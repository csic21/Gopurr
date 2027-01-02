import { platform } from "nsh";
import { GlobalShortcut } from "nsh/desktop";

/**
 * Shortcut action indices match `shortcuts.Action` in `internal/shortcuts/shortcuts.go`:
 * 0 ShowWindow, 1 ToggleProxy, 2 ToggleTUN, 3 RuleMode, 4 GlobalMode, 5 DirectMode.
 */
export const SHORTCUT_ACTION_COUNT = 6;

const MODIFIER_ORDER = ["mod", "cmd", "ctrl", "alt", "shift"] as const;
type CanonicalModifier = (typeof MODIFIER_ORDER)[number];

export function normalizeShortcut(combo: string, os: string = platform.os): string | null {
  if (typeof combo !== "string" || /[\r\n\t]/.test(combo)) return null;
  const raw = combo.trim();
  if (!raw || raw.length > 80) return null;
  const parts = raw.split("+");
  if (parts.length < 2) return null;

  const isMac = os === "macos" || os === "darwin";
  const mods = new Set<CanonicalModifier>();
  const semanticMods = new Set<string>();

  for (const part of parts.slice(0, -1)) {
    const token = part.trim().toLowerCase();
    let canonical: CanonicalModifier;
    let semantic: string;
    switch (token) {
      case "cmdorctrl":
      case "commandorcontrol":
      case "mod":
        canonical = "mod";
        semantic = isMac ? "cmd" : "ctrl";
        break;
      case "cmd":
      case "command":
      case "super":
      case "meta":
      case "win":
        canonical = "cmd";
        semantic = "cmd";
        break;
      case "ctrl":
      case "control":
        canonical = "ctrl";
        semantic = "ctrl";
        break;
      case "alt":
      case "option":
      case "opt":
        canonical = "alt";
        semantic = "alt";
        break;
      case "shift":
        canonical = "shift";
        semantic = "shift";
        break;
      default:
        return null;
    }
    if (semanticMods.has(semantic)) return null;
    semanticMods.add(semantic);
    mods.add(canonical);
  }

  if (!mods.has("mod") && !mods.has("cmd") && !mods.has("ctrl") && !mods.has("alt")) {
    return null;
  }

  const keyRaw = parts[parts.length - 1].trim().toUpperCase();
  let key: string;
  if (/^[A-Z0-9]$/.test(keyRaw) || keyRaw === "SPACE" || /^F([1-9]|1[0-2])$/.test(keyRaw)) {
    key = keyRaw.toLowerCase();
  } else {
    return null;
  }

  const ordered = MODIFIER_ORDER.filter(mod => mods.has(mod));
  return [...ordered, key].join("+");
}

export interface ShortcutRegistry {
  register(shortcut: string, onPress: () => void): Promise<boolean>;
  unregister(shortcut: string): void;
  unregisterAll(): void;
}

export interface ShortcutSyncOptions {
  request: (method: string, params?: any) => Promise<any>;
  onError?: (error: unknown) => void;
  registry?: ShortcutRegistry;
  os?: string;
}

export interface ShortcutSync {
  sync(combos: readonly string[] | undefined | null): Promise<void>;
  dispose(): void;
}

export function createShortcutSync(options: ShortcutSyncOptions): ShortcutSync {
  const targetOs = options.os ?? platform.os;
  // macOS keeps Go's Carbon shortcuts.Manager (avoiding double registration);
  // Linux waits for Wayland portal sign-off.
  const enabled = targetOs === "windows";
  const registry: ShortcutRegistry = options.registry ?? GlobalShortcut;
  const active = new Map<string, number>();
  let disposed = false;
  let queue: Promise<void> = Promise.resolve();

  function sync(combos: readonly string[] | undefined | null): Promise<void> {
    if (!enabled || disposed) return Promise.resolve();
    const list = Array.isArray(combos) ? [...combos] : [];
    const run = async () => {
      if (disposed) return;
      const desired = new Map<string, number>();
      const limit = Math.min(list.length, SHORTCUT_ACTION_COUNT);
      for (let action = 0; action < limit; action++) {
        const raw = list[action];
        if (typeof raw !== "string" || !raw.trim()) continue;
        const normalized = normalizeShortcut(raw, targetOs);
        if (!normalized) {
          options.onError?.(new Error(`Invalid shortcut: ${raw}`));
          continue;
        }
        if (desired.has(normalized)) {
          options.onError?.(new Error(`Duplicate shortcut: ${normalized}`));
          continue;
        }
        desired.set(normalized, action);
      }

      for (const existing of [...active.keys()]) {
        if (!desired.has(existing)) {
          active.delete(existing);
          try {
            registry.unregister(existing);
          } catch (error) {
            options.onError?.(error);
          }
        }
      }

      for (const [shortcut, action] of desired) {
        if (disposed) return;
        if (active.has(shortcut)) {
          active.set(shortcut, action);
          continue;
        }
        try {
          const accepted = await registry.register(shortcut, () => {
            if (disposed) return;
            const currentAction = active.get(shortcut);
            if (currentAction === undefined) return;
            void options.request("host.shortcut", { action: currentAction })
              .catch(error => options.onError?.(error));
          });
          if (disposed) {
            if (accepted) registry.unregister(shortcut);
            return;
          }
          if (accepted) {
            active.set(shortcut, action);
          } else {
            options.onError?.(new Error(`Shortcut unavailable: ${shortcut}`));
          }
        } catch (error) {
          options.onError?.(error);
        }
      }
    };
    const next = queue.then(run, run);
    queue = next;
    return next;
  }

  function dispose() {
    if (disposed) return;
    disposed = true;
    active.clear();
    if (!enabled) return;
    try {
      registry.unregisterAll();
    } catch (error) {
      options.onError?.(error);
    }
  }

  return { sync, dispose };
}
