import {
  detectInputKind,
  fmtExpiryCountdown,
  fmtRelativeTime,
  mergeDiff,
  parseSimpleYamlResult,
  runConcurrentPool,
  serializeSimpleYaml,
  SS_CIPHERS,
  VMESS_CIPHERS,
} from "../shared/proxy-common";
import {
  autoUpdateSummary,
  buildDesktopNodeValue,
  BUILTIN_PROXIES,
  DESKTOP_PROTOCOLS,
  extractDesktopNodeForm,
  FINGERPRINT_OPTIONS,
  formatDesktopTransportSummary,
  isBuiltinProxy,
  TRANSPORTS,
  type DesktopNodeForm,
} from "../shared/node-form";

export {
  autoUpdateSummary,
  BUILTIN_PROXIES,
  detectInputKind,
  fmtExpiryCountdown,
  fmtRelativeTime,
  mergeDiff,
  runConcurrentPool,
  SS_CIPHERS,
  TRANSPORTS,
  VMESS_CIPHERS,
};

export const PROTOCOLS = DESKTOP_PROTOCOLS;
export const FINGERPRINTS = FINGERPRINT_OPTIONS;
export type StructuredNodeForm = DesktopNodeForm;

export function isBuiltinNode(name: string): boolean {
  return isBuiltinProxy(name, false);
}

/** Lightweight YAML object parser for the Advanced YAML Override box (maps, nested maps, lists, scalars). */
export function parseSimpleYaml(text: string): Record<string, any> {
  const res = parseSimpleYamlResult(text);
  if (!res.ok) throw new Error(res.error);
  return res.value;
}

export function stringifySimpleYaml(obj: Record<string, any>, indent = 0): string {
  return serializeSimpleYaml(obj, indent);
}

export const extractNodeForm = extractDesktopNodeForm;
export const buildNodeValue = buildDesktopNodeValue;
export const transportSummary = formatDesktopTransportSummary;
