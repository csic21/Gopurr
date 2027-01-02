import { colorScheme, computed, effect, Overlay, reduceMotion, Scroll, signal, Text, View, windowSize } from "nsh";
import type { BoxShadowLayer, ImageAsset, JSX, KeyboardType, StyleProp, ViewStyle } from "nsh";
import { Button, Checkbox, Dialog, Input, Sheet, Toast, ToastStack } from "nsh/base";
import type { ToastEntry } from "nsh/base";
import { accentFill, bytes as foundationBytes, cardBorder, tint, confirmDialog as foundationConfirmDialog, elevation as foundationElevation, formatRateParts, groupTypeLabel, primaryShadow, scrimColor, toastChrome, toneColor, type Tone } from "../ui/foundation";
import { MarkdownText, Meter, PressableRow, SharedEmpty, SharedIcon, SharedNotice, SharedProgress, SharedSearchField, SharedSegmented, SharedStatusDot, SharedSwitch, SharedTag, SharedYamlEditor, TextInput } from "../ui/primitives";
import { delayTone, fmtExpiryCountdown, fmtRelativeTime, hasQuotaInfo, quotaPercent } from "../shared/proxy-common";

export { accentFill, cardBorder, delayTone, formatRateParts, groupTypeLabel, hasQuotaInfo, MarkdownText, Meter, PressableRow, quotaPercent, TextInput, tint, toneColor };
export type { Tone };
import { colors } from "../theme";
import { tr } from "../i18n";
import { haptic } from "./platform";
import { mutationBusy, sheetDismissSeq } from "./store";
import { dismissToast, setToastExpanded, toastEntries } from "./toast";

export type MobileIconName =
  | "activity" | "arrowDown" | "arrowMoveDown" | "arrowMoveUp" | "arrowUp" | "cable"
  | "check" | "chevronDown" | "chevronLeft" | "chevronRight" | "circleCheck" | "circle"
  | "copy" | "download" | "ellipsisVertical" | "eye" | "eyeOff" | "filter" | "layers" | "logs"
  | "network" | "overview" | "pencil" | "plus" | "power" | "profiles" | "proxies"
  | "radar" | "refresh" | "rotateCcw" | "route" | "search" | "server" | "settings"
  | "shield" | "sliders" | "stop" | "swap" | "trash" | "x";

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

export function formatUpdated(iso?: string): string {
  return fmtRelativeTime(iso, "");
}

export function formatExpiry(expireUnixSec?: number): { label: string; expired: boolean; soon: boolean } | null {
  const res = fmtExpiryCountdown(expireUnixSec);
  if (!res) return null;
  return { label: res.text, expired: res.expired, soon: res.soon };
}

export function Icon(props: { source?: ImageAsset; name?: MobileIconName; selected?: boolean; size?: number; color?: string }) {
  return <SharedIcon source={props.source} name={props.name} family="mobile" selected={props.selected} size={props.size ?? 18} color={props.color} />;
}

export function Label(props: { text: string; muted?: boolean; faint?: boolean; size?: number; bold?: boolean; weight?: number | `${number}`; color?: string; mono?: boolean; lines?: number; tabular?: boolean }) {
  const size = props.size ?? 13;
  const toneClass = props.color ? "" : (props.faint ? " text-faint" : props.muted ? " text-muted" : " text-text");
  return <Text
    class={`${props.mono ? "font-mono" : ""}${props.tabular ? " tabular-nums" : ""}${props.lines === 1 ? " truncate" : ""}${toneClass}`}
    style={{
      color: props.color,
      fontSize: size,
      fontWeight: props.weight ?? (props.bold ? "600" : "400"),
      lineHeight: Math.round(size * 1.42),
      numberOfLines: props.lines !== 1 ? props.lines : undefined,
    }}>{props.text}</Text>;
}

export function StatusDot(props: { on?: boolean; tone?: Tone; size?: number }) {
  return <SharedStatusDot on={props.on} tone={props.tone} size={props.size ?? 7} />;
}

export function StatusPill(props: { label: string; tone?: Tone; testID?: string }) {
  const dark = () => colorScheme() === "dark";
  const tone = () => props.tone ?? "muted";
  const fg = () => tone() === "muted" ? colors().muted : toneColor(tone());
  return <View testID={props.testID}
    class={`flex-row items-center gap-[6px] h-[26px] px-[10px] rounded-full border shrink-0 ${tone() === "muted" ? "bg-hover border-border" : ""}`}
    style={tone() === "muted" ? undefined : {
      backgroundColor: tint(fg(), dark() ? "1a" : "12"),
      borderColor: tint(fg(), dark() ? "30" : "24"),
    }}>
    <StatusDot tone={tone()} size={6} />
    <Text class={`text-[11.5px] font-semibold line-clamp-1 ${tone() === "muted" ? "text-text" : ""}`} style={tone() === "muted" ? undefined : { color: fg() }}>{props.label}</Text>
  </View>;
}

