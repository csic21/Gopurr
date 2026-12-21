import { AlertDialog } from "nsh/base";
import { colorScheme, platform, type BoxShadowLayer } from "nsh";
import { colors } from "../theme";
import { tr } from "../i18n";

// The shared foundation for both shells: semantic helpers over the generated
// theme tokens (internal/app/theme.go -> theme.json -> src/theme.ts). Raw hex
// belongs in the theme source, never in foundation or feature code. Desktop
// and mobile keep their own shells, densities and page trees; they share these
// primitives.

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
export function liftedSurface(): string { return colors().liftedSurface; }
export function liftedSurfaceHover(): string { return colors().liftedSurfaceHover; }
export function liftedBorder(): string { return colors().liftedBorder; }

// Switch off-state track. The thumb is white in both appearances.
export function switchOffBg(): string { return colors().switchOff; }
export function switchOffBorder(): string { return colors().switchOffBorder; }
export function switchThumbBg(): string { return colors().switchThumb; }
export function switchThumbShadow(): string { return tint(colors().shadowSwitchThumb, "38"); }

// Segmented track and raised indicator (one treatment for both shells).
export function segmentedChrome(): { track: string; trackBorder: string; indicator: string; indicatorBorder: string; indicatorShadow: BoxShadowLayer[] } {
  const dark = colorScheme() === "dark";
  return {
    track: colors().segmentedTrack,
    trackBorder: colors().segmentedTrackBorder,
    indicator: colors().segmentedIndicator,
    indicatorBorder: colors().segmentedIndicatorBorder,
    indicatorShadow: dark
      ? [{ x: 0, y: 1, blur: 2, color: tint(colors().shadowElevated, "40") }]
      : [{ x: 0, y: 1, blur: 2, color: tint(colors().shadowElevated, "18") }],
  };
}

// Modal/sheet scrim.
export function scrimColor(): string { return tint(colors().scrim, colorScheme() === "dark" ? "a0" : "66"); }

// Soft shadow edge trailing the collapsing desktop sidebar.
export function navEdgeShadow(): string { return tint(colors().shadow, colorScheme() === "dark" ? "38" : "12"); }

// Toast surface (mobile).
export function toastChrome(): { bg: string; border: string; fg: string } {
  return { bg: colors().toastBg, border: colors().toastBorder, fg: colors().toastFg };
}

// Quota/progress track.
export function progressTrack(): string { return colors().progressTrack; }

// Elevation: the mobile surface shadow is stronger (small/OLED screens);
// the desktop dialog shadow exists only there. Values are the ones each
// shell shipped before the merge.
export function elevation(kind: "surface" | "popover" | "dialog" = "surface", strength: "desktop" | "mobile" = "desktop"): BoxShadowLayer[] {
  const dark = colorScheme() === "dark";
  const sh = colors().shadow;
  const se = colors().shadowElevated;
  const hi = colors().shadowHighlight;
  if (strength === "mobile") {
    if (kind === "popover") {
      return dark
        ? [{ x: 0, y: 10, blur: 28, color: tint(se, "80") }, { x: 0, y: 0, blur: 0, spread: 1, color: tint(hi, "14"), inset: true }]
        : [{ x: 0, y: 10, blur: 26, color: tint(se, "2e") }, { x: 0, y: 1, blur: 2, color: tint(se, "14") }];
    }
    // Inset top highlight must stay blurred: a hard (blur 0) band reads as a
    // second inner border line at the rounded top corners on Android.
    return dark
      ? [{ x: 0, y: 6, blur: 18, color: tint(se, "59") }, { x: 0, y: 1, blur: 2, color: tint(hi, "14"), inset: true }]
      : [{ x: 0, y: 1, blur: 2, color: tint(sh, "14") }, { x: 0, y: 6, blur: 18, color: tint(sh, "14") }];
  }
  if (kind === "popover") return dark ? [{ x: 0, y: 12, blur: 34, color: tint(se, "8c") }, { x: 0, y: 0, blur: 0, spread: 1, color: tint(hi, "0d"), inset: true }] : [{ x: 0, y: 12, blur: 32, color: tint(se, "26") }, { x: 0, y: 1, blur: 2, color: tint(se, "0f") }];
  if (kind === "dialog") return dark ? [{ x: 0, y: 30, blur: 76, color: tint(se, "b8") }, { x: 0, y: 0, blur: 0, spread: 1, color: tint(hi, "0f"), inset: true }] : [{ x: 0, y: 28, blur: 70, color: tint(se, "33") }, { x: 0, y: 2, blur: 6, color: tint(se, "12") }];
  return dark ? [{ x: 0, y: 8, blur: 24, color: tint(sh, "38") }, { x: 0, y: 1, blur: 0, color: tint(hi, "0a"), inset: true }] : [{ x: 0, y: 1, blur: 2, color: tint(sh, "0a") }, { x: 0, y: 8, blur: 22, color: tint(sh, "0d") }];
}

