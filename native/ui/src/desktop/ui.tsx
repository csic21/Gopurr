import { colorScheme, computed, host, platform, Scroll, signal, Text, View, windowSize } from "nsh";
import type { JSX } from "nsh";
import { Button, Checkbox, Collapsible as NativeCollapsible, Dialog, Input, Menu, MenuItem, MenuSeparator } from "nsh/base";
import { Area, Dot, Grid, Line, Plot } from "nsh/base/plot";
import type { TrafficRow } from "./traffic";
import { colors } from "../theme";
import { tr } from "../i18n";
import { accentFill, bytes, confirmDialog as foundationConfirmDialog, elevation as foundationElevation, groupTypeLabel, liftedBorder, liftedShadow, liftedSurface, liftedSurfaceHover, material, navEdgeShadow, primaryShadow, tint } from "../ui/foundation";
import { CheckboxControl, MarkdownText, Meter, PressableRow, SharedEmpty, SharedIcon, SharedNotice, SharedProgress, SharedSearchField, SharedSegmented, SharedStatusDot, SharedSwitch, SharedTag, SharedYamlEditor, switchThumbTransform } from "../ui/primitives";
import { TooltipBubble } from "./tooltip";

export { accentFill, CheckboxControl, groupTypeLabel, MarkdownText, material, Meter, navEdgeShadow, PressableRow, switchThumbTransform, tint };
export type { MaterialRole } from "../ui/foundation";
export function Icon(p: { name: string; size?: number; color?: string }) {
  return <SharedIcon name={p.name} family="desktop" size={p.size ?? 16} color={p.color} />;
}

/**
 * One scale for the whole app. The system font supplies its own line metrics;
 * display sizes carry real weight, labels stay quiet, figures are tabular.
 */
export const TYPE = { display: 24, hero: 36, lead: 16, section: 12, body: 13, secondary: 12, caption: 11, micro: 10.5, metric: 30, mono: 12 } as const;
export const CONTROL_HEIGHT = 30;
export const ROW_HEIGHT = 50;
export const RADIUS = { control: 8, surface: 16, dialog: 16, pill: 999 } as const;
export const SPACE = { xs: 4, sm: 8, md: 12, lg: 16, xl: 20, xxl: 24 } as const;
const MOTION = { transitionProperty: "background-color, border-color, color, opacity, box-shadow", transitionDuration: 140, transitionTimingFunction: "ease-out" } as const;

/** How far a surface floats above the canvas. Kept low in light and deeper in the dark. */
export function elevation(kind: "surface" | "popover" | "dialog" = "surface") {
  return foundationElevation(kind, "desktop");
}

export function Label(p: { text: string; muted?: boolean; faint?: boolean; size?: number; weight?: number; bold?: boolean; color?: string; mono?: boolean; lines?: number; tabular?: boolean; tooltip?: string }) {
  return <Text tooltip={p.tooltip ? <TooltipBubble text={p.tooltip} /> : undefined} style={{ fontSize: p.size ?? TYPE.body, fontWeight: p.weight ?? (p.bold ? 600 : 400), fontFamily: p.mono ? "monospace" : "system-ui", color: p.color ?? (p.faint ? colors().faint : p.muted ? colors().muted : colors().text), numberOfLines: p.lines, textOverflow: p.lines === 1 ? "ellipsis" : undefined, fontVariant: p.tabular ? "tabular-nums" : undefined }}>{p.text}</Text>;
}

/**
 * One button geometry for the whole app: 30 high, 8 radius. Primary carries the
 * accent fill and subtle highlight, secondary a lifted hairline, quiet is text-only
 * inside rows and page heads. Destructive actions are red text rather than red fills.
 */
