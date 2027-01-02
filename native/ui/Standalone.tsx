import { cleanup, Clipboard, effect, mount, platform, signal, Storage, UrlScheme } from "nsh";
import { Application, FileDialog, Menu, Tray, Window } from "nsh/desktop";
import type { WindowRef } from "nsh/desktop";
import { DesktopApp, hasUnsavedDesktopDraft } from "./src/desktop/app";
import {
  chromeHeight,
  chromeInset,
  desktopPlatform,
  error,
  handleDesktopEvent,
  isDesktopPage,
  loaded,
  mapHostPlatform,
  navigate,
  onTrayInvalidated,
  page,
  state,
  supportsDockVisibility,
  useDesktopTransport,
} from "./src/desktop/client";
import { createLightModeController } from "./src/desktop/light-mode";
import { createShortcutSync } from "./src/desktop/shortcuts";
import { signedUpdates } from "./src/desktop/standalone-build";
import { startBackend } from "./src/desktop/stdio";
import type { StdioEvent } from "./src/desktop/stdio";
import { createTrayController } from "./src/desktop/tray";
import type { TrayController } from "./src/desktop/tray";
import { language, tr } from "./src/i18n";
import trayLinuxIcon from "./assets/tray.png";
import trayMacIcon from "./assets/tray.svg";
import trayWindowsIcon from "./assets/tray-windows-knockout.svg";

const first = Application.launch();
const nativeQuit = first.args.includes("--native-quit");

function launchPage(args: string[]) {
  const index = args.indexOf("--gopurr-page");
  const target = index < 0 ? undefined : args[index + 1];
  return isDesktopPage(target) ? target : undefined;
}

const delay = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));

const trayIcon =
  platform.os === "macos"
    ? trayMacIcon
    : platform.os === "windows"
      ? trayWindowsIcon
      : trayLinuxIcon;

const applicationFilters =
  platform.os === "macos"
    ? [{ name: tr("应用程序", "Applications"), extensions: ["app"] }]
    : platform.os === "windows"
      ? [{ name: tr("应用程序", "Applications"), extensions: ["exe"] }]
      : null;

const fileTypes = {
  backup: { name: "Gopurr", extensions: ["gopurr", "zip"] },
  yaml: { name: "YAML", extensions: ["yaml", "yml"] },
  profile: { name: "YAML", extensions: ["yaml", "yml"] },
  logs: { name: "Logs", extensions: ["txt", "log"] },
};

const initialPage = launchPage(first.args);
if (!nativeQuit) {
  desktopPlatform.set(mapHostPlatform(platform.os));
  chromeInset.set(platform.os === "macos" ? 80 : 0);
  chromeHeight.set(38);
  if (initialPage) page.set(initialPage);
}

let closing = false;
let restart = false;
let stopped = false;
let showEvents = 0;
let activated = false;
let hidden = false;
let lastEventId = 0;
let pendingFocus = false;
let pendingLegacySize: { width: number; height: number } | undefined;

const windowOpen = signal(false);
const windowHidden = signal(false);
const winRef = signal<WindowRef | null>(null);

function setHidden(value: boolean) {
  hidden = value;
  windowHidden.set(value);
}

const lightMode = createLightModeController({
  isEnabled: () => state().prefs?.lightMode === true,
  delaySeconds: () => Number(state().prefs?.lightDelaySeconds ?? 60),
  hasUnsavedDraft: hasUnsavedDesktopDraft,
  onRelease: () => {
    if (!hidden || closing) return;
    windowOpen.set(false);
    void request("host.lightReleased", {}).catch(() => {});
  },
});

const reportsTray = (Tray as typeof Tray & { supportsAvailability?: boolean }).supportsAvailability;
let firstTrayState: ((value: boolean) => void) | undefined;
const trayReady = new Promise<boolean>(resolve => { firstTrayState = resolve; });
let trayAvailable: boolean | undefined;
let trayFailed = false;
let trayController: TrayController | undefined;

function processHostEvent(event: StdioEvent) {
  if (!event || typeof event.id !== "number" || event.id <= lastEventId) return;
  lastEventId = event.id;
  if (event.kind === "quit") { closing = true; return; }
  if (event.kind === "show") { showEvents++; show(); }
  if (event.kind === "error") show();
  handleDesktopEvent(event);
}

