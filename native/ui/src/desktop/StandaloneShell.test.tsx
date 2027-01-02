import { expect, test } from "nsh/test";
import type { MenuItem } from "nsh/desktop";
import { backendAssetPath, routeStdioLine } from "./stdio";
import type { StdioEvent } from "./stdio";
import { createLightModeController } from "./light-mode";
import { mapHostPlatform } from "./client";
import { createShortcutSync, normalizeShortcut } from "./shortcuts";
import { createTrayController, mapTrayItems } from "./tray";
import type { TrayOptionsWithAvailability } from "./tray";

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

test("desktop backend asset path and platform mapping match target OS", () => {
  expect(backendAssetPath("windows")).toBe("asset:/gopurr-desktop.exe");
  expect(backendAssetPath("macos")).toBe("asset:/gopurr-desktop");
  expect(backendAssetPath("linux")).toBe("asset:/gopurr-desktop");
  expect(mapHostPlatform("macos")).toBe("darwin");
  expect(mapHostPlatform("windows")).toBe("windows");
  expect(mapHostPlatform("linux")).toBe("linux");
});

test("mapTrayItems maps separators, checked states, disabled items, submenus, and commands", () => {
  const invoked: string[] = [];
  const items = mapTrayItems(
    [
      { label: "System Proxy", type: "checkbox", checked: true, command: "1:0" },
      { label: "TUN Mode", type: "checkbox", checked: false, command: "1:1" },
      { type: "separator" },
      {
        label: "Mode",
        submenu: [
          { label: "Rule", type: "radio", checked: true, command: "1:2" },
          { label: "Global", type: "radio", checked: false, disabled: true, command: "1:3" },
        ],
      },
      { label: "Unavailable", disabled: true, command: "1:4" },
      { label: "Quit Gopurr", command: "1:5" },
    ],
    command => invoked.push(command),
  );

  expect(items.length).toBe(6);
  expect(items[0]).toMatchObject({ label: "System Proxy", checked: true });
  expect(items[1]).toMatchObject({ label: "TUN Mode", checked: false });
  expect(items[2]).toEqual({ type: "separator" });

  const mode = items[3] as Exclude<MenuItem, { type: "separator" }>;
  expect(mode.label).toBe("Mode");
  expect(mode.submenu?.length).toBe(2);
  const rule = mode.submenu![0] as Exclude<MenuItem, { type: "separator" }>;
  const global = mode.submenu![1] as Exclude<MenuItem, { type: "separator" }>;
  expect(rule.checked).toBe(true);
  expect(global.checked).toBe(false);
  expect(global.disabled).toBe(true);
  expect(global.onSelect).toBeUndefined();

  const unavailable = items[4] as Exclude<MenuItem, { type: "separator" }>;
  expect(unavailable.disabled).toBe(true);
  expect(unavailable.onSelect).toBeUndefined();

  (items[0] as Exclude<MenuItem, { type: "separator" }>).onSelect?.();
  rule.onSelect?.();
  (items[5] as Exclude<MenuItem, { type: "separator" }>).onSelect?.();
  expect(invoked).toEqual(["1:0", "1:2", "1:5"]);

  let quitCalls = 0;
  const quitInvoked: string[] = [];
  const withQuit = mapTrayItems(
    [
      { id: "quit", label: "Quit Gopurr", command: "1:5" },
      { id: "quit", label: "Disabled Quit", disabled: true, command: "1:6" },
    ],
    command => quitInvoked.push(command),
    () => { quitCalls++; },
  );
  (withQuit[0] as Exclude<MenuItem, { type: "separator" }>).onSelect?.();
  expect(quitCalls).toBe(1);
  expect(quitInvoked).toEqual([]);
  expect((withQuit[1] as Exclude<MenuItem, { type: "separator" }>).onSelect).toBeUndefined();

  const quitFallbackInvoked: string[] = [];
  const withoutQuit = mapTrayItems(
    [{ id: "quit", label: "Quit Gopurr", command: "1:5" }],
    command => quitFallbackInvoked.push(command),
  );
  (withoutQuit[0] as Exclude<MenuItem, { type: "separator" }>).onSelect?.();
  expect(quitFallbackInvoked).toEqual(["1:5"]);
});