export function Action(p: { label: string; onPress: () => void; primary?: boolean; danger?: boolean; quiet?: boolean; disabled?: boolean; testID?: string; bold?: boolean; icon?: string; size?: "regular" | "small" }) {
  const filled = () => !!p.primary, plain = () => !filled() && (p.quiet || p.danger);
  const fill = () => accentFill();
  const fg = () => filled() ? fill().fg : p.danger ? colors().danger : colors().text;
  const height = p.size === "small" ? 26 : CONTROL_HEIGHT;
  const shadow = () => filled() ? primaryShadow("desktop") : plain() ? [] : liftedShadow();
  return <Button testID={p.testID} onPress={p.onPress} disabled={p.disabled} style={{ height, minHeight: height, paddingHorizontal: plain() ? 8 : filled() ? 14 : 12, borderRadius: RADIUS.control, alignItems: "center", justifyContent: "center", borderWidth: filled() || plain() ? 0 : 1, borderColor: liftedBorder(), backgroundColor: filled() ? fill().bg : plain() ? "transparent" : liftedSurface(), boxShadow: shadow(), ...MOTION }}
    hoverStyle={{ backgroundColor: filled() ? fill().hover : plain() ? colors().hover : liftedSurfaceHover() }}
    activeStyle={{ backgroundColor: filled() ? fill().pressed : colors().selected, opacity: filled() ? 1 : 0.92 }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: 2 }}
    disabledStyle={{ opacity: 0.38 }}>
    <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
      <If when={!!p.icon}><Icon name={p.icon ?? "circle"} size={filled() ? 14 : 13.5} color={filled() ? fg() : p.danger ? colors().danger : colors().muted} /></If>
      <Text style={{ fontSize: p.size === "small" ? 12 : 12.5, fontWeight: filled() || p.bold ? 600 : 500, color: fg(), numberOfLines: 1 }}>{p.label}</Text>
    </View>
  </Button>;
}

export function IconButton(p: { icon: string; label: string; onPress: () => void; disabled?: boolean; testID?: string; flat?: boolean; size?: number }) {
  return <Button testID={p.testID} accessibilityLabel={p.label} disabled={p.disabled} onPress={p.onPress} style={{ width: p.size ?? CONTROL_HEIGHT, height: p.size ?? CONTROL_HEIGHT, alignItems: "center", justifyContent: "center", borderRadius: RADIUS.control, backgroundColor: "transparent", ...MOTION }}
    hoverStyle={{ backgroundColor: colors().hover }}
    activeStyle={{ backgroundColor: colors().selected }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: 1 }}
    disabledStyle={{ opacity: 0.35 }}><Icon name={p.icon} size={15} color={colors().muted} /></Button>;
}

export function StatusDot(p: { on: boolean; size?: number; color?: string; glow?: boolean }) {
  return <SharedStatusDot on={p.on} size={p.size ?? 6} color={p.color} glow={p.glow} />;
}

/** A small state label: tinted pill with semantic text, never color alone. */
export function Tag(p: { text: string; tone?: "accent" | "success" | "danger" | "muted" | "warn"; testID?: string }) {
  return <SharedTag text={p.text} tone={p.tone} density="desktop" testID={p.testID} />;
}

/** A floating surface: content card, dialog body or a page section. */
export function Panel(p: { children?: JSX.Element; padding?: number; gap?: number; style?: any; inset?: boolean }) {
  return <View style={{ padding: p.padding ?? 18, gap: p.gap ?? 12, borderRadius: RADIUS.surface, backgroundColor: colors().surface, borderWidth: 1, borderColor: colors().border, boxShadow: p.inset ? undefined : elevation("surface"), ...p.style }}>{p.children}</View>;
}

/**
 * Grouped rows: the container paints the hairline, rows sit on the surface and
 * one-point gaps become separators. No border per row, no nested cards.
 */
export function Group(p: { children?: JSX.Element; style?: any }) {
  return <View style={{ borderRadius: RADIUS.surface, backgroundColor: colors().border, overflow: "hidden", gap: 1, borderWidth: 1, borderColor: colors().border, boxShadow: elevation("surface"), ...p.style }}>{p.children}</View>;
}

export function GroupRow(p: { children?: JSX.Element; gap?: number; style?: any; hover?: boolean }) {
  return <View hoverStyle={p.hover ? { backgroundColor: colors().hover } : undefined} style={{ flexDirection: "row", alignItems: "center", minHeight: ROW_HEIGHT, paddingHorizontal: 16, paddingVertical: 10, gap: p.gap ?? 14, backgroundColor: colors().surface, ...MOTION, ...p.style }}>{p.children}</View>;
}

