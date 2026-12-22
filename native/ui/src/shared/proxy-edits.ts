import { tr } from "../i18n";
import { mergeDiff } from "./proxy-common";

export interface ProxyEditNodeLike {
  source?: string;
  localId?: string;
  name: string;
  type?: string;
  server?: string;
  port?: number;
  options?: Record<string, any>;
  base?: { name?: string; server?: string; port?: number; options?: Record<string, any> } | null;
}

export interface ProxyEditGroupLike {
  source?: string;
  name: string;
  type?: string;
  members?: string[];
  inheritedMembers?: string[];
  appendMembers?: string[];
  explicitMembers?: boolean;
  explicit?: boolean;
  deleted?: boolean;
  missing?: boolean;
  base?: { name?: string; type?: string; members?: string[] } | null;
}

export interface ProxyEditsLike {
  nodes?: any[];
  groups?: any[];
}

export interface ProxyEditorLike {
  isPureLocal?: boolean;
  nodes?: ProxyEditNodeLike[];
  groups?: ProxyEditGroupLike[];
  edits?: ProxyEditsLike | null;
}

export function cloneEdits(edits?: ProxyEditsLike | null): { nodes: any[]; groups: any[] } {
  if (!edits) return { nodes: [], groups: [] };
  const cloned = JSON.parse(JSON.stringify(edits)) as ProxyEditsLike;
  return {
    nodes: Array.isArray(cloned.nodes) ? cloned.nodes : [],
    groups: Array.isArray(cloned.groups) ? cloned.groups : [],
  };
}

export function compactEdits(edits: { nodes?: any[]; groups?: any[] }): { nodes?: any[]; groups?: any[] } | null {
  const nodes = (edits.nodes ?? []).filter(Boolean);
  const groups = (edits.groups ?? []).filter(Boolean);
  if (!nodes.length && !groups.length) return null;
  return { ...(nodes.length ? { nodes } : {}), ...(groups.length ? { groups } : {}) };
}

export function generateLocalId(suffix?: number): string {
  const mid = suffix !== undefined ? `${suffix}-` : "";
  return `local-${Date.now()}-${mid}${Math.random().toString(36).slice(2, 7)}`;
}

export function uniqueNodeName(desired: string, existingNames: Set<string>): string {
  const base = desired.trim() || "Node";
  if (!existingNames.has(base)) return base;
  for (let i = 2; i < 1000; i++) {
    const candidate = `${base} (${i})`;
    if (!existingNames.has(candidate)) return candidate;
  }
  return `${base}-${Date.now()}`;
}

export function groupsContainingNode(editor: ProxyEditorLike | null | undefined, nodeName: string): string[] {
  if (!editor || !nodeName) return [];
  const out: string[] = [];
  for (const g of editor.groups ?? []) {
    if (g.deleted || g.missing) continue;
    if ((g.members ?? []).includes(nodeName)) out.push(g.name);
  }
  return out;
}

export function findDefaultTargetGroups(editor: ProxyEditorLike | null | undefined, currentGroupName?: string): string[] {
  if (!editor) return [];
  const activeGroups = (editor.groups ?? []).filter((g) => !g.deleted && !g.missing);
  if (currentGroupName) {
    const found = activeGroups.find((g) => g.name === currentGroupName && String(g.type ?? "").toLowerCase() === "select");
    if (found) return [found.name];
  }
  const firstSelect = activeGroups.find((g) => String(g.type ?? "").toLowerCase() === "select");
  if (firstSelect) return [firstSelect.name];
  return activeGroups[0] ? [activeGroups[0].name] : [];
}

function findGroupEditIndex(list: any[], group: ProxyEditGroupLike): number {
  return list.findIndex((ge) => (group.source ? ge.source === group.source : !ge.source && ge.name === group.name));
}

