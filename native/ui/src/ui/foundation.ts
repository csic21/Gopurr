import { AlertDialog } from "nsh/base";
import { colorScheme, platform, type BoxShadowLayer } from "nsh";
import { colors } from "../theme";
import { tr } from "../i18n";

// The shared foundation for both shells: semantic helpers plus every
// scheme-dependent chrome literal that used to be copied between
// desktop/ui.tsx and mobile/ui.tsx. Raw hex belongs here (and in the
// generated theme), never in feature code. Desktop and mobile keep their
// own shells, densities and page trees; they share these primitives.

// A translucent step of a palette color, as the 8-digit hex NSH takes.
export function tint(color: string, alpha: string): string { return color + alpha; }

// Primary fill: palette accent in light, saturated cobalt in dark.
export function accentFill(): { bg: string; hover: string; pressed: string; fg: string } {
  return colorScheme() === "dark"
    ? { bg: colors().primaryDark, hover: colors().primaryDarkHover, pressed: colors().primaryDarkPressed, fg: colors().primaryDarkForeground }
    : { bg: colors().accent, hover: colors().accentHover, pressed: colors().accentPressed, fg: colors().accentText };
}

export type Tone = "accent" | "success" | "warn" | "danger" | "muted";

export function toneColor(tone: Tone = "muted"): string {
  switch (tone) {
    case "accent": return colors().accent;
    case "success": return colors().success;
    case "warn": return colors().warn;
    case "danger": return colors().danger;
    default: return colors().muted;
  }
}

// One step stronger than the shared border token so cards stay separable
// from the canvas on small/OLED screens. The value is a palette token.
export function cardBorder(): string { return colors().cardBorder; }

// Raised secondary surface (buttons, icon tiles) above the canvas.
export function liftedSurface(): string { return colorScheme() === "dark" ? "#1b1f2a" : colors().surface; }
export function liftedSurfaceHover(): string { return colorScheme() === "dark" ? "#232836" : colors().hover; }
export function liftedBorder(): string { return colorScheme() === "dark" ? "#2a3040" : colors().border; }

// Switch off-state track. The thumb is white in both appearances.
export function switchOffBg(): string { return colorScheme() === "dark" ? "#252b38" : "#d4dbe6"; }
export function switchOffBorder(): string { return colorScheme() === "dark" ? "#333b4d" : "#c5cedc"; }
export const switchThumbBg = "#ffffff";
export const switchThumbShadow = "#10182838";

// Segmented track and raised indicator (one treatment for both shells).
export function segmentedChrome(): { track: string; trackBorder: string; indicator: string; indicatorBorder: string; indicatorShadow: BoxShadowLayer[] } {
  const dark = colorScheme() === "dark";
  return {
    track: dark ? "#0b0d12" : "#e6eaf2",
    trackBorder: dark ? "#222733" : "#d6dce8",
    indicator: dark ? "#202532" : "#ffffff",
    indicatorBorder: dark ? "#2e3546" : "#d8dfe9",
    indicatorShadow: dark ? [{ x: 0, y: 1, blur: 2, color: "#00000040" }] : [{ x: 0, y: 1, blur: 2, color: "#131c3018" }],
  };
}

// Modal/sheet scrim.
export function scrimColor(): string { return colorScheme() === "dark" ? "#05070ca0" : "#0b122466"; }

// Soft shadow edge trailing the collapsing desktop sidebar.
export function navEdgeShadow(): string { return colorScheme() === "dark" ? "#00000038" : "#0f172a12"; }

// Toast surface (mobile).
export function toastChrome(): { bg: string; border: string; fg: string } {
  return colorScheme() === "dark"
    ? { bg: "#222736", border: "#343b4f", fg: "#ffffff" }
    : { bg: "#111622", border: "#262e40", fg: "#ffffff" };
}

// Quota/progress track.
export function progressTrack(): string { return colorScheme() === "dark" ? "#262c3d" : "#e2e7f0"; }

