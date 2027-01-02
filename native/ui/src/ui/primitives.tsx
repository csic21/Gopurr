import { colorScheme, Image, reduceMotion, Text, View } from "nsh";
import type { ImageAsset, JSX, StyleProp, ViewStyle } from "nsh";
import { Button, Checkbox, Editor, Input, Progress, Switch, Tab, Tabs as NativeTabs, TextView } from "nsh/base";
import type { ButtonProps, CheckboxProps, InputProps, ProgressProps } from "nsh/base";
import { colors } from "../theme";
import { tr } from "../i18n";
import {
  accentFill,
  segmentedChrome,
  switchThumbShadow,
  switchTrackShadow,
  tint,
  toneColor,
  type Tone,
} from "./foundation";
import { resolveIcon } from "./icons";

export type Density = "desktop" | "mobile";

const DESKTOP_MOTION_CLASS = "transition-[background-color,border-color,color,opacity,box-shadow] duration-[140ms] ease-out";

export function SharedIcon(p: {
  source?: ImageAsset;
  name?: string;
  family?: Density;
  selected?: boolean;
  size?: number;
  color?: string;
}) {
  const asset = () => p.source ?? resolveIcon(p.name, p.family ?? "mobile");
  const rotate = () => p.name === "chevronLeft" ? [{ rotate: "180deg" }] : undefined;
  return (
    <Image
      src={asset()}
      class="object-contain"
      style={{
        width: p.size ?? (p.family === "desktop" ? 16 : 18),
        height: p.size ?? (p.family === "desktop" ? 16 : 18),
        tintColor: p.color ?? (p.selected ? colors().accent : colors().muted),
        transform: rotate(),
      }}
    />
  );
}

export function SharedStatusDot(p: {
  on?: boolean;
  tone?: Tone;
  size?: number;
  color?: string;
  glow?: boolean;
}) {
  const size = () => p.size ?? 6;
  const dotColor = () => p.color ?? (p.tone ? toneColor(p.tone) : (p.on ? colors().success : colors().faint));
  return (
    <View
      class="shrink-0"
      style={{
        width: size(),
        height: size(),
        borderRadius: size() / 2,
        backgroundColor: dotColor(),
        boxShadow: p.glow
          ? [{ x: 0, y: 0, blur: 0, spread: size() > 4 ? 2.5 : 1.5, color: tint(dotColor(), "22") }]
          : undefined,
      }}
    />
  );
}

export function SharedTag(p: {
  text: string;
  tone?: Tone;
  density?: Density;
  testID?: string;
}) {
  const dark = () => colorScheme() === "dark";
  const isDesktop = () => p.density === "desktop";
  const tone = () => p.tone ?? "accent";
  const fg = () => toneColor(tone());
  return (
    <View
      testID={p.testID}
      class={
        (isDesktop() ? "h-[20px] px-[7px] justify-center rounded-[6px]" : "h-[22px] px-2 items-center justify-center rounded-[6px] shrink-0")
        + (tone() === "muted" ? " bg-hover border-0" : " border")
      }
      style={
        tone() === "muted"
          ? undefined
          : {
              backgroundColor: tint(fg(), dark() ? (isDesktop() ? "16" : "1a") : "12"),
              borderColor: tint(fg(), dark() ? (isDesktop() ? "24" : "2c") : (isDesktop() ? "1e" : "22")),
            }
      }
    >
      <Text
        class={isDesktop() ? "text-[10.5px] font-medium tracking-[0.1px] line-clamp-1" : "text-[11px] font-semibold line-clamp-1"}
        style={{ color: fg() }}
      >
        {p.text}
      </Text>
    </View>
  );
}

export function SharedProgress(p: {
  value: number;
  color: string;
  trackBg?: string;
  accessibilityLabel: string;
  testID?: string;
}) {
  const clamped = () => Math.min(100, Math.max(0, Number.isFinite(p.value) ? p.value : 0));
  return (
    <Progress
      testID={p.testID}
      value={clamped()}
      accessibilityLabel={p.accessibilityLabel}
      trackClass="h-1 rounded-[2px] bg-progress-track overflow-hidden"
      trackStyle={p.trackBg ? { backgroundColor: p.trackBg } : undefined}
      indicatorClass="h-1 rounded-[2px]"
      indicatorStyle={{ backgroundColor: p.color }}
    />
  );
}