export function Row(p: { children?: JSX.Element; gap?: number; justify?: "space-between" | "flex-end" | "flex-start" | "center"; wrap?: boolean; style?: any; testID?: string }) {
  return <View testID={p.testID} style={{ flexDirection: "row", alignItems: "center", gap: p.gap ?? 8, justifyContent: p.justify, flexWrap: p.wrap ? "wrap" : "nowrap", ...p.style }}>{p.children}</View>;
}

export function Column(p: { children?: JSX.Element; gap?: number; flex?: number; style?: any }) {
  return <View style={{ gap: p.gap ?? 8, flex: p.flex, ...p.style }}>{p.children}</View>;
}

export function Heading(p: { title: string; description: string; action?: () => JSX.Element; descriptionTone?: "muted" | "danger" }) {
  return <View style={{ gap: 6 }}>
    <Row justify="space-between" style={{ minHeight: CONTROL_HEIGHT, gap: 12 }}>
      <Text role="header" style={{ fontSize: windowSize().height < 660 ? 21 : TYPE.display, fontWeight: "600", letterSpacing: -0.6, color: colors().text, numberOfLines: 1, flexShrink: 1, minWidth: 0 }}>{p.title}</Text>
      <View style={{ flexShrink: 0 }}>{p.action?.()}</View>
    </Row>
    <Text style={{ fontSize: 12.5, lineHeight: 17, color: p.descriptionTone === "danger" ? colors().danger : colors().muted, numberOfLines: 1, textOverflow: "ellipsis" }}>{p.description}</Text>
  </View>;
}

/** A quiet group label above a grouped surface; the page title stays the loudest element. */
export function Section(p: { title: string; subtitle?: string }) {
  return <Row justify="space-between" style={{ paddingTop: windowSize().height < 660 ? 8 : 14, paddingHorizontal: 2, gap: 8 }}>
    <Text style={{ fontSize: TYPE.section, fontWeight: "600", letterSpacing: 0.2, color: colors().muted, numberOfLines: 1 }}>{p.title}</Text>
    <If when={!!p.subtitle}><Label text={p.subtitle ?? ""} faint size={TYPE.caption} lines={1} tabular /></If>
  </Row>;
}

// autoComplete="off" on every desktop input below: node passwords/UUIDs and
// the remote token are not web credentials, and macOS otherwise launches its
// Safari autofill helper for any editable field.
export function Field(p: { accessibilityLabel?: string; label?: string; value: string; onChange: (value: string) => void; placeholder?: string; multiline?: boolean; height?: number; readonly?: boolean; secret?: boolean; testID?: string }) {
  return <View style={{ gap: 6 }}>
    <If when={!!p.label}><Text style={{ fontSize: TYPE.secondary, fontWeight: "600", color: colors().muted }}>{p.label ?? ""}</Text></If>
    <Input testID={p.testID} accessibilityLabel={p.accessibilityLabel ?? p.label} value={p.value} onChange={({ value }) => p.onChange(value)} placeholder={p.placeholder} multiline={p.multiline} readonly={p.readonly} masked={p.secret} autoComplete="off" autoCorrect={false} autoCapitalize="none"
      style={{ height: p.height ?? (p.multiline ? 150 : 32), minHeight: 32, paddingHorizontal: 10, paddingVertical: 7, borderRadius: 8, borderWidth: 1, borderColor: colors().border, backgroundColor: colorScheme() === "dark" ? colors().bg : colors().surface, color: colors().text, placeholderColor: colors().faint, fontSize: p.multiline ? TYPE.mono : TYPE.body, fontFamily: p.multiline ? "monospace" : "system-ui", ...MOTION }}
      focusStyle={{ borderColor: colors().accent, backgroundColor: colors().surface, boxShadow: [{ x: 0, y: 0, blur: 0, spread: 3, color: tint(colors().accent, "1f") }] }} />
  </View>;
}

export function SearchField(p: { value: string; onChange: (value: string) => void; placeholder: string; testID?: string; label?: string; style?: any }) {
  return <SharedSearchField value={p.value} onChange={p.onChange} placeholder={p.placeholder} testID={p.testID} accessibilityLabel={p.label} density="desktop" style={p.style} />;
}