export function upsertGroupMembership(
  edits: { nodes: any[]; groups: any[] },
  group: ProxyEditGroupLike,
  nodeName: string,
  oldNodeName: string,
  include: boolean,
  isPureLocal?: boolean,
): void {
  const effectiveOld = oldNodeName || nodeName;
  const list = edits.groups;
  const idx = findGroupEditIndex(list, group);
  const existing = idx >= 0 ? list[idx] : undefined;
  const currentMembers = existing?.members ? [...existing.members] : [...(group.members ?? [])];
  const inherited = group.inheritedMembers ?? (group.source ? (group.base?.members ?? []) : []);
  const explicit = Boolean(group.explicitMembers || group.explicit || !group.source || isPureLocal || existing?.members !== undefined);

  if (explicit) {
    let nextMembers = currentMembers;
    if (include) {
      const oldIdx = effectiveOld !== nodeName ? nextMembers.indexOf(effectiveOld) : -1;
      if (oldIdx >= 0) nextMembers[oldIdx] = nodeName;
      else if (!nextMembers.includes(nodeName)) nextMembers.push(nodeName);
      else if (effectiveOld === nodeName) return;
    } else {
      const filtered = nextMembers.filter((m) => m !== effectiveOld && m !== nodeName);
      if (filtered.length === nextMembers.length) return;
      nextMembers = filtered;
    }
    const nextEdit: any = existing
      ? { ...existing, members: nextMembers }
      : { source: group.source ?? "", ...(group.source ? {} : { name: group.name, type: group.type }), members: nextMembers };
    delete nextEdit.appendMembers;
    if (idx >= 0) list[idx] = nextEdit;
    else list.push(nextEdit);
    return;
  }

  // Follow-subscription mode: use appendMembers when possible.
  const inheritedSet = new Set(inherited);
  const currentAppends: string[] = existing?.appendMembers ? [...existing.appendMembers] : [...(group.appendMembers ?? [])];
  if (include) {
    if (inheritedSet.has(nodeName) || currentAppends.includes(nodeName)) return;
    const nextAppends = [...currentAppends, nodeName];
    const nextEdit: any = existing ? { ...existing, appendMembers: nextAppends } : { source: group.source, appendMembers: nextAppends };
    if (idx >= 0) list[idx] = nextEdit;
    else list.push(nextEdit);
    return;
  }

  const nextAppends = currentAppends.filter((m) => m !== effectiveOld && m !== nodeName);
  const hadInherited = inheritedSet.has(effectiveOld) || inheritedSet.has(nodeName);
  if (hadInherited) {
    const nextMembers = (group.members ?? []).filter((m) => m !== effectiveOld && m !== nodeName);
    const nextEdit: any = existing ? { ...existing, members: nextMembers } : { source: group.source, members: nextMembers };
    delete nextEdit.appendMembers;
    if (idx >= 0) list[idx] = nextEdit;
    else list.push(nextEdit);
  } else if (nextAppends.length !== currentAppends.length && existing) {
    const nextEdit: any = { ...existing, appendMembers: nextAppends.length ? nextAppends : undefined };
    const isEmpty = !nextEdit.name && !nextEdit.type && !nextEdit.members && !(nextEdit.appendMembers?.length) && !nextEdit.delete;
    if (isEmpty) list.splice(idx, 1);
    else list[idx] = nextEdit;
  }
}

