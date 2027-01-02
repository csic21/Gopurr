import { cleanup, colorScheme, createAnimatedValue, effect, host, Image, reduceMotion, setColorScheme, Storage, Text, View } from "nsh";
import { BackHandler } from "nsh/mobile";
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
  return <View role="navigation" class={`gap-1 bg-side border-border ${compact() ? "w-full flex-row px-2 py-[6px] border-t border-r-0" : "w-[184px] flex-col p-[10px] border-r border-t-0"}`}>
    <If when={!compact()}>
      <View class="flex-row items-center gap-[10px] px-[10px] pt-[6px] pb-5">
        <Image src={logo} class="w-[30px] h-[30px] object-contain" />
        <Label text="Gopurr" size={16} bold />
      </View>
    </If>
    <Each of={nav} key={item => item.id}>{item => {
      const active = () => page() === item().id;
      return <PressableRow
        testID={`nav-${item().id}`}
        selected={active()}
        onPress={() => { if (page() !== item().id) haptic("selection"); navigate(item().id); }}
        class={`items-center rounded-[10px] transition-[background-color] focus-visible:outline-2 focus-visible:outline-accent active:opacity-[0.72] ${compact() ? "flex-1 min-h-[52px] flex-col justify-center gap-[3px] px-1" : "min-h-[48px] flex-row justify-start gap-[10px] px-3"} ${active() ? "bg-selected" : "bg-side hover:bg-hover"}`}
        style={{ transitionDuration: reduceMotion() ? 0 : 140 }}>
        <Icon name={item().icon} selected={active()} size={20} />
        <Text class={`line-clamp-1 ${active() ? "text-accent font-semibold" : "text-muted font-medium"} ${compact() ? "text-[11px]" : "text-[13.5px]"}`}>{tr(item().zh, item().en)}</Text>
      </PressableRow>;
    }}</Each>
  </View>;
}

function MobilePageStack() {
  return <View class="flex-1 min-h-0">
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

  return <View class={`flex-1 bg-bg ${compact() ? "flex-col" : "flex-row"}`} style={{
    paddingTop: "env(safe-area-inset-top)",
    paddingLeft: "env(safe-area-inset-left)",
    paddingRight: "env(safe-area-inset-right)",
    paddingBottom: "env(safe-area-inset-bottom)",
  }}>
    <If when={!compact()}><Navigation /></If>
    <View class="flex-1 min-h-0">
      <If when={!!props.preview}>
        <View class="px-4 py-[6px] bg-selected">
          <Text class="text-[11px] text-accent">{tr("界面预览 · 演示数据，不连接真实代理", "UI preview · Fixture data, no live proxy")}</Text>
        </View>
      </If>
      <If when={!!error()}>
        <View testID="error-banner" role="alert" class="m-4 mb-0">
          <Notice
            text={error()}
            tone="danger"
            action={() => <View class="flex-row gap-1">
              <Action size="compact" quiet label={tr("重试", "Retry")} disabled={false} onPress={() => void refresh()} />
              <Action size="compact" quiet label={tr("关闭", "Dismiss")} disabled={false} onPress={() => error.set("")} />
            </View>} />
        </View>
      </If>
      <View class="flex-1 min-h-0" style={{ opacity: pageProgress, transform: [{ translateY: pageProgress.interpolate({ inputRange: [0, 1], outputRange: [4, 0] }) }] }}>
        <If when={colorScheme() === "light"}><MobilePageStack /></If>
        <If when={colorScheme() === "dark"}><MobilePageStack /></If>
      </View>
    </View>
    <If when={compact() && !subpage()}><Navigation /></If>
    <ToastHost />
  </View>;
}