export function Toggle(p: { checked: boolean; onChange: (v: boolean) => void; label?: string; disabled?: boolean; testID?: string; showLabel?: boolean }) {
  return <Row><If when={!!p.label && p.showLabel !== false}><Label text={p.label ?? ""} /></If>
    <SharedSwitch checked={p.checked} onChange={p.onChange} label={p.label} disabled={p.disabled} testID={p.testID} density="desktop" /></Row>;
}

/**
 * Segmented control: a recessed track with one raised selected pill. The
 * indicator moves natively; text and press targets stay fixed.
 */
export function Tabs(p: { items: { id: string; label: string }[]; value: string; onChange: (v: string) => void; disabled?: boolean; testIDPrefix?: string; fit?: boolean }) {
  return <SharedSegmented items={p.items} value={p.value} onChange={p.onChange} disabled={p.disabled} testIDPrefix={p.testIDPrefix} fit={p.fit} density="desktop" />;
}

export { Select } from "./select";

export function Feedback(p: { text: string; danger?: boolean }) {
  return <SharedNotice text={p.text} tone={p.danger ? "danger" : "info"} density="desktop" />;
}

export function Empty(p: { title: string; description?: string; action?: () => JSX.Element; icon?: string }) {
  return <SharedEmpty title={p.title} description={p.description} action={p.action} icon={p.icon} density="desktop" />;
}

// NSH 0.4.0's Win32 backend stops asking the window for frames once a dialog
// has finished fading out: the dismissed dialog stays in the back buffer and
// later updates go undrawn, which reads as a window that cannot be closed.
// The Windows host draws the whole window once more on
// `desktop.window.repaint`. Windows also dismisses the dialog through the app
// so that this repaint lands after the 160 ms exit fade instead of meeting
// its picture; elsewhere the platform may close it itself.
const closeOnEscape = platform.os !== "windows";
const closeOnBackdropPress = platform.os !== "windows";

/** Asks the Windows host for one whole-window frame. */
function requestWindowRepaint() {
  if (platform.os !== "windows") return;
  try { void Promise.resolve(host.call("desktop.window.repaint", {})).catch(() => {}); } catch {}
}

/**
 * Dialog: one surface, a title row, a scrolling body and a footer that stays
 * put. The close action keeps its label so keyboard and screen-reader users
 * always have a named way out.
 */
export function Modal(p: { title: string; open: boolean; onClose: () => void; children?: JSX.Element; footer?: () => JSX.Element; width?: number; height?: number; error?: string; testID?: string; closeTestID?: string }) {
  // Dialog recreates its native layer whenever its open dependency changes.
  // Deduplicate visibility so fresh snapshots update content without reopening.
  const open = computed(() => p.open);
  // A press on Close, Escape or the backdrop removes the dialog from the app;
  // a footer action that closes it does so itself. Both end in the dialog
  // going away: ask for the repaint once the 160 ms exit fade is over.
  const close = () => { p.onClose(); if (platform.os === "windows") setTimeout(requestWindowRepaint, 240); };
  return <Dialog testID={p.testID} open={open()} onOpenChange={({ open }) => { if (!open) close(); }} onCancel={close} onClose={requestWindowRepaint} closeOnEscape={closeOnEscape} closeOnBackdropPress={closeOnBackdropPress} animation="fade"
    style={{ marginHorizontal: "auto", marginVertical: "auto", width: Math.min(p.width ?? 560, windowSize().width - 48), maxHeight: windowSize().height - 48, padding: 0, gap: 0, borderRadius: RADIUS.dialog, borderWidth: 1, borderColor: colors().border, boxShadow: elevation("dialog"), ...material("dialog") }}
    backdropStyle={material("scrim")}>
    <Row justify="space-between" gap={12} style={{ paddingHorizontal: 20, paddingTop: 16, paddingBottom: 13 }}>
      <Text style={{ fontSize: 16, fontWeight: "600", letterSpacing: -0.2, color: colors().text, numberOfLines: 1, textOverflow: "ellipsis" }}>{p.title}</Text>
      <Action quiet testID={p.closeTestID} label={tr("关闭", "Close")} onPress={close} />
    </Row>
    <Scroll style={{ maxHeight: p.height ?? windowSize().height - 210 }} contentStyle={{ paddingHorizontal: 20, paddingBottom: 18, gap: 13 }}>{p.children}</Scroll>
    <If when={!!p.error}><View style={{ paddingHorizontal: 20, paddingBottom: 13 }}><Feedback text={p.error ?? ""} danger /></View></If>
    <If when={!!p.footer}><View style={{ paddingHorizontal: 20, paddingVertical: 13, borderTopWidth: 1, borderColor: colors().border, borderBottomLeftRadius: RADIUS.dialog - 1, borderBottomRightRadius: RADIUS.dialog - 1, backgroundColor: colorScheme() === "dark" ? tint(colors().surface, "00") : tint(colors().bg, "66") }}>{p.footer?.()}</View></If>
  </Dialog>;
}