export function Tag(props: { text: string; tone?: Tone; testID?: string }) {
  return <SharedTag text={props.text} tone={props.tone} density="mobile" testID={props.testID} />;
}

export function ProgressBar(props: {
  percent: number;
  tone?: Tone;
  expired?: boolean;
  testID?: string;
  accessibilityLabel?: string;
}) {
  const fillColor = () => {
    if (props.tone) return toneColor(props.tone);
    const clamped = Math.min(100, Math.max(0, Number.isFinite(props.percent) ? props.percent : 0));
    if (props.expired || clamped >= 98) return colors().danger;
    if (clamped >= 85) return colors().warn;
    return colors().accent;
  };
  return <SharedProgress
    testID={props.testID}
    value={props.percent}
    color={fillColor()}
    accessibilityLabel={props.accessibilityLabel ?? tr("流量使用进度", "Traffic quota usage")} />;
}

export function MobileCheckbox(props: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: string;
  disabled?: boolean;
  testID?: string;
}) {
  const dark = () => colorScheme() === "dark";
  const indicatorClass = () => props.checked
    ? (dark() ? "bg-primary-dark border-primary-dark" : "bg-accent border-accent")
    : "bg-bg border-border";
  return <Checkbox
    testID={props.testID}
    checked={props.checked}
    disabled={props.disabled}
    accessibilityLabel={props.label}
    hitSlop={{ top: 10, bottom: 10, left: 10, right: 10 }}
    onChange={({ checked }) => { haptic("selection"); props.onChange(checked); }}
    class="flex-row items-center gap-2 min-h-[24px] disabled:opacity-[0.45]"
    indicatorClass={`w-[22px] h-[22px] rounded-[6px] items-center justify-center border-[1.5px] ${indicatorClass()}`}
    indicator={props.checked ? <Icon name="check" size={14} color={accentFill().fg} /> : undefined}>
    <If when={!!props.label}><Label text={props.label ?? ""} size={13} /></If>
  </Checkbox>;
}

export function Notice(props: { text: string; tone?: "info" | "warn" | "danger" | "success"; action?: () => JSX.Element; testID?: string }) {
  return <SharedNotice text={props.text} tone={props.tone} density="mobile" action={props.action} testID={props.testID} />;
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
  const fg = () => filled() ? accentFill().fg : props.danger ? colors().danger : colors().text;
  const sizeClass = props.size === "large"
    ? "min-h-[50px] py-2 "
    : props.size === "compact"
      ? "min-h-[40px] py-[6px] "
      : "min-h-[48px] py-2 ";
  const padXClass = () => plain() ? "px-[10px]" : props.size === "large" ? "px-[18px]" : "px-[14px]";
  const surfaceClass = () => {
    if (filled()) {
      return dark()
        ? "border-0 bg-primary-dark hover:bg-primary-dark-hover active:bg-primary-dark-pressed active:opacity-100 disabled:opacity-[0.55]"
        : "border-0 bg-accent hover:bg-accent-hover active:bg-accent-pressed active:opacity-100 disabled:opacity-[0.55]";
    }
    if (plain()) {
      return "border-0 bg-transparent hover:bg-hover active:bg-selected active:opacity-[0.88] disabled:opacity-[0.42] transition-opacity";
    }
    return `border ${dark() ? "border-lifted-border" : "border-card-border"} bg-lifted-surface hover:bg-lifted-surface-hover active:bg-selected active:opacity-[0.88] disabled:opacity-[0.42] transition-[background-color,opacity]`;
  };
  const labelColorClass = () => filled() ? (dark() ? "text-primary-dark-foreground" : "text-accent-foreground") : (props.danger ? "text-danger" : "text-text");
  const hitSlop = props.size === "compact" ? { top: 4, bottom: 4, left: 4, right: 4 } : undefined;
  return <Button
    testID={props.testID}
    onPress={props.onPress}
    disabled={props.disabled ?? mutationBusy()}
    hitSlop={hitSlop}
    class={`items-center justify-center rounded-[10px] focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-2 ${sizeClass}${padXClass()} ${props.full ? "w-full " : ""}${surfaceClass()}${filled() ? " transition-[background-color,opacity]" : ""}`}
    style={{
      boxShadow: filled() ? primaryShadow("mobile") : undefined,
      transitionDuration: reduceMotion() ? 0 : 140,
    }}>
    <View class="flex-row items-center justify-center gap-[6px]">
      <If when={!!props.icon}><Icon name={props.icon} size={props.size === "large" ? 16 : 15} color={fg()} /></If>
      <Text class={`${props.size === "large" ? "text-[15px]" : "text-[13.5px]"} ${filled() || props.size === "large" ? "font-semibold" : "font-medium"} line-clamp-1 ${labelColorClass()}`}>{props.label}</Text>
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
    class="w-12 h-12 rounded-[10px] items-center justify-center bg-transparent transition-opacity hover:bg-hover active:bg-selected active:opacity-80 focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-[0.38]"
    style={{ transitionDuration: reduceMotion() ? 0 : 140 }}>
    <View class="items-center justify-center">
      <Icon name={props.icon} size={props.size ?? 19} color={props.color ?? colors().muted} />
      <If when={!!props.dot}>
        <View class="absolute top-[-2px] right-[-3px] w-[7px] h-[7px] rounded-[3.5px] bg-accent border-[1.5px] border-bg" />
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
    class="w-12 h-12 rounded-[10px] items-center justify-center bg-transparent hover:bg-hover active:bg-selected active:opacity-80 focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-[0.38]">
    <Icon name="ellipsisVertical" size={18} color={colors().muted} />
  </Button>;
}

