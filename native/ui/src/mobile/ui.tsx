import { colorScheme, computed, effect, Image, Overlay, reduceMotion, Scroll, signal, Text, View, windowSize } from "nsh";
import type { BoxShadowLayer, ImageAsset, JSX, KeyboardType, StyleProp, ViewStyle } from "nsh";
import { Button, Checkbox, Dialog, Editor, Input, Progress, Sheet, Switch, Tab, Tabs as NativeTabs, TextView, Toast, ToastStack } from "nsh/base";
import type { ButtonProps, InputProps, ProgressProps, ToastEntry } from "nsh/base";
import { accentFill, bytes as foundationBytes, cardBorder, tint, confirmDialog as foundationConfirmDialog, elevation as foundationElevation, formatRateParts, groupTypeLabel, liftedBorder, liftedSurface, liftedSurfaceHover, primaryShadow, progressTrack, scrimColor, segmentedChrome, switchOffBg, switchOffBorder, switchThumbBg, switchThumbShadow, toastChrome, toneColor, type Tone } from "../ui/foundation";

export { accentFill, cardBorder, formatRateParts, groupTypeLabel, tint, toneColor } from "../ui/foundation";
export type { Tone };
import type { ProfileInfo } from "../client";
import { colors } from "../theme";
import { tr } from "../i18n";
import { haptic } from "./platform";
import { mutationBusy, sheetDismissSeq } from "./store";
import { dismissToast, setToastExpanded, toastEntries } from "./toast";
import { LUCIDE_ICONS } from "../ui/icons";

export type MobileIconName =
  | "activity" | "arrowDown" | "arrowMoveDown" | "arrowMoveUp" | "arrowUp" | "cable"
  | "check" | "chevronDown" | "chevronLeft" | "chevronRight" | "circleCheck" | "circle"
  | "copy" | "download" | "ellipsisVertical" | "eye" | "eyeOff" | "filter" | "layers" | "logs"
  | "network" | "overview" | "pencil" | "plus" | "power" | "profiles" | "proxies"
  | "radar" | "refresh" | "rotateCcw" | "route" | "search" | "server" | "settings"
  | "shield" | "sliders" | "stop" | "swap" | "trash" | "x";

const ICONS: Record<Exclude<MobileIconName, "chevronLeft">, ImageAsset> = {
  activity: LUCIDE_ICONS.activity,
  arrowDown: LUCIDE_ICONS.arrowDownLeft,
  arrowMoveDown: LUCIDE_ICONS.arrowDown,
  arrowMoveUp: LUCIDE_ICONS.arrowUp,
  arrowUp: LUCIDE_ICONS.arrowUpRight,
  cable: LUCIDE_ICONS.cable,
  check: LUCIDE_ICONS.check,
  chevronDown: LUCIDE_ICONS.chevronDown,
  chevronRight: LUCIDE_ICONS.chevronRight,
  circleCheck: LUCIDE_ICONS.circleCheck,
  circle: LUCIDE_ICONS.circle,
  copy: LUCIDE_ICONS.copy,
  download: LUCIDE_ICONS.download,
  ellipsisVertical: LUCIDE_ICONS.ellipsisVertical,
  eye: LUCIDE_ICONS.eye,
  eyeOff: LUCIDE_ICONS.eyeOff,
  filter: LUCIDE_ICONS.listFilter,
  layers: LUCIDE_ICONS.layers2,
  logs: LUCIDE_ICONS.squareTerminal,
  network: LUCIDE_ICONS.network,
  overview: LUCIDE_ICONS.layoutDashboard,
  pencil: LUCIDE_ICONS.pencil,
  plus: LUCIDE_ICONS.plus,
  power: LUCIDE_ICONS.power,
  profiles: LUCIDE_ICONS.fileText,
  proxies: LUCIDE_ICONS.globe,
  radar: LUCIDE_ICONS.radar,
  refresh: LUCIDE_ICONS.refreshCw,
  rotateCcw: LUCIDE_ICONS.rotateCcw,
  route: LUCIDE_ICONS.route,
  search: LUCIDE_ICONS.search,
  server: LUCIDE_ICONS.server,
  settings: LUCIDE_ICONS.settings2,
  shield: LUCIDE_ICONS.shieldCheck,
  sliders: LUCIDE_ICONS.slidersHorizontal,
  stop: LUCIDE_ICONS.squareStop,
  swap: LUCIDE_ICONS.arrowLeftRight,
  trash: LUCIDE_ICONS.trash2,
  x: LUCIDE_ICONS.x,
};

// 3-tier responsive breakpoints:
// <680: phone bottom bar + BottomSheet/Subpage (390x844)
// 680-903: sidebar + single column + Dialog (840x560)
// >=904: sidebar + 2-column Master-Detail (360px list + >=348px detail/editor, 1060x720)
export const compact = () => windowSize().width < 680;
export const wideMasterDetail = () => windowSize().width >= 904;
export const RADIUS = { control: 10, surface: 16, sheet: 20, pill: 999 } as const;

export function elevation(kind: "surface" | "popover" = "surface"): BoxShadowLayer[] {
  return foundationElevation(kind, "mobile");
}

export function bytes(value: number, rate = false): string { return foundationBytes(value, rate); }

import { fmtExpiryCountdown, fmtRelativeTime } from "../shared/proxy-common";

export function formatUpdated(iso?: string): string {
  return fmtRelativeTime(iso, "");
}

export function hasQuotaInfo(info?: ProfileInfo | null): boolean {
  if (!info) return false;
  return info.total > 0 || info.upload > 0 || info.download > 0 || info.expire > 0;
}

