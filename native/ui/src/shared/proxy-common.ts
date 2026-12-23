import { tr } from "../i18n";

export const SS_CIPHERS = [
  "aes-128-gcm",
  "aes-256-gcm",
  "chacha20-ietf-poly1305",
  "2022-blake3-aes-128-gcm",
  "2022-blake3-aes-256-gcm",
  "2022-blake3-chacha20-poly1305",
  "none",
];

export const VMESS_CIPHERS = ["auto", "aes-128-gcm", "chacha20-poly1305", "zero", "none"];

export const NETWORK_TYPES = ["tcp", "ws", "grpc", "h2", "httpupgrade"];

export const FINGERPRINTS = ["", "chrome", "firefox", "safari", "ios", "android", "edge", "random"];

export function normalizeProtocolId(type?: string): string {
  const key = String(type ?? "").toLowerCase();
  if (key === "shadowsocks") return "ss";
  if (key === "hy2") return "hysteria2";
  if (key === "wg") return "wireguard";
  return key || "vless";
}

export function mergeDiff(base: unknown, value: unknown): unknown {
  if (JSON.stringify(base) === JSON.stringify(value)) return undefined;
  if (value && typeof value === "object" && !Array.isArray(value)) {
    const baseObj = base && typeof base === "object" && !Array.isArray(base) ? (base as Record<string, unknown>) : {};
    const valObj = value as Record<string, unknown>;
    const out: Record<string, unknown> = {};
    for (const key of new Set([...Object.keys(baseObj), ...Object.keys(valObj)])) {
      if (!(key in valObj)) out[key] = null;
      else {
        const diff = mergeDiff(baseObj[key], valObj[key]);
        if (diff !== undefined) out[key] = diff;
      }
    }
    return Object.keys(out).length ? out : undefined;
  }
  return value;
}

/** Quote-aware YAML comment stripper that preserves '#' inside single/double quotes and unquoted values. */
export function stripYamlComment(rawLine: string): string {
  let inSingle = false;
  let inDouble = false;
  for (let i = 0; i < rawLine.length; i++) {
    const ch = rawLine[i];
    if (inSingle) {
      if (ch === "'") {
        if (rawLine[i + 1] === "'") i++;
        else inSingle = false;
      }
      continue;
    }
    if (inDouble) {
      if (ch === "\\") {
        i++;
      } else if (ch === '"') {
        inDouble = false;
      }
      continue;
    }
    if (ch === "'") {
      inSingle = true;
    } else if (ch === '"') {
      inDouble = true;
    } else if (ch === "#" && (i === 0 || /\s/.test(rawLine[i - 1]))) {
      return rawLine.slice(0, i);
    }
  }
  return rawLine;
}

function parseYamlScalar(raw: string): unknown {
  const s = raw.trim();
  if (s === "" || s === "null" || s === "~") return null;
  if (s === "true") return true;
  if (s === "false") return false;
  if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
  if ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
    if (s.startsWith('"')) {
      try {
        return JSON.parse(s);
      } catch {
        return s.slice(1, -1);
      }
    }
    return s.slice(1, -1).replace(/''/g, "'");
  }
  if ((s.startsWith("[") && s.endsWith("]")) || (s.startsWith("{") && s.endsWith("}"))) {
    try {
      return JSON.parse(s);
    } catch {
      if (s.startsWith("[") && s.endsWith("]")) {
        const inner = s.slice(1, -1).trim();
        if (!inner) return [];
        return inner.split(",").map((part) => parseYamlScalar(part));
      }
    }
  }
  return s;
}