const request: (method: string, params?: any) => Promise<any> = nativeQuit
  ? () => Promise.reject(new Error("Quitting"))
  : startBackend(code => {
      stopped = true;
      lightMode.dispose();
      if (code === 23) return Application.quit();
      console.log("backend exit", code);
      if (closing && code === 0) {
        if (restart) Application.restart();
        else Application.quit();
        return;
      }
      closing = false;
      const active = windowOpen() ? (winRef() ?? Window.get("main")) : null;
      if (active) {
        active.show();
        active.focus();
        pendingFocus = false;
      } else {
        windowOpen.set(true);
        pendingFocus = true;
      }
      error.set(tr("后台进程已退出，请重新启动。", "Backend exited. Please restart.") + " (" + code + ")");
    }, first.args, processHostEvent);

function show() {
  activated = true;
  setHidden(false);
  lightMode.onShown();
  const active = windowOpen() ? (winRef() ?? Window.get("main")) : null;
  if (active) {
    active.show();
    active.focus();
    pendingFocus = false;
  } else {
    windowOpen.set(true);
    pendingFocus = true;
  }
  if (!stopped) void request("host.visible", { visible: true }).catch(report);
}

function report(e: unknown) {
  error.set(String(e));
  show();
}

async function shutdown(relaunch = false) {
  if (closing) return;
  if (hasUnsavedDesktopDraft()) {
    Application.cancelQuitRequest();
    report(tr("请先保存或放弃未完成的编辑。", "Save or discard pending edits before quitting."));
    return;
  }
  if (stopped) {
    if (relaunch) Application.restart();
    else Application.quit();
    return;
  }
  closing = true;
  restart = relaunch;
  try {
    await request("host.shutdown", { relaunch });
  } catch (e) {
    if (stopped) return;
    closing = false;
    restart = false;
    Application.cancelQuitRequest();
    report(e);
  }
}

async function hasTray(): Promise<boolean> {
  if (trayAvailable !== undefined) return trayAvailable;
  if (trayFailed) return false;
  if (!reportsTray) {
    if (platform.os === "macos" || platform.os === "windows") return true;
    return Boolean(await request("host.tray.available"));
  }
  // Never hide on the strength of a panel alone. Wait for this icon's registration.
  await Promise.race([trayReady, delay(2500)]);
  return trayAvailable === true;
}

function trayChanged(available: boolean) {
  trayAvailable = available;
  firstTrayState?.(available);
  if (!available && hidden && !closing) show();
}

async function hideWindow() {
  if (closing) return;
  await request("host.visible", { visible: false });
  if (trayAvailable === false || trayFailed) return show();
  setHidden(true);
  // Hide without closing first so quick reopens preserve drafts, scroll offsets, and filters.
  (winRef() ?? Window.get("main"))?.hide();
  lightMode.onHidden();
  void request("host.lightReleased", {}).catch(() => {});
}

async function closeWindow(confirmed = false) {
  if (closing) return;
  if (stopped || !await hasTray()) return shutdown();
  if (!confirmed && !state().prefs.closeToTrayAcknowledged) {
    handleDesktopEvent({ kind: "closeRequested" });
    return;
  }
  await hideWindow();
}

async function chooseFile(save: boolean, params: { kind: string; name?: string; content?: string }) {
  const { kind, name } = params;
  if (kind !== "application" && !Object.prototype.hasOwnProperty.call(fileTypes, kind)) {
    throw new Error("Unknown file kind: " + kind);
  }
  const options =
    kind === "application"
      ? (applicationFilters ? { filters: applicationFilters } : {})
      : { filters: [fileTypes[kind as keyof typeof fileTypes]] };
  if (!save) return { path: await FileDialog.openFile(options) };
  const fileName = name?.split(/[\\/]/).pop();
  const path = await FileDialog.saveFile(fileName ? { ...options, fileName } : options);
  // Logs and backups have separate export commands. Profiles arrive as YAML.
  if (path && kind === "profile") {
    await request("host.profile.save", { path, content: params.content });
  }
  return { path };
}

async function events() {
  try {
    const sub = await request("host.events.subscribe", { after: lastEventId });
    if (sub?.subscribed) {
      for (const event of sub.events ?? []) processHostEvent(event);
      return;
    }
  } catch (e) {
    if (stopped) return;
    console.log("event subscribe fallback", String(e));
  }
  while (!stopped) {
    try {
      const batch = await request("host.events", { after: lastEventId, waitMs: 15000 });
      for (const event of batch) processHostEvent(event);
    } catch (e) {
      if (stopped) return;
      report(e);
      await delay(1000);
    }
  }
}