export function quotaPercent(info?: ProfileInfo | null): number {
  if (!info || info.total <= 0) return 0;
  const used = Math.max(0, (info.upload || 0) + (info.download || 0));
  return Math.min(100, Math.max(0, (used / info.total) * 100));
}

export function formatExpiry(expireUnixSec?: number): { label: string; expired: boolean; soon: boolean } | null {
  const res = fmtExpiryCountdown(expireUnixSec);
  if (!res) return null;
  return { label: res.text, expired: res.expired, soon: res.soon };
}

export function delayTone(delay: number): Tone {
  if (delay <= 0) return "danger";
  if (delay < 150) return "success";
  if (delay < 400) return "warn";
  return "danger";
}

export function Icon(props: { source?: ImageAsset; name?: MobileIconName; selected?: boolean; size?: number; color?: string }) {
  const asset = props.source ?? (props.name === "chevronLeft" ? ICONS.chevronRight : props.name ? ICONS[props.name] : LUCIDE_ICONS.circle);
  const rotate = props.name === "chevronLeft" ? [{ rotate: "180deg" }] : undefined;
  return <Image src={asset} style={{ width: props.size ?? 18, height: props.size ?? 18, objectFit: "contain", tintColor: props.color ?? (props.selected ? colors().accent : colors().muted), transform: rotate }} />;
}

export function Label(props: { text: string; muted?: boolean; faint?: boolean; size?: number; bold?: boolean; weight?: number | `${number}`; color?: string; mono?: boolean; lines?: number; tabular?: boolean }) {
  const size = props.size ?? 13;
  return <Text style={{
    color: props.color ?? (props.faint ? colors().faint : props.muted ? colors().muted : colors().text),
    fontSize: size,
    fontWeight: props.weight ?? (props.bold ? "600" : "400"),
    lineHeight: Math.round(size * 1.42),
    fontFamily: props.mono ? "monospace" : undefined,
    numberOfLines: props.lines,
    textOverflow: props.lines === 1 ? "ellipsis" : undefined,
    fontVariant: props.tabular ? "tabular-nums" : undefined,
  }}>{props.text}</Text>;
}

export function StatusDot(props: { on?: boolean; tone?: Tone; size?: number }) {
  const size = props.size ?? 7;
  const color = () => props.tone ? toneColor(props.tone) : (props.on ? colors().success : colors().faint);
  return <View style={{ width: size, height: size, borderRadius: size / 2, backgroundColor: color(), flexShrink: 0 }} />;
}

export function StatusPill(props: { label: string; tone?: Tone; testID?: string }) {
  const dark = () => colorScheme() === "dark";
  const tone = () => props.tone ?? "muted";
  const fg = () => tone() === "muted" ? colors().muted : toneColor(tone());
  return <View testID={props.testID} style={{
    flexDirection: "row", alignItems: "center", gap: 6, height: 26, paddingHorizontal: 10,
    borderRadius: RADIUS.pill,
    backgroundColor: tone() === "muted" ? colors().hover : tint(fg(), dark() ? "1a" : "12"),
    borderWidth: 1,
    borderColor: tone() === "muted" ? colors().border : tint(fg(), dark() ? "30" : "24"),
    flexShrink: 0,
  }}>
    <StatusDot tone={tone()} size={6} />
    <Text style={{ fontSize: 11.5, fontWeight: "600", color: tone() === "muted" ? colors().text : fg(), numberOfLines: 1 }}>{props.label}</Text>
  </View>;
}

export function Tag(props: { text: string; tone?: Tone; testID?: string }) {
  const dark = () => colorScheme() === "dark";
  const tone = () => props.tone ?? "accent";
  const fg = () => toneColor(tone());
  return <View testID={props.testID} style={{
    height: 22, paddingHorizontal: 8, alignItems: "center", justifyContent: "center",
    borderRadius: 6,
    backgroundColor: tone() === "muted" ? colors().hover : tint(fg(), dark() ? "1a" : "12"),
    borderWidth: tone() === "muted" ? 0 : 1,
    borderColor: tone() === "muted" ? "transparent" : tint(fg(), dark() ? "2c" : "22"),
    flexShrink: 0,
  }}>
    <Text style={{ fontSize: 11, fontWeight: "600", color: fg(), numberOfLines: 1 }}>{props.text}</Text>
  </View>;
}

export function ProgressBar(props: {
  percent: number;
  tone?: Tone;
  expired?: boolean;
  testID?: string;
  accessibilityLabel?: string;
}) {
  const clamped = () => Math.min(100, Math.max(0, Number.isFinite(props.percent) ? props.percent : 0));
  const fillColor = () => {
    if (props.tone) return toneColor(props.tone);
    if (props.expired || clamped() >= 98) return colors().danger;
    if (clamped() >= 85) return colors().warn;
    return colors().accent;
  };
  return <Progress
    testID={props.testID}
    value={clamped()}
    accessibilityLabel={props.accessibilityLabel ?? tr("流量使用进度", "Traffic quota usage")}
    trackStyle={{ height: 4, borderRadius: 2, backgroundColor: progressTrack(), overflow: "hidden" }}
    indicatorStyle={{ height: 4, borderRadius: 2, backgroundColor: fillColor() }} />;
}

