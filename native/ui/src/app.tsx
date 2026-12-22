import { cleanup, colorScheme, createAnimatedValue, effect, host, Image, reduceMotion, setColorScheme, Storage, Text, View } from "nsh";
import { BackHandler } from "nsh/mobile";
import { colors } from "./theme";
import { setAppLanguage, tr } from "./i18n";
import {
  error, message, navigate, page, popSubpage, refresh, startMobileStore, subpage,
} from "./mobile/store";
import { androidCall, androidHost, haptic } from "./mobile/platform";
import { Action, compact, Icon, Label, Notice, PressableRow, ToastHost } from "./mobile/ui";
import type { MobileIconName } from "./mobile/ui";
import { Overview } from "./mobile/overview";
import { AppsPage } from "./mobile/apps";
import { LogsPage } from "./mobile/logs";
import { appearance, Settings } from "./mobile/settings";
import { MeshPage } from "./mobile/mesh";
import { ParsePreviewPage, Proxies } from "./mobile/nodes";
import { NodeEditorPage } from "./mobile/node-editor";
import { GroupEditorPage, GroupsManagerPage } from "./mobile/group-editor";
import { Profiles } from "./mobile/profiles";
import logo from "../assets/sidebar.png";

const nav: { id: "overview" | "proxies" | "profiles" | "settings"; zh: string; en: string; icon: MobileIconName }[] = [
  { id: "overview", zh: "连接", en: "Connect", icon: "overview" },
  { id: "proxies", zh: "节点", en: "Nodes", icon: "proxies" },
  { id: "profiles", zh: "订阅", en: "Profiles", icon: "profiles" },
  { id: "settings", zh: "设置", en: "Settings", icon: "settings" },
];

function Navigation() {
  return <View role="navigation" style={{
    width: compact() ? "100%" : 184,
    flexDirection: compact() ? "row" : "column",
    paddingHorizontal: compact() ? 8 : 10,
    paddingVertical: compact() ? 6 : 10,
    gap: 4,
    backgroundColor: colors().side,
    borderColor: colors().border,
    borderRightWidth: compact() ? 0 : 1,
    borderTopWidth: compact() ? 1 : 0,
  }}>
    <If when={!compact()}>
      <View style={{ flexDirection: "row", alignItems: "center", gap: 10, paddingHorizontal: 10, paddingTop: 6, paddingBottom: 20 }}>
        <Image src={logo} style={{ width: 30, height: 30, objectFit: "contain" }} />
        <Label text="Gopurr" size={16} bold />
      </View>
    </If>
    <Each of={nav} key={item => item.id}>{item => {
      const active = () => page() === item().id;
      return <PressableRow
        testID={`nav-${item().id}`}
        selected={active()}
        onPress={() => { if (page() !== item().id) haptic("selection"); navigate(item().id); }}
        style={{
          flex: compact() ? 1 : undefined,
          minHeight: compact() ? 52 : 48,
          flexDirection: compact() ? "column" : "row",
          alignItems: "center",
          justifyContent: compact() ? "center" : "flex-start",
          gap: compact() ? 3 : 10,
          paddingHorizontal: compact() ? 4 : 12,
          borderRadius: 10,
          backgroundColor: active() ? colors().selected : colors().side,
          transitionProperty: "background-color",
          transitionDuration: reduceMotion() ? 0 : 140,
        }}
        hoverStyle={{ backgroundColor: active() ? colors().selected : colors().hover }}
        focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}
        activeStyle={{ opacity: 0.72 }}>
        <Icon name={item().icon} selected={active()} size={20} />
        <Text style={{ color: active() ? colors().accent : colors().muted, fontSize: compact() ? 11 : 13.5, fontWeight: active() ? "600" : "500", numberOfLines: 1 }}>{tr(item().zh, item().en)}</Text>
      </PressableRow>;
    }}</Each>
  </View>;
}