export function buildSaveNodeEdits(
  editor: ProxyEditorLike,
  params: {
    editingNode: ProxyEditNodeLike | null;
    name: string;
    server: string;
    port: number;
    options: Record<string, any>;
    targetGroups: string[];
  },
): { edits: { nodes: any[]; groups: any[] }; savedName: string } {
  const edits = cloneEdits(editor.edits);
  const editing = params.editingNode;
  const finalName = params.name.trim();
  const finalServer = params.server.trim();
  const finalPort = params.port;
  const isNew = !editing || (!editing.source && !editing.localId);
  const isLocal = !editing?.source;
  const localId = editing?.localId || (isLocal ? generateLocalId() : "");
  const prevIdx = edits.nodes.findIndex((n) => (localId ? n.localId === localId : n.source === editing?.source));
  const prev = prevIdx >= 0 ? edits.nodes[prevIdx] : undefined;
  const aliases = editing?.source && editing.name !== editing.source && editing.name !== finalName
    ? [...new Set([...(prev?.aliases ?? []), editing.name])].filter((a) => a !== finalName && a !== editing.source)
    : editing && !editing.source && editing.name && editing.name !== finalName
      ? [...new Set([...(prev?.aliases ?? []), editing.name])].filter((a) => a !== finalName)
      : prev?.aliases;

  const entry: any = {
    source: editing?.source ?? "",
    ...(localId ? { localId } : {}),
    ...(aliases?.length ? { aliases } : {}),
  };

  if (isLocal) {
    entry.name = finalName;
    entry.server = finalServer;
    entry.port = finalPort;
    entry.options = params.options;
  } else {
    const base = editing?.base;
    if (!base || base.name !== finalName) entry.name = finalName;
    if (!base || base.server !== finalServer) entry.server = finalServer;
    if (!base || base.port !== finalPort) entry.port = finalPort;
    const optDiff = mergeDiff(base?.options ?? {}, params.options);
    if (optDiff && typeof optDiff === "object" && !Array.isArray(optDiff)) {
      entry.options = optDiff;
    }
  }

  const unchanged = !isLocal && entry.name === undefined && entry.server === undefined && entry.port === undefined && entry.options === undefined;
  if (prevIdx >= 0) {
    if (unchanged) edits.nodes.splice(prevIdx, 1);
    else edits.nodes[prevIdx] = entry;
  } else if (!unchanged || isNew) {
    edits.nodes.push(entry);
  }

  const desiredGroups = new Set(params.targetGroups);
  const oldName = editing?.name ?? "";
  for (const group of editor.groups ?? []) {
    if (group.deleted || group.missing) continue;
    const shouldInclude = desiredGroups.has(group.name);
    const members = group.members ?? [];
    const currentlyIncluded = Boolean(oldName && members.includes(oldName));
    if (!editing && !shouldInclude) continue;
    if (editing && currentlyIncluded === shouldInclude && (!shouldInclude || oldName === finalName)) continue;
    upsertGroupMembership(edits, group, finalName, oldName, shouldInclude, editor.isPureLocal);
  }

  return { edits, savedName: finalName };
}

export function buildBatchAddNodesEdits(
  editor: ProxyEditorLike,
  nodes: { name?: string; type?: string; server: string; port: number; options?: Record<string, any> }[],
  targetGroups: string[],
  fallbackTypeLabel?: (type?: string) => string,
): { edits: { nodes: any[]; groups: any[] }; addedNames: string[] } {
  const edits = cloneEdits(editor.edits);
  const existingNames = new Set<string>((editor.nodes ?? []).map((n) => n.name));
  for (const g of editor.groups ?? []) existingNames.add(g.name);
  const addedNames: string[] = [];

  for (let i = 0; i < nodes.length; i++) {
    const n = nodes[i];
    const typeLabel = fallbackTypeLabel ? fallbackTypeLabel(n.type) : (n.type || "proxy");
    const candidate = uniqueNodeName(n.name || `${typeLabel}-${n.server}`, existingNames);
    existingNames.add(candidate);
    addedNames.push(candidate);
    const opts: Record<string, any> = { ...(n.options ?? {}), type: n.options?.type ?? n.type ?? "vless" };
    delete opts.name;
    delete opts.server;
    delete opts.port;
    edits.nodes.push({
      source: "",
      localId: generateLocalId(i),
      name: candidate,
      server: n.server,
      port: n.port,
      options: opts,
    });
  }

  const desiredGroups = new Set(targetGroups);
  for (const group of editor.groups ?? []) {
    if (group.deleted || group.missing || !desiredGroups.has(group.name)) continue;
    for (const nodeName of addedNames) {
      upsertGroupMembership(edits, group, nodeName, "", true, editor.isPureLocal);
    }
  }
  return { edits, addedNames };
}