export function MobileCheckbox(props: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: string;
  disabled?: boolean;
  testID?: string;
}) {
  const fill = () => accentFill();
  return <Checkbox
    testID={props.testID}
    checked={props.checked}
    disabled={props.disabled}
    accessibilityLabel={props.label}
    hitSlop={{ top: 10, bottom: 10, left: 10, right: 10 }}
    onChange={({ checked }) => { haptic("selection"); props.onChange(checked); }}
    style={{ flexDirection: "row", alignItems: "center", gap: 8, minHeight: 24, opacity: props.disabled ? 0.45 : 1 }}
    indicatorStyle={{
      width: 22, height: 22, borderRadius: 6,
      alignItems: "center", justifyContent: "center",
      backgroundColor: props.checked ? fill().bg : colors().bg,
      borderWidth: 1.5,
      borderColor: props.checked ? fill().bg : colors().border,
    }}
    indicator={props.checked ? <Icon name="check" size={14} color={fill().fg} /> : undefined}>
    <If when={!!props.label}><Label text={props.label ?? ""} size={13} /></If>
  </Checkbox>;
}

export function Notice(props: { text: string; tone?: "info" | "warn" | "danger" | "success"; action?: () => JSX.Element; testID?: string }) {
  const dark = () => colorScheme() === "dark";
  const color = () => {
    switch (props.tone) {
      case "danger": return colors().danger;
      case "warn": return colors().warn;
      case "success": return colors().success;
      default: return colors().accent;
    }
  };
  return <View testID={props.testID} role={props.tone === "danger" ? "alert" : undefined} style={{
    flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 10,
    paddingHorizontal: 12, paddingVertical: 10, borderRadius: 10,
    backgroundColor: tint(color(), dark() ? "18" : "10"),
    borderWidth: 1, borderColor: tint(color(), dark() ? "30" : "26"),
  }}>
    <View style={{ pointerEvents: "none", position: "absolute", left: 3, top: 8, bottom: 8, width: 3, borderRadius: 2, backgroundColor: color() }} />
    <Text style={{ flex: 1, fontSize: 12, lineHeight: 17, color: props.tone === "danger" ? colors().danger : colors().text }}>{props.text}</Text>
    <If when={!!props.action}><View style={{ flexShrink: 0 }}>{props.action?.()}</View></If>
  </View>;
}

export function Action(props: {
  label: string;
  onPress: () => void;
  primary?: boolean;
  quiet?: boolean;
  danger?: boolean;
  disabled?: boolean;
  full?: boolean;
  size?: "regular" | "large" | "compact";
  icon?: MobileIconName;
  testID?: string;
}) {
  const filled = () => !!props.primary;
  const plain = () => !filled() && !!props.quiet;
  const dark = () => colorScheme() === "dark";
  const fill = () => accentFill();
  const fg = () => filled() ? fill().fg : props.danger ? colors().danger : colors().text;
  const minHeight = props.size === "large" ? 50 : props.size === "compact" ? 40 : 48;
  const hitSlop = props.size === "compact" ? { top: 4, bottom: 4, left: 4, right: 4 } : undefined;
  return <Button
    testID={props.testID}
    onPress={props.onPress}
    disabled={props.disabled ?? mutationBusy()}
    hitSlop={hitSlop}
    style={{
      minHeight,
      width: props.full ? "100%" : undefined,
      paddingHorizontal: plain() ? 10 : props.size === "large" ? 18 : 14,
      paddingVertical: props.size === "compact" ? 6 : 8,
      borderRadius: RADIUS.control,
      alignItems: "center",
      justifyContent: "center",
      backgroundColor: filled() ? fill().bg : plain() ? "transparent" : liftedSurface(),
      borderWidth: filled() || plain() ? 0 : 1,
      borderColor: dark() ? liftedBorder() : cardBorder(),
      boxShadow: filled() ? primaryShadow("mobile") : undefined,
      transitionProperty: plain() ? "opacity" : "background-color, opacity",
      transitionDuration: reduceMotion() ? 0 : 140,
    }}
    hoverStyle={{ backgroundColor: filled() ? fill().hover : plain() ? colors().hover : liftedSurfaceHover() }}
    activeStyle={{ backgroundColor: filled() ? fill().pressed : colors().selected, opacity: filled() ? 1 : 0.88 }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: 2 }}
    disabledStyle={{ opacity: filled() ? 0.55 : 0.42 }}>
    <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "center", gap: 6 }}>
      <If when={!!props.icon}><Icon name={props.icon} size={props.size === "large" ? 16 : 15} color={fg()} /></If>
      <Text style={{ color: fg(), fontSize: props.size === "large" ? 15 : 13.5, fontWeight: filled() || props.size === "large" ? "600" : "500", numberOfLines: 1 }}>{props.label}</Text>
    </View>
  </Button>;
}