async function restoreStartup() {
  const startup = await request("host.startup");
  if (startup.legacySize && !await Storage.getItem("gopurr.legacySizeImported")) {
    if (!await Storage.getItem("nsh.window:main")) {
      const active = winRef() ?? Window.get("main");
      if (active) {
        active.setBounds({ size: startup.legacySize });
        await Storage.setItem("gopurr.legacySizeImported", "1");
      } else {
        pendingLegacySize = startup.legacySize;
      }
    } else {
      await Storage.setItem("gopurr.legacySizeImported", "1");
    }
  }
  const silentLaunch =
    (first.args.includes("--autostart") || startup.silentStart === true)
    && !startup.showWindow
    && !initialPage;
  if (silentLaunch && await hasTray() && !activated && !closing) {
    await request("host.visible", { visible: false });
    if (trayAvailable === false || trayFailed) return show();
    if (!activated && !closing) {
      setHidden(true);
      const active = winRef() ?? Window.get("main");
      if (active) active.hide();
      else windowOpen.set(false);
      lightMode.onHidden();
      void request("host.lightReleased", {}).catch(() => {});
    }
    return;
  }
  if (!activated && !closing) {
    setHidden(false);
    windowOpen.set(true);
    if (!stopped) void request("host.visible", { visible: true }).catch(report);
  }
}