export function SharedNotice(p: {
  text: string;
  tone?: "info" | "warn" | "danger" | "success";
  density?: Density;
  action?: () => JSX.Element;
  testID?: string;
}) {
  const dark = () => colorScheme() === "dark";
  const isDesktop = () => p.density === "desktop";
  const tone = () => {
    switch (p.tone) {
      case "danger": return colors().danger;
      case "warn": return colors().warn;
      case "success": return colors().success;
      default: return colors().accent;
    }
  };
  if (isDesktop()) {
    return (
      <View
        testID={p.testID}
        role="alert"
        class="pl-[14px] pr-[13px] py-[10px] rounded-[9px] border"
        style={{
          backgroundColor: tint(tone(), "10"),
          borderColor: tint(tone(), "26"),
        }}
      >
        <View
          class="pointer-events-none absolute left-[4px] top-2 bottom-2 w-[3px] rounded-[2px]"
          style={{ backgroundColor: tone() }}
        />
        <Text class={p.tone === "danger" ? "text-[12px] leading-[17px] text-danger" : "text-[12px] leading-[17px] text-text"}>
          {p.text}
        </Text>
      </View>
    );
  }
  return (
    <View
      testID={p.testID}
      role={p.tone === "danger" ? "alert" : undefined}
      class="flex-row items-center justify-between gap-[10px] px-3 py-[10px] rounded-[10px] border"
      style={{
        backgroundColor: tint(tone(), dark() ? "18" : "10"),
        borderColor: tint(tone(), dark() ? "30" : "26"),
      }}
    >
      <View class="pointer-events-none absolute left-[3px] top-2 bottom-2 w-[3px] rounded-[2px]" style={{ backgroundColor: tone() }} />
      <Text class={p.tone === "danger" ? "flex-1 text-[12px] leading-[17px] text-danger" : "flex-1 text-[12px] leading-[17px] text-text"}>
        {p.text}
      </Text>
      <If when={!!p.action}><View class="shrink-0">{p.action?.()}</View></If>
    </View>
  );
}

export function switchThumbTransform(checked: boolean): string {
  return checked ? "translateX(16px)" : "none";
}

export function SharedSwitch(p: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: string;
  disabled?: boolean;
  testID?: string;
  density?: Density;
  onToggle?: (checked: boolean) => void;
}) {
  const isDesktop = () => p.density === "desktop";
  const duration = () => reduceMotion() ? 0 : 240;
  const checkedTrackClass = () => colorScheme() === "dark" ? "bg-primary-dark border-primary-dark" : "bg-accent border-accent";
  return (
    <Switch
      testID={p.testID}
      checked={p.checked}
      disabled={p.disabled}
      accessibilityLabel={p.label}
      hitSlop={isDesktop() ? undefined : { top: 11, bottom: 11, left: 8, right: 8 }}
      onChange={({ checked }) => {
        p.onToggle?.(checked);
        p.onChange(checked);
      }}
      class={isDesktop() ? "w-[36px] h-[20px] disabled:opacity-[0.38]" : "w-[44px] h-[26px] disabled:opacity-40"}
      trackClass={
        (isDesktop() ? "w-[36px] h-[20px] p-[2px] rounded-[10px] border transition-[background-color,border-color,box-shadow] ease-out " : "w-[44px] h-[26px] p-[3px] rounded-[13px] border transition-[background-color,border-color] ease-out ")
        + (p.checked ? checkedTrackClass() : "bg-switch-off border-switch-off-border")
      }
      trackStyle={{
        boxShadow: isDesktop() ? switchTrackShadow(p.checked) : undefined,
        transitionDuration: duration(),
      }}
      thumbClass={isDesktop() ? "w-[14px] h-[14px] rounded-[7px] bg-switch-thumb transition-transform ease-out" : "w-[18px] h-[18px] rounded-[9px] bg-switch-thumb transition-transform ease-out"}
      thumbStyle={{
        boxShadow: [{ x: 0, y: 1, blur: isDesktop() ? 2.5 : 2, color: switchThumbShadow() }],
        transform: isDesktop()
          ? switchThumbTransform(p.checked)
          : (p.checked ? [{ translateX: 18 }] : [{ translateX: 0 }]),
        transitionDuration: duration(),
      }}
    />
  );
}

export interface SegmentedOption {
  id: string;
  label: string;
  testID?: string;
}