test("createTrayController starts with fallback menu, dedups refreshes, discards stale responses, and recovers on error", async () => {
  const updates: Array<TrayOptionsWithAvailability | null> = [];
  const calls: Array<{ method: string; params?: any }> = [];
  const errors: unknown[] = [];
  let pendingMenu = deferred<any>();
  let failNext = false;

  const controller = createTrayController({
    icon: "tray.svg",
    onShow: () => {},
    onQuit: () => {},
    onError: error => errors.push(error),
    setTray: next => updates.push(next),
    request: (method, params) => {
      calls.push({ method, params });
      if (method === "host.tray.menu") {
        if (failNext) return Promise.reject(new Error("menu failed"));
        return pendingMenu.promise;
      }
      if (method === "host.tray.activate") {
        return Promise.resolve({ accepted: true });
      }
      return Promise.resolve(null);
    },
  });

  // Initial fallback menu is installed immediately.
  expect(updates.length).toBe(1);
  const initialMenu = updates[0]!.menu!;
  expect((initialMenu[0] as Exclude<MenuItem, { type: "separator" }>).label).toBe("Gopurr");
  expect((initialMenu[2] as Exclude<MenuItem, { type: "separator" }>).label).toBe("Quit Gopurr");

  // Concurrent refresh calls share one in-flight host.tray.menu request.
  const first = controller.refresh();
  const second = controller.refresh();
  expect(first).toBe(second);
  expect(calls.filter(c => c.method === "host.tray.menu").length).toBe(1);

  // Applying a newer menu invalidates the in-flight response.
  controller.apply([{ label: "Fresh Menu", command: "2:0" }]);
  pendingMenu.resolve([{ label: "Stale Menu", command: "1:0" }]);
  expect(await first).toBe(false);
  const afterStale = updates[updates.length - 1]!.menu!;
  expect(afterStale.length).toBe(1);
  expect((afterStale[0] as Exclude<MenuItem, { type: "separator" }>).label).toBe("Fresh Menu");

  // onMenuOpen triggers a non-blocking refresh and updates in place when resolved.
  pendingMenu = deferred<any>();
  updates[updates.length - 1]!.onMenuOpen?.();
  expect(calls.filter(c => c.method === "host.tray.menu").length).toBe(2);
  pendingMenu.resolve([{ label: "Updated On Open", command: "3:0" }]);
  await new Promise<void>(resolve => setTimeout(resolve, 0));
  const afterOpen = updates[updates.length - 1]!.menu!;
  expect((afterOpen[0] as Exclude<MenuItem, { type: "separator" }>).label).toBe("Updated On Open");

  // Activating an item calls host.tray.activate then refreshes.
  pendingMenu = deferred<any>();
  (afterOpen[0] as Exclude<MenuItem, { type: "separator" }>).onSelect?.();
  await new Promise<void>(resolve => setTimeout(resolve, 0));
  expect(calls.some(c => c.method === "host.tray.activate" && c.params?.command === "3:0")).toBe(true);
  expect(calls.filter(c => c.method === "host.tray.menu").length).toBe(3);
  pendingMenu.resolve([{ label: "After Activate", command: "4:0" }]);
  await new Promise<void>(resolve => setTimeout(resolve, 0));

  // Errors fall back cleanly to [Gopurr, separator, Quit Gopurr].
  failNext = true;
  expect(await controller.refresh()).toBe(false);
  expect(errors.length).toBe(1);
  const fallback = updates[updates.length - 1]!.menu!;
  expect((fallback[0] as Exclude<MenuItem, { type: "separator" }>).label).toBe("Gopurr");
  expect((fallback[2] as Exclude<MenuItem, { type: "separator" }>).label).toBe("Quit Gopurr");

  // Dispose removes the tray icon and ignores further refreshes.
  controller.dispose();
  expect(updates[updates.length - 1]).toBeNull();
  const callsBefore = calls.length;
  expect(await controller.refresh()).toBe(false);
  expect(calls.length).toBe(callsBefore);
});

