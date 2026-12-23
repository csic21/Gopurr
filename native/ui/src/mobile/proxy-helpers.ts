import type { ParsedProxyNode, ProxyEditorGroup, ProxyEditorNode, ProxyEditorPayload, ProxyEdits } from "../client";
import {
  FINGERPRINTS,
  mergeDiff,
  NETWORK_TYPES,
  normalizeProtocolId,
  parseSimpleYamlResult,
  serializeSimpleYaml,
  SS_CIPHERS,
  VMESS_CIPHERS,
} from "../shared/proxy-common";
import {
  extractTransportSummary,
  isBuiltinProxy as sharedIsBuiltinProxy,
  MOBILE_BUILTIN_PROXIES,
  PROTOCOLS,
  protocolLabel,
  type ProtocolMeta,
} from "../shared/node-form";
import {
  buildAssignGroupsEdits as sharedBuildAssignGroupsEdits,
  buildBatchAddNodesEdits as sharedBuildBatchAddNodesEdits,
  buildDeleteGroupEdits as sharedBuildDeleteGroupEdits,
  buildDeleteNodeEdits as sharedBuildDeleteNodeEdits,
  buildGroupCycleGraph,
  buildResetGroupEdits as sharedBuildResetGroupEdits,
  buildResetNodeEdits as sharedBuildResetNodeEdits,
  buildSaveGroupEdits as sharedBuildSaveGroupEdits,
  buildSaveNodeEdits as sharedBuildSaveNodeEdits,
  cloneEdits,
  compactEdits,
  findDefaultTargetGroups,
  generateLocalId,
  uniqueNodeName,
  wouldCreateGroupCycle,
  wouldCreateGroupCycleFromGraph,
} from "../shared/proxy-edits";

export {
  buildGroupCycleGraph,
  cloneEdits,
  compactEdits,
  extractTransportSummary,
  FINGERPRINTS,
  findDefaultTargetGroups,
  generateLocalId,
  mergeDiff,
  NETWORK_TYPES,
  normalizeProtocolId,
  PROTOCOLS,
  protocolLabel,
  serializeSimpleYaml,
  SS_CIPHERS,
  uniqueNodeName,
  VMESS_CIPHERS,
  wouldCreateGroupCycle,
  wouldCreateGroupCycleFromGraph,
};
export type { ProtocolMeta };

export const BUILTIN_PROXIES = MOBILE_BUILTIN_PROXIES;

export function isBuiltinProxy(name: string): boolean {
  return sharedIsBuiltinProxy(name, true);
}

export function parseAdvancedYaml(text: string): { ok: true; value: Record<string, unknown> } | { ok: false; error: string } {
  return parseSimpleYamlResult(text, { rejectReservedKeys: true });
}

export function buildSaveNodeEdits(
  editor: ProxyEditorPayload,
  params: {
    editingNode: ProxyEditorNode | null;
    name: string;
    server: string;
    port: number;
    options: Record<string, unknown>;
    targetGroups: string[];
  },
): ProxyEdits | null {
  return compactEdits(sharedBuildSaveNodeEdits(editor, params).edits) as ProxyEdits | null;
}

export function buildBatchAddNodesEdits(
  editor: ProxyEditorPayload,
  nodes: ParsedProxyNode[],
  targetGroups: string[],
): ProxyEdits | null {
  return compactEdits(sharedBuildBatchAddNodesEdits(editor, nodes, targetGroups, protocolLabel).edits) as ProxyEdits | null;
}

export function buildDeleteNodeEdits(editor: ProxyEditorPayload, node: ProxyEditorNode): ProxyEdits | null {
  const res = sharedBuildDeleteNodeEdits(editor, node);
  if (res.error) throw new Error(res.error);
  return compactEdits(res.edits) as ProxyEdits | null;
}

export function buildResetNodeEdits(editor: ProxyEditorPayload, node: ProxyEditorNode): ProxyEdits | null {
  return compactEdits(sharedBuildResetNodeEdits(editor, node)) as ProxyEdits | null;
}

export function buildAssignGroupsEdits(
  editor: ProxyEditorPayload,
  nodeNames: string[],
  groupNames: string[],
  mode: "set" | "add",
): ProxyEdits | null {
  return compactEdits(sharedBuildAssignGroupsEdits(editor, nodeNames, groupNames, mode)) as ProxyEdits | null;
}

export function buildSaveGroupEdits(
  editor: ProxyEditorPayload,
  params: {
    editingGroup: ProxyEditorGroup | null;
    name: string;
    type: string;
    explicitMode: boolean;
    members: string[];
    appendMembers: string[];
  },
): ProxyEdits | null {
  return compactEdits(sharedBuildSaveGroupEdits(editor, params).edits) as ProxyEdits | null;
}

export function buildDeleteGroupEdits(editor: ProxyEditorPayload, group: ProxyEditorGroup): ProxyEdits | null {
  return compactEdits(sharedBuildDeleteGroupEdits(editor, group)) as ProxyEdits | null;
}

export function buildResetGroupEdits(editor: ProxyEditorPayload, group: ProxyEditorGroup): ProxyEdits | null {
  return compactEdits(sharedBuildResetGroupEdits(editor, group)) as ProxyEdits | null;
}