// Elevation: the mobile surface shadow is stronger (small/OLED screens);
// the desktop dialog shadow exists only there. Values are the ones each
// shell shipped before the merge.
export function elevation(kind: "surface" | "popover" | "dialog" = "surface", strength: "desktop" | "mobile" = "desktop"): BoxShadowLayer[] {
  const dark = colorScheme() === "dark";
  if (strength === "mobile") {
    if (kind === "popover") {
      return dark
        ? [{ x: 0, y: 10, blur: 28, color: "#00000080" }, { x: 0, y: 0, blur: 0, spread: 1, color: "#ffffff14", inset: true }]
        : [{ x: 0, y: 10, blur: 26, color: "#131c302e" }, { x: 0, y: 1, blur: 2, color: "#131c3014" }];
    }
    // Inset top highlight must stay blurred: a hard (blur 0) band reads as a
    // second inner border line at the rounded top corners on Android.
    return dark
      ? [{ x: 0, y: 6, blur: 18, color: "#00000059" }, { x: 0, y: 1, blur: 2, color: "#ffffff14", inset: true }]
      : [{ x: 0, y: 1, blur: 2, color: "#0f172a14" }, { x: 0, y: 6, blur: 18, color: "#0f172a14" }];
  }
  if (kind === "popover") return dark ? [{ x: 0, y: 12, blur: 34, color: "#0000008c" }, { x: 0, y: 0, blur: 0, spread: 1, color: "#ffffff0d", inset: true }] : [{ x: 0, y: 12, blur: 32, color: "#131c3026" }, { x: 0, y: 1, blur: 2, color: "#131c300f" }];
  if (kind === "dialog") return dark ? [{ x: 0, y: 30, blur: 76, color: "#000000b8" }, { x: 0, y: 0, blur: 0, spread: 1, color: "#ffffff0f", inset: true }] : [{ x: 0, y: 28, blur: 70, color: "#131c3033" }, { x: 0, y: 2, blur: 6, color: "#131c3012" }];
  return dark ? [{ x: 0, y: 8, blur: 24, color: "#00000038" }, { x: 0, y: 1, blur: 0, color: "#ffffff0a", inset: true }] : [{ x: 0, y: 1, blur: 2, color: "#0f172a0a" }, { x: 0, y: 8, blur: 22, color: "#0f172a0d" }];
}

// Primary-button shadow per shell.
export function primaryShadow(strength: "desktop" | "mobile"): BoxShadowLayer[] {
  const dark = colorScheme() === "dark";
  if (strength === "mobile") {
    return dark
      ? [{ x: 0, y: 1, blur: 0, color: "#ffffff2e", inset: true }, { x: 0, y: 2, blur: 6, color: "#00000040" }]
      : [{ x: 0, y: 1, blur: 2, color: "#131c3026" }];
  }
  return dark
    ? [{ x: 0, y: 1, blur: 0, color: "#ffffff24", inset: true }, { x: 0, y: 2, blur: 6, color: "#0b1a4a55" }]
    : [{ x: 0, y: 1, blur: 0, color: "#ffffff28", inset: true }, { x: 0, y: 1, blur: 3, color: tint(colors().accent, "38") }];
}

// Secondary (non-filled, non-plain) button shadow, desktop.
export function liftedShadow(): BoxShadowLayer[] {
  return colorScheme() === "dark"
    ? [{ x: 0, y: 1, blur: 0, color: "#ffffff0b", inset: true }]
    : [{ x: 0, y: 1, blur: 2, color: "#0f172a0c" }];
}

export function bytes(value: number, rate = false): string {
  let size = Math.max(0, value || 0), unit = 0;
  const units = ["B", "KB", "MB", "GB", "TB"];
  while (size >= 1024 && unit < units.length - 1) { size /= 1024; unit++; }
  return `${size.toFixed(unit ? 1 : 0)} ${units[unit]}${rate ? "/s" : ""}`;
}