export function IconButton(props: {
  icon: MobileIconName;
  label: string;
  onPress: () => void;
  disabled?: boolean;
  color?: string;
  size?: number;
  dot?: boolean;
  testID?: string;
}) {
  return <Button
    testID={props.testID}
    accessibilityLabel={props.label}
    disabled={props.disabled}
    onPress={props.onPress}
    style={{
      width: 48, height: 48, borderRadius: RADIUS.control,
      alignItems: "center", justifyContent: "center",
      backgroundColor: "transparent",
      transitionProperty: "opacity",
      transitionDuration: reduceMotion() ? 0 : 140,
    }}
    hoverStyle={{ backgroundColor: colors().hover }}
    activeStyle={{ backgroundColor: colors().selected, opacity: 0.8 }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
    disabledStyle={{ opacity: 0.38 }}>
    <View style={{ alignItems: "center", justifyContent: "center" }}>
      <Icon name={props.icon} size={props.size ?? 19} color={props.color ?? colors().muted} />
      <If when={!!props.dot}>
        <View style={{
          position: "absolute", top: -2, right: -3,
          width: 7, height: 7, borderRadius: 3.5,
          backgroundColor: colors().accent,
          borderWidth: 1.5, borderColor: colors().bg,
        }} />
      </If>
    </View>
  </Button>;
}

export function MoreButton(props: { label: string; onPress: () => void; disabled?: boolean; testID?: string }) {
  return <Button
    testID={props.testID}
    accessibilityLabel={props.label}
    disabled={props.disabled}
    onPress={props.onPress}
    style={{
      width: 48, height: 48, borderRadius: RADIUS.control,
      alignItems: "center", justifyContent: "center",
      backgroundColor: "transparent",
    }}
    hoverStyle={{ backgroundColor: colors().hover }}
    activeStyle={{ backgroundColor: colors().selected, opacity: 0.8 }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
    disabledStyle={{ opacity: 0.38 }}>
    <Icon name="ellipsisVertical" size={18} color={colors().muted} />
  </Button>;
}

export function ToggleSwitch(props: { checked: boolean; onChange: (checked: boolean) => void; label: string; disabled?: boolean; testID?: string }) {
  const duration = () => reduceMotion() ? 0 : 240;
  const checkedBg = () => accentFill().bg;
  return <Switch
    testID={props.testID}
    checked={props.checked}
    disabled={props.disabled}
    accessibilityLabel={props.label}
    hitSlop={{ top: 11, bottom: 11, left: 8, right: 8 }}
    onChange={({ checked }) => { haptic(checked ? "toggleOn" : "toggleOff"); props.onChange(checked); }}
    style={{ width: 44, height: 26, opacity: props.disabled ? 0.4 : 1 }}
    trackStyle={{
      width: 44, height: 26, padding: 3, borderRadius: 13,
      backgroundColor: props.checked ? checkedBg() : switchOffBg(),
      borderWidth: 1,
      borderColor: props.checked ? checkedBg() : switchOffBorder(),
      transitionProperty: "background-color, border-color",
      transitionDuration: duration(),
      transitionTimingFunction: "ease-out",
    }}
    thumbStyle={{
      width: 18, height: 18, borderRadius: 9,
      backgroundColor: switchThumbBg(),
      boxShadow: [{ x: 0, y: 1, blur: 2, color: switchThumbShadow() }],
      transform: props.checked ? [{ translateX: 18 }] : [{ translateX: 0 }],
      transitionProperty: "transform",
      transitionDuration: duration(),
      transitionTimingFunction: "ease-out",
    }} />;
}

export interface SegmentedItem {
  id: string;
  label: string;
  testID?: string;
}

export function Segmented(props: { items: SegmentedItem[]; value: string; onChange: (id: string) => void; disabled?: boolean; testIDPrefix?: string }) {
  return <NativeTabs
    style={{
      flexDirection: "row", width: "100%", gap: 2, padding: 3, borderRadius: 12,
      backgroundColor: segmentedChrome().track,
      borderWidth: 1, borderColor: segmentedChrome().trackBorder,
      opacity: props.disabled ? 0.5 : 1,
    }}
    indicatorStyle={{
      top: 3, bottom: 3, borderRadius: 9,
      backgroundColor: segmentedChrome().indicator,
      borderWidth: 1, borderColor: segmentedChrome().indicatorBorder,
      boxShadow: segmentedChrome().indicatorShadow,
    }}>
    <Each of={props.items} key={item => item.id}>{item => <Tab
      testID={item().testID ?? (props.testIDPrefix ? `${props.testIDPrefix}-${item().id}` : undefined)}
      selected={props.value === item().id}
      disabled={props.disabled}
      onPress={() => { if (props.value !== item().id) haptic("selection"); props.onChange(item().id); }}
      style={{ flex: 1, minHeight: 42, paddingHorizontal: 8, paddingVertical: 6, borderRadius: 9, alignItems: "center", justifyContent: "center", backgroundColor: "transparent" }}
      hoverStyle={{ backgroundColor: props.value === item().id ? "transparent" : colors().hover }}
      focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}>
      <Text style={{ fontSize: 13, fontWeight: props.value === item().id ? "600" : "500", color: props.value === item().id ? colors().text : colors().muted, numberOfLines: 1, textOverflow: "ellipsis" }}>{item().label}</Text>
    </Tab>}</Each>
  </NativeTabs>;
}

export function Panel(props: { children?: JSX.Element; padding?: number; gap?: number; style?: StyleProp<ViewStyle>; accentLeft?: boolean; accentColor?: string; testID?: string }) {
  return <View testID={props.testID} style={[{
    padding: props.padding ?? 16,
    gap: props.gap ?? 12,
    borderRadius: RADIUS.surface,
    backgroundColor: colors().surface,
    borderWidth: 1,
    borderColor: cardBorder(),
    boxShadow: elevation("surface"),
  }, props.style]}>
    <If when={!!props.accentLeft}><View style={{ pointerEvents: "none", position: "absolute", left: 3, top: 12, bottom: 12, width: 3, borderRadius: 2, backgroundColor: props.accentColor ?? colors().accent }} /></If>
    {props.children}
  </View>;
}

export function SectionLabel(props: { title: string; trailing?: string }) {
  return <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", paddingHorizontal: 4, paddingTop: 4, gap: 8 }}>
    <Text style={{ fontSize: 12, fontWeight: "600", color: colors().muted, letterSpacing: 0.2 }}>{props.title}</Text>
    <If when={!!props.trailing}><Label text={props.trailing ?? ""} faint size={11} tabular /></If>
  </View>;
}

/**
 * Repaints a clipped card's border with an overlay outside the clip.
 * Cards whose rows fill them edge to edge (Group, list cards) need
 * overflow:"hidden" to clip row corners to the card radius, but then their
 * own border is drawn underneath the rows and clipped with them; on Android
 * (which strokes each border side separately) that breaks the border at the
 * rounded corners. A Panel needs neither clip nor covering child, so its
 * border renders complete. This overlay gives clipped cards the same
 * unclipped, uncovered 1px frame. Layout props (flex, height, margins) go
 * on the wrapper; the clipped card inside keeps its own border as before.
 */
export function CardFrame(props: { children?: JSX.Element; style?: StyleProp<ViewStyle>; radius?: number }) {
  return <View style={props.style}>
    {props.children}
    <View style={{
      pointerEvents: "none",
      position: "absolute", left: 0, top: 0, width: "100%", height: "100%",
      borderRadius: props.radius ?? RADIUS.surface, borderWidth: 1, borderColor: cardBorder(),
    }} />
  </View>;
}

export function Group(props: { children?: JSX.Element; style?: StyleProp<ViewStyle> }) {
  return <CardFrame style={props.style}>
    <View style={{
      borderRadius: RADIUS.surface,
      backgroundColor: cardBorder(),
      borderWidth: 1,
      borderColor: cardBorder(),
      overflow: "hidden",
      gap: 1,
      boxShadow: elevation("surface"),
    }}>{props.children}</View>
  </CardFrame>;
}

export function GroupRow(props: {
  icon?: MobileIconName;
  iconColor?: string;
  title: string;
  subtitle?: string;
  value?: string;
  valueTone?: Tone;
  chevron?: boolean;
  trailing?: () => JSX.Element;
  onPress?: () => void;
  disabled?: boolean;
  danger?: boolean;
  children?: JSX.Element;
  testID?: string;
}) {
  const hasSide = () => !!props.value || !!props.trailing;
  const content = () => <View android={props.onPress ? { ripple: { color: tint(colors().accent, "1a") } } : undefined} style={{
    paddingHorizontal: 16, paddingVertical: 12, minHeight: 54, gap: props.children ? 10 : 0,
    backgroundColor: colors().surface, justifyContent: "center",
  }}>
    <View style={{ flexDirection: "row", alignItems: "flex-start", gap: 12 }}>
      <If when={!!props.icon}>
        <View style={{
          width: 32, height: 32, borderRadius: 8, alignItems: "center", justifyContent: "center", flexShrink: 0, marginTop: 1,
          backgroundColor: liftedSurfaceHover(),
        }}>
          <Icon name={props.icon} size={17} color={props.iconColor ?? (props.danger ? colors().danger : colors().muted)} />
        </View>
      </If>
      <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
          <Text style={{ flex: 1, minWidth: 0, fontSize: 14, fontWeight: "500", color: props.danger ? colors().danger : colors().text, numberOfLines: 2 }}>{props.title}</Text>
          <If when={!!props.value}><Text style={{ fontSize: 12.5, fontWeight: "500", color: toneColor(props.valueTone ?? "muted"), numberOfLines: 1, maxWidth: 140, textOverflow: "ellipsis", flexShrink: 0 }}>{props.value ?? ""}</Text></If>
          <If when={!!props.trailing}><View style={{ flexShrink: 0 }}>{props.trailing?.()}</View></If>
          <If when={!!props.chevron}><Icon name="chevronRight" size={16} color={colors().faint} /></If>
        </View>
        <If when={!!props.subtitle}><Text style={{ fontSize: 12, lineHeight: 17, color: colors().muted, numberOfLines: hasSide() ? 1 : 2, textOverflow: hasSide() ? "ellipsis" : undefined }}>{props.subtitle ?? ""}</Text></If>
      </View>
    </View>
    <If when={!!props.children}><View>{props.children}</View></If>
  </View>;
  if (!props.onPress) return content();
  return <Button testID={props.testID} disabled={props.disabled} onPress={props.onPress}
    style={{ width: "100%", backgroundColor: colors().surface }}
    hoverStyle={{ opacity: 0.96 }}
    activeStyle={{ opacity: 0.82 }}
    focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
    disabledStyle={{ opacity: 0.45 }}>
    {content()}
  </Button>;
}

export function Heading(props: { title: string; description?: string; action?: () => JSX.Element }) {
  return <View style={{ gap: 4 }}>
    <View style={{ flexDirection: "row", gap: 12, alignItems: "center", justifyContent: "space-between", minHeight: 44 }}>
      <Text role="header" style={{ fontSize: 22, fontWeight: "600", letterSpacing: -0.4, color: colors().text, flexShrink: 1 }}>{props.title}</Text>
      <If when={!!props.action}><View style={{ flexShrink: 0 }}>{props.action?.()}</View></If>
    </View>
    <If when={!!props.description}><Label text={props.description ?? ""} muted size={12.5} /></If>
  </View>;
}

export function SubpageHeader(props: { title: string; subtitle?: string; onBack: () => void; backDisabled?: boolean; backTestID?: string; action?: () => JSX.Element }) {
  return <View style={{
    flexDirection: "row", alignItems: "center", gap: 6, minHeight: 52,
    paddingHorizontal: 8, paddingVertical: 4,
    backgroundColor: colors().bg, borderBottomWidth: 1, borderColor: colors().border,
  }}>
    <Button
      testID={props.backTestID}
      accessibilityLabel={tr("返回", "Back")}
      disabled={props.backDisabled}
      onPress={props.onBack}
      style={{ flexDirection: "row", alignItems: "center", gap: 2, minWidth: 48, minHeight: 48, paddingHorizontal: 8, borderRadius: RADIUS.control }}
      hoverStyle={{ backgroundColor: colors().hover }}
      activeStyle={{ backgroundColor: colors().selected, opacity: 0.8 }}
      focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
      disabledStyle={{ opacity: 0.4 }}>
      <Icon name="chevronLeft" size={20} color={colors().text} />
      <Text style={{ fontSize: 14, fontWeight: "500", color: colors().text }}>{tr("返回", "Back")}</Text>
    </Button>
    <View style={{ flex: 1, minWidth: 0, gap: 1 }}>
      <Text role="header" style={{ fontSize: 17, fontWeight: "600", color: colors().text, numberOfLines: 1, textOverflow: "ellipsis" }}>{props.title}</Text>
      <If when={!!props.subtitle}><Text style={{ fontSize: 11.5, color: colors().muted, numberOfLines: 1, textOverflow: "ellipsis" }}>{props.subtitle ?? ""}</Text></If>
    </View>
    <If when={!!props.action}><View style={{ flexShrink: 0, paddingRight: 4 }}>{props.action?.()}</View></If>
  </View>;
}

export function Empty(props: { title: string; description: string; icon?: MobileIconName; action?: () => JSX.Element }) {
  return <View style={{ alignItems: "center", justifyContent: "center", paddingVertical: 32, paddingHorizontal: 20, gap: 10 }}>
    <View style={{ width: 46, height: 46, borderRadius: 14, alignItems: "center", justifyContent: "center", backgroundColor: colors().hover, borderWidth: 1, borderColor: colors().border }}>
      <Icon name={props.icon ?? "circle"} size={22} color={colors().faint} />
    </View>
    <Text style={{ fontSize: 15, fontWeight: "600", color: colors().text, textAlign: "center" }}>{props.title}</Text>
    <Text style={{ fontSize: 12.5, lineHeight: 18, color: colors().muted, textAlign: "center", maxWidth: 340 }}>{props.description}</Text>
    <If when={!!props.action}><View style={{ paddingTop: 4 }}>{props.action?.()}</View></If>
  </View>;
}

export function Field(props: {
  label?: string;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  multiline?: boolean;
  height?: number;
  disabled?: boolean;
  secret?: boolean;
  keyboardType?: KeyboardType;
  trailing?: () => JSX.Element;
  helper?: string;
  error?: string;
  testID?: string;
  accessibilityLabel?: string;
}) {
  const revealed = signal(false);
  const hasFrameAddon = () => !!props.secret || !!props.trailing;

  return <View style={{ gap: 6 }}>
    <If when={!!props.label}><Label text={props.label ?? ""} bold size={12} muted /></If>
    <If when={!hasFrameAddon()}>
      <Input
        testID={props.testID}
        accessibilityLabel={props.accessibilityLabel ?? props.label ?? props.placeholder}
        value={props.value}
        onChange={({ value }) => props.onChange(value)}
        placeholder={props.placeholder}
        multiline={props.multiline}
        keyboardType={props.keyboardType}
        autoCapitalize="none"
        autoCorrect={false}
        autoComplete="off"
        readonly={props.disabled}
        style={{
          minHeight: 48,
          height: props.multiline ? (props.height ?? 150) : undefined,
          paddingHorizontal: 12, paddingVertical: 10,
          borderWidth: 1, borderColor: props.error ? colors().danger : cardBorder(), borderRadius: RADIUS.control,
          color: colors().text,
          fontSize: props.multiline ? 12 : 14,
          fontFamily: props.multiline ? "monospace" : undefined,
          backgroundColor: colors().inputBg,
          placeholderColor: colors().faint,
        }}
        focusStyle={{ borderColor: props.error ? colors().danger : colors().accent }} />
    </If>
    <If when={hasFrameAddon()}>
      <View
        style={{
          flexDirection: "row", alignItems: "center", minHeight: 48,
          paddingLeft: 12, paddingRight: 2,
          borderWidth: 1, borderColor: props.error ? colors().danger : cardBorder(), borderRadius: RADIUS.control,
          backgroundColor: colors().inputBg,
        }}
        focusWithinStyle={{ borderColor: props.error ? colors().danger : colors().accent }}>
        <Input
          testID={props.testID}
          accessibilityLabel={props.accessibilityLabel ?? props.label ?? props.placeholder}
          value={props.value}
          onChange={({ value }) => props.onChange(value)}
          placeholder={props.placeholder}
          masked={!!props.secret && !revealed()}
          keyboardType={props.keyboardType}
          autoCapitalize="none"
          autoCorrect={false}
          autoComplete="off"
          readonly={props.disabled}
          style={{
            flex: 1, minWidth: 0, minHeight: 42,
            paddingHorizontal: 0, paddingVertical: 8,
            borderWidth: 0, backgroundColor: "transparent",
            color: colors().text,
            fontSize: 14,
            placeholderColor: colors().faint,
          }} />
        <If when={!!props.secret}>
          <IconButton
            testID={props.testID ? `${props.testID}-reveal` : undefined}
            icon={revealed() ? "eyeOff" : "eye"}
            size={18}
            label={revealed() ? tr("隐藏敏感内容", "Hide secret") : tr("显示敏感内容", "Reveal secret")}
            onPress={() => { haptic("selection"); revealed.set(!revealed()); }} />
        </If>
        <If when={!!props.trailing}><View style={{ flexShrink: 0 }}>{props.trailing?.()}</View></If>
      </View>
    </If>
    <If when={!!props.error}><Label text={props.error ?? ""} color={colors().danger} size={11.5} /></If>
    <If when={!props.error && !!props.helper}><Label text={props.helper ?? ""} muted size={11.5} /></If>
  </View>;
}

export function YamlEditor(props: {
  value: string;
  onChange: (value: string) => void;
  height?: number;
  testID?: string;
  placeholder?: string;
  accessibilityLabel?: string;
  error?: string;
  helper?: string;
  disabled?: boolean;
}) {
  const dark = () => colorScheme() === "dark";
  return <View style={{ gap: 6 }}>
    <View style={{
      height: props.height ?? 120,
      borderRadius: RADIUS.control,
      borderWidth: 1,
      borderColor: props.error ? colors().danger : cardBorder(),
      backgroundColor: colors().inputBg,
      overflow: "hidden",
      opacity: props.disabled ? 0.5 : 1,
    }}>
      <Editor
        testID={props.testID}
        value={props.value}
        onChange={({ value }) => props.onChange(value)}
        language="yaml"
        placeholder={props.placeholder}
        readOnly={props.disabled}
        accessibilityLabel={props.accessibilityLabel}
        lineNumbers
        softWrap
        folding
        tabSize={2}
        fontSize={12}
        lineHeight={18}
        class="flex-1 min-h-0"
        styles={{
          gutter: { paddingLeft: 8, paddingRight: 8, backgroundColor: "transparent" },
          lineNumber: { color: colors().faint, fontSize: 11 },
          activeLineNumber: { color: colors().muted },
          content: { color: colors().text, fontFamily: "monospace", fontSize: 12 },
          line: { lineHeight: 18 },
          activeLine: { backgroundColor: tint(colors().text, dark() ? "08" : "06") },
          selection: { backgroundColor: tint(colors().accent, "33") },
          caret: { backgroundColor: colors().accent },
          placeholder: { color: colors().faint },
          foldMarker: { color: colors().faint },
          indentGuide: { backgroundColor: tint(colors().border, "99") },
          foldPlaceholder: { color: colors().faint },
          matchingBracket: { borderColor: tint(colors().accent, "88") },
        }}
      />
    </View>
    <If when={!!props.error}><Label text={props.error ?? ""} color={colors().danger} size={11.5} /></If>
    <If when={!props.error && !!props.helper}><Label text={props.helper ?? ""} muted size={11.5} /></If>
  </View>;
}

/** Selectable Markdown for release notes and other app-owned rich text. */
export function MarkdownText(props: { text: string; onLink?: (url: string) => void }) {
  return <TextView
    markdown={props.text}
    selectable
    links="report"
    onLinkPress={({ url }) => props.onLink?.(url)}
    class="text-[12px] leading-[18px] text-muted"
    classes={{
      heading1: "text-[13px] font-semibold text-text",
      heading2: "text-[13px] font-semibold text-text",
      heading3: "text-[12.5px] font-semibold text-text",
      strong: "text-text",
      link: "text-accent",
      code: "font-mono text-[11.5px]",
    }}
  />;
}

export function SearchField(props: { value: string; onChange: (value: string) => void; placeholder: string; testID?: string; accessibilityLabel?: string }) {
  return <View style={{
    flexDirection: "row", alignItems: "center", minHeight: 48, gap: 8,
    paddingLeft: 12, paddingRight: props.value ? 2 : 12,
    borderRadius: RADIUS.control, borderWidth: 1, borderColor: cardBorder(),
    backgroundColor: colors().surface,
  }} focusWithinStyle={{ borderColor: colors().accent }}>
    <Icon name="search" size={16} color={colors().faint} />
    <Input
      testID={props.testID}
      accessibilityLabel={props.accessibilityLabel ?? props.placeholder}
      value={props.value}
      onChange={({ value }) => props.onChange(value)}
      placeholder={props.placeholder}
      autoCorrect={false}
      autoCapitalize="none"
      autoComplete="off"
      style={{ flex: 1, minWidth: 0, minHeight: 46, paddingHorizontal: 0, paddingVertical: 8, borderWidth: 0, backgroundColor: "transparent", color: colors().text, placeholderColor: colors().faint, fontSize: 14 }} />
    <If when={!!props.value}>
      <Button
        testID={props.testID ? `${props.testID}-clear` : undefined}
        accessibilityLabel={tr("清空搜索", "Clear search")}
        onPress={() => props.onChange("")}
        style={{ width: 44, height: 44, borderRadius: 8, alignItems: "center", justifyContent: "center" }}
        hoverStyle={{ backgroundColor: colors().hover }}
        activeStyle={{ opacity: 0.7 }}>
        <Icon name="x" size={15} color={colors().muted} />
      </Button>
    </If>
  </View>;
}

export function BottomSheet(props: {
  open: boolean;
  onClose: () => void;
  title?: string;
  subtitle?: string;
  scrollable?: boolean;
  closeOnSwipe?: boolean;
  closeOnEscape?: boolean;
  closeOnBackdropPress?: boolean;
  onCancel?: () => void;
  error?: string;
  footer?: () => JSX.Element;
  children?: JSX.Element;
  testID?: string;
  closeTestID?: string;
}) {
  const open = computed(() => props.open);
  let seenDismiss = sheetDismissSeq();
  effect(() => {
    const seq = sheetDismissSeq();
    if (seq !== seenDismiss) {
      seenDismiss = seq;
      if (props.open) props.onClose();
    }
  });
  const backdrop = () => ({ backgroundColor: scrimColor() });
  const innerContent = (showHandle: boolean) => <View style={{ paddingBottom: showHandle ? "env(safe-area-inset-bottom)" : 0, maxHeight: "100%" }}>
    <If when={showHandle}>
      <View style={{ alignItems: "center", paddingTop: 10, paddingBottom: 4 }}>
        <View style={{ width: 36, height: 4, borderRadius: 2, backgroundColor: colors().border }} />
      </View>
    </If>
    <If when={!!props.title}>
      <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 12, paddingLeft: 20, paddingRight: 8, paddingTop: showHandle ? 0 : 12, paddingBottom: 8 }}>
        <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
          <Text style={{ fontSize: 17, fontWeight: "600", color: colors().text, numberOfLines: 1, textOverflow: "ellipsis" }}>{props.title ?? ""}</Text>
          <If when={!!props.subtitle}><Label text={props.subtitle ?? ""} muted size={12} lines={2} /></If>
        </View>
        <IconButton testID={props.closeTestID} icon="x" label={tr("关闭", "Close")} onPress={props.onClose} />
      </View>
    </If>
    <If when={!!props.scrollable}>
      <Scroll keyboardShouldPersistTaps="handled" keyboardDismissMode="on-drag" style={{ maxHeight: Math.max(200, Math.floor(windowSize().height * (showHandle ? 0.62 : 0.66))) }} contentStyle={{ paddingHorizontal: 20, paddingBottom: 16, gap: 14 }}>
        {props.children}
      </Scroll>
    </If>
    <If when={!props.scrollable}>
      <View style={{ paddingHorizontal: 20, paddingBottom: 16, gap: 14 }}>{props.children}</View>
    </If>
    <If when={!!props.error}><View style={{ paddingHorizontal: 20, paddingBottom: 12 }}><Notice text={props.error ?? ""} tone="danger" /></View></If>
    <If when={!!props.footer}>
      <View style={{ paddingHorizontal: 20, paddingVertical: 12, borderTopWidth: 1, borderColor: colors().border }}>
        {props.footer?.()}
      </View>
    </If>
  </View>;

  return <>
    <If when={compact()}>
      <Sheet
        testID={props.testID}
        open={open()}
        side="bottom"
        closeOnSwipe={props.closeOnSwipe ?? !props.scrollable}
        closeOnEscape={props.closeOnEscape ?? true}
        closeOnBackdropPress={props.closeOnBackdropPress ?? true}
        onOpenChange={({ open: next }) => { if (!next && props.open) props.onClose(); }}
        onCancel={props.onCancel}
        backdropStyle={backdrop()}
        popupStyle={{
          width: "100%",
          maxHeight: "88%",
          backgroundColor: colors().surface,
          borderTopLeftRadius: RADIUS.sheet,
          borderTopRightRadius: RADIUS.sheet,
          borderWidth: 1,
          borderBottomWidth: 0,
          borderColor: colors().border,
          paddingBottom: "env(keyboard-inset-height)",
          boxShadow: elevation("popover"),
        }}>
        {innerContent(true)}
      </Sheet>
    </If>
    <If when={!compact()}>
      <Dialog
        testID={props.testID}
        open={open()}
        closeOnEscape={props.closeOnEscape ?? true}
        closeOnBackdropPress={props.closeOnBackdropPress ?? true}
        onOpenChange={({ open: next }) => { if (!next && props.open) props.onClose(); }}
        onCancel={props.onCancel}
        animation="fade"
        backdropStyle={backdrop()}
        style={{
          marginHorizontal: "auto",
          marginVertical: "auto",
          width: Math.min(520, windowSize().width - 48),
          maxHeight: windowSize().height - 48,
          padding: 0,
          gap: 0,
          backgroundColor: colors().surface,
          borderRadius: RADIUS.surface,
          borderWidth: 1,
          borderColor: colors().border,
          boxShadow: elevation("popover"),
        }}>
        {innerContent(false)}
      </Dialog>
    </If>
  </>;
}