export function SharedSegmented(p: {
  items: SegmentedOption[];
  value: string;
  onChange: (id: string) => void;
  disabled?: boolean;
  testIDPrefix?: string;
  density?: Density;
  fit?: boolean;
  onSelect?: (id: string) => void;
}) {
  const isDesktop = () => p.density === "desktop";
  const prefix = () => p.testIDPrefix ?? (isDesktop() ? "desktop-tab" : undefined);
  return (
    <NativeTabs
      class={
        "flex-row gap-[2px] p-[3px] border bg-segmented-track border-segmented-track-border "
        + (isDesktop()
          ? (p.fit ? "w-full rounded-[10px]" : "self-start rounded-[10px]")
          : ("w-full rounded-[12px]" + (p.disabled ? " opacity-50" : "")))
      }
      indicatorClass={
        "top-[3px] bottom-[3px] border bg-segmented-indicator border-segmented-indicator-border "
        + (isDesktop() ? "rounded-[7px]" : "rounded-[9px]")
      }
      indicatorStyle={{
        boxShadow: segmentedChrome().indicatorShadow,
      }}
    >
      <Each of={p.items} key={(item) => item.id}>
        {(item) => (
          <Tab
            testID={item().testID ?? (prefix() ? `${prefix()}-${item().id}` : undefined)}
            selected={p.value === item().id}
            disabled={p.disabled}
            onPress={() => {
              p.onSelect?.(item().id);
              p.onChange(item().id);
            }}
            class={
              "items-center justify-center bg-transparent focus-visible:outline-2 focus-visible:outline-accent "
              + (isDesktop()
                ? (p.fit ? "flex-1 " : "min-w-[56px] ") + "px-[13px] py-[3px] min-h-[24px] rounded-[7px]"
                : "flex-1 min-h-[42px] px-2 py-[6px] rounded-[9px]")
              + (p.value === item().id ? "" : " hover:bg-hover")
            }
          >
            <Text
              class={
                (isDesktop() ? "text-[12px] leading-4" : "text-[13px] truncate")
                + (p.value === item().id
                  ? " font-semibold text-text" + (isDesktop() ? " tracking-[-0.1px]" : "")
                  : " font-medium text-muted" + (isDesktop() ? " tracking-normal" : ""))
              }
            >
              {item().label}
            </Text>
          </Tab>
        )}
      </Each>
    </NativeTabs>
  );
}

export function SharedSearchField(p: {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
  testID?: string;
  accessibilityLabel?: string;
  density?: Density;
  style?: StyleProp<ViewStyle>;
}) {
  const isDesktop = () => p.density === "desktop";
  if (isDesktop()) {
    return (
      <View
        class={`h-[32px] min-h-[32px] flex-row items-center gap-[7px] pl-[10px] pr-1 rounded-[8px] border border-border ${colorScheme() === "dark" ? "bg-bg" : "bg-surface"} ${DESKTOP_MOTION_CLASS}`}
        style={p.style}
        focusWithinStyle={{
          borderColor: colors().accent,
          boxShadow: [{ x: 0, y: 0, blur: 0, spread: 3, color: tint(colors().accent, "1c") }],
        }}
      >
        <SharedIcon name="search" family="desktop" size={14} color={colors().faint} />
        <Input
          testID={p.testID}
          accessibilityLabel={p.accessibilityLabel ?? p.placeholder}
          value={p.value}
          onChange={({ value }) => p.onChange(value)}
          placeholder={p.placeholder}
          autoComplete="off"
          autoCorrect={false}
          autoCapitalize="none"
          class="flex-1 min-w-0 h-[30px] px-0 py-0 border-0 bg-transparent text-text text-[12.5px]"
          style={{ placeholderColor: colors().faint }}
        />
        <If when={!!p.value}>
          <Button
            testID={p.testID ? `${p.testID}-clear` : undefined}
            accessibilityLabel={tr("清空搜索", "Clear search")}
            onPress={() => p.onChange("")}
            class={`w-6 h-6 items-center justify-center rounded-[6px] hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent ${DESKTOP_MOTION_CLASS}`}
          >
            <SharedIcon name="x" family="desktop" size={13} />
          </Button>
        </If>
      </View>
    );
  }
  return (
    <View
      class={`flex-row items-center min-h-[48px] gap-2 pl-3 rounded-[10px] border border-card-border bg-surface focus-within:border-accent ${p.value ? "pr-[2px]" : "pr-3"}`}
      style={p.style}
    >
      <SharedIcon name="search" family="mobile" size={16} color={colors().faint} />
      <Input
        testID={p.testID}
        accessibilityLabel={p.accessibilityLabel ?? p.placeholder}
        value={p.value}
        onChange={({ value }) => p.onChange(value)}
        placeholder={p.placeholder}
        autoCorrect={false}
        autoCapitalize="none"
        autoComplete="off"
        class="flex-1 min-w-0 min-h-[46px] px-0 py-2 border-0 bg-transparent text-text text-[14px]"
        style={{ placeholderColor: colors().faint }}
      />
      <If when={!!p.value}>
        <Button
          testID={p.testID ? `${p.testID}-clear` : undefined}
          accessibilityLabel={tr("清空搜索", "Clear search")}
          onPress={() => p.onChange("")}
          class="w-11 h-11 rounded-[8px] items-center justify-center hover:bg-hover active:opacity-70"
        >
          <SharedIcon name="x" family="mobile" size={15} color={colors().muted} />
        </Button>
      </If>
    </View>
  );
}