// Primary-button shadow per shell.
export function primaryShadow(strength: "desktop" | "mobile"): BoxShadowLayer[] {
  const dark = colorScheme() === "dark";
  const hi = colors().shadowHighlight;
  if (strength === "mobile") {
    return dark
      ? [{ x: 0, y: 1, blur: 0, color: tint(hi, "2e"), inset: true }, { x: 0, y: 2, blur: 6, color: tint(colors().shadowElevated, "40") }]
      : [{ x: 0, y: 1, blur: 2, color: tint(colors().shadowElevated, "26") }];
  }
  return dark
    ? [{ x: 0, y: 1, blur: 0, color: tint(hi, "24"), inset: true }, { x: 0, y: 2, blur: 6, color: tint(colors().primaryShadow, "55") }]
    : [{ x: 0, y: 1, blur: 0, color: tint(hi, "28"), inset: true }, { x: 0, y: 1, blur: 3, color: tint(colors().primaryShadow, "38") }];
}

// Secondary (non-filled, non-plain) button shadow, desktop.
export function liftedShadow(): BoxShadowLayer[] {
  return colorScheme() === "dark"
    ? [{ x: 0, y: 1, blur: 0, color: tint(colors().shadowHighlight, "0b"), inset: true }]
    : [{ x: 0, y: 1, blur: 2, color: tint(colors().shadow, "0c") }];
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
  const hi = colors().shadowHighlight;
  switch (role) {
    case "sidebar": return windows ? SIDEBAR_SOLID() : { backgroundColor: tint(colors().side, "c8"), ...GLASS };
    case "status": return windows
      ? { backgroundColor: tint(hi, colorScheme() === "dark" ? "09" : "cc") }
      : { backgroundColor: tint(hi, colorScheme() === "dark" ? "12" : "b8"), glassEffect: "regular" as const, backdropFilter: "blur(16px)", borderCurve: "continuous" as const };
    case "popover": return windows ? { backgroundColor: fill ?? colors().surface } : { backgroundColor: tint(fill ?? colors().surface, "cc"), ...GLASS };
    case "floating": return windows ? { backgroundColor: fill ?? colors().surface } : { backgroundColor: tint(fill ?? colors().surface, "cc"), ...GLASS };
    case "dialog": return windows ? { backgroundColor: fill ?? colors().surface } : { backgroundColor: tint(fill ?? colors().surface, "c8"), ...GLASS };
    case "scrim": {
      const backgroundColor = tint(colors().scrim, colorScheme() === "dark" ? "8c" : "70");
      return windows ? { backgroundColor } : { backgroundColor, glassEffect: "regular" as const, backdropFilter: "blur(22px)" };
    }
  }
}

// Switch track shadow: checked gets a soft drop shadow, unchecked an inset line.
export function switchTrackShadow(checked: boolean): BoxShadowLayer[] {
  if (!checked) return [{ x: 0, y: 1, blur: 1, color: tint(colors().shadow, "0f"), inset: true }];
  return colorScheme() === "dark"
    ? [{ x: 0, y: 1, blur: 2, color: tint(colors().shadow, "38") }]
    : [{ x: 0, y: 1, blur: 2, color: tint(colors().shadow, "1a") }];
}