export async function confirmDialog(options: {
  title: string;
  description?: string;
  confirmLabel: string;
  cancelLabel?: string;
  destructive?: boolean;
}): Promise<boolean> {
  return foundationConfirmDialog(options, () => haptic("reject"));
}

export function ToastHost() {
  return <Overlay style={{ position: "fixed", left: 16, right: 16, bottom: compact() ? 78 : 24, marginBottom: "env(safe-area-inset-bottom)", alignItems: "center", pointerEvents: "box-none" }}>
    <ToastStack
      placement="bottomCenter"
      style={{ width: "100%", maxWidth: 420, pointerEvents: "box-none" }}
      onExpandedChange={({ expanded }) => setToastExpanded(expanded)}
      onCancel={() => {
        const current = [...toastEntries()].reverse().find((entry) => entry.status !== "ending");
        if (current) dismissToast(current.id);
      }}
    >
      <Each of={toastEntries()} key={(entry: ToastEntry) => entry.id}>
        {(entry) => <Toast
          testID="toast-banner"
          transitionStatus={entry().status}
          accessibilityLabel={String(entry().value)}
          swipeDirection="down"
          onDismissRequest={() => dismissToast(entry().id)}
          class="transition-all duration-200 ease-out"
          startingClass="opacity-0 translate-y-3"
          endingClass="opacity-0 translate-y-2"
          swipingClass="transition-none"
          style={{
            maxWidth: 420,
            paddingHorizontal: 16,
            paddingVertical: 10,
            borderRadius: RADIUS.pill,
            backgroundColor: toastChrome().bg,
            borderWidth: 1,
            borderColor: toastChrome().border,
            boxShadow: elevation("popover"),
            pointerEvents: "none",
          }}
        >
          <Text style={{ fontSize: 13, fontWeight: "500", color: toastChrome().fg, textAlign: "center" }}>{String(entry().value)}</Text>
        </Toast>}
      </Each>
    </ToastStack>
  </Overlay>;
}

/** Full-row press target for feature pages; the look stays with the caller. */
export function PressableRow(p: ButtonProps) { return <Button {...p} />; }

/** Text input for feature pages that need a custom frame. */
export function TextInput(p: InputProps) { return <Input {...p} />; }

/** Determinate/indeterminate meter for feature pages. */
export function Meter(p: ProgressProps) { return <Progress {...p} />; }
