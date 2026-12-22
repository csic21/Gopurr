import { signal } from "nsh";
import { ToastManager, type ToastEntry } from "nsh/base";

const LIMIT = 3;
const manager = new ToastManager();

export const toastEntries = signal<ToastEntry[]>([]);

let expanded = false;
let tick: ReturnType<typeof setInterval> | undefined;
let seq = 0;

function sync(): void {
  toastEntries.set(manager.visible(LIMIT));
  if (manager.isEmpty() && tick !== undefined) {
    clearInterval(tick);
    tick = undefined;
  }
}

function advance(): void {
  const next = manager.advance(expanded);
  if (next.changed) sync();
  else if (manager.isEmpty() && tick !== undefined) {
    clearInterval(tick);
    tick = undefined;
  }
}

export function showToast(value: string, duration = 2600): void {
  if (!value) return;
  const id = `gopurr-toast-${++seq}`;
  manager.push(id, value, { timeout: duration });
  if (tick === undefined) tick = setInterval(advance, 50);
  sync();
}

export function clearToast(): void {
  manager.dismissAll();
  sync();
}

export function dismissToast(id: string): void {
  if (manager.dismiss(id)) sync();
}

export function setToastExpanded(value: boolean): void {
  expanded = value;
}
