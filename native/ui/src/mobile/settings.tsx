import { effect, lifecycle, Scroll, setColorScheme, signal, Storage, Text, View } from "nsh";
import { colors } from "../theme";
import { language, setAppLanguage, tr } from "../i18n";
import {
  action, appUpdate, awaitingMeshPermission, error, message, openSubpage, status, tasks,
} from "./store";
import { androidCall, androidHost, haptic } from "./platform";
import type { AppUpdate, NotificationSettings } from "./platform";
import {
  Action, BottomSheet, bytes, Group, GroupRow, Heading, Label, MarkdownText, Meter, Notice, Panel,
  SectionLabel, Segmented, Tag,
} from "./ui";
import type { Tone } from "./ui";
import { appScopeSummary, refreshAppScopeSummary, scopeSummaryText } from "./apps";

// Module-level drafts & sheet state survive appearance remounts.
export const appearance = signal<"system" | "light" | "dark">("system");
const notifSheetOpen = signal(false);
const updateSheetOpen = signal(false);
const notifSettings = signal<NotificationSettings | null>(null);

async function refreshNotificationSettings() {
  if (!androidHost()) return;
  try { notifSettings.set(await androidCall<NotificationSettings>("android.notifications")); }
  catch (value) { error.set(message(value)); }
}

function updateSummary(value: AppUpdate): string {
  if (!value.supported) return tr("当前为开发构建；正式签名版本支持应用内更新。", "Debug builds cannot install release updates. Use a signed release to enable in-app updates.");
  switch (value.phase) {
    case "idle": return tr("检查 GitHub Releases 上的新版本。", "Check GitHub Releases for a new version.");
    case "checking": return tr("正在检查新版本…", "Checking for a new version…");
    case "current": return tr("当前已是最新版本。", "You are up to date.");
    case "available": return tr(`发现 Gopurr ${value.version}`, `Gopurr ${value.version} is available`);
    case "downloading": return tr(`正在下载 Gopurr ${value.version}`, `Downloading Gopurr ${value.version}`);
    case "ready": return value.canInstall ? tr(`Gopurr ${value.version} 已下载并校验。`, `Gopurr ${value.version} is downloaded and verified.`) : tr(`Gopurr ${value.version} 已下载；允许安装未知应用后继续。`, `Gopurr ${value.version} is downloaded. Allow app installs to continue.`);
    case "installing": return tr("正在等待系统安装程序…", "Waiting for the system installer…");
    case "installed": return tr("更新已安装，重新打开应用后生效。", "The update was installed. Reopen the app to use it.");
    case "failed": return tr("检查更新失败。", "Could not check for updates.");
    default: return "";
  }
}

function updateAction(method: string) {
  haptic("impact");
  void androidCall<AppUpdate>(`android.update.${method}`).then(value => appUpdate.set(value)).catch(value => { haptic("reject"); error.set(message(value)); });
}