export function formatRateParts(value: number): { num: string; unit: string } {
  let size = Math.max(0, value || 0), unit = 0;
  const units = ["B/s", "KB/s", "MB/s", "GB/s", "TB/s"];
  while (size >= 1024 && unit < units.length - 1) { size /= 1024; unit++; }
  return { num: size.toFixed(unit ? 1 : 0), unit: units[unit] };
}

export function groupTypeLabel(kind: string): string {
  switch (String(kind).toLowerCase()) {
    case "selector": case "select": return tr("手动选择", "Manual");
    case "urltest": case "url-test": return tr("自动选择", "Auto");
    case "fallback": return tr("故障转移", "Fallback");
    case "loadbalance": case "load-balance": return tr("负载均衡", "Load balance");
    case "relay": return tr("链式代理", "Relay");
    default: return kind;
  }
}

/** Native AlertDialog confirmation. Default action keeps the user editing. */
export async function confirmDialog(options: {
  title: string;
  description?: string;
  confirmLabel: string;
  cancelLabel?: string;
  destructive?: boolean;
}, onDestructiveConfirm?: () => void): Promise<boolean> {
  const result = await AlertDialog.show({
    title: options.title,
    description: options.description,
    presentation: "alert",
    actions: [
      { id: "cancel", label: options.cancelLabel ?? tr("取消", "Cancel"), role: "cancel" },
      { id: "confirm", label: options.confirmLabel, role: options.destructive ? "destructive" : "default" },
    ],
  });
  if (result.action === "confirm" && options.destructive) onDestructiveConfirm?.();
  return result.action === "confirm";
}

/**
 * How a desktop surface is built on what is behind it. Pages ask for a
 * role, never for a platform: the resolver owns the glass, blur and solid
 * fallbacks.
 */
export type MaterialRole = "sidebar" | "popover" | "floating" | "dialog" | "scrim" | "status";

const GLASS = { glassEffect: "regular" as const, backdropFilter: "blur(22px)", borderCurve: "continuous" as const };
const SIDEBAR_SOLID = () => ({ backgroundColor: colors().side, backgroundImage: "linear-gradient(180deg, " + colors().side + " 0%, " + colors().bg + " 100%)" });

export function material(role: MaterialRole, fill?: string) {
  const windows = platform.os === "windows";
  switch (role) {
    case "sidebar": return windows ? SIDEBAR_SOLID() : { backgroundColor: tint(colors().side, "c8"), ...GLASS };
    case "status": return windows
      ? { backgroundColor: colorScheme() === "dark" ? "#ffffff09" : "#ffffffcc" }
      : { backgroundColor: colorScheme() === "dark" ? "#ffffff12" : "#ffffffb8", glassEffect: "regular" as const, backdropFilter: "blur(16px)", borderCurve: "continuous" as const };
    case "popover": return windows ? { backgroundColor: fill ?? colors().surface } : { backgroundColor: tint(fill ?? colors().surface, "cc"), ...GLASS };
    case "floating": return windows ? { backgroundColor: fill ?? colors().surface } : { backgroundColor: tint(fill ?? colors().surface, "cc"), ...GLASS };
    case "dialog": return windows ? { backgroundColor: fill ?? colors().surface } : { backgroundColor: tint(fill ?? colors().surface, "c8"), ...GLASS };
    case "scrim": {
      const backgroundColor = colorScheme() === "dark" ? "#05070c8c" : "#0b122470";
      return windows ? { backgroundColor } : { backgroundColor, glassEffect: "regular" as const, backdropFilter: "blur(22px)" };
    }
  }
}

// Switch track shadow: checked gets a soft drop shadow, unchecked an inset line.
export function switchTrackShadow(checked: boolean): BoxShadowLayer[] {
  if (!checked) return [{ x: 0, y: 1, blur: 1, color: "#0000000f", inset: true }];
  return colorScheme() === "dark"
    ? [{ x: 0, y: 1, blur: 2, color: "#00000038" }]
    : [{ x: 0, y: 1, blur: 2, color: "#0f172a1a" }];
}