function Root() {
  Application.on("quitRequest", () => void shutdown());
  if (typeof Application.setQuitMode === "function") {
    Application.setQuitMode("explicit");
  }
  if (typeof Application.setQuitRequestOptions === "function") {
    Application.setQuitRequestOptions({ system: true });
  }
  UrlScheme.on("open", ({ url }) => {
    if (/^(gopurr|clash):\/\//i.test(url)) void request("host.importURL", { url }).catch(report);
  });
  Application.on("secondInstance", ({ args }) => {
    if (args.includes("--native-quit")) {
      void shutdown(false);
      return;
    }
    for (const arg of args) {
      if (/^(gopurr|clash):\/\//i.test(arg)) {
        void request("host.importURL", { url: arg }).catch(report);
      }
    }
    const target = launchPage(args);
    if (target) {
      navigate(target);
      void request("desktop.page.set", { page: target }).catch(report);
    }
    show();
  });
  Application.on("reopen", show);

  const setActivationPolicy = (Application as typeof Application & {
    setActivationPolicy?: (policy: "regular" | "accessory") => void;
  }).setActivationPolicy;
  const canSetActivationPolicy = platform.os === "macos" && typeof setActivationPolicy === "function";
  supportsDockVisibility.set(canSetActivationPolicy);
  if (canSetActivationPolicy) {
    effect(() => {
      const mode = state().prefs?.dockVisibility ?? "show";
      const policy =
        mode === "hide"
          ? "accessory"
          : mode === "follow-window"
            ? (windowOpen() && !windowHidden() ? "regular" : "accessory")
            : "regular";
      setActivationPolicy.call(Application, policy);
    });
  }

  effect(() => {
    void state().prefs?.lightMode;
    void state().prefs?.lightDelaySeconds;
    lightMode.syncPrefs();
  });

  if (platform.os === "macos") {
    effect(() => {
      // Read language() so switching language updates the macOS menu bar.
      language();
      Menu.setApplicationMenu([
        {
          label: "Gopurr",
          submenu: [
            { role: "about" },
            { type: "separator" },
            {
              label: tr("设置…", "Settings…"),
              shortcut: "mod+,",
              onSelect: () => {
                navigate("settings");
                show();
              },
            },
            { type: "separator" },
            { role: "hide" },
            { role: "hideOthers" },
            { role: "showAll" },
            { type: "separator" },
            { role: "quit" },
          ],
        },
        {
          label: tr("编辑", "Edit"),
          submenu: [
            { role: "undo" },
            { role: "redo" },
            { type: "separator" },
            { role: "cut" },
            { role: "copy" },
            { role: "paste" },
            { role: "selectAll" },
          ],
        },
        {
          label: tr("窗口", "Window"),
          submenu: [
            { role: "minimize" },
            { role: "zoom" },
            { role: "toggleFullScreen" },
            { type: "separator" },
            { role: "close" },
          ],
        },
      ]);
    });

    effect(() => {
      const active = winRef();
      if (!active) return;
      const tb = active.titleBar();
      if (Number.isFinite(tb.left) && tb.left >= 0) chromeInset.set(tb.left);
      if (Number.isFinite(tb.height) && tb.height > 0) chromeHeight.set(Math.max(38, tb.height));
    });
  }

  try {
    trayController = createTrayController({
      request,
      icon: trayIcon,
      tooltip: "Gopurr",
      onShow: show,
      onQuit: () => void shutdown(),
      onError: e => console.log("tray error", e),
      quitLabel: () => tr("退出 Gopurr", "Quit Gopurr"),
      onAvailable: () => trayChanged(true),
      onUnavailable: () => trayChanged(false),
    });
  } catch (e) {
    trayFailed = true;
    console.log("tray init failed", e);
  }

  const stopTrayInvalidated = onTrayInvalidated(() => {
    void trayController?.refresh();
  });

  const shortcutSync = createShortcutSync({
    request,
    onError: e => console.log("shortcut error", e),
  });

  let lastTrayKey = "";
  effect(() => {
    const snap = state();
    const status = snap.status ?? {};
    const prefs = snap.prefs ?? {};
    const trayKey = JSON.stringify([
      !!status.kernel,
      !!status.busy,
      !!status.systemProxy,
      !!status.tun,
      status.mode ?? "",
      status.profile ?? "",
      prefs.language ?? "",
      prefs.appearance ?? "",
      prefs.dockVisibility ?? "",
      loaded(),
    ]);
    if (trayKey === lastTrayKey) return;
    lastTrayKey = trayKey;
    void trayController?.refresh();
  });

  effect(() => {
    const combos = state().prefs?.shortcuts;
    if (!Array.isArray(combos)) return;
    void shortcutSync.sync(combos);
  });

  cleanup(() => {
    lightMode.dispose();
    stopTrayInvalidated();
    shortcutSync.dispose();
    trayController?.dispose();
  });

  void events();
  if (initialPage) void request("desktop.page.set", { page: initialPage }).catch(report);
  void restoreStartup().catch(report);

  return (
    <Window
      id="main"
      title="Gopurr"
      open={windowOpen()}
      defaultSize={{ width: 1060, height: 720 }}
      minSize={{ width: 840, height: 560 }}
      maxSize={{ width: 7680, height: 4320 }}
      restoreBounds
      closeOnPress={false}
      titleBar={platform.os === "macos" ? { style: "hidden", height: 38, controlsOffset: { x: 20, y: 12 } } : undefined}
      ref={next => {
        winRef.set(next);
        if (pendingLegacySize) {
          const size = pendingLegacySize;
          pendingLegacySize = undefined;
          next.setBounds({ size });
          void Storage.setItem("gopurr.legacySizeImported", "1").catch(() => {});
        }
        if (pendingFocus) {
          pendingFocus = false;
          next.focus();
        }
      }}
      onOpenChange={({ open }) => {
        if (!open) {
          winRef.set(null);
          if (windowOpen()) windowOpen.set(false);
        }
      }}
      onClosePress={() => void closeWindow().catch(report)}
    >
      <DesktopApp />
    </Window>
  );
}

if (nativeQuit) {
  Application.quit();
} else {
  useDesktopTransport(request, async (method, params) => {
    switch (method) {
      case "desktop.window.close": return closeWindow(true);
      case "desktop.window.restart": return shutdown(true);
      case "desktop.clipboard.write":
        if (platform.os === "macos" || platform.os === "windows") {
          return request("host.clipboard.write", params);
        }
        if (await Clipboard.writeText(params.text) === "failed") {
          throw new Error(tr("复制失败", "Copy failed"));
        }
        return { ok: true };
      case "desktop.file.open": return chooseFile(false, params);
      case "desktop.file.save": return chooseFile(true, params);
      case "desktop.openURL":
      case "desktop.reveal":
        return request(method.replace(/^desktop\./, "host."), params);
      default:
        throw new Error("Unknown desktop operation: " + method);
    }
  }, signedUpdates);

  mount(Root);

  if (!signedUpdates && first.args.includes("--smoke")) {
    void (async () => {
      console.log("initial page", page());
      console.log("Go version", (await request("host.ping")).version);
      await request("host.activate");
      const large = await request("host.ping", { padding: "节点🐾".repeat(220000) });
      console.log("large request", large.ready);
      const apps = await request("desktop.applications.scan");
      console.log("application scan", Array.isArray(apps));
      for (let i = 0; i < 100 && (!loaded() || !showEvents); i++) await delay(100);
      console.log("snapshot loaded", loaded(), error());
      console.log("show events", showEvents);
      await delay(2500);
      await closeWindow();
    })().catch(e => { console.error(String(e)); report(e); });
  }
}
