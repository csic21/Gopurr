import type { Page } from "./types";

const hasOwn = Object.prototype.hasOwnProperty;

function sameValue(a: any, b: any): boolean {
  if (a === b) return true;
  if (a === null || b === null || typeof a !== "object" || typeof b !== "object") return false;
  const aIsArray = Array.isArray(a);
  if (aIsArray !== Array.isArray(b)) return false;
  if (aIsArray) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!sameValue(a[i], b[i])) return false;
    }
    return true;
  }
  const ak = Object.keys(a);
  const bk = Object.keys(b);
  if (ak.length !== bk.length) return false;
  for (let i = 0; i < ak.length; i++) {
    const key = ak[i];
    if (!hasOwn.call(b, key) || !sameValue(a[key], b[key])) return false;
  }
  return true;
}

function mergeValue(previous: any, next: any): any {
  if (previous === next) return previous;
  if (previous === null || next === null || typeof previous !== "object" || typeof next !== "object") {
    return next;
  }
  const prevIsArray = Array.isArray(previous);
  if (prevIsArray !== Array.isArray(next)) return next;
  if (prevIsArray) {
    if (previous.length !== next.length) return next;
    for (let i = 0; i < previous.length; i++) {
      if (!sameValue(previous[i], next[i])) return next;
    }
    return previous;
  }
  const nextKeys = Object.keys(next);
  const prevKeys = Object.keys(previous);
  const result: Record<string, any> = {};
  let same = nextKeys.length === prevKeys.length;
  for (let i = 0; i < nextKeys.length; i++) {
    const key = nextKeys[i];
    const hasPrev = hasOwn.call(previous, key);
    const merged = hasPrev ? mergeValue(previous[key], next[key]) : next[key];
    result[key] = merged;
    if (same && (!hasPrev || merged !== previous[key])) same = false;
  }
  return same ? previous : result;
}

function mergeStatus(
  prevStatus: Record<string, any>,
  nextStatus: Record<string, any>,
  ignoreConns: boolean,
): Record<string, any> {
  const nextKeys = Object.keys(nextStatus);
  const prevKeys = Object.keys(prevStatus);
  const result: Record<string, any> = {};
  let same = true;
  let count = 0;
  let sawTraffic = false;
  let sawConnections = false;
  for (let i = 0; i < nextKeys.length; i++) {
    const key = nextKeys[i];
    if (key === "traffic" && hasOwn.call(prevStatus, "traffic")) {
      sawTraffic = true;
      result.traffic = prevStatus.traffic;
      count++;
      continue;
    }
    if (ignoreConns && key === "connections" && hasOwn.call(prevStatus, "connections")) {
      sawConnections = true;
      result.connections = prevStatus.connections;
      count++;
      continue;
    }
    if (nextStatus[key] === undefined) continue;
    const hasPrev = hasOwn.call(prevStatus, key);
    const merged = hasPrev ? mergeValue(prevStatus[key], nextStatus[key]) : nextStatus[key];
    result[key] = merged;
    count++;
    if (same && (!hasPrev || merged !== prevStatus[key])) same = false;
  }
  if (!sawTraffic && hasOwn.call(prevStatus, "traffic")) {
    result.traffic = prevStatus.traffic;
    count++;
  }
  if (ignoreConns && !sawConnections && hasOwn.call(prevStatus, "connections")) {
    result.connections = prevStatus.connections;
    count++;
  }
  return same && count === prevKeys.length ? prevStatus : result;
}

/**
 * Snapshots cross a JSON boundary and contain fresh objects even when their
 * values did not change. Reuse the previous identities in a single bottom-up
 * pass so NSH keeps rows, lists and controls still, and refresh can skip a
 * commit when the visible page did not change.
 */
export function mergeDesktopSnapshot(previous: any, next: any, requestedPage?: Page): any {
  if (!previous) return next;
  if (!next || typeof next !== "object") return next;
  if (Array.isArray(previous) || Array.isArray(next) || typeof previous !== "object") {
    return mergeValue(previous, next);
  }
  const unchangedList: unknown[] | null = Array.isArray(next.unchanged) ? next.unchanged : null;
  if (previous === next && !unchangedList) return previous;

  const unchangedSet = unchangedList ? new Set<string>() : null;
  if (unchangedList && unchangedSet) {
    for (let i = 0; i < unchangedList.length; i++) {
      const k = unchangedList[i];
      if (typeof k === "string" && k !== "unchanged") unchangedSet.add(k);
    }
  }

  // The backend writes live traffic and connection counts into every
  // snapshot, and sampling history changes every second as well. Keep them
  // out of static pages so a sample alone does not re-render controls that
  // are not visible. Navigation fetches the requested page after switching.
  const ignoreLiveStatus = Boolean(requestedPage && requestedPage !== "overview" && next.status && previous.status);
  const ignoreConns = ignoreLiveStatus && requestedPage !== "conns";
  const ignoreHistory = Boolean(requestedPage && requestedPage !== "overview");

  const prevKeys = Object.keys(previous);
  const nextKeys = Object.keys(next);
  const result: Record<string, any> = {};
  let same = true;
  let resultCount = 0;

  for (let i = 0; i < nextKeys.length; i++) {
    const key = nextKeys[i];
    if (key === "unchanged") continue;
    if (unchangedSet?.has(key)) continue;
    if (key === "history" && ignoreHistory) {
      if (hasOwn.call(previous, "history") && previous.history !== undefined) {
        result.history = previous.history;
        resultCount++;
      }
      continue;
    }
    if (next[key] === undefined) continue;
    const hasPrev = hasOwn.call(previous, key);
    let merged: any;
    if (
      key === "status" &&
      ignoreLiveStatus &&
      next.status &&
      typeof next.status === "object" &&
      !Array.isArray(next.status) &&
      previous.status &&
      typeof previous.status === "object" &&
      !Array.isArray(previous.status)
    ) {
      merged = mergeStatus(previous.status, next.status, ignoreConns);
    } else {
      merged = hasPrev ? mergeValue(previous[key], next[key]) : next[key];
    }
    result[key] = merged;
    resultCount++;
    if (same && (!hasPrev || merged !== previous[key])) same = false;
  }

  // Page snapshots omit fields that belong to other pages, and incremental
  // snapshots omit keys listed in `unchanged`. Retaining an absent key as
  // `undefined` would defeat identity reuse and the no-commit fast path.
  if (unchangedSet) {
    for (const key of unchangedSet) {
      if (hasOwn.call(result, key)) continue;
      if (!hasOwn.call(previous, key) || previous[key] === undefined) continue;
      result[key] = previous[key];
      resultCount++;
    }
  }

  return same && resultCount === prevKeys.length ? previous : result;
}
