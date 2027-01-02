export interface LightModeOptions {
  isEnabled: () => boolean;
  delaySeconds: () => number;
  hasUnsavedDraft: () => boolean;
  onRelease: () => void;
  setTimer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>;
  clearTimer?: (id: ReturnType<typeof setTimeout>) => void;
}

export interface LightModeController {
  onHidden: () => void;
  onShown: () => void;
  syncPrefs: () => void;
  dispose: () => void;
}

function normalizeDelayMs(seconds: number): number {
  const n = Number(seconds);
  if (!Number.isFinite(n) || n <= 0) return 60_000;
  return Math.max(1, n) * 1000;
}

/**
 * Unmounts the hidden desktop window tree after the user's lightweight-mode
 * delay, while preserving tray ownership, backend stdio, and unsaved drafts.
 */
export function createLightModeController(options: LightModeOptions): LightModeController {
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms));
  const clearTimer = options.clearTimer ?? (id => clearTimeout(id));
  let timer: ReturnType<typeof setTimeout> | undefined;
  let hidden = false;
  let released = false;
  let disposed = false;
  let lastEnabled = Boolean(options.isEnabled());
  let lastDelayMs = normalizeDelayMs(options.delaySeconds());

  function cancel() {
    if (timer !== undefined) {
      clearTimer(timer);
      timer = undefined;
    }
  }

  function schedule(ms: number) {
    cancel();
    timer = setTimer(() => {
      timer = undefined;
      if (disposed || !hidden || released) return;
      if (!options.isEnabled() || options.hasUnsavedDraft()) return;
      released = true;
      options.onRelease();
    }, ms);
  }

  return {
    onHidden() {
      if (disposed) return;
      hidden = true;
      released = false;
      lastEnabled = Boolean(options.isEnabled());
      lastDelayMs = normalizeDelayMs(options.delaySeconds());
      if (lastEnabled) schedule(lastDelayMs);
      else cancel();
    },
    onShown() {
      hidden = false;
      released = false;
      cancel();
    },
    syncPrefs() {
      const enabled = Boolean(options.isEnabled());
      const delayMs = normalizeDelayMs(options.delaySeconds());
      const changed = enabled !== lastEnabled || delayMs !== lastDelayMs;
      lastEnabled = enabled;
      lastDelayMs = delayMs;
      if (disposed || !hidden || released) return;
      if (!enabled) {
        cancel();
        return;
      }
      if (changed || timer === undefined) {
        schedule(delayMs);
      }
    },
    dispose() {
      disposed = true;
      hidden = false;
      cancel();
    },
  };
}
