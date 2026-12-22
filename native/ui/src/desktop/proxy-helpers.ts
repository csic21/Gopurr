import { tr } from "../i18n";
import {
  applyTransportAndTlsOptions,
  detectInputKind,
  extractExtraNodeOptions,
  FINGERPRINTS as SHARED_FINGERPRINTS,
  fmtExpiryCountdown,
  fmtRelativeTime,
  mergeDiff,
  normalizeProtocolId,
  parseSimpleYamlResult,
  runConcurrentPool,
  serializeSimpleYaml,
  SS_CIPHERS,
  VMESS_CIPHERS,
} from "../shared/proxy-common";

export { detectInputKind, fmtExpiryCountdown, fmtRelativeTime, mergeDiff, runConcurrentPool, SS_CIPHERS, VMESS_CIPHERS };

export const BUILTIN_PROXIES = new Set(["DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE"]);

export function isBuiltinNode(name: string): boolean {
  return BUILTIN_PROXIES.has(name);
}

export const PROTOCOLS = [
  { value: "vless", title: "VLESS" },
  { value: "vmess", title: "VMess" },
  { value: "trojan", title: "Trojan" },
  { value: "ss", title: "Shadowsocks (SS)" },
  { value: "hysteria2", title: "Hysteria2" },
  { value: "tuic", title: "TUIC" },
  { value: "wireguard", title: "WireGuard" },
  { value: "socks5", title: "SOCKS5" },
  { value: "http", title: "HTTP" },
] as const;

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

export const FINGERPRINTS = SHARED_FINGERPRINTS.map((value) => ({
  value,
  title: FINGERPRINT_TITLES[value] ?? value,
}));

export interface StructuredNodeForm {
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

const STRUCTURED_OPTION_KEYS = new Set([
  "name", "type", "server", "port",
  "uuid", "password", "username", "cipher", "alterId", "flow",
  "private-key", "public-key", "ip", "ipv6", "obfs", "obfs-password", "congestion-controller",
  "tls", "servername", "sni", "client-fingerprint", "alpn", "skip-cert-verify",
  "reality-opts", "network", "ws-opts", "grpc-opts", "h2-opts",
]);

/** Lightweight YAML object parser for the Advanced YAML Override box (maps, nested maps, lists, scalars). */
export function parseSimpleYaml(text: string): Record<string, any> {
  const res = parseSimpleYamlResult(text);
  if (!res.ok) throw new Error(res.error);
  return res.value;
}

export function stringifySimpleYaml(obj: Record<string, any>, indent = 0): string {
  return serializeSimpleYaml(obj, indent);
}

export function extractNodeForm(row: any): StructuredNodeForm {
  const opts: Record<string, any> = { ...(row?.options ?? {}) };
  const type = normalizeProtocolId(String(opts.type ?? row?.type ?? "vless"));
  const reality = opts["reality-opts"] && typeof opts["reality-opts"] === "object" ? opts["reality-opts"] : {};
  const wsOpts = opts["ws-opts"] && typeof opts["ws-opts"] === "object" ? opts["ws-opts"] : {};
  const wsHeaders = wsOpts.headers && typeof wsOpts.headers === "object" ? wsOpts.headers : {};
  const grpcOpts = opts["grpc-opts"] && typeof opts["grpc-opts"] === "object" ? opts["grpc-opts"] : {};
  const h2Opts = opts["h2-opts"] && typeof opts["h2-opts"] === "object" ? opts["h2-opts"] : {};
  const alpnList = Array.isArray(opts.alpn) ? opts.alpn.join(", ") : typeof opts.alpn === "string" ? opts.alpn : "";
  const extra = extractExtraNodeOptions(opts, STRUCTURED_OPTION_KEYS);
  const hasTls = Boolean(opts.tls || type === "trojan" || type === "hysteria2" || type === "tuic");
  const sniKey = type === "trojan" || type === "hysteria2" || type === "tuic" ? (opts.sni ?? opts.servername ?? "") : (opts.servername ?? opts.sni ?? "");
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
    h2Host: Array.isArray(h2Opts.host) ? h2Opts.host.join(", ") : String(h2Opts.host ?? ""),
    advancedYaml: Object.keys(extra).length ? serializeSimpleYaml(extra) : "",
  };
}

export function buildNodeValue(form: StructuredNodeForm): { name: string; type: string; server: string; port: number; options: Record<string, any> } {
  const server = form.server.trim();
  const port = Number(form.port.trim());
  if (!server) throw new Error(tr("请填写服务器地址", "Server address is required"));
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error(tr("端口必须是 1 到 65535 之间的整数", "Port must be an integer between 1 and 65535"));
  }
  const type = form.type.trim().toLowerCase() || "vless";
  const name = form.name.trim() || `${type.toUpperCase()}-${server}`;
  const extra = parseSimpleYaml(form.advancedYaml);
  const options: Record<string, any> = { ...extra, type };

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

export function transportSummary(form: StructuredNodeForm): string {
  const parts: string[] = [];
  if (form.tls || ["trojan", "hysteria2", "tuic"].includes(form.type)) parts.push("TLS");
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
