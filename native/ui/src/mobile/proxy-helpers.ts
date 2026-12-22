import type { ParsedProxyNode, ProxyEditorGroup, ProxyEditorNode, ProxyEditorPayload, ProxyEdits } from "../client";
import { tr } from "../i18n";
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
  FINGERPRINTS,
  findDefaultTargetGroups,
  generateLocalId,
  mergeDiff,
  NETWORK_TYPES,
  normalizeProtocolId,
  serializeSimpleYaml,
  SS_CIPHERS,
  uniqueNodeName,
  VMESS_CIPHERS,
  wouldCreateGroupCycle,
  wouldCreateGroupCycleFromGraph,
};

export const BUILTIN_PROXIES = new Set(["DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "PASS-RULE", "GLOBAL"]);

export function isBuiltinProxy(name: string): boolean {
  return BUILTIN_PROXIES.has(name);
}

export interface ProtocolMeta {
  id: string;
  label: string;
  defaultPort: number;
  supportsTls: boolean;
  supportsTransport: boolean;
}

export const PROTOCOLS: ProtocolMeta[] = [
  { id: "vless", label: "VLESS", defaultPort: 443, supportsTls: true, supportsTransport: true },
  { id: "vmess", label: "VMess", defaultPort: 443, supportsTls: true, supportsTransport: true },
  { id: "trojan", label: "Trojan", defaultPort: 443, supportsTls: true, supportsTransport: true },
  { id: "ss", label: "Shadowsocks", defaultPort: 8388, supportsTls: false, supportsTransport: false },
  { id: "hysteria2", label: "Hysteria2", defaultPort: 443, supportsTls: true, supportsTransport: false },
  { id: "tuic", label: "TUIC", defaultPort: 443, supportsTls: true, supportsTransport: false },
  { id: "wireguard", label: "WireGuard", defaultPort: 51820, supportsTls: false, supportsTransport: false },
  { id: "socks5", label: "SOCKS5", defaultPort: 1080, supportsTls: true, supportsTransport: false },
  { id: "http", label: "HTTP", defaultPort: 8080, supportsTls: true, supportsTransport: false },
];

export function protocolLabel(type?: string): string {
  const key = String(type ?? "").toLowerCase();
  const found = PROTOCOLS.find((p) => p.id === key);
  if (found) return found.label;
  if (key === "shadowsocks") return "Shadowsocks";
  if (key === "hy2") return "Hysteria2";
  if (key === "wg") return "WireGuard";
  return type || "Proxy";
}

export function extractTransportSummary(opts: Record<string, unknown>, protocol: string): string {
  const p = normalizeProtocolId(protocol);
  if (p === "wireguard") return tr("UDP 隧道", "UDP tunnel");
  if (p === "ss") {
    const udp = opts.udp !== false ? "UDP" : tr("仅 TCP", "TCP only");
    return opts.plugin ? `${String(opts.plugin)} · ${udp}` : udp;
  }
  const parts: string[] = [];
  const tls = opts.tls === true || p === "trojan" || p === "hysteria2" || p === "tuic";
  if (tls) parts.push("TLS");
  if (opts["reality-opts"] && typeof opts["reality-opts"] === "object") parts.push("Reality");
  const net = String(opts.network ?? "tcp").toUpperCase();
  if (p !== "hysteria2" && p !== "tuic") parts.push(net);
  if (opts["skip-cert-verify"] === true) parts.push(tr("跳过校验", "Insecure"));
  return parts.length ? parts.join(" · ") : tr("默认传输", "Default transport");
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