/** Canonical lightweight YAML / JSON object parser for Advanced YAML Override fields. */
export function parseSimpleYamlResult(
  text: string,
  options?: { rejectReservedKeys?: boolean },
): { ok: true; value: Record<string, any> } | { ok: false; error: string } {
  const trimmed = text.trim();
  if (!trimmed) return { ok: true, value: {} };
  if (trimmed.startsWith("{")) {
    try {
      const parsed = JSON.parse(trimmed);
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        return { ok: false, error: tr("高级 YAML 覆写必须是键值对映射", "Advanced YAML override must be a key-value mapping") };
      }
      return { ok: true, value: parsed as Record<string, any> };
    } catch (e) {
      return { ok: false, error: e instanceof Error ? e.message : tr("JSON/YAML 格式无效", "Invalid JSON/YAML syntax") };
    }
  }
  const lines = text.split(/\r?\n/);
  const root: Record<string, any> = {};
  const stack: { indent: number; target: Record<string, any> | any[]; key?: string }[] = [{ indent: -1, target: root }];
  for (let i = 0; i < lines.length; i++) {
    const rawLine = lines[i];
    const clean = stripYamlComment(rawLine);
    if (!clean.trim()) continue;
    const indent = rawLine.search(/\S/);
    const trimmedLine = clean.trim();
    while (stack.length > 1 && indent <= stack[stack.length - 1].indent) {
      stack.pop();
    }
    const parent = stack[stack.length - 1];
    if (trimmedLine.startsWith("- ")) {
      const val = parseYamlScalar(trimmedLine.slice(2));
      if (Array.isArray(parent.target)) {
        parent.target.push(val);
      } else if (parent.key && parent.target && typeof parent.target === "object") {
        if (!Array.isArray(parent.target[parent.key])) parent.target[parent.key] = [];
        (parent.target[parent.key] as any[]).push(val);
      } else {
        return { ok: false, error: tr(`第 ${i + 1} 行 YAML 列表缺少父键`, `Line ${i + 1}: YAML list has no parent key`) };
      }
      continue;
    }
    const colon = trimmedLine.indexOf(":");
    if (colon <= 0) {
      return { ok: false, error: tr(`第 ${i + 1} 行 YAML 格式无效：缺少冒号`, `Line ${i + 1}: missing ':' separator`) };
    }
    const key = trimmedLine.slice(0, colon).trim().replace(/^["']|["']$/g, "");
    const rest = trimmedLine.slice(colon + 1).trim();
    if (!key) {
      return { ok: false, error: tr(`第 ${i + 1} 行键名不能为空`, `Line ${i + 1}: key cannot be empty`) };
    }
    if (options?.rejectReservedKeys && (key === "name" || key === "server" || key === "port")) {
      return { ok: false, error: tr(`请在基础表单中填写 ${key}，不要放入高级覆写`, `Edit "${key}" in Basic info instead of Advanced YAML`) };
    }
    if (Array.isArray(parent.target)) {
      return { ok: false, error: tr(`第 ${i + 1} 行 YAML 缩进无效`, `Line ${i + 1}: invalid YAML indentation`) };
    }
    if (rest === "") {
      let nextIsList = false;
      for (let j = i + 1; j < lines.length; j++) {
        const nextClean = stripYamlComment(lines[j]).trim();
        if (!nextClean) continue;
        nextIsList = nextClean.startsWith("- ");
        break;
      }
      const child: Record<string, any> | any[] = nextIsList ? [] : {};
      parent.target[key] = child;
      stack.push({ indent, target: child, key });
    } else {
      parent.target[key] = parseYamlScalar(rest);
    }
  }
  return { ok: true, value: root };
}

export function serializeSimpleYaml(obj: Record<string, any>, indent = 0): string {
  const keys = Object.keys(obj);
  if (!keys.length) return "";
  const pad = "  ".repeat(indent);
  const lines: string[] = [];
  for (const key of keys) {
    const val = obj[key];
    if (val === undefined) continue;
    if (val === null) {
      lines.push(`${pad}${key}: null`);
    } else if (typeof val === "boolean" || typeof val === "number") {
      lines.push(`${pad}${key}: ${String(val)}`);
    } else if (typeof val === "string") {
      const needsQuote = val === "" || /[:#\n\r\t\[\]{},]|^\s|\s$|^(true|false|null|~|\d+(\.\d+)?)$/i.test(val);
      lines.push(`${pad}${key}: ${needsQuote ? JSON.stringify(val) : val}`);
    } else if (Array.isArray(val)) {
      if (!val.length) {
        lines.push(`${pad}${key}: []`);
      } else if (val.every((item) => typeof item !== "object" || item === null)) {
        lines.push(`${pad}${key}: [${val.map((v) => (typeof v === "string" ? JSON.stringify(v) : String(v))).join(", ")}]`);
      } else {
        lines.push(`${pad}${key}:`);
        for (const item of val) {
          lines.push(`${pad}  - ${item && typeof item === "object" ? JSON.stringify(item) : String(item)}`);
        }
      }
    } else if (typeof val === "object") {
      const entries = Object.entries(val).filter(([, v]) => v !== undefined);
      if (!entries.length) {
        lines.push(`${pad}${key}: {}`);
      } else {
        lines.push(`${pad}${key}:`);
        lines.push(serializeSimpleYaml(val, indent + 1));
      }
    }
  }
  return lines.join("\n");
}

/** Extract unmanaged options (including nested extras inside reality/ws/grpc/h2 opts). */
export function extractExtraNodeOptions(
  opts: Record<string, any>,
  managedKeys: Set<string>,
): Record<string, any> {
  const reality = opts["reality-opts"] && typeof opts["reality-opts"] === "object" ? opts["reality-opts"] : {};
  const wsOpts = opts["ws-opts"] && typeof opts["ws-opts"] === "object" ? opts["ws-opts"] : {};
  const grpcOpts = opts["grpc-opts"] && typeof opts["grpc-opts"] === "object" ? opts["grpc-opts"] : {};
  const h2Opts = opts["h2-opts"] && typeof opts["h2-opts"] === "object" ? opts["h2-opts"] : {};

  const extra: Record<string, any> = {};
  for (const [k, v] of Object.entries(opts)) {
    if (!managedKeys.has(k)) extra[k] = v;
  }

  const realityExtra: Record<string, any> = {};
  for (const [k, v] of Object.entries(reality)) {
    if (k !== "public-key" && k !== "short-id" && k !== "support-x25519mlkem768") realityExtra[k] = v;
  }
  if (Object.keys(realityExtra).length) extra["reality-opts"] = realityExtra;

  const wsExtra: Record<string, any> = {};
  for (const [k, v] of Object.entries(wsOpts)) {
    if (k === "path") continue;
    if (k === "headers" && v && typeof v === "object" && !Array.isArray(v)) {
      const extraHeaders: Record<string, any> = {};
      for (const [hk, hv] of Object.entries(v as Record<string, any>)) {
        if (hk !== "Host" && hk !== "host") extraHeaders[hk] = hv;
      }
      if (Object.keys(extraHeaders).length) wsExtra.headers = extraHeaders;
    } else {
      wsExtra[k] = v;
    }
  }
  if (Object.keys(wsExtra).length) extra["ws-opts"] = wsExtra;

  const grpcExtra: Record<string, any> = {};
  for (const [k, v] of Object.entries(grpcOpts)) {
    if (k !== "grpc-service-name") grpcExtra[k] = v;
  }
  if (Object.keys(grpcExtra).length) extra["grpc-opts"] = grpcExtra;

  const h2Extra: Record<string, any> = {};
  for (const [k, v] of Object.entries(h2Opts)) {
    if (k !== "path" && k !== "host") h2Extra[k] = v;
  }
  if (Object.keys(h2Extra).length) extra["h2-opts"] = h2Extra;

  return extra;
}

export interface TransportTlsInput {
  type: string;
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
  allowTls?: boolean;
  allowTransport?: boolean;
  deleteDisabledTls?: boolean;
}

export function applyTransportAndTlsOptions(options: Record<string, any>, form: TransportTlsInput): void {
  const type = form.type;
  const implicitTls = type === "trojan" || type === "hysteria2" || type === "tuic";
  const allowTls = form.allowTls ?? true;
  if (allowTls) {
    if (form.tls && !implicitTls) options.tls = true;
    if (form.deleteDisabledTls && !form.tls && !implicitTls && "tls" in options) delete options.tls;
    if (implicitTls || form.tls || form.deleteDisabledTls) {
      if (form.sni.trim()) {
        if (implicitTls) options.sni = form.sni.trim();
        else options.servername = form.sni.trim();
      }
      if (form.fingerprint.trim()) options["client-fingerprint"] = form.fingerprint.trim();
      if (form.alpn.trim()) {
        const alpn = form.alpn.split(",").map((s) => s.trim()).filter(Boolean);
        if (alpn.length) options.alpn = alpn;
      }
      if (form.skipCertVerify) options["skip-cert-verify"] = true;
      if (type === "vless" || form.deleteDisabledTls) {
        const extraReality =
          options["reality-opts"] && typeof options["reality-opts"] === "object" && !Array.isArray(options["reality-opts"])
            ? { ...(options["reality-opts"] as Record<string, any>) }
            : {};
        if (form.realityPublicKey.trim() || form.realityShortId.trim() || form.realitySupportX25519Mlkem768 || Object.keys(extraReality).length) {
          const r: Record<string, any> = { ...extraReality };
          if (form.realityPublicKey.trim()) r["public-key"] = form.realityPublicKey.trim();
          if (form.realityShortId.trim()) r["short-id"] = form.realityShortId.trim();
          if (form.realitySupportX25519Mlkem768) r["support-x25519mlkem768"] = true;
          if (Object.keys(r).length) options["reality-opts"] = r;
        }
      }
    }
  }

  const net = form.network.trim().toLowerCase();
  const allowTransport = form.allowTransport ?? (type !== "wireguard" && type !== "hysteria2" && type !== "tuic");
  if (allowTransport && net && net !== "tcp") {
    options.network = net;
    if (net === "ws" || net === "httpupgrade") {
      const extraWs =
        options["ws-opts"] && typeof options["ws-opts"] === "object" && !Array.isArray(options["ws-opts"])
          ? { ...(options["ws-opts"] as Record<string, any>) }
          : {};
      const extraHeaders =
        extraWs.headers && typeof extraWs.headers === "object" && !Array.isArray(extraWs.headers)
          ? { ...(extraWs.headers as Record<string, any>) }
          : {};
      const ws: Record<string, any> = { ...extraWs };
      if (form.wsPath.trim()) ws.path = form.wsPath.trim();
      if (form.wsHost.trim()) ws.headers = { ...extraHeaders, Host: form.wsHost.trim() };
      else if (Object.keys(extraHeaders).length) ws.headers = extraHeaders;
      if (Object.keys(ws).length) options["ws-opts"] = ws;
    } else if (net === "grpc") {
      const extraGrpc =
        options["grpc-opts"] && typeof options["grpc-opts"] === "object" && !Array.isArray(options["grpc-opts"])
          ? { ...(options["grpc-opts"] as Record<string, any>) }
          : {};
      const grpc: Record<string, any> = { ...extraGrpc };
      if (form.grpcServiceName.trim()) grpc["grpc-service-name"] = form.grpcServiceName.trim();
      if (Object.keys(grpc).length) options["grpc-opts"] = grpc;
    } else if (net === "h2") {
      const extraH2 =
        options["h2-opts"] && typeof options["h2-opts"] === "object" && !Array.isArray(options["h2-opts"])
          ? { ...(options["h2-opts"] as Record<string, any>) }
          : {};
      const h2: Record<string, any> = { ...extraH2 };
      if (form.h2Path.trim()) h2.path = form.h2Path.trim();
      if (form.h2Host.trim()) h2.host = form.h2Host.split(",").map((s) => s.trim()).filter(Boolean);
      if (Object.keys(h2).length) options["h2-opts"] = h2;
    }
  }
}

/** Client-side controlled concurrency pool for latency testing. */
export async function runConcurrentPool<T>(
  items: T[],
  concurrency: number,
  worker: (item: T) => Promise<void>,
  isCancelled: () => boolean,
  onProgress?: (done: number, total: number) => void,
): Promise<void> {
  const total = items.length;
  if (!total) return;
  const limit = Math.max(1, Math.min(8, concurrency || 6, total));
  let cursor = 0;
  let done = 0;
  onProgress?.(0, total);
  const runners = Array.from({ length: limit }, async () => {
    while (!isCancelled()) {
      const idx = cursor++;
      if (idx >= total) break;
      try {
        await worker(items[idx]);
      } catch {
        // Individual node timeout/error shouldn't stop the rest of the batch.
      } finally {
        done++;
        if (!isCancelled()) onProgress?.(done, total);
      }
    }
  });
  await Promise.all(runners);
}

/** Shared relative update time formatter for desktop and mobile profile cards. */
export function fmtRelativeTime(iso?: string, emptyText?: string): string {
  if (!iso) return emptyText ?? tr("从未更新", "Never updated");
  const ts = Date.parse(iso);
  if (Number.isNaN(ts) || ts <= 0) return emptyText === "" ? "" : iso;
  const diffMin = Math.floor((Date.now() - ts) / 60000);
  if (diffMin >= 0 && diffMin < 1) return tr("刚刚更新", "Updated just now");
  if (diffMin >= 1 && diffMin < 60) return tr(`${diffMin} 分钟前更新`, `Updated ${diffMin}m ago`);
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr >= 1 && diffHr < 24) return tr(`${diffHr} 小时前更新`, `Updated ${diffHr}h ago`);
  const diffDays = Math.floor(diffHr / 24);
  if (diffDays >= 1 && diffDays < 30 && emptyText === undefined) return tr(`${diffDays} 天前更新`, `Updated ${diffDays}d ago`);
  const d = new Date(ts);
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  return tr(`更新于 ${mm}-${dd}`, `Updated ${mm}-${dd}`);
}

/** Shared expiry countdown formatter for subscription userinfo. */
export function fmtExpiryCountdown(expireSec?: number): { text: string; expired: boolean; soon: boolean } | null {
  if (!expireSec || expireSec <= 0) return null;
  const ms = expireSec > 1e12 ? expireSec : expireSec * 1000;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return null;
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  const diffDays = Math.ceil((ms - Date.now()) / 86400000);
  if (diffDays < 0) return { text: tr(`已过期 (${mm}-${dd})`, `Expired (${mm}-${dd})`), expired: true, soon: true };
  if (diffDays === 0) return { text: tr("今日到期", "Expires today"), expired: false, soon: true };
  return { text: tr(`剩余 ${diffDays} 天 · ${mm}-${dd} 到期`, `${diffDays}d left · expires ${mm}-${dd}`), expired: false, soon: diffDays <= 7 };
}

/** Shared quota presence check for subscription userinfo. */
export function hasQuotaInfo(info?: { upload: number; download: number; total: number; expire: number } | null): boolean {
  if (!info) return false;
  return info.total > 0 || info.upload > 0 || info.download > 0 || info.expire > 0;
}

/** Shared quota percentage clamped to 0..100. */
export function quotaPercent(info?: { upload: number; download: number; total: number } | null): number {
  if (!info || info.total <= 0) return 0;
  const used = Math.max(0, (info.upload || 0) + (info.download || 0));
  return Math.min(100, Math.max(0, (used / info.total) * 100));
}

/** Semantic latency tone shared across node views. */
export function delayTone(delay: number): "success" | "warn" | "danger" {
  if (delay <= 0) return "danger";
  if (delay < 150) return "success";
  if (delay < 400) return "warn";
  return "danger";
}

/** Quick synchronous heuristic for input preview before backend parse responds. */
export function detectInputKind(raw: string): "empty" | "url" | "nodes" | "clash_yaml" | "unknown" {
  const s = raw.trim();
  if (!s) return "empty";
  if (/^(vless|vmess|trojan|ss|ssr|hysteria|hysteria2|hy2|tuic|wireguard|wg|socks|socks5|socks5h|anytls):\/\//i.test(s)) return "nodes";
  if (/^https?:\/\/\S+$/i.test(s) && !s.includes("\n")) {
    try {
      const u = new URL(s);
      if (u.username || u.password) return "nodes";
      return "url";
    } catch {
      return "unknown";
    }
  }
  if (/(^|\n)\s*(proxies|proxy-groups|rules)\s*:/i.test(s)) return "clash_yaml";
  const lines = s.split(/\r?\n/).map((v) => v.trim()).filter(Boolean);
  if (lines.length > 1 && lines.some((l) => /^(vless|vmess|trojan|ss|ssr|hysteria2?|hy2|tuic|wireguard|wg|socks5?h?|https?):\/\//i.test(l))) return "nodes";
  return "unknown";
}
