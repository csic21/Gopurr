import { Clipboard, host, openUrl, Picker } from "nsh";
import { Haptics } from "nsh/mobile";

export interface AppScope { mode: "all" | "include" | "exclude"; packages: string[]; excludeSelf: boolean }
export interface AndroidSession {
  phase: "idle" | "awaitingPermission" | "connecting" | "connected" | "disconnecting" | "failed";
  generation: number;
  busy: boolean;
  connected: boolean;
  meshTunnel?: boolean;
  awaitingMeshPermission?: boolean;
  reason?: string;
  error?: { code: string; message: string };
  scope: AppScope;
}
export interface InstalledApp { packageName: string; name: string; system: boolean }
export interface NotificationSettings { granted: boolean; enabled: boolean; canRequest: boolean; traffic: boolean }
export type AppUpdatePhase = "unsupported" | "idle" | "checking" | "current" | "available" | "downloading" | "ready" | "installing" | "installed" | "failed";
export interface AppUpdate {
  supported: boolean;
  phase: AppUpdatePhase;
  currentVersion: string;
  currentVersionCode: number;
  version: string;
  notes: string;
  downloaded: number;
  total: number;
  error: string;
  detail: string;
  canInstall: boolean;
}
export type HapticKind = "selection" | "toggleOn" | "toggleOff" | "impact" | "confirm" | "reject";
type PreviewTransport = (method: string, params: Record<string, unknown>) => Promise<unknown>;
let previewTransport: PreviewTransport | undefined;
// Only AndroidPreview.tsx installs this fixture; the real app requires its host.
export function usePreviewAndroidTransport(transport: PreviewTransport): void { previewTransport = transport; }
export const androidHost = () => !!previewTransport || host.params.android === true;
export function haptic(kind: HapticKind): void {
  if (!androidHost() || previewTransport || !host.available()) return;
  try {
    switch (kind) {
      case "selection": Haptics.selection(); break;
      case "toggleOn":
      case "toggleOff": Haptics.impact("light"); break;
      case "impact": Haptics.impact("medium"); break;
      case "confirm": Haptics.notification("success"); break;
      case "reject": Haptics.notification("error"); break;
    }
  }
  catch { /* Never block UI interactions if host haptics are unavailable. */ }
}
const MAX_IMPORT_BYTES = 8 * 1024 * 1024;
export interface PickedImportFile { name?: string; content?: string; cancelled: boolean }

export async function openExternalUrl(url: string): Promise<boolean> {
  if (!/^https?:\/\//i.test(url)) return false;
  if (previewTransport) {
    const res = await previewTransport("android.url.open", { url }) as { opened?: boolean } | null;
    return res?.opened !== false;
  }
  const res = await openUrl(url);
  return res.opened;
}

export async function copyText(text: string): Promise<boolean> {
  if (!text) return false;
  if (previewTransport) {
    const res = await previewTransport("android.clipboard.write", { text }) as { written?: boolean } | null;
    return res?.written !== false;
  }
  const status = await Clipboard.writeText(text);
  return status === "written" || status === "requested";
}

export async function pickImportFile(): Promise<PickedImportFile> {
  if (previewTransport) {
    return await previewTransport("android.file.pick", {}) as PickedImportFile;
  }
  // Omit filters so Android document pickers never hide .yaml/.yml/.conf files labeled octet-stream.
  const picked = await Picker.pickFiles({ multiple: false, maxSize: MAX_IMPORT_BYTES });
  if (!picked.length) return { cancelled: true };
  const entry = picked[0];
  if (entry.status === "tooLarge" || !entry.file || entry.size > MAX_IMPORT_BYTES) {
    throw new Error("The selected configuration exceeds 8 MiB.");
  }
  const rawBytes = await entry.file.bytes();
  if (rawBytes.byteLength > MAX_IMPORT_BYTES) {
    throw new Error("The selected configuration exceeds 8 MiB.");
  }
  let content = new TextDecoder("utf-8", { fatal: true }).decode(rawBytes);
  if (content.startsWith("\uFEFF")) content = content.slice(1);
  if (!content) throw new Error("The selected file is empty.");
  return { name: entry.name || entry.file.name || "configuration.yaml", content, cancelled: false };
}

export async function androidCall<T>(method: string, params: Record<string, unknown> = {}): Promise<T> {
  if (previewTransport) return await previewTransport(method, params) as T;
  // The user may spend arbitrarily long in a system picker/permission dialog.
  // Activity teardown rejects abandoned replies; native work has its own limits.
  const prompt = method === "android.file.save" || method === "android.notifications.request";
  return await host.call(method, params, { timeout: prompt ? 0 : 45000 }) as T;
}