export function Stat(p: { label: string; value: string; tooltip?: string }) {
  return <View style={{ flexDirection: "row", alignItems: "baseline", gap: 6, minWidth: 0 }}>
    <Label text={p.label} faint size={TYPE.micro} lines={1} />
    <Label text={p.value} size={12.5} weight={600} tabular tooltip={p.tooltip} />
  </View>;
}

export function fmtBytes(value: number): string { return bytes(value); }
export function fmtRate(value: number): string { return `${fmtBytes(value)}/s`; }
export function fmtTime(value: string | number): string { if (!value) return "—"; const d = new Date(value); return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString(); }
export function modeLabel(mode: string): string { switch (mode) { case "global": return tr("全局", "Global"); case "direct": return tr("直连", "Direct"); default: return tr("规则", "Rule"); } }

/** Native AlertDialog confirmation helper (default action = keep editing / cancel). */
export async function confirmDialog(options: {
  title: string;
  description?: string;
  confirmLabel: string;
  cancelLabel?: string;
  destructive?: boolean;
}): Promise<boolean> {
  return foundationConfirmDialog(options);
}

/** Secret input with masked text and a 26x26 eye / eye-off reveal button. */
export function SecretField(p: { label?: string; value: string; onChange: (value: string) => void; placeholder?: string; testID?: string; accessibilityLabel?: string }) {
  const revealed = signal(false);
  return <View style={{ gap: 6 }}>
    <If when={!!p.label}><Text style={{ fontSize: TYPE.secondary, fontWeight: "600", color: colors().muted }}>{p.label ?? ""}</Text></If>
    <View style={{ height: 32, minHeight: 32, flexDirection: "row", alignItems: "center", gap: 4, paddingLeft: 10, paddingRight: 3, borderRadius: 8, borderWidth: 1, borderColor: colors().border, backgroundColor: colorScheme() === "dark" ? colors().bg : colors().surface, ...MOTION }}
      focusWithinStyle={{ borderColor: colors().accent, backgroundColor: colors().surface, boxShadow: [{ x: 0, y: 0, blur: 0, spread: 3, color: tint(colors().accent, "1f") }] }}>
      <Input testID={p.testID} accessibilityLabel={p.accessibilityLabel ?? p.label} value={p.value} onChange={({ value }) => p.onChange(value)} placeholder={p.placeholder} masked={!revealed()} autoComplete="off" autoCorrect={false} autoCapitalize="none"
        style={{ flex: 1, minWidth: 0, height: 30, paddingHorizontal: 0, paddingVertical: 0, borderWidth: 0, backgroundColor: "transparent", color: colors().text, placeholderColor: colors().faint, fontSize: TYPE.body, fontFamily: "system-ui" }} />
      <Button testID={p.testID ? `${p.testID}-toggle` : undefined} accessibilityLabel={revealed() ? tr("隐藏内容", "Hide value") : tr("显示内容", "Show value")} onPress={() => revealed.set(!revealed())}
        style={{ width: 26, height: 26, alignItems: "center", justifyContent: "center", borderRadius: 6, ...MOTION }}
        hoverStyle={{ backgroundColor: colors().hover }}
        focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}>
        <Icon name={revealed() ? "eyeOff" : "eye"} size={14} color={colors().muted} />
      </Button>
    </View>
  </View>;
}

