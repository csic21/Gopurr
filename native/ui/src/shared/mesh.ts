import { tr } from "../i18n";

export interface MeshDevice {
  id: string;
  name: string;
  dnsName: string;
  os: string;
  owner: string;
  login: string;
  ips: string[];
  tags: string[];
  online: boolean;
  active: boolean;
  lastSeen: string;
  path: string;
}

export interface MeshService {
  protocol: string;
  port: number;
}

export interface MeshVisit {
  key: string;
  deviceId: string;
  device: string;
  owner: string;
  login: string;
  remote: string;
  local: string;
  protocol: string;
  active: boolean;
  firstSeen: string;
  lastSeen: string;
}

export interface MeshSnapshot {
  managed: boolean;
  started: boolean;
  busy: boolean;
  action: string;
  autoConnect: boolean;
  accessReady: boolean;
  error: string;
  monitorError: string;
  updated: string;
  status: {
    installed: boolean;
    official: boolean;
    running: boolean;
    shieldsKnown: boolean;
    shieldsUp: boolean;
    state: string;
    version: string;
    authURL: string;
    tailnet: string;
    self: MeshDevice;
    peers: MeshDevice[];
    services: MeshService[];
    blocked: string[];
    health: string[];
  };
  visits: MeshVisit[];
}

export interface MeshProbeResult {
  deviceId: string;
  state: string;
  message: string;
  port: number;
  checked: string;
}

export interface ClipboardPeer {
  deviceId: string;
  name: string;
  online: boolean;
  blocked: boolean;
  allowSend: boolean;
  allowReceive: boolean;
  fingerprint?: string;
  pinMismatch?: boolean;
}

export interface PendingClipboardFile {
  token: string;
  fromDeviceId: string;
  fromDevice: string;
  kind: string;
  size: number;
  fileName?: string;
  mime?: string;
  expiresAt: string;
  ready?: boolean;
}

export interface ClipboardStatus {
  enabled: boolean;
  autoSend: boolean;
  supportsWatch: boolean;
  meshRunning: boolean;
  selfDeviceId?: string;
  selfFingerprint?: string;
  peers: ClipboardPeer[];
  lastActivity?: string;
  error?: string;
  pendingFile?: PendingClipboardFile;
}

export interface ClipboardPermissions {
  batteryIgnored: boolean;
  notificationsGranted: boolean;
  notificationsCanRequest: boolean;
}

export const PROBE_PRESETS = [
  { port: "22", label: "SSH · 22" },
  { port: "3389", label: "RDP · 3389" },
  { port: "5900", label: "VNC · 5900" },
  { port: "8080", label: "HTTP · 8080" },
] as const;

export const INBOUND_PRESETS = ["8080/tcp", "5555/tcp", "22/tcp", "3389/tcp", "5900/tcp"] as const;

export function deviceIP(device?: { ips?: string[] } | null): string {
  const ips = device?.ips ?? [];
  return ips.find((ip) => !ip.includes(":")) ?? ips[0] ?? "";
}

export function formatClipBytes(n: number): string {
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(2)} GiB`;
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MiB`;
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${Math.max(0, n)} B`;
}

export function serviceProtocol(services?: { protocol: string; port: number }[], sep = ","): string {
  return (services ?? []).map((s) => `${s.port}/${s.protocol}`).join(sep);
}

export function peerDirection(p: { allowSend?: boolean; allowReceive?: boolean }): string {
  return p.allowSend && p.allowReceive ? "both" : p.allowSend ? "send" : p.allowReceive ? "receive" : "paused";
}

export function directionFlags(dir: string): { allowSend: boolean; allowReceive: boolean } {
  return { allowSend: dir === "both" || dir === "send", allowReceive: dir === "both" || dir === "receive" };
}

export function filterMeshDevices<
  T extends { name?: string; dnsName?: string; owner?: string; login?: string; os?: string; ips?: string[]; tags?: string[] },
>(devices: T[], query: string): T[] {
  const q = query.trim().toLowerCase();
  if (!q) return devices;
  return devices.filter((d) =>
    [d.name, d.dnsName, d.owner, d.login, d.os, ...(d.ips ?? [])].join(" ").toLowerCase().includes(q),
  );
}

export function peerClipStatusLabel(peer: {
  pinMismatch?: boolean;
  blocked?: boolean;
  online?: boolean;
  fingerprint?: string;
}): string {
  if (peer.pinMismatch) return tr("指纹不匹配，已拒绝同步", "Fingerprint mismatch · sync refused");
  if (peer.blocked) return tr("组网已封禁", "Blocked");
  return `${peer.online ? tr("在线", "Online") : tr("离线", "Offline")}${peer.fingerprint ? ` · ${tr("指纹", "Fingerprint")} ${peer.fingerprint}` : ""}`;
}

export function clipboardDirectionItems(): { value: string; title: string }[] {
  return [
    { value: "both", title: tr("双向同步", "Two-way") },
    { value: "send", title: tr("仅发给它", "Send only") },
    { value: "receive", title: tr("仅接收它", "Receive only") },
    { value: "paused", title: tr("暂停同步", "Paused") },
  ];
}

export function defaultProbePort(device: { os?: string }): string {
  const os = (device.os ?? "").toLowerCase();
  if (os.includes("windows")) return "3389";
  if (os.includes("mac") || os.includes("darwin")) return "5900";
  return "22";
}

export function probeProtocol(port: number): string {
  if (port === 3389) return "rdp";
  if (port === 5900) return "vnc";
  return "ssh";
}

export function formatPathShort(path?: string): string {
  const p = (path ?? "").trim();
  if (!p) return "";
  if (p.toLowerCase() === "direct") return tr("直连", "Direct");
  if (p.toLowerCase().startsWith("derp")) return p.toUpperCase().replace("DERP(", "DERP (");
  return p;
}

export function appendServicePreset(current: string, preset: string): string {
  const existing = current
    .split(/[\s,，]+/)
    .map((v) => v.trim())
    .filter(Boolean);
  if (existing.some((v) => v.toLowerCase() === preset.toLowerCase())) return existing.join(", ");
  return [...existing, preset].join(", ");
}