test("normalizeShortcut converts valid Gopurr combos and rejects invalid inputs", () => {
  expect(normalizeShortcut("CmdOrCtrl+Shift+P", "windows")).toBe("mod+shift+p");
  expect(normalizeShortcut("CmdOrCtrl+Shift+P", "macos")).toBe("mod+shift+p");
  expect(normalizeShortcut("Ctrl+Alt+G", "windows")).toBe("ctrl+alt+g");
  expect(normalizeShortcut("Cmd+Shift+G", "macos")).toBe("cmd+shift+g");
  expect(normalizeShortcut("Super+Ctrl+Alt+Shift+F12", "windows")).toBe("cmd+ctrl+alt+shift+f12");
  expect(normalizeShortcut("Option+Space", "macos")).toBe("alt+space");
  expect(normalizeShortcut("ctrl+1", "windows")).toBe("ctrl+1");

  expect(normalizeShortcut("", "windows")).toBeNull();
  expect(normalizeShortcut("Shift+P", "windows")).toBeNull();
  expect(normalizeShortcut("P", "windows")).toBeNull();
  expect(normalizeShortcut("Ctrl+F13", "windows")).toBeNull();
  expect(normalizeShortcut("Ctrl+Ctrl+P", "windows")).toBeNull();
  expect(normalizeShortcut("CmdOrCtrl+Ctrl+P", "windows")).toBeNull();
  expect(normalizeShortcut("CmdOrCtrl+Cmd+P", "macos")).toBeNull();
  expect(normalizeShortcut("Ctrl+Tab", "windows")).toBeNull();
  expect(normalizeShortcut("Ctrl+\nP", "windows")).toBeNull();
  expect(normalizeShortcut("Ctrl+" + "A".repeat(80), "windows")).toBeNull();
});

test("createShortcutSync registers only on Windows, diffs stale bindings, swaps actions, and disposes cleanly", async () => {
  const registered = new Map<string, () => void>();
  const ops: string[] = [];
  const actions: number[] = [];
  const errors: unknown[] = [];
  const registry = {
    async register(shortcut: string, onPress: () => void) {
      ops.push(`reg:${shortcut}`);
      registered.set(shortcut, onPress);
      return true;
    },
    unregister(shortcut: string) {
      ops.push(`unreg:${shortcut}`);
      registered.delete(shortcut);
    },
    unregisterAll() {
      ops.push("unregAll");
      registered.clear();
    },
  };
  const request = async (method: string, params?: any) => {
    if (method === "host.shortcut") actions.push(params.action);
    return { ok: true };
  };

  // Non-Windows platforms stay no-ops.
  for (const os of ["macos", "linux"]) {
    const noopSync = createShortcutSync({ os, registry, request, onError: e => errors.push(e) });
    await noopSync.sync(["Ctrl+Alt+G", "Ctrl+Alt+P"]);
    noopSync.dispose();
  }
  expect(ops).toEqual([]);

  // Windows registers valid unique bindings and ignores invalid/duplicate ones.
  const sync = createShortcutSync({ os: "windows", registry, request, onError: e => errors.push(e) });
  await sync.sync(["Ctrl+Alt+G", "Shift+X", "Ctrl+Alt+G", "CmdOrCtrl+Shift+T", "", "Ctrl+Alt+D"]);
  expect([...registered.keys()]).toEqual(["ctrl+alt+g", "mod+shift+t", "ctrl+alt+d"]);
  expect(errors.length).toBe(2);

  registered.get("ctrl+alt+g")?.();
  registered.get("mod+shift+t")?.();
  registered.get("ctrl+alt+d")?.();
  await new Promise<void>(resolve => setTimeout(resolve, 0));
  expect(actions).toEqual([0, 3, 5]);

  // Removing one binding and swapping two keeps shared keys registered without churn.
  ops.length = 0;
  actions.length = 0;
  await sync.sync(["mod+shift+t", "ctrl+alt+g", "", "", "", ""]);
  expect(ops).toEqual(["unreg:ctrl+alt+d"]);
  registered.get("mod+shift+t")?.();
  registered.get("ctrl+alt+g")?.();
  await new Promise<void>(resolve => setTimeout(resolve, 0));
  expect(actions).toEqual([0, 1]);

  // Dispose unregisters everything and blocks further syncs.
  sync.dispose();
  expect(ops[ops.length - 1]).toBe("unregAll");
  expect(registered.size).toBe(0);
  await sync.sync(["Ctrl+Alt+G"]);
  expect(registered.size).toBe(0);
});