export interface MenuPopoverItem {
  id: string;
  label: string;
  icon?: string;
  danger?: boolean;
  disabled?: boolean;
  dividerBefore?: boolean;
  onPress: () => void;
}

/** Overflow (`⋮`) menu: NSH owns keyboard, typeahead and menu semantics. */
export function MenuPopover(p: { items: MenuPopoverItem[]; triggerIcon?: string; triggerLabel: string; triggerSize?: number; testID?: string; disabled?: boolean }) {
  const open = signal(false);
  return <Menu onOpenChange={({ open: next }) => open.set(next)} placement="bottom" align="end" offset={4} margin={12}
    popupStyle={{ minWidth: 176, maxWidth: 260, padding: 5, borderWidth: 1, borderColor: colors().border, borderRadius: 10, boxShadow: elevation("popover"), gap: 2, ...material("popover") }}
    trigger={<View testID={p.testID} role="button" accessibilityLabel={p.triggerLabel} accessibilityState={{ expanded: open(), disabled: !!p.disabled }} disabled={p.disabled}
      style={{ width: p.triggerSize ?? CONTROL_HEIGHT, height: p.triggerSize ?? CONTROL_HEIGHT, alignItems: "center", justifyContent: "center", borderRadius: RADIUS.control, backgroundColor: open() ? colors().hover : "transparent", opacity: p.disabled ? 0.35 : 1, ...MOTION }}
      hoverStyle={{ backgroundColor: colors().hover }}
      activeStyle={{ backgroundColor: colors().selected }}
      focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: 1 }}>
      <Icon name={p.triggerIcon ?? "ellipsis"} size={15} color={colors().muted} />
    </View>}>
    <Each of={p.items} key={(it) => it.id}>{(it) => <>
      <If when={!!it().dividerBefore}><MenuSeparator style={{ height: 1, backgroundColor: colors().grid, marginVertical: 3, marginHorizontal: 6 }} /></If>
      <MenuItem testID={p.testID ? `${p.testID}-${it().id}` : undefined} disabled={it().disabled} destructive={it().danger} onSelect={() => it().onPress()}
        style={{ minHeight: 30, paddingHorizontal: 10, paddingVertical: 5, borderRadius: 6, flexDirection: "row", alignItems: "center", gap: 8 }}
        hoverStyle={{ backgroundColor: colors().hover }}
        focusStyle={{ backgroundColor: colors().hover }}
        activeStyle={{ backgroundColor: colors().selected }}
        disabledStyle={{ opacity: 0.38 }}>
        <If when={!!it().icon}><Icon name={it().icon ?? "circle"} size={14} color={it().danger ? colors().danger : colors().muted} /></If>
        <Text style={{ fontSize: 12.5, fontWeight: "500", color: it().danger ? colors().danger : colors().text, numberOfLines: 1, flexShrink: 1 }}>{it().label}</Text>
      </MenuItem>
    </>}</Each>
  </Menu>;
}

