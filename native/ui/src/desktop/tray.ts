import type { ImageAsset } from "nsh";
import { Tray } from "nsh/desktop";
import type { MenuItem, TrayClickEvent, TrayOptions } from "nsh/desktop";

export interface NativeTrayItem {
  id?: string;
  command?: string;
  label?: string;
  type?: string;
  checked?: boolean;
  disabled?: boolean;
  toolTip?: string;
  submenu?: NativeTrayItem[];
}

export type TrayOptionsWithAvailability = TrayOptions & {
  onAvailable?: () => void;
  onUnavailable?: () => void;
};

export type TraySetter = (options: TrayOptionsWithAvailability | null) => void;

export interface TrayControllerOptions {
  request: (method: string, params?: any) => Promise<any>;
  icon: ImageAsset | string;
  tooltip?: string;
  onShow: () => void;
  onQuit: () => void;
  onError?: (error: unknown) => void;
  setTray?: TraySetter;
  quitLabel?: () => string;
  onAvailable?: () => void;
  onUnavailable?: () => void;
}

export interface TrayController {
  refresh(): Promise<boolean>;
  apply(items: readonly NativeTrayItem[]): MenuItem[];
  dispose(): void;
}

export function mapTrayItems(
  items: readonly NativeTrayItem[],
  onActivate: (command: string) => void,
  onQuit?: () => void,
): MenuItem[] {
  const out: MenuItem[] = [];
  for (const item of items) {
    if (item.type === "separator") {
      out.push({ type: "separator" });
      continue;
    }
    const entry: Exclude<MenuItem, { type: "separator" }> = {
      label: item.label ?? "",
    };
    if (item.disabled) entry.disabled = true;
    if (item.type === "checkbox" || item.type === "radio") {
      entry.checked = !!item.checked;
    } else if (item.checked) {
      entry.checked = true;
    }
    if (item.submenu && item.submenu.length > 0) {
      entry.submenu = mapTrayItems(item.submenu, onActivate, onQuit);
    } else if (item.id === "quit" && !item.disabled && onQuit) {
      entry.onSelect = () => onQuit();
    } else if (item.command && !item.disabled) {
      const command = item.command;
      entry.onSelect = () => onActivate(command);
    }
    out.push(entry);
  }
  return out;
}

export function createTrayController(options: TrayControllerOptions): TrayController {
  const setTray: TraySetter = options.setTray ?? (next => Tray.set(next));
  const quitLabel = options.quitLabel ?? (() => "Quit Gopurr");
  const fallbackMenu = (): MenuItem[] => [
    { label: "Gopurr", onSelect: options.onShow },
    { type: "separator" },
    { label: quitLabel(), onSelect: options.onQuit },
  ];

  let generation = 0;
  let disposed = false;
  let inFlight: Promise<boolean> | null = null;
  let currentMenu: MenuItem[] = fallbackMenu();

  function pushMenu(menu: MenuItem[]) {
    if (disposed) return;
    currentMenu = menu;
    const next: TrayOptionsWithAvailability = {
      icon: options.icon,
      tooltip: options.tooltip ?? "Gopurr",
      menu,
      onClick: (_event: TrayClickEvent) => options.onShow(),
      onMenuOpen: () => {
        // Tray.onMenuOpen is synchronous in NSH 0.12.0; kick off an async
        // refresh so any drift updates the menu in place without blocking.
        void refresh();
      },
    };
    if (options.onAvailable) next.onAvailable = options.onAvailable;
    if (options.onUnavailable) next.onUnavailable = options.onUnavailable;
    try {
      setTray(next);
    } catch (e) {
      options.onError?.(e);
    }
  }

  function activate(command: string) {
    if (disposed) return;
    void options.request("host.tray.activate", { command })
      .catch(error => options.onError?.(error))
      .finally(() => {
        if (!disposed) void refresh();
      });
  }

  function apply(items: readonly NativeTrayItem[]): MenuItem[] {
    if (disposed) return currentMenu;
    generation++;
    inFlight = null;
    const menu = items.length > 0 ? mapTrayItems(items, activate, options.onQuit) : fallbackMenu();
    pushMenu(menu);
    return menu;
  }

  function refresh(): Promise<boolean> {
    if (disposed) return Promise.resolve(false);
    if (inFlight) return inFlight;
    const seq = ++generation;
    const task = options.request("host.tray.menu")
      .then(result => {
        if (disposed || seq !== generation) return false;
        if (!Array.isArray(result)) {
          pushMenu(fallbackMenu());
          return false;
        }
        const menu = result.length > 0 ? mapTrayItems(result as NativeTrayItem[], activate, options.onQuit) : fallbackMenu();
        pushMenu(menu);
        return true;
      })
      .catch(error => {
        if (disposed || seq !== generation) return false;
        options.onError?.(error);
        pushMenu(fallbackMenu());
        return false;
      })
      .finally(() => {
        if (inFlight === task) inFlight = null;
      });
    inFlight = task;
    return task;
  }

  function dispose() {
    if (disposed) return;
    disposed = true;
    generation++;
    inFlight = null;
    setTray(null);
  }

  // Publish the fallback menu immediately so the icon appears before startup finishes.
  pushMenu(currentMenu);

  return { refresh, apply, dispose };
}
