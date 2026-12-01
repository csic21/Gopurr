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