/** Styled desktop checkbox row using native Checkbox semantics. */
export function CheckRow(p: { checked: boolean; onChange: (checked: boolean) => void; label: string; subtitle?: string; disabled?: boolean; testID?: string; trailing?: () => JSX.Element }) {
  const fill = () => accentFill();
  return <Checkbox testID={p.testID} checked={p.checked} disabled={p.disabled} onChange={({ checked }) => p.onChange(checked)}
    style={{ flexDirection: "row", alignItems: "center", gap: 10, paddingHorizontal: 10, paddingVertical: 7, minHeight: 34, borderRadius: 8, backgroundColor: "transparent", ...MOTION }}
    hoverStyle={{ backgroundColor: colors().hover }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
    disabledStyle={{ opacity: 0.4 }}
    indicatorStyle={{ width: 16, height: 16, borderRadius: 4, borderWidth: 1, borderColor: p.checked ? fill().bg : colors().border, backgroundColor: p.checked ? fill().bg : (colorScheme() === "dark" ? colors().bg : colors().surface), alignItems: "center", justifyContent: "center", flexShrink: 0 }}
    indicator={<If when={p.checked}><Icon name="checkMark" size={11} color={fill().fg} /></If>}>
    <View style={{ flex: 1, minWidth: 0, gap: 1 }}>
      <Text style={{ fontSize: 12.5, fontWeight: "500", color: colors().text, numberOfLines: 1, textOverflow: "ellipsis" }} tooltip={<TooltipBubble text={p.label} />}>{p.label}</Text>
      <If when={!!p.subtitle}><Text style={{ fontSize: 11, color: colors().faint, numberOfLines: 1, textOverflow: "ellipsis" }}>{p.subtitle}</Text></If>
    </View>
    <If when={!!p.trailing}><View style={{ flexShrink: 0 }}>{p.trailing?.()}</View></If>
  </Checkbox>;
}

/** Thin 4px determinate progress bar for subscription quota visualization. */
export function QuotaBar(p: { ratio: number; tone?: "accent" | "warn" | "danger"; label: string; testID?: string }) {
  const barColor = () => p.tone === "danger" ? colors().danger : p.tone === "warn" ? colors().warn : colors().accent;
  return <SharedProgress testID={p.testID} value={p.ratio * 100} color={barColor()} trackBg={colors().border} accessibilityLabel={p.label} />;
}

/** Collapsible disclosure section for progressive forms. */
export function Collapsible(p: { title: string; summary?: string; open: boolean; onToggle: () => void; children?: JSX.Element; testID?: string }) {
  return <View style={{ borderRadius: 10, borderWidth: 1, borderColor: colors().border, backgroundColor: colorScheme() === "dark" ? tint(colors().text, "03") : tint(colors().bg, "70"), overflow: "hidden" }}>
    <NativeCollapsible open={p.open} reveal
      content={<View style={{ paddingHorizontal: 12, paddingTop: 4, paddingBottom: 12, gap: 10, borderTopWidth: 1, borderColor: colors().grid }}>{p.children}</View>}>
      <Button testID={p.testID} onPress={p.onToggle} accessibilityState={{ expanded: p.open }}
        style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8, minHeight: 36, paddingHorizontal: 12, paddingVertical: 7, backgroundColor: "transparent", ...MOTION }}
        hoverStyle={{ backgroundColor: colors().hover }}
        focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: -2 }}>
        <Row gap={7} style={{ flex: 1, minWidth: 0 }}>
          <Icon name={p.open ? "chevronDown" : "chevronRight"} size={13} color={colors().muted} />
          <Text style={{ fontSize: 12, fontWeight: 600, color: colors().text, numberOfLines: 1 }}>{p.title}</Text>
        </Row>
        <If when={!!p.summary}><Text style={{ fontSize: 11, color: colors().faint, numberOfLines: 1, textOverflow: "ellipsis", flexShrink: 1 }}>{p.summary}</Text></If>
      </Button>
    </NativeCollapsible>
  </View>;
}

/** Code editor for YAML overrides, rules and runtime configuration. */
export function YamlEditor(p: {
  value: string;
  onChange: (value: string) => void;
  height?: number;
  readonly?: boolean;
  testID?: string;
  accessibilityLabel?: string;
  placeholder?: string;
  language?: string | null;
}) {
  return <SharedYamlEditor
    value={p.value}
    onChange={p.onChange}
    height={p.height}
    readonly={p.readonly}
    testID={p.testID}
    accessibilityLabel={p.accessibilityLabel}
    placeholder={p.placeholder}
    language={p.language}
    density="desktop"
  />;
}

/**
 * Live two-channel traffic surface on the official Plot marks. The caller
 * owns the rows, the fixed sliding x domain and the stable y scale; this
 * wrapper owns the paint: quiet grid lines over a baseline, per-channel
 * gradient areas and strokes, the newest sample's dot, and the hover cross
 * line with per-series dots. The caller supplies the read-out tooltip and
 * hears which row the pointer (or the keys) is on. Marks draw the dense
 * monotone cubic resampling (`smoothRows`) with straight segments between
 * its points: the official natural spline undershoots below zero beside
 * isolated spikes, while monotone resampling stays inside the recorded
 * samples and reads as a smooth curve at screen resolution.
 */