function MobilePageStack() {
  return <View style={{ flex: 1, minHeight: 0 }}>
    <If when={!subpage() && page() === "overview"}><Overview /></If>
    <If when={!subpage() && page() === "profiles"}><Profiles /></If>
    <If when={!subpage() && page() === "proxies"}><Proxies /></If>
    <If when={!subpage() && page() === "settings"}><Settings /></If>
    <If when={subpage() === "apps"}><AppsPage /></If>
    <If when={subpage() === "logs"}><LogsPage /></If>
    <If when={subpage() === "mesh"}><MeshPage onBack={() => subpage.set("")} /></If>
    <If when={subpage() === "node-editor"}><NodeEditorPage /></If>
    <If when={subpage() === "groups-manager"}><GroupsManagerPage /></If>
    <If when={subpage() === "group-editor"}><GroupEditorPage /></If>
    <If when={subpage() === "parse-preview"}><ParsePreviewPage /></If>
  </View>;
}

export function GopurrApp(props: { preview?: boolean } = {}) {
  void Promise.all([Storage.getItem("appearance"), Storage.getItem("language")]).then(([theme, lang]) => {
    if (theme === "system" || theme === "light" || theme === "dark") { appearance.set(theme); setColorScheme(theme); }
    if (lang === "system" || lang === "zh-Hans" || lang === "en") setAppLanguage(lang);
  }).catch(e => error.set(message(e)));

  startMobileStore(!!props.preview);

  if (androidHost()) {
    cleanup(host.on("android.navigate", value => {
      const target = (value as unknown as { page?: string }).page;
      if (target === "overview" || target === "profiles" || target === "proxies" || target === "settings") {
        navigate(target);
      }
    }));
  }

  effect(() => {
    const scheme = colorScheme();
    if (androidHost()) {
      void androidCall("android.appearance", { scheme }).catch(() => {});
    }
  });

  // Plain view animation avoids a ShaderView/Vulkan surface on Android. It
  // ends after the page enters and never delays navigation or disables input.
  const pageProgress = createAnimatedValue(1);
  let previousRoute = `${page()}-${subpage()}`;
  effect(() => {
    const route = `${page()}-${subpage()}`;
    const reduced = reduceMotion();
    if (route === previousRoute && !reduced) return;
    previousRoute = route;
    void pageProgress.stop();
    if (reduced) { pageProgress.set(1); return; }
    pageProgress.set(0);
    void pageProgress.timing(1, { duration: 180, easing: "easeOut" });
  });
  cleanup(() => void pageProgress.stop());

  // Open BottomSheet instances consume Android back natively via closeOnEscape.
  cleanup(BackHandler.on("press", () => {
    if (subpage()) { popSubpage(); return true; }
    if (page() !== "overview") { navigate("overview"); return true; }
    return false;
  }));

  return <View style={{
    flex: 1,
    backgroundColor: colors().bg,
    paddingTop: "env(safe-area-inset-top)",
    paddingLeft: "env(safe-area-inset-left)",
    paddingRight: "env(safe-area-inset-right)",
    paddingBottom: "env(safe-area-inset-bottom)",
    flexDirection: compact() ? "column" : "row",
  }}>
    <If when={!compact()}><Navigation /></If>
    <View style={{ flex: 1, minHeight: 0 }}>
      <If when={!!props.preview}>
        <View style={{ paddingHorizontal: 16, paddingVertical: 6, backgroundColor: colors().selected }}>
          <Text style={{ fontSize: 11, color: colors().accent }}>{tr("界面预览 · 演示数据，不连接真实代理", "UI preview · Fixture data, no live proxy")}</Text>
        </View>
      </If>
      <If when={!!error()}>
        <View testID="error-banner" role="alert" style={{ margin: 16, marginBottom: 0 }}>
          <Notice
            text={error()}
            tone="danger"
            action={() => <View style={{ flexDirection: "row", gap: 4 }}>
              <Action size="compact" quiet label={tr("重试", "Retry")} disabled={false} onPress={() => void refresh()} />
              <Action size="compact" quiet label={tr("关闭", "Dismiss")} disabled={false} onPress={() => error.set("")} />
            </View>} />
        </View>
      </If>
      <View style={{ flex: 1, minHeight: 0, opacity: pageProgress, transform: [{ translateY: pageProgress.interpolate({ inputRange: [0, 1], outputRange: [4, 0] }) }] }}>
        <If when={colorScheme() === "light"}><MobilePageStack /></If>
        <If when={colorScheme() === "dark"}><MobilePageStack /></If>
      </View>
    </View>
    <If when={compact() && !subpage()}><Navigation /></If>
    <ToastHost />
  </View>;
}
