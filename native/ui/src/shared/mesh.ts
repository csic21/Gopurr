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