export function ToggleSwitch(props: { checked: boolean; onChange: (checked: boolean) => void; label: string; disabled?: boolean; testID?: string }) {
  return <SharedSwitch
    checked={props.checked}
    onChange={props.onChange}
    label={props.label}
    disabled={props.disabled}
    testID={props.testID}
    density="mobile"
    onToggle={(checked) => haptic(checked ? "toggleOn" : "toggleOff")} />;
}

export interface SegmentedItem {
  id: string;
  label: string;
  testID?: string;
}

export function Segmented(props: { items: SegmentedItem[]; value: string; onChange: (id: string) => void; disabled?: boolean; testIDPrefix?: string }) {
  return <SharedSegmented
    items={props.items}
    value={props.value}
    onChange={props.onChange}
    disabled={props.disabled}
    testIDPrefix={props.testIDPrefix}
    density="mobile"
    onSelect={(id) => { if (props.value !== id) haptic("selection"); }} />;
}

export function Panel(props: { children?: JSX.Element; padding?: number; gap?: number; style?: StyleProp<ViewStyle>; accentLeft?: boolean; accentColor?: string; testID?: string }) {
  return <View testID={props.testID}
    class="p-4 gap-3 rounded-2xl bg-surface border border-card-border"
    style={[{
      ...(props.padding !== undefined ? { padding: props.padding } : null),
      ...(props.gap !== undefined ? { gap: props.gap } : null),
      boxShadow: elevation("surface"),
    }, props.style]}>
    <If when={!!props.accentLeft}><View class="pointer-events-none absolute left-[3px] top-3 bottom-3 w-[3px] rounded-[2px]" style={{ backgroundColor: props.accentColor ?? colors().accent }} /></If>
    {props.children}
  </View>;
}

export function SectionLabel(props: { title: string; trailing?: string }) {
  return <View class="flex-row items-center justify-between px-1 pt-1 gap-2">
    <Text class="text-[12px] font-semibold text-muted tracking-[0.2px]">{props.title}</Text>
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
    <View class="pointer-events-none absolute left-0 top-0 w-full h-full border border-card-border" style={{ borderRadius: props.radius ?? RADIUS.surface }} />
  </View>;
}