function NotificationSheet() {
  const settings = notifSettings;
  const configure = (traffic: boolean) => void action("notification", async () => {
    settings.set(await androidCall<NotificationSettings>("android.notifications.configure", { traffic }));
  }, false);
  const permission = () => void action("notification", async () => {
    settings.set(await androidCall<NotificationSettings>("android.notifications.request"));
  }, false);
  const systemSettings = () => void action("notification", async () => {
    await androidCall("android.notifications.settings");
  }, false);

  return <BottomSheet
    testID="notification-sheet"
    open={notifSheetOpen()}
    onClose={() => notifSheetOpen.set(false)}
    title={tr("状态栏通知", "Status notification")}
    subtitle={settings()?.enabled ? tr("已允许显示通知", "Notifications enabled") : tr("未允许显示通知", "Notifications disabled")}>
    <Label text={tr("VPN 连接时常驻，点击通知返回连接页，也可直接断开。", "Stays visible while VPN is connected. Tap to open Connect, or disconnect directly.")} muted size={12.5} />
    <View style={{ gap: 6 }}>
      <Label text={tr("通知内容", "Notification content")} bold size={12} muted />
      <Segmented
        value={settings()?.traffic === false ? "state" : "traffic"}
        disabled={!settings() || !!tasks().notification}
        onChange={id => configure(id === "traffic")}
        items={[
          { id: "traffic", label: tr("实时流量", "Live traffic"), testID: "notification-traffic" },
          { id: "state", label: tr("仅连接状态", "Connection only"), testID: "notification-state-only" },
        ]} />
    </View>
    <Label text={tr("亮屏时每 2 秒更新速率，省电模式下每 10 秒更新；熄屏暂停，亮屏后恢复。", "Rates update every 2 seconds, or 10 seconds in battery saver. Updates pause with the screen off and resume when it wakes.")} muted size={12} />
    <View style={{ gap: 8 }}>
      <If when={!!settings()?.canRequest}>
        <Action testID="notification-permission" primary full label={tr("允许通知", "Allow notifications")} disabled={!!tasks().notification} onPress={permission} />
      </If>
      <Action testID="notification-settings" full label={tr("系统通知设置", "System notification settings")} disabled={!!tasks().notification} onPress={systemSettings} />
    </View>
  </BottomSheet>;
}