test("routeStdioLine distinguishes pushed events from RPC replies", () => {
  const replies: Array<{ id: number; result: any; error?: string }> = [];
  const events: StdioEvent[] = [];
  routeStdioLine(
    JSON.stringify({ id: 7, result: { ok: true } }),
    (id, result, error) => replies.push({ id, result, error }),
    event => events.push(event),
  );
  routeStdioLine(
    JSON.stringify({ event: { id: 3, kind: "tray" } }),
    (id, result, error) => replies.push({ id, result, error }),
    event => events.push(event),
  );
  routeStdioLine(
    JSON.stringify({ id: 8, result: null, error: "boom" }),
    (id, result, error) => replies.push({ id, result, error }),
    event => events.push(event),
  );
  expect(replies).toEqual([
    { id: 7, result: { ok: true }, error: undefined },
    { id: 8, result: null, error: "boom" },
  ]);
  expect(events).toEqual([{ id: 3, kind: "tray" }]);
});

test("createLightModeController schedules, cancels, guards drafts, and reacts to pref updates", () => {
  let nextId = 1;
  const timers = new Map<number, { fn: () => void; ms: number }>();
  const setTimer = (fn: () => void, ms: number) => {
    const id = nextId++;
    timers.set(id, { fn, ms });
    return id as unknown as ReturnType<typeof setTimeout>;
  };
  const clearTimer = (id: ReturnType<typeof setTimeout>) => {
    timers.delete(id as unknown as number);
  };
  const fireAll = () => {
    for (const [id, entry] of [...timers.entries()]) {
      timers.delete(id);
      entry.fn();
    }
  };

  let enabled = true;
  let delaySec = 30;
  let dirty = false;
  let releases = 0;

  const ctrl = createLightModeController({
    isEnabled: () => enabled,
    delaySeconds: () => delaySec,
    hasUnsavedDraft: () => dirty,
    onRelease: () => { releases++; },
    setTimer,
    clearTimer,
  });

  // Hide arms release with configured delay.
  ctrl.onHidden();
  expect([...timers.values()].map(t => t.ms)).toEqual([30_000]);
  fireAll();
  expect(releases).toBe(1);

  // Reopening before the timer cancels release.
  ctrl.onShown();
  ctrl.onHidden();
  expect(timers.size).toBe(1);
  ctrl.onShown();
  expect(timers.size).toBe(0);
  fireAll();
  expect(releases).toBe(1);

  // Unsaved draft blocks release.
  dirty = true;
  ctrl.onHidden();
  fireAll();
  expect(releases).toBe(1);

  // Disabling lightMode while hidden cancels the pending timer; re-enabling re-arms it.
  dirty = false;
  ctrl.onShown();
  ctrl.onHidden();
  expect(timers.size).toBe(1);
  enabled = false;
  ctrl.syncPrefs();
  expect(timers.size).toBe(0);
  enabled = true;
  delaySec = 60;
  ctrl.syncPrefs();
  expect([...timers.values()].map(t => t.ms)).toEqual([60_000]);
  fireAll();
  expect(releases).toBe(2);

  ctrl.dispose();
  expect(timers.size).toBe(0);
});