/** Shared single-node delete builder with empty-group constraint check. */
export function buildDeleteNodeEdits(
  editor: ProxyEditorLike,
  node: ProxyEditNodeLike,
): { edits: { nodes: any[]; groups: any[] }; error?: string } {
  const edits = cloneEdits(editor.edits);
  const nodeName = node.name;
  const targetNames = new Set([nodeName, node.source].filter(Boolean) as string[]);

  for (const g of editor.groups ?? []) {
    if (g.deleted || g.missing) continue;
    const members = g.members ?? [];
    if (members.some((m) => targetNames.has(m)) && members.every((m) => targetNames.has(m))) {
      return {
        edits,
        error: tr(
          `无法删除“${nodeName}”：它是策略组“${g.name}”的唯一成员，请先向该策略组添加其他成员。`,
          `Cannot delete “${nodeName}”: it is the only member of group “${g.name}”. Add another member first.`,
        ),
      };
    }
  }

  if (node.source && editor.isPureLocal) {
    edits.nodes = edits.nodes.filter((n) => n.source !== node.source);
    edits.nodes.push({ source: node.source, delete: true });
  } else {
    edits.nodes = edits.nodes.filter((n) => (node.localId ? n.localId !== node.localId : n.source !== node.source));
  }

  scrubGroupMembers(editor, edits, targetNames);
  return { edits };
}

/** Shared batch node delete builder with empty-group guard. */
export function buildBatchDeleteNodesEdits(
  editor: ProxyEditorLike,
  targets: ProxyEditNodeLike[],
): { edits: { nodes: any[]; groups: any[] } | null; error?: string } {
  const edits = cloneEdits(editor.edits);
  const localIds = new Set<string>();
  const localNamesWithoutId = new Set<string>();
  const sources = new Set<string>();
  const targetNames = new Set<string>();

  for (const node of targets) {
    if (node.name) targetNames.add(node.name);
    if (node.source) targetNames.add(node.source);
    if (!node.source) {
      if (node.localId) localIds.add(node.localId);
      else if (node.name) localNamesWithoutId.add(node.name);
    } else if (editor.isPureLocal) {
      sources.add(node.source);
    }
  }

  for (const g of editor.groups ?? []) {
    if (g.deleted || g.missing) continue;
    const members = g.members ?? [];
    if (members.length > 0 && members.some((m) => targetNames.has(m)) && members.every((m) => targetNames.has(m))) {
      return {
        edits: null,
        error: tr(
          `无法删除所选节点：策略组“${g.name}”将没有剩余成员。`,
          `Cannot delete selected nodes: group “${g.name}” would become empty.`,
        ),
      };
    }
  }

  edits.nodes = edits.nodes.filter((n) => {
    if (!n.source) {
      if (n.localId && localIds.has(n.localId)) return false;
      if (!n.localId && n.name && localNamesWithoutId.has(n.name)) return false;
      return true;
    }
    return !sources.has(n.source);
  });
  for (const source of sources) edits.nodes.push({ source, delete: true });

  scrubGroupMembers(editor, edits, targetNames);
  return { edits: compactEdits(edits) as { nodes: any[]; groups: any[] } | null };
}