export function Group(props: { children?: JSX.Element; style?: StyleProp<ViewStyle> }) {
  return <CardFrame style={props.style}>
    <View class="rounded-2xl bg-card-border border border-card-border overflow-hidden gap-[1px]" style={{ boxShadow: elevation("surface") }}>{props.children}</View>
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
  const content = () => <View android={props.onPress ? { ripple: { color: tint(colors().accent, "1a") } } : undefined}
    class={`px-4 py-3 min-h-[54px] bg-surface justify-center ${props.children ? "gap-[10px]" : "gap-0"}`}>
    <View class="flex-row items-start gap-3">
      <If when={!!props.icon}>
        <View class="w-8 h-8 rounded-[8px] items-center justify-center shrink-0 mt-[1px] bg-lifted-surface-hover">
          <Icon name={props.icon} size={17} color={props.iconColor ?? (props.danger ? colors().danger : colors().muted)} />
        </View>
      </If>
      <View class="flex-1 min-w-0 gap-[2px]">
        <View class="flex-row items-center gap-2">
          <Text class={`flex-1 min-w-0 text-[14px] font-medium line-clamp-2 ${props.danger ? "text-danger" : "text-text"}`}>{props.title}</Text>
          <If when={!!props.value}><Text class="text-[12.5px] font-medium max-w-[140px] truncate shrink-0" style={{ color: toneColor(props.valueTone ?? "muted") }}>{props.value ?? ""}</Text></If>
          <If when={!!props.trailing}><View class="shrink-0">{props.trailing?.()}</View></If>
          <If when={!!props.chevron}><Icon name="chevronRight" size={16} color={colors().faint} /></If>
        </View>
        <If when={!!props.subtitle}><Text class={`text-[12px] leading-[17px] text-muted ${hasSide() ? "truncate" : "line-clamp-2"}`}>{props.subtitle ?? ""}</Text></If>
      </View>
    </View>
    <If when={!!props.children}><View>{props.children}</View></If>
  </View>;
  if (!props.onPress) return content();
  return <Button testID={props.testID} disabled={props.disabled} onPress={props.onPress}
    class="w-full bg-surface hover:opacity-[0.96] active:opacity-[0.82] focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-[0.45]">
    {content()}
  </Button>;
}

export function Heading(props: { title: string; description?: string; action?: () => JSX.Element }) {
  return <View class="gap-1">
    <View class="flex-row gap-3 items-center justify-between min-h-[44px]">
      <Text role="header" class="text-[22px] font-semibold tracking-[-0.4px] text-text shrink">{props.title}</Text>
      <If when={!!props.action}><View class="shrink-0">{props.action?.()}</View></If>
    </View>
    <If when={!!props.description}><Label text={props.description ?? ""} muted size={12.5} /></If>
  </View>;
}

export function SubpageHeader(props: { title: string; subtitle?: string; onBack: () => void; backDisabled?: boolean; backTestID?: string; action?: () => JSX.Element }) {
  return <View class="flex-row items-center gap-[6px] min-h-[52px] px-2 py-1 bg-bg border-b border-border">
    <Button
      testID={props.backTestID}
      accessibilityLabel={tr("返回", "Back")}
      disabled={props.backDisabled}
      onPress={props.onBack}
      class="flex-row items-center gap-[2px] min-w-[48px] min-h-[48px] px-2 rounded-[10px] hover:bg-hover active:bg-selected active:opacity-80 focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-40">
      <Icon name="chevronLeft" size={20} color={colors().text} />
      <Text class="text-[14px] font-medium text-text">{tr("返回", "Back")}</Text>
    </Button>
    <View class="flex-1 min-w-0 gap-[1px]">
      <Text role="header" class="text-[17px] font-semibold text-text truncate">{props.title}</Text>
      <If when={!!props.subtitle}><Text class="text-[11.5px] text-muted truncate">{props.subtitle ?? ""}</Text></If>
    </View>
    <If when={!!props.action}><View class="shrink-0 pr-1">{props.action?.()}</View></If>
  </View>;
}