function UpdateSheet() {
  const value = appUpdate;
  return <BottomSheet
    testID="update-sheet"
    open={updateSheetOpen()}
    onClose={() => updateSheetOpen.set(false)}
    title="Gopurr"
    subtitle={tr(`当前版本 ${value()?.currentVersion ?? "—"}`, `Version ${value()?.currentVersion ?? "—"}`)}
    scrollable>
    <Label text={tr("让连接简单一点。", "Connections, simplified.")} muted size={12.5} />
    <If when={!value()}><Label text={tr("此版本未提供应用内更新。", "This build does not provide in-app updates.")} muted size={12.5} /></If>
    <If when={!!value()}>
      <Label text={updateSummary(value()!)} size={13.5} bold />
      <If when={!!value()?.detail}><Label text={value()?.detail ?? ""} muted size={12} /></If>
      <If when={!!value()?.error}><Notice text={value()?.error ?? ""} tone="danger" /></If>
      <If when={!!value()?.notes && value()?.phase === "available"}>
        <Panel padding={12} gap={6}>
          <Label text={tr("版本说明", "Release notes")} muted size={11.5} bold />
          <MarkdownText text={value()?.notes ?? ""} onLink={url => { if (/^https?:\/\//i.test(url)) void androidCall("android.url.open", { url }).catch(() => {}); }} />
        </Panel>
      </If>
      <If when={value()?.phase === "checking" || value()?.phase === "downloading"}>
        <Meter
          testID="update-progress"
          value={value()?.phase === "checking" ? 0 : Math.min(100, ((value()?.downloaded ?? 0) / Math.max(1, value()?.total ?? 0)) * 100)}
          indeterminate={value()?.phase === "checking"}
          accessibilityLabel={tr("更新进度", "Update progress")}
          trackStyle={{ height: 6, borderRadius: 3, backgroundColor: colors().border, overflow: "hidden" }}
          indicatorStyle={{ height: 6, borderRadius: 3, backgroundColor: colors().accent }} />
      </If>
      <If when={value()?.phase === "downloading"}>
        <Label text={`${bytes(value()?.downloaded ?? 0)} / ${(value()?.total ?? 0) > 0 ? bytes(value()?.total ?? 0) : tr("大小待确认", "Size unknown")}`} muted size={12} tabular />
      </If>
      <View style={{ gap: 8, paddingTop: 4 }}>
        <If when={!value()?.supported}><Action full label={tr("仅正式版可用", "Release builds only")} disabled onPress={() => {}} /></If>
        <If when={!!value()?.supported && (value()?.phase === "idle" || value()?.phase === "current" || value()?.phase === "failed" || value()?.phase === "installed")}>
          <Action testID="update-check" full primary={value()?.phase !== "installed"} label={value()?.phase === "current" ? tr("重新检查", "Check again") : tr("检查更新", "Check for updates")} disabled={false} onPress={() => updateAction("check")} />
        </If>
        <If when={value()?.phase === "checking"}><Action full label={tr("正在检查…", "Checking…")} disabled onPress={() => {}} /></If>
        <If when={value()?.phase === "available"}><Action testID="update-download" full primary label={tr("下载更新", "Download update")} disabled={false} onPress={() => updateAction("download")} /></If>
        <If when={value()?.phase === "downloading"}><Action testID="update-cancel" full label={tr("取消下载", "Cancel download")} disabled={false} onPress={() => updateAction("cancel")} /></If>
        <If when={value()?.phase === "ready"}><Action testID="update-install" full primary label={value()?.canInstall ? tr("安装更新", "Install update") : tr("允许安装", "Allow install")} disabled={false} onPress={() => updateAction("install")} /></If>
        <If when={value()?.phase === "installing"}><Action full label={tr("等待确认", "Waiting for confirmation")} disabled onPress={() => {}} /></If>
      </View>
    </If>
  </BottomSheet>;
}

export function Settings() {
  effect(() => {
    if (lifecycle() !== "active" || !androidHost()) return;
    void refreshNotificationSettings();
    void refreshAppScopeSummary();
  });

  const changeAppearance = (value: "system" | "light" | "dark") => {
    appearance.set(value);
    setColorScheme(value);
    void Storage.setItem("appearance", value).catch(e => error.set(message(e)));
  };
  const changeLanguage = (value: "system" | "zh-Hans" | "en") => {
    setAppLanguage(value);
    void Storage.setItem("language", value).catch(e => error.set(message(e)));
  };

  const meshValue = () => {
    if (awaitingMeshPermission()) return tr("等待授权", "Permission needed");
    if (status()?.mesh?.running) return tr(`已连接 · ${status()?.mesh?.peerCount ?? 0} 台`, `Connected · ${status()?.mesh?.peerCount ?? 0}`);
    return tr("未连接", "Disconnected");
  };

  const notifValue = () => {
    const s = notifSettings();
    if (!s) return "";
    if (!s.enabled) return tr("未开启", "Off");
    return s.traffic ? tr("实时流量", "Live traffic") : tr("仅连接状态", "Status only");
  };

  const updateBadge = () => {
    const u = appUpdate();
    if (!u) return null;
    if (u.phase === "available") return { text: tr(`新版本 ${u.version}`, `New ${u.version}`), tone: "accent" as Tone };
    if (u.phase === "ready") return { text: tr("待安装", "Ready"), tone: "success" as Tone };
    if (u.phase === "downloading") return { text: `${Math.min(100, Math.round(((u.downloaded ?? 0) / Math.max(1, u.total ?? 1)) * 100))}%`, tone: "accent" as Tone };
    if (u.phase === "failed") return { text: tr("检查失败", "Failed"), tone: "danger" as Tone };
    return null;
  };

  return <View style={{ flex: 1 }}>
    <Scroll testID="settings-scroll" style={{ flex: 1 }} contentStyle={{ padding: 16, gap: 14 }}>
      <Heading title={tr("设置", "Settings")} />

      <SectionLabel title={tr("连接与网络", "Connection & network")} />
      <Group>
        <GroupRow
          testID="open-mesh"
          icon="network"
          iconColor={status()?.mesh?.running ? colors().success : colors().muted}
          title={tr("设备组网", "Mesh")}
          subtitle={tr("连接自己的设备，不受代理模式影响", "Connect your own devices independently of proxy mode")}
          value={meshValue()}
          valueTone={status()?.mesh?.running ? "success" : awaitingMeshPermission() ? "accent" : "muted"}
          chevron
          onPress={() => openSubpage("mesh")} />
        <If when={androidHost()}>
          <GroupRow
            testID="open-app-scope"
            icon="layers"
            title={tr("应用范围", "App scope")}
            subtitle={tr("选择参与 VPN 的应用", "Choose which apps use VPN")}
            value={scopeSummaryText(appScopeSummary())}
            chevron
            onPress={() => openSubpage("apps")} />
          <GroupRow
            testID="open-notifications"
            icon="activity"
            title={tr("状态栏通知", "Status notification")}
            subtitle={tr("常驻通知与实时速率显示", "Persistent VPN notification & live rates")}
            value={notifValue()}
            valueTone={notifSettings()?.enabled ? "muted" : "warn"}
            chevron
            onPress={() => notifSheetOpen.set(true)} />
        </If>
      </Group>

      <SectionLabel title={tr("外观与语言", "Appearance & language")} />
      <Group>
        <GroupRow title={tr("外观", "Appearance")}>
          <Segmented
            testIDPrefix="appearance"
            value={appearance()}
            onChange={id => changeAppearance(id as "system" | "light" | "dark")}
            items={[
              { id: "system", label: tr("跟随系统", "System") },
              { id: "light", label: tr("浅色", "Light") },
              { id: "dark", label: tr("深色", "Dark") },
            ]} />
        </GroupRow>
        <GroupRow title={tr("语言", "Language")}>
          <Segmented
            testIDPrefix="language"
            value={language()}
            onChange={id => changeLanguage(id as "system" | "zh-Hans" | "en")}
            items={[
              { id: "system", label: tr("跟随系统", "System") },
              { id: "zh-Hans", label: "简体中文" },
              { id: "en", label: "English" },
            ]} />
        </GroupRow>
      </Group>

      <SectionLabel title={tr("诊断与关于", "Diagnostics & about")} />
      <Group>
        <GroupRow
          testID="open-logs"
          icon="logs"
          title={tr("诊断日志", "Diagnostic logs")}
          subtitle={tr("查看最近的连接与内核事件", "Review recent connection and engine events")}
          chevron
          onPress={() => openSubpage("logs")} />
        <If when={androidHost()}>
          <GroupRow
            testID="open-update"
            icon="shield"
            title={tr("关于与更新", "About & updates")}
            subtitle={tr(`当前版本 ${appUpdate()?.currentVersion ?? "—"} · 让连接简单一点。`, `Version ${appUpdate()?.currentVersion ?? "—"} · Connections, simplified.`)}
            trailing={() => <If when={!!updateBadge()}><Tag text={updateBadge()!.text} tone={updateBadge()!.tone} /></If>}
            chevron
            onPress={() => updateSheetOpen.set(true)}>
            <If when={appUpdate()?.phase === "downloading"}>
              <View style={{ gap: 4 }}>
                <Meter
                  value={Math.min(100, ((appUpdate()?.downloaded ?? 0) / Math.max(1, appUpdate()?.total ?? 0)) * 100)}
                  accessibilityLabel={tr("更新进度", "Update progress")}
                  trackStyle={{ height: 5, borderRadius: 3, backgroundColor: colors().border, overflow: "hidden" }}
                  indicatorStyle={{ height: 5, borderRadius: 3, backgroundColor: colors().accent }} />
                <Label text={`${bytes(appUpdate()?.downloaded ?? 0)} / ${(appUpdate()?.total ?? 0) > 0 ? bytes(appUpdate()?.total ?? 0) : tr("大小待确认", "Size unknown")}`} muted size={11} tabular />
              </View>
            </If>
          </GroupRow>
        </If>
        <If when={!androidHost()}>
          <GroupRow icon="shield" title="Gopurr" subtitle={tr("让连接简单一点。", "Connections, simplified.")} />
        </If>
      </Group>
    </Scroll>

    <If when={androidHost()}>
      <NotificationSheet />
      <UpdateSheet />
    </If>
  </View>;
}