function scrubGroupMembers(
  editor: ProxyEditorLike,
  edits: { nodes: any[]; groups: any[] },
  targetNames: Set<string>,
): void {
  if (!targetNames.size) return;
  for (const group of editor.groups ?? []) {
    if (group.deleted || group.missing) continue;
    const idx = findGroupEditIndex(edits.groups, group);
    const existing = idx >= 0 ? edits.groups[idx] : undefined;
    const currentMembers: string[] = existing?.members ? [...existing.members] : [...(group.members ?? [])];
    const currentAppends: string[] = existing?.appendMembers ? [...existing.appendMembers] : [...(group.appendMembers ?? [])];
    const explicit = Boolean(group.explicitMembers || group.explicit || !group.source || editor.isPureLocal || existing?.members !== undefined);
    if (explicit) {
      if (!currentMembers.some((m) => targetNames.has(m))) continue;
      const nextMembers = currentMembers.filter((m) => !targetNames.has(m));
      const nextEdit: any = existing
        ? { ...existing, members: nextMembers }
        : { source: group.source ?? "", ...(group.source ? {} : { name: group.name, type: group.type }), members: nextMembers };
      if (idx >= 0) edits.groups[idx] = nextEdit;
      else edits.groups.push(nextEdit);
    } else {
      const hasInheritedHit = (group.inheritedMembers ?? []).some((m) => targetNames.has(m));
      const hasAppendHit = currentAppends.some((m) => targetNames.has(m));
      if (!hasInheritedHit && !hasAppendHit) continue;
      if (hasInheritedHit) {
        const nextMembers = (group.members ?? []).filter((m) => !targetNames.has(m));
        const nextEdit: any = existing ? { ...existing, members: nextMembers } : { source: group.source, members: nextMembers };
        delete nextEdit.appendMembers;
        if (idx >= 0) edits.groups[idx] = nextEdit;
        else edits.groups.push(nextEdit);
      } else if (existing) {
        const nextAppends = currentAppends.filter((m) => !targetNames.has(m));
        const nextEdit: any = { ...existing, appendMembers: nextAppends.length ? nextAppends : undefined };
        const isEmpty = !nextEdit.name && !nextEdit.type && !nextEdit.members && !(nextEdit.appendMembers?.length) && !nextEdit.delete;
        if (isEmpty) edits.groups.splice(idx, 1);
        else edits.groups[idx] = nextEdit;
      }
    }
  }
}

export function buildResetNodeEdits(editor: ProxyEditorLike, node: ProxyEditNodeLike): { nodes: any[]; groups: any[] } {
  const edits = cloneEdits(editor.edits);
  edits.nodes = edits.nodes.filter((n) => (node.source ? n.source !== node.source : n.localId !== node.localId));
  return edits;
}

export function buildAssignGroupsEdits(
  editor: ProxyEditorLike,
  nodeNames: string[],
  groupNames: string[],
  mode: "set" | "add",
): { nodes: any[]; groups: any[] } {
  const edits = cloneEdits(editor.edits);
  const selectedGroups = new Set(groupNames);
  for (const group of editor.groups ?? []) {
    if (group.deleted || group.missing) continue;
    const members = group.members ?? [];
    for (const nodeName of nodeNames) {
      if (mode === "add") {
        if (selectedGroups.has(group.name)) {
          upsertGroupMembership(edits, group, nodeName, "", true, editor.isPureLocal);
        }
      } else {
        const shouldInclude = selectedGroups.has(group.name);
        if (shouldInclude !== members.includes(nodeName)) {
          upsertGroupMembership(edits, group, nodeName, "", shouldInclude, editor.isPureLocal);
        }
      }
    }
  }
  return edits;
}