export function TrafficPlot(p: {
  data: TrafficRow[];
  smoothRows: TrafficRow[];
  xDomain: [number, number];
  yMax: number;
  animate: boolean;
  accessibilityText: string | null;
  onHoverChange: (index: number | null) => void;
  tooltip: JSX.Element | null;
  testID?: string;
}) {
  const hoverDot = (color: string) => ({ width: 7, height: 7, borderRadius: 4, backgroundColor: color, borderWidth: 1.5, borderColor: colors().surface });
  const fade = (color: string) => tint(color, colorScheme() === "dark" ? "24" : "1e");
  const latestRows = () => { const row = p.data[p.data.length - 1]; return row ? [row] : []; };
  const latestValue = (key: "down" | "up") => (row: TrafficRow) => row[key] > 0 ? row[key] : -p.yMax;
  // p.animate must be read inside the JSX bindings below: this body runs
  // once, when animate is still false, and would freeze motion at undefined
  // (the chart then jumps every sample instead of sliding).
  return (
    <View style={{ flex: 1 }}>
    <Plot
      testID={p.testID}
      data={p.data}
      x="seq"
      xScale={{ type: "linear", domain: p.xDomain }}
      yScale={{ type: "linear", domain: [0, p.yMax] }}
      motion={p.animate ? { update: { duration: 400, easing: "easeInOut" } } : undefined}
      accessibilityLabel={tr("上下行流量趋势", "Upload and download traffic trend")}
      accessibilityValue={p.accessibilityText ? { text: p.accessibilityText } : null}
      onHoverChange={({ index }) => p.onHoverChange(index)}
      crossLineStyle={{ width: 1, backgroundColor: tint(colors().faint, "73") }}
      tooltipContent={p.tooltip ?? undefined}
      tooltipPlacement="top"
      tooltipOffset={4}
      focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: 1 }}
      style={{ flex: 1, cursor: "crosshair" }}
    >
      <Grid y={[p.yMax / 4, p.yMax / 2, (p.yMax * 3) / 4]} style={{ stroke: tint(colors().grid, "b3") }} />
      <Grid y={[0]} style={{ stroke: colors().border }} />
      {/* With fewer than three samples the area is a narrow column at the
          right edge, which reads as a stray bar; show the wash once a real
          segment spans time. */}
      <Area data={p.data.length > 2 ? p.smoothRows : []} x="seq" y1="down" curve="linear" backgroundStyle={{ backgroundImage: `linear-gradient(180deg, ${fade(colors().down)} 0%, ${tint(colors().down, "00")} 100%)` }} hoverDotClass="hidden" />
      <Area data={p.data.length > 2 ? p.smoothRows : []} x="seq" y1="up" curve="linear" backgroundStyle={{ backgroundImage: `linear-gradient(180deg, ${fade(colors().up)} 0%, ${tint(colors().up, "00")} 100%)` }} hoverDotClass="hidden" />
      <Line data={p.smoothRows} x="seq" y="down" curve="linear" style={{ stroke: colors().down, strokeWidth: 1.85 }} hoverDotStyle={hoverDot(colors().down)} />
      <Line data={p.smoothRows} x="seq" y="up" curve="linear" style={{ stroke: colors().up, strokeWidth: 1.85 }} hoverDotStyle={hoverDot(colors().up)} />
    </Plot>
    {/* The newest sample's dots ride a second, non-interactive plot on the
        same sliding domain: Dot marks in the main plot would hijack its
        hover (only rows near a dot would report), while this overlay takes
        no pointer and shares the main plot's domain motion. A channel at
        zero puts its dot a plot height below the baseline, off-canvas. */}
    <Plot
      data={latestRows()}
      x="seq"
      xScale={{ type: "linear", domain: p.xDomain }}
      yScale={{ type: "linear", domain: [0, p.yMax] }}
      motion={p.animate ? { update: { duration: 400, easing: "easeInOut" } } : undefined}
      interactive={false}
      accessibilityElementsHidden
      style={{ position: "absolute", left: 0, right: 0, top: 0, bottom: 0, pointerEvents: "none" }}
    >
      <Dot value={latestValue("down")} r={2.6} style={{ fill: colors().down, stroke: colors().surface, strokeWidth: 1.5 }} />
      <Dot value={latestValue("up")} r={2.6} style={{ fill: colors().up, stroke: colors().surface, strokeWidth: 1.5 }} />
    </Plot>
    </View>
  );
}
