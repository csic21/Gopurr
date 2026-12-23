import { colorScheme, Image, reduceMotion, Text, View } from "nsh";
import type { ImageAsset, JSX, StyleProp, ViewStyle } from "nsh";
import { Button, Checkbox, Editor, Input, Progress, Switch, Tab, Tabs as NativeTabs, TextView } from "nsh/base";
import type { ButtonProps, CheckboxProps, InputProps, ProgressProps } from "nsh/base";
import { colors } from "../theme";
import { tr } from "../i18n";
import {
  accentFill,
  cardBorder,
  progressTrack,
  segmentedChrome,
  switchOffBg,
  switchOffBorder,
  switchThumbBg,
  switchThumbShadow,
  switchTrackShadow,
  tint,
  toneColor,
  type Tone,
} from "./foundation";
import { resolveIcon } from "./icons";

export type Density = "desktop" | "mobile";

const DESKTOP_MOTION = {
  transitionProperty: "background-color, border-color, color, opacity, box-shadow",
  transitionDuration: 140,
  transitionTimingFunction: "ease-out",
} as const;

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
      style={{
        width: p.size ?? (p.family === "desktop" ? 16 : 18),
        height: p.size ?? (p.family === "desktop" ? 16 : 18),
        objectFit: "contain",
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
      style={{
        width: size(),
        height: size(),
        borderRadius: size() / 2,
        backgroundColor: dotColor(),
        flexShrink: 0,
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
      style={{
        height: isDesktop() ? 20 : 22,
        paddingHorizontal: isDesktop() ? 7 : 8,
        alignItems: isDesktop() ? undefined : "center",
        justifyContent: "center",
        borderRadius: 6,
        backgroundColor: tone() === "muted" ? colors().hover : tint(fg(), dark() ? (isDesktop() ? "16" : "1a") : "12"),
        borderWidth: tone() === "muted" ? 0 : 1,
        borderColor: tone() === "muted" ? "transparent" : tint(fg(), dark() ? (isDesktop() ? "24" : "2c") : (isDesktop() ? "1e" : "22")),
        flexShrink: isDesktop() ? undefined : 0,
      }}
    >
      <Text
        style={{
          fontSize: isDesktop() ? 10.5 : 11,
          fontWeight: isDesktop() ? "500" : "600",
          letterSpacing: isDesktop() ? 0.1 : undefined,
          color: fg(),
          numberOfLines: 1,
        }}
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
      trackStyle={{ height: 4, borderRadius: 2, backgroundColor: p.trackBg ?? progressTrack(), overflow: "hidden" }}
      indicatorStyle={{ height: 4, borderRadius: 2, backgroundColor: p.color }}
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
        style={{
          paddingHorizontal: 13,
          paddingVertical: 10,
          borderRadius: 9,
          backgroundColor: tint(tone(), "10"),
          borderWidth: 1,
          borderColor: tint(tone(), "26"),
          borderLeftWidth: 3,
          borderLeftColor: tone(),
        }}
      >
        <Text style={{ fontSize: 12, lineHeight: 17, color: p.tone === "danger" ? colors().danger : colors().text }}>
          {p.text}
        </Text>
      </View>
    );
  }
  return (
    <View
      testID={p.testID}
      role={p.tone === "danger" ? "alert" : undefined}
      style={{
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "space-between",
        gap: 10,
        paddingHorizontal: 12,
        paddingVertical: 10,
        borderRadius: 10,
        backgroundColor: tint(tone(), dark() ? "18" : "10"),
        borderWidth: 1,
        borderColor: tint(tone(), dark() ? "30" : "26"),
      }}
    >
      <View style={{ pointerEvents: "none", position: "absolute", left: 3, top: 8, bottom: 8, width: 3, borderRadius: 2, backgroundColor: tone() }} />
      <Text style={{ flex: 1, fontSize: 12, lineHeight: 17, color: p.tone === "danger" ? colors().danger : colors().text }}>
        {p.text}
      </Text>
      <If when={!!p.action}><View style={{ flexShrink: 0 }}>{p.action?.()}</View></If>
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
  const checkedBg = () => accentFill().bg;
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
      style={{
        width: isDesktop() ? 36 : 44,
        height: isDesktop() ? 20 : 26,
        opacity: p.disabled ? (isDesktop() ? 0.38 : 0.4) : 1,
      }}
      trackStyle={{
        width: isDesktop() ? 36 : 44,
        height: isDesktop() ? 20 : 26,
        padding: isDesktop() ? 2 : 3,
        borderRadius: isDesktop() ? 10 : 13,
        backgroundColor: p.checked ? checkedBg() : switchOffBg(),
        borderWidth: 1,
        borderColor: p.checked ? checkedBg() : switchOffBorder(),
        boxShadow: isDesktop() ? switchTrackShadow(p.checked) : undefined,
        transitionProperty: isDesktop() ? "background-color, border-color, box-shadow" : "background-color, border-color",
        transitionDuration: duration(),
        transitionTimingFunction: "ease-out",
      }}
      thumbStyle={{
        width: isDesktop() ? 14 : 18,
        height: isDesktop() ? 14 : 18,
        borderRadius: isDesktop() ? 7 : 9,
        backgroundColor: switchThumbBg(),
        boxShadow: [{ x: 0, y: 1, blur: isDesktop() ? 2.5 : 2, color: switchThumbShadow() }],
        transform: isDesktop()
          ? switchThumbTransform(p.checked)
          : (p.checked ? [{ translateX: 18 }] : [{ translateX: 0 }]),
        transitionProperty: "transform",
        transitionDuration: duration(),
        transitionTimingFunction: "ease-out",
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
      style={{
        flexDirection: "row",
        ...(isDesktop() && !p.fit ? { alignSelf: "flex-start" } : { width: "100%" }),
        gap: 2,
        padding: 3,
        borderRadius: isDesktop() ? 10 : 12,
        backgroundColor: segmentedChrome().track,
        borderWidth: 1,
        borderColor: segmentedChrome().trackBorder,
        opacity: isDesktop() ? undefined : (p.disabled ? 0.5 : 1),
      }}
      indicatorStyle={{
        top: 3,
        bottom: 3,
        borderRadius: isDesktop() ? 7 : 9,
        backgroundColor: segmentedChrome().indicator,
        borderWidth: 1,
        borderColor: segmentedChrome().indicatorBorder,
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
            style={{
              ...(isDesktop()
                ? {
                    ...(p.fit ? { flex: 1 } : { minWidth: 56 }),
                    paddingHorizontal: 13,
                    paddingVertical: 3,
                    minHeight: 24,
                    borderRadius: 7,
                  }
                : {
                    flex: 1,
                    minHeight: 42,
                    paddingHorizontal: 8,
                    paddingVertical: 6,
                    borderRadius: 9,
                  }),
              alignItems: "center",
              justifyContent: "center",
              backgroundColor: "transparent",
            }}
            hoverStyle={{ backgroundColor: p.value === item().id ? "transparent" : colors().hover }}
            focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
          >
            <Text
              style={{
                fontSize: isDesktop() ? 12 : 13,
                lineHeight: isDesktop() ? 16 : undefined,
                fontWeight: p.value === item().id ? "600" : "500",
                letterSpacing: isDesktop() ? (p.value === item().id ? -0.1 : 0) : undefined,
                color: p.value === item().id ? colors().text : colors().muted,
                numberOfLines: isDesktop() ? undefined : 1,
                textOverflow: isDesktop() ? undefined : "ellipsis",
              }}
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
        style={[
          {
            height: 32,
            minHeight: 32,
            flexDirection: "row",
            alignItems: "center",
            gap: 7,
            paddingLeft: 10,
            paddingRight: 4,
            borderRadius: 8,
            borderWidth: 1,
            borderColor: colors().border,
            backgroundColor: colorScheme() === "dark" ? colors().bg : colors().surface,
            ...DESKTOP_MOTION,
          },
          p.style,
        ]}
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
          style={{
            flex: 1,
            minWidth: 0,
            height: 30,
            paddingHorizontal: 0,
            paddingVertical: 0,
            borderWidth: 0,
            backgroundColor: "transparent",
            color: colors().text,
            placeholderColor: colors().faint,
            fontSize: 12.5,
          }}
        />
        <If when={!!p.value}>
          <Button
            testID={p.testID ? `${p.testID}-clear` : undefined}
            accessibilityLabel={tr("清空搜索", "Clear search")}
            onPress={() => p.onChange("")}
            style={{ width: 24, height: 24, alignItems: "center", justifyContent: "center", borderRadius: 6, ...DESKTOP_MOTION }}
            hoverStyle={{ backgroundColor: colors().hover }}
            focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
          >
            <SharedIcon name="x" family="desktop" size={13} />
          </Button>
        </If>
      </View>
    );
  }
  return (
    <View
      style={[
        {
          flexDirection: "row",
          alignItems: "center",
          minHeight: 48,
          gap: 8,
          paddingLeft: 12,
          paddingRight: p.value ? 2 : 12,
          borderRadius: 10,
          borderWidth: 1,
          borderColor: cardBorder(),
          backgroundColor: colors().surface,
        },
        p.style,
      ]}
      focusWithinStyle={{ borderColor: colors().accent }}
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
        style={{
          flex: 1,
          minWidth: 0,
          minHeight: 46,
          paddingHorizontal: 0,
          paddingVertical: 8,
          borderWidth: 0,
          backgroundColor: "transparent",
          color: colors().text,
          placeholderColor: colors().faint,
          fontSize: 14,
        }}
      />
      <If when={!!p.value}>
        <Button
          testID={p.testID ? `${p.testID}-clear` : undefined}
          accessibilityLabel={tr("清空搜索", "Clear search")}
          onPress={() => p.onChange("")}
          style={{ width: 44, height: 44, borderRadius: 8, alignItems: "center", justifyContent: "center" }}
          hoverStyle={{ backgroundColor: colors().hover }}
          activeStyle={{ opacity: 0.7 }}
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
      style={
        isDesktop()
          ? { flex: 1, minHeight: 190, padding: 26, gap: 10, alignItems: "center", justifyContent: "center" }
          : { alignItems: "center", justifyContent: "center", paddingVertical: 32, paddingHorizontal: 20, gap: 10 }
      }
    >
      <View
        style={{
          width: 46,
          height: 46,
          borderRadius: isDesktop() ? 15 : 14,
          alignItems: "center",
          justifyContent: "center",
          backgroundColor: colors().hover,
          borderWidth: 1,
          borderColor: colors().border,
        }}
      >
        <SharedIcon name={p.icon ?? "circle"} family={isDesktop() ? "desktop" : "mobile"} size={22} color={colors().faint} />
      </View>
      <Text
        style={{
          fontSize: isDesktop() ? 14 : 15,
          fontWeight: "600",
          letterSpacing: isDesktop() ? -0.1 : undefined,
          color: colors().text,
          textAlign: "center",
        }}
      >
        {p.title}
      </Text>
      <If when={!!p.description}>
        <Text
          style={{
            fontSize: isDesktop() ? 12 : 12.5,
            lineHeight: 18,
            color: colors().muted,
            maxWidth: isDesktop() ? 360 : 340,
            textAlign: "center",
          }}
        >
          {p.description}
        </Text>
      </If>
      <If when={!!p.action}>
        <View style={{ paddingTop: isDesktop() ? 6 : 4 }}>{p.action?.()}</View>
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
      style={{
        height: p.height ?? (isDesktop() ? 180 : 120),
        minHeight: isDesktop() ? 80 : undefined,
        borderRadius: isDesktop() ? 8 : 10,
        borderWidth: 1,
        borderColor: isDesktop()
          ? colors().border
          : (p.error ? colors().danger : cardBorder()),
        backgroundColor: isDesktop()
          ? (dark() ? colors().bg : colors().surface)
          : colors().inputBg,
        overflow: "hidden",
        opacity: isDesktop() ? (p.readonly ? 0.92 : 1) : (p.disabled ? 0.5 : 1),
      }}
    >
      <Editor
        testID={p.testID}
        value={p.value}
        onChange={({ value }) => p.onChange(value)}
        language={p.language === undefined ? "yaml" : p.language}
        placeholder={p.placeholder}
        readOnly={isDesktop() ? p.readonly : p.disabled}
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
    <View style={{ gap: 6 }}>
      {editorFrame()}
      <If when={!!p.error}>
        <Text style={{ color: colors().danger, fontSize: 11.5, lineHeight: Math.round(11.5 * 1.42) }}>{p.error ?? ""}</Text>
      </If>
      <If when={!p.error && !!p.helper}>
        <Text style={{ color: colors().muted, fontSize: 11.5, lineHeight: Math.round(11.5 * 1.42) }}>{p.helper ?? ""}</Text>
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