export function buildSaveGroupEdits(
  editor: ProxyEditorLike,
  params: {
    editingGroup: ProxyEditGroupLike | null;
    name: string;
    type: string;
    explicitMode: boolean;
    members: string[];
    appendMembers: string[];
    inheritedMembers?: string[];
  },
): { edits: { nodes: any[]; groups: any[] }; savedName: string } {
  const trimmedName = params.name.trim();
  if (!trimmedName) throw new Error(tr("请填写策略组名称", "Policy group name is required"));
  const effectiveCount = params.explicitMode
    ? params.members.length
    : (params.inheritedMembers?.length ?? 0) + params.appendMembers.length;
  if (params.inheritedMembers !== undefined && effectiveCount === 0) {
    throw new Error(tr("策略组至少需要一个成员", "A policy group must contain at least one member"));
  }
  const edits = cloneEdits(editor.edits);
  const editing = params.editingGroup;
  const list = edits.groups;
  const isLocal = !editing?.source;
  const prevIdx = editing ? findGroupEditIndex(list, editing) : -1;
  const prev = prevIdx >= 0 ? list[prevIdx] : undefined;
  const aliases = editing?.source && editing.name !== editing.source && editing.name !== trimmedName
    ? [...new Set([...(prev?.aliases ?? []), editing.name])].filter((a) => a !== trimmedName && a !== editing.source)
    : prev?.aliases;

  const entry: any = {
    source: editing?.source ?? "",
    ...(aliases?.length ? { aliases } : {}),
  };

  if (isLocal) {
    entry.name = trimmedName;
    entry.type = params.type || "select";
    entry.members = [...params.members];
  } else {
    const base = editing?.base;
    if (!base || base.name !== trimmedName) entry.name = trimmedName;
    if (!base || String(base.type ?? "select").toLowerCase() !== (params.type || "select")) entry.type = params.type || "select";
    if (params.explicitMode) {
      if (!base?.members || JSON.stringify(params.members) !== JSON.stringify(base.members)) {
        entry.members = [...params.members];
      }
    } else if (params.appendMembers.length > 0) {
      entry.appendMembers = [...params.appendMembers];
    }
  }

  const unchanged = !isLocal && entry.name === undefined && entry.type === undefined && entry.members === undefined && entry.appendMembers === undefined;
  if (prevIdx >= 0) {
    if (unchanged) list.splice(prevIdx, 1);
    else list[prevIdx] = entry;
  } else if (!unchanged) {
    list.push(entry);
  }
  return { edits, savedName: trimmedName };
}

export function buildDeleteGroupEdits(editor: ProxyEditorLike, group: ProxyEditGroupLike): { nodes: any[]; groups: any[] } {
  const edits = cloneEdits(editor.edits);
  edits.groups = edits.groups.filter((g) => !(group.source ? g.source === group.source : !g.source && g.name === group.name));
  if (group.source) edits.groups.push({ source: group.source, delete: true });
  return edits;
}

export function buildResetGroupEdits(editor: ProxyEditorLike, group: ProxyEditGroupLike): { nodes: any[]; groups: any[] } {
  const edits = cloneEdits(editor.edits);
  edits.groups = edits.groups.filter((g) => !(group.source ? g.source === group.source : !g.source && g.name === group.name));
  return edits;
}

/** Precompute adjacency map once so checking N candidates does not rebuild the graph N times. */
export function buildGroupCycleGraph(groups: ProxyEditGroupLike[]): Map<string, string[]> {
  const byName = new Map<string, string[]>();
  for (const g of groups) {
    if (!g.deleted && !g.missing) byName.set(g.name, g.members ?? []);
  }
  return byName;
}

export function wouldCreateGroupCycleFromGraph(
  byName: Map<string, string[]>,
  groupName: string,
  candidate: string,
): boolean {
  if (!groupName || !candidate) return false;
  if (candidate === groupName) return true;
  const visited = new Set<string>();
  const queue = [candidate];
  while (queue.length) {
    const cur = queue.shift()!;
    if (cur === groupName) return true;
    if (visited.has(cur)) continue;
    visited.add(cur);
    const next = byName.get(cur);
    if (next) {
      for (const m of next) queue.push(m);
    }
  }
  return false;
}

export function wouldCreateGroupCycle(
  groups: ProxyEditGroupLike[],
  groupName: string,
  candidate: string,
): boolean {
  return wouldCreateGroupCycleFromGraph(buildGroupCycleGraph(groups), groupName, candidate);
}
