import type { ProxyEditorNode, ProxyEditorPayload } from "../client";
import { tr } from "../i18n";
import {
  applyTransportAndTlsOptions,
  extractExtraNodeOptions,
  FINGERPRINTS as SHARED_FINGERPRINTS,
  NETWORK_TYPES,
  normalizeProtocolId,
  parseSimpleYamlResult,
  serializeSimpleYaml,
} from "./proxy-common";
import { findDefaultTargetGroups, uniqueNodeName } from "./proxy-edits";

export const BUILTIN_PROXIES = new Set(["DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE"]);
export const MOBILE_BUILTIN_PROXIES = new Set(["DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "PASS-RULE", "GLOBAL"]);

export function isBuiltinProxy(name: string, includeExtended = false): boolean {
  return includeExtended ? MOBILE_BUILTIN_PROXIES.has(name) : BUILTIN_PROXIES.has(name);
}

export interface ProtocolMeta {
  id: string;
  label: string;
  desktopTitle: string;
  defaultPort: number;
  supportsTls: boolean;
  supportsTransport: boolean;
}

export const PROTOCOLS: ProtocolMeta[] = [
  { id: "vless", label: "VLESS", desktopTitle: "VLESS", defaultPort: 443, supportsTls: true, supportsTransport: true },
  { id: "vmess", label: "VMess", desktopTitle: "VMess", defaultPort: 443, supportsTls: true, supportsTransport: true },
  { id: "trojan", label: "Trojan", desktopTitle: "Trojan", defaultPort: 443, supportsTls: true, supportsTransport: true },
  { id: "ss", label: "Shadowsocks", desktopTitle: "Shadowsocks (SS)", defaultPort: 8388, supportsTls: false, supportsTransport: false },
  { id: "hysteria2", label: "Hysteria2", desktopTitle: "Hysteria2", defaultPort: 443, supportsTls: true, supportsTransport: false },
  { id: "tuic", label: "TUIC", desktopTitle: "TUIC", defaultPort: 443, supportsTls: true, supportsTransport: false },
  { id: "wireguard", label: "WireGuard", desktopTitle: "WireGuard", defaultPort: 51820, supportsTls: false, supportsTransport: false },
  { id: "socks5", label: "SOCKS5", desktopTitle: "SOCKS5", defaultPort: 1080, supportsTls: true, supportsTransport: false },
  { id: "http", label: "HTTP", desktopTitle: "HTTP", defaultPort: 8080, supportsTls: true, supportsTransport: false },
];

export const DESKTOP_PROTOCOLS = PROTOCOLS.map((p) => ({ value: p.id, title: p.desktopTitle }));

export const TRANSPORTS = [
  { value: "tcp", title: "TCP" },
  { value: "ws", title: "WebSocket (WS)" },
  { value: "grpc", title: "gRPC" },
  { value: "h2", title: "HTTP/2 (H2)" },
  { value: "httpupgrade", title: "HTTPUpgrade" },
];

const FINGERPRINT_TITLES: Record<string, string> = {
  "": "Default",
  chrome: "Chrome",
  firefox: "Firefox",
  safari: "Safari",
  ios: "iOS",
  android: "Android",
  edge: "Edge",
  random: "Random",
};

export const FINGERPRINT_OPTIONS = SHARED_FINGERPRINTS.map((value) => ({
  value,
  title: FINGERPRINT_TITLES[value] ?? value,
}));

export const GROUP_TYPES = [
  { id: "select", zh: "手动", en: "Manual" },
  { id: "url-test", zh: "自动选择", en: "Auto" },
  { id: "fallback", zh: "故障转移", en: "Fallback" },
  { id: "load-balance", zh: "负载均衡", en: "Balance" },
] as const;

export function protocolLabel(type?: string): string {
  const key = String(type ?? "").toLowerCase();
  const found = PROTOCOLS.find((p) => p.id === key);
  if (found) return found.label;
  if (key === "shadowsocks") return "Shadowsocks";
  if (key === "hy2") return "Hysteria2";
  if (key === "wg") return "WireGuard";
  return type || "Proxy";
}

export interface DesktopNodeForm {
  type: string;
  name: string;
  server: string;
  port: string;
  uuid: string;
  password: string;
  username: string;
  cipher: string;
  alterId: string;
  flow: string;
  privateKey: string;
  publicKey: string;
  ip: string;
  ipv6: string;
  obfs: string;
  obfsPassword: string;
  congestionController: string;
  tls: boolean;
  sni: string;
  fingerprint: string;
  alpn: string;
  skipCertVerify: boolean;
  realityPublicKey: string;
  realityShortId: string;
  realitySupportX25519Mlkem768: boolean;
  network: string;
  wsPath: string;
  wsHost: string;
  grpcServiceName: string;
  h2Path: string;
  h2Host: string;
  advancedYaml: string;
}

export interface MobileNodeDraft {
  protocol: string;
  name: string;
  server: string;
  port: string;
  // Auth
  uuid: string;
  password: string;
  cipher: string;
  alterId: string;
  flow: string;
  encryption: string;
  udp: boolean;
  obfs: string;
  obfsPassword: string;
  upMbps: string;
  downMbps: string;
  congestionController: string;
  udpRelayMode: string;
  privateKey: string;
  publicKey: string;
  ip: string;
  presharedKey: string;
  mtu: string;
  username: string;
  // Transport & Security
  tls: boolean;
  sni: string;
  fingerprint: string;
  skipCertVerify: boolean;
  alpn: string;
  realityPublicKey: string;
  realityShortId: string;
  realitySupportX25519Mlkem768: boolean;
  network: string;
  wsPath: string;
  wsHost: string;
  grpcServiceName: string;
  // Groups
  targetGroups: string[];
  // Advanced YAML Override
  advancedYaml: string;
}

/** Exact managed keys for Desktop's StructuredNodeForm YAML round-trip. */
export const DESKTOP_STRUCTURED_OPTION_KEYS = new Set([
  "name", "type", "server", "port",
  "uuid", "password", "username", "cipher", "alterId", "flow",
  "private-key", "public-key", "ip", "ipv6", "obfs", "obfs-password", "congestion-controller",
  "tls", "servername", "sni", "client-fingerprint", "alpn", "skip-cert-verify",
  "reality-opts", "network", "ws-opts", "grpc-opts", "h2-opts",
]);

/** Exact managed keys for Mobile's NodeEditorDraft YAML round-trip. */
export const MOBILE_MANAGED_OPTION_KEYS = new Set([
  "type", "uuid", "password", "cipher", "alterId", "flow", "encryption", "udp",
  "obfs", "obfs-password", "up", "down", "congestion-controller", "udp-relay-mode",
  "private-key", "public-key", "ip", "pre-shared-key", "mtu", "username",
  "tls", "servername", "sni", "client-fingerprint", "skip-cert-verify", "alpn",
  "reality-opts", "network", "ws-opts", "grpc-opts", "h2-opts",
]);

function readTransportParts(opts: Record<string, any>) {
  const reality = opts["reality-opts"] && typeof opts["reality-opts"] === "object" ? opts["reality-opts"] as Record<string, any> : {};
  const wsOpts = opts["ws-opts"] && typeof opts["ws-opts"] === "object" ? opts["ws-opts"] as Record<string, any> : {};
  const wsHeaders = wsOpts.headers && typeof wsOpts.headers === "object" ? wsOpts.headers as Record<string, any> : {};
  const grpcOpts = opts["grpc-opts"] && typeof opts["grpc-opts"] === "object" ? opts["grpc-opts"] as Record<string, any> : {};
  const h2Opts = opts["h2-opts"] && typeof opts["h2-opts"] === "object" ? opts["h2-opts"] as Record<string, any> : {};
  const alpnList = Array.isArray(opts.alpn) ? opts.alpn.map(String).join(", ") : typeof opts.alpn === "string" ? opts.alpn : "";
  const h2HostStr = Array.isArray(h2Opts.host) ? h2Opts.host.map(String).join(", ") : String(h2Opts.host ?? "");
  return { reality, wsOpts, wsHeaders, grpcOpts, h2Opts, alpnList, h2HostStr };
}

function isImplicitTls(type: string): boolean {
  return type === "trojan" || type === "hysteria2" || type === "tuic";
}

export function extractDesktopNodeForm(row: any): DesktopNodeForm {
  const opts: Record<string, any> = { ...(row?.options ?? {}) };
  const type = normalizeProtocolId(String(opts.type ?? row?.type ?? "vless"));
  const { reality, wsOpts, wsHeaders, grpcOpts, h2Opts, alpnList, h2HostStr } = readTransportParts(opts);
  const extra = extractExtraNodeOptions(opts, DESKTOP_STRUCTURED_OPTION_KEYS);
  const hasTls = Boolean(opts.tls || isImplicitTls(type));
  const sniKey = isImplicitTls(type) ? (opts.sni ?? opts.servername ?? "") : (opts.servername ?? opts.sni ?? "");
  return {
    type,
    name: String(row?.name ?? ""),
    server: String(row?.server ?? opts.server ?? ""),
    port: row?.port ? String(row.port) : opts.port ? String(opts.port) : "443",
    uuid: String(opts.uuid ?? ""),
    password: String(opts.password ?? ""),
    username: String(opts.username ?? ""),
    cipher: String(opts.cipher ?? (type === "vmess" ? "auto" : "aes-128-gcm")),
    alterId: opts.alterId !== undefined ? String(opts.alterId) : "0",
    flow: String(opts.flow ?? ""),
    privateKey: String(opts["private-key"] ?? ""),
    publicKey: String(opts["public-key"] ?? ""),
    ip: String(opts.ip ?? ""),
    ipv6: String(opts.ipv6 ?? ""),
    obfs: String(opts.obfs ?? ""),
    obfsPassword: String(opts["obfs-password"] ?? ""),
    congestionController: String(opts["congestion-controller"] ?? ""),
    tls: hasTls,
    sni: String(sniKey),
    fingerprint: String(opts["client-fingerprint"] ?? ""),
    alpn: alpnList,
    skipCertVerify: Boolean(opts["skip-cert-verify"]),
    realityPublicKey: String(reality["public-key"] ?? ""),
    realityShortId: String(reality["short-id"] ?? ""),
    realitySupportX25519Mlkem768: reality["support-x25519mlkem768"] === true,
    network: String(opts.network ?? "tcp").toLowerCase(),
    wsPath: String(wsOpts.path ?? ""),
    wsHost: String(wsHeaders.Host ?? wsHeaders.host ?? ""),
    grpcServiceName: String(grpcOpts["grpc-service-name"] ?? ""),
    h2Path: String(h2Opts.path ?? ""),
    h2Host: h2HostStr,
    advancedYaml: Object.keys(extra).length ? serializeSimpleYaml(extra) : "",
  };
}

export function buildDesktopNodeValue(form: DesktopNodeForm): {
  name: string;
  type: string;
  server: string;
  port: number;
  options: Record<string, any>;
} {
  const server = form.server.trim();
  const port = Number(form.port.trim());
  if (!server) throw new Error(tr("请填写服务器地址", "Server address is required"));
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error(tr("端口必须是 1 到 65535 之间的整数", "Port must be an integer between 1 and 65535"));
  }
  const type = form.type.trim().toLowerCase() || "vless";
  const name = form.name.trim() || `${type.toUpperCase()}-${server}`;
  const res = parseSimpleYamlResult(form.advancedYaml);
  if (!res.ok) throw new Error(res.error);
  const options: Record<string, any> = { ...res.value, type };

  if (type === "vless") {
    if (form.uuid.trim()) options.uuid = form.uuid.trim();
    if (form.flow.trim()) options.flow = form.flow.trim();
  } else if (type === "vmess") {
    if (form.uuid.trim()) options.uuid = form.uuid.trim();
    options.cipher = form.cipher.trim() || "auto";
    options.alterId = Number(form.alterId.trim() || "0") || 0;
  } else if (type === "trojan") {
    if (form.password.trim()) options.password = form.password.trim();
  } else if (type === "ss") {
    options.cipher = form.cipher.trim() || "aes-128-gcm";
    if (form.password.trim()) options.password = form.password.trim();
  } else if (type === "hysteria2") {
    if (form.password.trim()) options.password = form.password.trim();
    if (form.obfs.trim()) options.obfs = form.obfs.trim();
    if (form.obfsPassword.trim()) options["obfs-password"] = form.obfsPassword.trim();
  } else if (type === "tuic") {
    if (form.uuid.trim()) options.uuid = form.uuid.trim();
    if (form.password.trim()) options.password = form.password.trim();
    if (form.congestionController.trim()) options["congestion-controller"] = form.congestionController.trim();
  } else if (type === "wireguard") {
    if (form.privateKey.trim()) options["private-key"] = form.privateKey.trim();
    if (form.publicKey.trim()) options["public-key"] = form.publicKey.trim();
    if (form.ip.trim()) options.ip = form.ip.trim();
    if (form.ipv6.trim()) options.ipv6 = form.ipv6.trim();
  } else if (type === "socks5" || type === "http") {
    if (form.username.trim()) options.username = form.username.trim();
    if (form.password.trim()) options.password = form.password.trim();
  } else {
    if (form.password.trim()) options.password = form.password.trim();
    if (form.uuid.trim()) options.uuid = form.uuid.trim();
  }

  applyTransportAndTlsOptions(options, { ...form, type, deleteDisabledTls: true });
  return { name, type, server, port, options };
}

export function createEmptyMobileNodeDraft(protocol = "vless", targetGroups: string[] = []): MobileNodeDraft {
  const meta = PROTOCOLS.find((p) => p.id === protocol) ?? PROTOCOLS[0];
  return {
    protocol,
    name: "",
    server: "",
    port: String(meta.defaultPort),
    uuid: "",
    password: "",
    cipher: protocol === "ss" ? "aes-128-gcm" : "auto",
    alterId: "0",
    flow: "",
    encryption: "none",
    udp: true,
    obfs: "",
    obfsPassword: "",
    upMbps: "",
    downMbps: "",
    congestionController: "bbr",
    udpRelayMode: "native",
    privateKey: "",
    publicKey: "",
    ip: "",
    presharedKey: "",
    mtu: "",
    username: "",
    tls: protocol === "vless" || isImplicitTls(protocol),
    sni: "",
    fingerprint: "chrome",
    skipCertVerify: false,
    alpn: "",
    realityPublicKey: "",
    realityShortId: "",
    realitySupportX25519Mlkem768: false,
    network: "tcp",
    wsPath: "/",
    wsHost: "",
    grpcServiceName: "",
    targetGroups,
    advancedYaml: "",
  };
}

export function extractMobileNodeDraft(
  node: ProxyEditorNode,
  editor: ProxyEditorPayload,
  duplicate = false,
  currentGroupName?: string,
): MobileNodeDraft {
  const protocol = normalizeProtocolId(node.type || String(node.options?.type ?? "vless"));
  const opts = (node.options ?? {}) as Record<string, any>;
  const base = createEmptyMobileNodeDraft(protocol);
  const { reality, wsOpts, wsHeaders, grpcOpts, h2Opts, alpnList, h2HostStr } = readTransportParts(opts);
  const extra = extractExtraNodeOptions(opts, MOBILE_MANAGED_OPTION_KEYS);

  const memberGroups = editor.groups
    .filter((g) => !g.deleted && !g.missing && g.members.includes(node.name))
    .map((g) => g.name);

  const existingNames = new Set(editor.nodes.map((n) => n.name));
  const displayName = duplicate ? uniqueNodeName(`${node.name} Copy`, existingNames) : node.name;
  const network = String(opts.network ?? "tcp");

  return {
    ...base,
    protocol,
    name: displayName,
    server: node.server ?? "",
    port: node.port ? String(node.port) : String(base.port),
    uuid: String(opts.uuid ?? ""),
    password: String(opts.password ?? ""),
    cipher: String(opts.cipher ?? (protocol === "ss" ? "aes-128-gcm" : "auto")),
    alterId: opts.alterId !== undefined ? String(opts.alterId) : "0",
    flow: String(opts.flow ?? ""),
    encryption: String(opts.encryption ?? "none"),
    udp: opts.udp !== false,
    obfs: String(opts.obfs ?? ""),
    obfsPassword: String(opts["obfs-password"] ?? ""),
    upMbps: String(opts.up ?? ""),
    downMbps: String(opts.down ?? ""),
    congestionController: String(opts["congestion-controller"] ?? "bbr"),
    udpRelayMode: String(opts["udp-relay-mode"] ?? "native"),
    privateKey: String(opts["private-key"] ?? ""),
    publicKey: String(opts["public-key"] ?? ""),
    ip: String(opts.ip ?? ""),
    presharedKey: String(opts["pre-shared-key"] ?? ""),
    mtu: opts.mtu !== undefined ? String(opts.mtu) : "",
    username: String(opts.username ?? ""),
    tls: opts.tls === true || isImplicitTls(protocol),
    sni: String(opts.servername ?? opts.sni ?? ""),
    fingerprint: String(opts["client-fingerprint"] ?? ""),
    skipCertVerify: opts["skip-cert-verify"] === true,
    alpn: alpnList,
    realityPublicKey: String(reality["public-key"] ?? ""),
    realityShortId: String(reality["short-id"] ?? ""),
    realitySupportX25519Mlkem768: reality["support-x25519mlkem768"] === true,
    network,
    wsPath: String(wsOpts.path ?? (network === "h2" ? h2Opts.path ?? "" : "")),
    wsHost: String(wsHeaders.Host ?? wsHeaders.host ?? (network === "h2" ? h2HostStr : "")),
    grpcServiceName: String(grpcOpts["grpc-service-name"] ?? ""),
    targetGroups: memberGroups.length ? memberGroups : findDefaultTargetGroups(editor, currentGroupName),
    advancedYaml: serializeSimpleYaml(extra),
  };
}

export function buildMobileNodeOptions(d: MobileNodeDraft, advanced: Record<string, unknown>): Record<string, unknown> {
  const opts: Record<string, unknown> = { ...advanced, type: d.protocol };
  const p = d.protocol;

  if (p === "vless") {
    if (d.uuid.trim()) opts.uuid = d.uuid.trim();
    if (d.flow.trim()) opts.flow = d.flow.trim();
    if (d.encryption.trim() && d.encryption.trim() !== "none") opts.encryption = d.encryption.trim();
    opts.udp = d.udp;
  } else if (p === "vmess") {
    if (d.uuid.trim()) opts.uuid = d.uuid.trim();
    opts.alterId = Number.isFinite(Number(d.alterId)) ? Math.max(0, Math.floor(Number(d.alterId))) : 0;
    opts.cipher = d.cipher.trim() || "auto";
    opts.udp = d.udp;
  } else if (p === "trojan") {
    if (d.password) opts.password = d.password;
    opts.udp = d.udp;
  } else if (p === "ss") {
    opts.cipher = d.cipher.trim() || "aes-128-gcm";
    if (d.password) opts.password = d.password;
    opts.udp = d.udp;
  } else if (p === "hysteria2") {
    if (d.password) opts.password = d.password;
    if (d.obfs.trim()) opts.obfs = d.obfs.trim();
    if (d.obfsPassword) opts["obfs-password"] = d.obfsPassword;
    if (d.upMbps.trim()) opts.up = d.upMbps.trim();
    if (d.downMbps.trim()) opts.down = d.downMbps.trim();
  } else if (p === "tuic") {
    if (d.uuid.trim()) opts.uuid = d.uuid.trim();
    if (d.password) opts.password = d.password;
    if (d.congestionController.trim()) opts["congestion-controller"] = d.congestionController.trim();
    if (d.udpRelayMode.trim()) opts["udp-relay-mode"] = d.udpRelayMode.trim();
  } else if (p === "wireguard") {
    if (d.privateKey.trim()) opts["private-key"] = d.privateKey.trim();
    if (d.publicKey.trim()) opts["public-key"] = d.publicKey.trim();
    if (d.ip.trim()) opts.ip = d.ip.trim();
    if (d.presharedKey.trim()) opts["pre-shared-key"] = d.presharedKey.trim();
    if (d.mtu.trim() && Number.isFinite(Number(d.mtu))) opts.mtu = Math.floor(Number(d.mtu));
    opts.udp = true;
  } else if (p === "socks5" || p === "http") {
    if (d.username.trim()) opts.username = d.username.trim();
    if (d.password) opts.password = d.password;
    opts.udp = d.udp;
  }

  const meta = PROTOCOLS.find((item) => item.id === p);
  applyTransportAndTlsOptions(opts, {
    type: p,
    tls: d.tls,
    sni: d.sni,
    fingerprint: d.fingerprint,
    alpn: d.alpn,
    skipCertVerify: d.skipCertVerify,
    realityPublicKey: d.realityPublicKey,
    realityShortId: d.realityShortId,
    realitySupportX25519Mlkem768: d.realitySupportX25519Mlkem768,
    network: d.network,
    wsPath: d.wsPath,
    wsHost: d.wsHost,
    grpcServiceName: d.grpcServiceName,
    h2Path: d.wsPath,
    h2Host: d.wsHost,
    allowTls: !!meta?.supportsTls,
    allowTransport: !!meta?.supportsTransport,
    deleteDisabledTls: false,
  });

  return opts;
}

export function extractTransportSummary(opts: Record<string, unknown>, protocol: string): string {
  const p = normalizeProtocolId(protocol);
  if (p === "wireguard") return tr("UDP 隧道", "UDP tunnel");
  if (p === "ss") {
    const udp = opts.udp !== false ? "UDP" : tr("仅 TCP", "TCP only");
    return opts.plugin ? `${String(opts.plugin)} · ${udp}` : udp;
  }
  const parts: string[] = [];
  const tls = opts.tls === true || isImplicitTls(p);
  if (tls) parts.push("TLS");
  if (opts["reality-opts"] && typeof opts["reality-opts"] === "object") parts.push("Reality");
  const net = String(opts.network ?? "tcp").toUpperCase();
  if (p !== "hysteria2" && p !== "tuic") parts.push(net);
  if (opts["skip-cert-verify"] === true) parts.push(tr("跳过校验", "Insecure"));
  return parts.length ? parts.join(" · ") : tr("默认传输", "Default transport");
}

export function formatDesktopTransportSummary(form: DesktopNodeForm): string {
  const parts: string[] = [];
  if (form.tls || isImplicitTls(form.type)) parts.push("TLS");
  if (form.realityPublicKey.trim() || form.realitySupportX25519Mlkem768) parts.push("Reality");
  if (form.network && form.network !== "tcp") parts.push(form.network.toUpperCase());
  else if (!["wireguard", "hysteria2", "tuic"].includes(form.type)) parts.push("TCP");
  if (form.sni.trim()) parts.push(form.sni.trim());
  return parts.join(" · ") || tr("默认", "Default");
}

export function autoUpdateSummary(updateHours: number | null | undefined, globalHours: number | undefined): string {
  if (updateHours === 0) return tr("不自动更新", "Manual update");
  if (typeof updateHours === "number" && updateHours > 0) return tr(`每 ${updateHours}h 自动更新`, `Every ${updateHours}h`);
  if (globalHours && globalHours > 0) return tr(`跟随全局 (每 ${globalHours}h)`, `Global (${globalHours}h)`);
  return tr("跟随全局 (关闭)", "Global (off)");
}

export { NETWORK_TYPES, SHARED_FINGERPRINTS };
