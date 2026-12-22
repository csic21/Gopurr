export interface DelayQueue<T> {
  queue(name: string, value: T): void;
  remove(name: string): void;
  flush(): void;
  discard(): void;
  hasPending(): boolean;
}

/** Coalesces bursts of per-node latency updates into one signal flush per window. */
export function createDelayQueue<T>(
  applyChunk: (chunk: Record<string, T>) => void,
  windowMs = 80,
): DelayQueue<T> {
  let pending: Record<string, T> = {};
  let has = false;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const clearTimer = () => {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
  };

  const flush = () => {
    clearTimer();
    if (!has) return;
    const chunk = pending;
    pending = {};
    has = false;
    applyChunk(chunk);
  };

  const discard = () => {
    clearTimer();
    pending = {};
    has = false;
  };

  const queue = (name: string, value: T) => {
    pending[name] = value;
    has = true;
    if (timer === undefined) {
      timer = setTimeout(() => {
        timer = undefined;
        flush();
      }, windowMs);
    }
  };

  const remove = (name: string) => {
    if (has && Object.prototype.hasOwnProperty.call(pending, name)) {
      delete pending[name];
    }
  };

  return { queue, remove, flush, discard, hasPending: () => has };
}