export function SharedEmpty(p: {
  title: string;
  description?: string;
  icon?: string;
  action?: () => JSX.Element;
  density?: Density;
}) {
  const isDesktop = () => p.density === "desktop";
  return (
    <View
      class={
        isDesktop()
          ? "flex-1 min-h-[190px] p-[26px] gap-[10px] items-center justify-center"
          : "items-center justify-center py-8 px-5 gap-[10px]"
      }
    >
      <View
        class={
          "w-[46px] h-[46px] items-center justify-center bg-hover border border-border "
          + (isDesktop() ? "rounded-[15px]" : "rounded-[14px]")
        }
      >
        <SharedIcon name={p.icon ?? "circle"} family={isDesktop() ? "desktop" : "mobile"} size={22} color={colors().faint} />
      </View>
      <Text
        class={
          isDesktop()
            ? "text-[14px] font-semibold tracking-[-0.1px] text-text text-center"
            : "text-[15px] font-semibold text-text text-center"
        }
      >
        {p.title}
      </Text>
      <If when={!!p.description}>
        <Text
          class={
            isDesktop()
              ? "text-[12px] leading-[18px] text-muted max-w-[360px] text-center"
              : "text-[12.5px] leading-[18px] text-muted max-w-[340px] text-center"
          }
        >
          {p.description}
        </Text>
      </If>
      <If when={!!p.action}>
        <View class={isDesktop() ? "pt-[6px]" : "pt-1"}>{p.action?.()}</View>
      </If>
    </View>
  );
}

export function SharedYamlEditor(p: {
  value: string;
  onChange: (value: string) => void;
  height?: number;
  readonly?: boolean;
  disabled?: boolean;
  testID?: string;
  accessibilityLabel?: string;
  placeholder?: string;
  language?: string | null;
  error?: string;
  helper?: string;
  density?: Density;
}) {
  const dark = () => colorScheme() === "dark";
  const isDesktop = () => p.density === "desktop";
  const editorFrame = () => (
    <View
      class={
        "border overflow-hidden "
        + (isDesktop()
          ? `min-h-[80px] rounded-[8px] border-border ${dark() ? "bg-bg" : "bg-surface"} ${p.readonly ? "opacity-[0.92]" : "opacity-100"}`
          : `rounded-[10px] bg-input-bg ${p.error ? "border-danger" : "border-card-border"} ${p.disabled ? "opacity-50" : "opacity-100"}`)
      }
      style={{
        height: p.height ?? (isDesktop() ? 180 : 120),
      }}
    >
      <Editor
        testID={p.testID}
        value={p.value}
        onChange={({ value }) => p.onChange(value)}
        language={p.language === undefined ? "yaml" : p.language}
        placeholder={p.placeholder}
        readOnly={p.readonly || (!isDesktop() && p.disabled)}
        accessibilityLabel={p.accessibilityLabel}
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
  );

  if (isDesktop()) return editorFrame();
  return (
    <View class="gap-[6px]">
      {editorFrame()}
      <If when={!!p.error}>
        <Text class="text-danger text-[11.5px] leading-[16px]">{p.error ?? ""}</Text>
      </If>
      <If when={!p.error && !!p.helper}>
        <Text class="text-muted text-[11.5px] leading-[16px]">{p.helper ?? ""}</Text>
      </If>
    </View>
  );
}

/** Selectable Markdown for release notes and other app-owned rich text. */
export function MarkdownText(p: { text: string; onLink?: (url: string) => void }) {
  return (
    <TextView
      markdown={p.text}
      selectable
      links="report"
      onLinkPress={({ url }) => p.onLink?.(url)}
      class="text-[12px] leading-[18px] text-muted"
      classes={{
        heading1: "text-[13px] font-semibold text-text",
        heading2: "text-[13px] font-semibold text-text",
        heading3: "text-[12.5px] font-semibold text-text",
        strong: "text-text",
        link: "text-accent",
        code: "font-mono text-[11.5px]",
      }}
    />
  );
}

/** Full-row press target for feature pages; the look stays with the caller. */
export function PressableRow(p: ButtonProps) { return <Button {...p} />; }

/** Text input for feature pages that need a custom frame. */
export function TextInput(p: InputProps) { return <Input {...p} />; }

/** Determinate/indeterminate meter for feature pages. */
export function Meter(p: ProgressProps) { return <Progress {...p} />; }

/** Checkbox with a caller-drawn indicator, for rows CheckRow does not fit. */
export function CheckboxControl(p: CheckboxProps) { return <Checkbox {...p} />; }
