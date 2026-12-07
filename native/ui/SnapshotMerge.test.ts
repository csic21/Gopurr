import { expect, test } from "nsh/test";
import { mergeDesktopSnapshot } from "./src/desktop/snapshot";
import { knownSnapshotRevisions } from "./src/desktop/client";

function snapshot(revision: number) {
  return {
    apiVersion: 2,
    status: { kernel: true, traffic: { up: revision, down: revision * 2 }, connections: revision },
    history: [{ up: revision, down: revision * 2 }],
    prefs: { appearance: "dark", language: "en" },
    profiles: [{ id: "daily", name: "Daily", updated: "2026-11-14" }],
    groups: [{ name: "Route", now: "One", members: [{ name: "One" }] }],
  };
}

test("identical snapshots keep the previous object identity", () => {
  const previous = snapshot(1);
  const next = snapshot(1);
  expect(mergeDesktopSnapshot(previous, next, "settings")).toBe(previous);
});

test("static pages ignore live traffic while retaining changed settings", () => {
  const previous = snapshot(1);
  const next = snapshot(2);
  next.prefs.language = "zh-Hans";
  const merged = mergeDesktopSnapshot(previous, next, "settings");
  expect(merged.status.traffic.up).toBe(1);
  expect(merged.status.connections).toBe(1);
  expect(merged.history).toBe(previous.history);
  expect(merged.prefs.language).toBe("zh-Hans");
  expect(merged.prefs).not.toBe(previous.prefs);
});

test("page-specific fields do not survive a page switch as undefined keys", () => {
  const previous = snapshot(1);
  const next: any = { apiVersion: 2, status: previous.status, prefs: previous.prefs };
  const merged = mergeDesktopSnapshot(previous, next, "settings");
  expect(Object.keys(merged).sort()).toEqual(["apiVersion", "prefs", "status"]);
  expect("groups" in merged).toBe(false);
  expect("profiles" in merged).toBe(false);
});

test("unchanged subtrees survive a changed sibling", () => {
  const previous = snapshot(1);
  const next = snapshot(2);
  const merged = mergeDesktopSnapshot(previous, next, "overview");
  expect(merged.status.traffic.up).toBe(2);
  expect(merged.history).not.toBe(previous.history);
  expect(merged.profiles).toBe(previous.profiles);
  expect(merged.prefs).toBe(previous.prefs);
});

test("unchanged fast path reuses previous subtrees, skips absent keys, and preserves root identity", () => {
  const previous: any = {
    ...snapshot(1),
    revisions: { profiles: "p1", groups: "slim:g1" },
  };
  const next: any = {
    apiVersion: 2,
    status: { kernel: true, traffic: { up: 99, down: 198 }, connections: 9 },
    history: [{ up: 99, down: 198 }],
    prefs: { appearance: "dark", language: "en" },
    revisions: { profiles: "p1", groups: "slim:g1" },
    unchanged: ["profiles", "groups", "absentPayload"],
  };
  const merged = mergeDesktopSnapshot(previous, next, "settings");
  expect(merged).toBe(previous);
  expect("unchanged" in merged).toBe(false);
  expect("absentPayload" in merged).toBe(false);
  expect(merged.profiles).toBe(previous.profiles);
  expect(merged.groups).toBe(previous.groups);

  // When one sibling changes, unchanged keys still keep their exact object identities.
  const nextChanged: any = {
    apiVersion: 2,
    status: { kernel: true, traffic: { up: 2, down: 4 }, connections: 2 },
    history: [{ up: 2, down: 4 }],
    prefs: { appearance: "light", language: "en" },
    revisions: { profiles: "p1", groups: "full:g1" },
    unchanged: ["profiles", "missingSection"],
    groups: [{ name: "Route", now: "Two", members: [{ name: "Two" }] }],
  };
  const mergedChanged = mergeDesktopSnapshot(previous, nextChanged, "proxies");
  expect(mergedChanged).not.toBe(previous);
  expect(mergedChanged.profiles).toBe(previous.profiles);
  expect(mergedChanged.prefs.appearance).toBe("light");
  expect(mergedChanged.groups[0].now).toBe("Two");
  expect("unchanged" in mergedChanged).toBe(false);
  expect("missingSection" in mergedChanged).toBe(false);
});

test("knownSnapshotRevisions sends only present keys and drops slim groups on proxies page", () => {
  const snap: any = {
    apiVersion: 2,
    status: {},
    prefs: {},
    network: {},
    features: {},
    profiles: [{ id: "p1" }],
    groups: [{ name: "Select", members: [] }],
    history: [],
    service: {},
    capabilities: {},
    revisions: {
      profiles: "p-rev-1",
      groups: "slim:g-rev-1",
      effectiveRules: "r-rev-1", // absent from snap!
    },
  };
  expect(knownSnapshotRevisions(snap, "overview")).toEqual({
    profiles: "p-rev-1",
    groups: "slim:g-rev-1",
  });
  expect(knownSnapshotRevisions(snap, "proxies")).toEqual({
    profiles: "p-rev-1",
  });

  snap.revisions.groups = "full:g-rev-1";
  expect(knownSnapshotRevisions(snap, "proxies")).toEqual({
    profiles: "p-rev-1",
    groups: "full:g-rev-1",
  });

  expect(knownSnapshotRevisions({ ...snap, revisions: undefined }, "overview")).toBeUndefined();
});