export function Empty(props: { title: string; description: string; icon?: MobileIconName; action?: () => JSX.Element }) {
  return <SharedEmpty title={props.title} description={props.description} icon={props.icon} action={props.action} density="mobile" />;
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

  return <View class="gap-[6px]">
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
        class={`min-h-[48px] px-3 py-[10px] border rounded-[10px] text-text bg-input-bg ${props.error ? "border-danger focus:border-danger" : "border-card-border focus:border-accent"} ${props.multiline ? "text-[12px] font-mono" : "text-[14px]"}`}
        style={{
          height: props.multiline ? (props.height ?? 150) : undefined,
          placeholderColor: colors().faint,
        }} />
    </If>
    <If when={hasFrameAddon()}>
      <View
        class={`flex-row items-center min-h-[48px] pl-3 pr-[2px] border rounded-[10px] bg-input-bg ${props.error ? "border-danger focus-within:border-danger" : "border-card-border focus-within:border-accent"}`}>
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
          class="flex-1 min-w-0 min-h-[42px] px-0 py-2 border-0 bg-transparent text-text text-[14px]"
          style={{ placeholderColor: colors().faint }} />
        <If when={!!props.secret}>
          <IconButton
            testID={props.testID ? `${props.testID}-reveal` : undefined}
            icon={revealed() ? "eyeOff" : "eye"}
            size={18}
            label={revealed() ? tr("隐藏敏感内容", "Hide secret") : tr("显示敏感内容", "Reveal secret")}
            onPress={() => { haptic("selection"); revealed.set(!revealed()); }} />
        </If>
        <If when={!!props.trailing}><View class="shrink-0">{props.trailing?.()}</View></If>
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
  readonly?: boolean;
  testID?: string;
  placeholder?: string;
  accessibilityLabel?: string;
  error?: string;
  helper?: string;
  disabled?: boolean;
}) {
  return <SharedYamlEditor
    value={props.value}
    onChange={props.onChange}
    height={props.height}
    readonly={props.readonly}
    testID={props.testID}
    placeholder={props.placeholder}
    accessibilityLabel={props.accessibilityLabel}
    error={props.error}
    helper={props.helper}
    disabled={props.disabled}
    density="mobile" />;
}

export function SearchField(props: { value: string; onChange: (value: string) => void; placeholder: string; testID?: string; accessibilityLabel?: string }) {
  return <SharedSearchField
    value={props.value}
    onChange={props.onChange}
    placeholder={props.placeholder}
    testID={props.testID}
    accessibilityLabel={props.accessibilityLabel}
    density="mobile" />;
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
  const innerContent = (showHandle: boolean) => <View class="max-h-full" style={{ paddingBottom: showHandle ? "env(safe-area-inset-bottom)" : 0 }}>
    <If when={showHandle}>
      <View class="items-center pt-[10px] pb-1">
        <View class="w-9 h-1 rounded-[2px] bg-border" />
      </View>
    </If>
    <If when={!!props.title}>
      <View class={`flex-row items-center justify-between gap-3 pl-5 pr-2 pb-2 ${showHandle ? "pt-0" : "pt-3"}`}>
        <View class="flex-1 min-w-0 gap-[2px]">
          <Text class="text-[17px] font-semibold text-text truncate">{props.title ?? ""}</Text>
          <If when={!!props.subtitle}><Label text={props.subtitle ?? ""} muted size={12} lines={2} /></If>
        </View>
        <IconButton testID={props.closeTestID} icon="x" label={tr("关闭", "Close")} onPress={props.onClose} />
      </View>
    </If>
    <If when={!!props.scrollable}>
      <Scroll keyboardShouldPersistTaps="handled" keyboardDismissMode="on-drag" style={{ maxHeight: Math.max(200, Math.floor(windowSize().height * (showHandle ? 0.62 : 0.66))) }} contentClass="px-5 pb-4 gap-[14px]">
        {props.children}
      </Scroll>
    </If>
    <If when={!props.scrollable}>
      <View class="px-5 pb-4 gap-[14px]">{props.children}</View>
    </If>
    <If when={!!props.error}><View class="px-5 pb-3"><Notice text={props.error ?? ""} tone="danger" /></View></If>
    <If when={!!props.footer}>
      <View class="px-5 py-3 border-t border-border">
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
        popupClass="w-full max-h-[88%] bg-surface rounded-t-[20px] border border-b-0 border-border"
        popupStyle={{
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
        class="mx-auto my-auto p-0 gap-0 bg-surface rounded-2xl border border-border"
        style={{
          width: Math.min(520, windowSize().width - 48),
          maxHeight: windowSize().height - 48,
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
  return <Overlay class={`fixed left-4 right-4 items-center pointer-events-none ${compact() ? "bottom-[78px]" : "bottom-6"}`} style={{ marginBottom: "env(safe-area-inset-bottom)", pointerEvents: "box-none" }}>
    <ToastStack
      placement="bottomCenter"
      class="w-full max-w-[420px]"
      style={{ pointerEvents: "box-none" }}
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
          class="max-w-[420px] px-4 py-[10px] rounded-full bg-toast-bg border border-toast-border pointer-events-none transition-all duration-200 ease-out"
          startingClass="opacity-0 translate-y-3"
          endingClass="opacity-0 translate-y-2"
          swipingClass="transition-none"
          style={{
            boxShadow: elevation("popover"),
          }}
        >
          <Text class="text-[13px] font-medium text-toast-fg text-center">{String(entry().value)}</Text>
        </Toast>}
      </Each>
    </ToastStack>
  </Overlay>;
}
