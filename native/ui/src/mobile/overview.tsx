import { colorScheme, Image, Scroll, signal, Text, View } from "nsh";
import { colors } from "../theme";
import { tr } from "../i18n";
import {
  activeProfile, changeMode, connected, connecting, loaded, meshAvailable, meshTunnel,
  mutationBusy, navigate, openProxiesForGroup, openSubpage, profiles, reconnectVpn,
  refresh, selectedGroup, session, status, tasks, toggleEngine, vpnActive,
} from "./store";
import { androidHost, haptic } from "./platform";
import {
  Action, BottomSheet, bytes, compact, formatRateParts, formatUpdated, Group, GroupRow,
  Heading, Icon, IconButton, Label, Notice, Panel, PressableRow, RADIUS, Segmented,
  StatusPill, Tag, tint,
} from "./ui";
import type { Tone } from "./ui";
import { MeshGlanceCard } from "./mesh";
import { openAddProfileSheet, requestSwitchProfile } from "./profiles";
import logo from "../../assets/sidebar.png";

// Module-level sheet state survives appearance remounts.
const quickSwitchOpen = signal(false);
const overviewRefreshing = signal(false);

function stateLabel(): string {
  const hasProfile = !!activeProfile();
  const meshOnlyTunnel = meshTunnel() && !connected();
  switch (session()?.phase) {
    case "awaitingPermission": return tr("等待系统授权", "Waiting for VPN permission");
    case "connecting": return tr("正在连接…", "Connecting…");
    case "disconnecting": return tr("正在断开…", "Disconnecting…");
    case "failed": return tr("连接失败", "Connection failed");
    case "connected": return tr("设备 VPN 已连接", "Device VPN connected");
    case "idle":
      if (meshOnlyTunnel && hasProfile) return tr("代理未开启", "Proxy off");
      if (meshOnlyTunnel && !hasProfile) return tr("组网直连运行中", "Mesh direct active");
      return tr("尚未连接", "Disconnected");
  }
  return status()?.tun ? tr("设备 VPN 已连接", "Device VPN connected") : status()?.running ? tr("本地代理已运行", "Local proxy running") : tr("尚未连接", "Disconnected");
}

function stateTone(): Tone {
  const phase = session()?.phase;
  if (phase === "failed") return "danger";
  if (phase === "awaitingPermission" || phase === "connecting" || phase === "disconnecting") return "accent";
  if (connected() || status()?.running) return "success";
  if (meshTunnel() && !activeProfile()) return "success";
  return "muted";
}

export function connectionDisabled(): boolean {
  const hasProfile = !!activeProfile();
  if (!hasProfile && meshTunnel() && !connected()) return true;
  const canStart = hasProfile || meshAvailable();
  if (androidHost()) return session()?.phase === "disconnecting" || !!tasks().connection || (!connected() && !connecting() && (!canStart || mutationBusy()));
  return !!tasks().connection || (!connected() && (!canStart || mutationBusy()));
}

function connectionAction(): string {
  if (session()?.phase === "disconnecting") return tr("正在断开…", "Disconnecting…");
  if (androidHost() && connecting()) return tr("取消连接", "Cancel connection");
  if (tasks().connection) return tr("处理中…", "Working…");
  if (!activeProfile() && meshTunnel() && !connected()) return tr("组网直连运行中", "Mesh direct active");
  return status()?.vpnSupported
    ? connected() ? tr("断开连接", "Disconnect") : tr("连接 VPN", "Connect VPN")
    : connected() ? tr("停止本地代理", "Stop local proxy") : tr("启动本地代理", "Start local proxy");
}

export function Overview() {
  const hasProfile = () => !!activeProfile();
  const isMeshTunnelOnly = () => meshTunnel() && !connected();
  const primaryTitle = () => activeProfile()?.name
    ?? (meshAvailable()
      ? (isMeshTunnelOnly() ? tr("组网直连运行中", "Mesh direct active") : tr("组网直连模式", "Mesh direct mode"))
      : tr("先添加一个订阅", "Add your first profile"));

  const heroSubtitle = () => {
    if (connected() && status()?.vpnSupported) {
      return activeProfile()
        ? tr("设备流量按当前配置转发。", "Device traffic follows your active profile.")
        : tr("设备组网流量通过 VPN 直连转发。", "Device mesh traffic routes directly via VPN.");
    }
    if (isMeshTunnelOnly() && hasProfile()) {
      return tr("仅接管组网流量，点击下方按钮开启代理。", "Mesh tunnel active. Connect to enable proxy routing.");
    }
    if (isMeshTunnelOnly() && !hasProfile()) {
      return tr("组网直连隧道已运行，无需代理订阅。", "Mesh split-tunnel is running without a proxy profile.");
    }
    if (status()?.running && !status()?.vpnSupported) {
      return tr(`监听本机端口 ${status()?.mixedPort}`, `Listening locally on port ${status()?.mixedPort}`);
    }
    if (session()?.phase === "awaitingPermission") {
      return tr("请在系统弹窗中允许创建 VPN 连接。", "Allow VPN access in the system prompt.");
    }
    if (meshAvailable() && !hasProfile()) {
      return tr("已启用组网，可直接连接 VPN，无需代理订阅。", "Mesh is ready. Connect VPN directly without a proxy profile.");
    }
    if (!hasProfile()) {
      return tr("选择或导入订阅后即可启动连接。", "Import and select a profile to start.");
    }
    return status()?.vpnSupported
      ? tr("点击下方按钮连接设备 VPN。", "Tap below to connect device VPN.")
      : tr("本地代理运行不会自动接管设备流量。", "Starting the local proxy does not route device traffic automatically.");
  };

  const downParts = () => formatRateParts(status()?.traffic.down ?? 0);
  const upParts = () => formatRateParts(status()?.traffic.up ?? 0);
  const showRate = () => loaded() && !!status()?.running;
  const pullRefresh = () => {
    haptic("impact");
    overviewRefreshing.set(true);
    void refresh().finally(() => overviewRefreshing.set(false));
  };

  return <View style={{ flex: 1 }}>
    <If when={compact()}>
      <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", paddingHorizontal: 16, paddingTop: 10, paddingBottom: 6, gap: 8 }}>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 8, flex: 1, minWidth: 0 }}>
          <Image src={logo} style={{ width: 24, height: 24, objectFit: "contain", flexShrink: 0 }} />
          <Text role="header" style={{ fontSize: 22, fontWeight: "600", letterSpacing: -0.4, color: colors().text, numberOfLines: 1 }}>{tr("连接", "Connect")}</Text>
        </View>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 4, flexShrink: 0 }}>
          <StatusPill testID="overview-status-pill" label={stateLabel()} tone={stateTone()} />
          <IconButton testID="overview-refresh" icon="refresh" label={tr("刷新", "Refresh")} onPress={() => { haptic("selection"); void refresh(); }} />
        </View>
      </View>
    </If>
    <Scroll testID="overview-scroll" refreshing={overviewRefreshing()} onRefresh={pullRefresh} style={{ flex: 1 }} contentStyle={{ padding: 16, paddingTop: compact() ? 8 : 16, gap: 14 }}>
      <If when={!compact()}>
        <Heading title={tr("连接", "Connect")} action={() => <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
          <StatusPill testID="overview-status-pill" label={stateLabel()} tone={stateTone()} />
          <IconButton testID="overview-refresh" icon="refresh" label={tr("刷新", "Refresh")} onPress={() => { haptic("selection"); void refresh(); }} />
        </View>} />
      </If>

      <Panel accentLeft={connected() || !!status()?.running} accentColor={colors().success} gap={14}
        style={{ backgroundImage: connected() || status()?.running ? `radial-gradient(ellipse farthest-side at 0% 0%, ${tint(colors().success, colorScheme() === "dark" ? "16" : "10")}, transparent 70%)` : undefined }}>
        <View style={{ gap: 6 }}>
          <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
            <Label text={hasProfile() ? tr("当前配置", "Active profile") : tr("连接状态", "Connection")} muted size={12} bold />
            <If when={profiles().length > 0}>
              <PressableRow testID="overview-switch-profile" onPress={() => quickSwitchOpen.set(true)} disabled={mutationBusy()}
                style={{ flexDirection: "row", alignItems: "center", gap: 2, minHeight: 36, paddingHorizontal: 8, borderRadius: 8 }}
                hitSlop={{ top: 4, bottom: 4, left: 4, right: 4 }}
                hoverStyle={{ backgroundColor: colors().hover }} activeStyle={{ opacity: 0.7 }} disabledStyle={{ opacity: 0.4 }}>
                <Text style={{ fontSize: 12.5, fontWeight: "500", color: colors().accent }}>{tr("切换", "Switch")}</Text>
                <Icon name="chevronRight" size={14} color={colors().accent} />
              </PressableRow>
            </If>
          </View>
          <Text style={{ fontSize: 21, fontWeight: "600", letterSpacing: -0.3, color: colors().text, numberOfLines: 2 }}>{primaryTitle()}</Text>
          <Label text={heroSubtitle()} muted size={12.5} />
        </View>

        <If when={!!status()?.running && !!selectedGroup()}>
          <PressableRow testID="overview-current-node" onPress={() => openProxiesForGroup(selectedGroup()?.name)}
            style={{
              flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 10,
              minHeight: 44, paddingHorizontal: 12, paddingVertical: 8,
              borderRadius: RADIUS.control, backgroundColor: colors().bg,
            }}
            hoverStyle={{ backgroundColor: colors().hover }} activeStyle={{ opacity: 0.8 }} focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent }}>
            <View style={{ flexDirection: "row", alignItems: "center", gap: 8, flex: 1, minWidth: 0 }}>
              <Icon name="proxies" size={15} color={colors().accent} />
              <Text style={{ flex: 1, fontSize: 13, fontWeight: "500", color: colors().text, numberOfLines: 1, textOverflow: "ellipsis" }}>
                {`${selectedGroup()?.name} · ${selectedGroup()?.now}`}
              </Text>
            </View>
            <View style={{ flexDirection: "row", alignItems: "center", gap: 2, flexShrink: 0 }}>
              <Text style={{ fontSize: 12, color: colors().muted }}>{tr("节点", "Nodes")}</Text>
              <Icon name="chevronRight" size={14} color={colors().faint} />
            </View>
          </PressableRow>
        </If>

        <Action testID="toggle-engine" primary full size="large" icon="power" label={connectionAction()} onPress={toggleEngine} disabled={connectionDisabled()} />

        <If when={!!status()?.reconnectRequired}>
          <Notice
            testID="reconnect-required"
            tone="warn"
            text={tr("节点或订阅配置已更新，重新连接后生效。", "Configuration updated. Reconnect to apply.")}
            action={() => <If when={connected() || !!status()?.running}>
              <Action testID="overview-reconnect-btn" size="compact" label={tr("重新连接", "Reconnect")} disabled={connectionDisabled()} onPress={() => void reconnectVpn()} />
            </If>} />
        </If>

        <Segmented
          testIDPrefix="mode"
          value={status()?.mode ?? "rule"}
          disabled={!status()?.running || mutationBusy()}
          onChange={id => void changeMode(id as "rule" | "global" | "direct")}
          items={[
            { id: "rule", label: tr("规则", "Rule") },
            { id: "global", label: tr("全局", "Global") },
            { id: "direct", label: tr("直连", "Direct") },
          ]} />
        <If when={!status()?.vpnSupported && !!status()?.running}>
          <Label text={tr("本地代理运行不会自动接管设备流量。", "Starting the local proxy does not route device traffic automatically.")} muted size={12} />
        </If>
      </Panel>

      <Panel gap={12}>
        <View style={{ flexDirection: "row", gap: 16 }}>
          <View style={{ flex: 1, gap: 4 }}>
            <View style={{ flexDirection: "row", alignItems: "center", gap: 4 }}>
              <Icon name="arrowDown" size={13} color={colors().down} />
              <Label text={tr("下载", "Download")} muted size={12} />
            </View>
            <If when={showRate()}>
              <View style={{ flexDirection: "row", alignItems: "baseline", gap: 4 }}>
                <Text style={{ color: colors().down, fontSize: 26, fontWeight: "600", fontVariant: "tabular-nums" }}>{downParts().num}</Text>
                <Text style={{ color: colors().down, fontSize: 12, fontWeight: "500" }}>{downParts().unit}</Text>
              </View>
            </If>
            <If when={!showRate()}>
              <Text style={{ color: colors().muted, fontSize: 24, fontWeight: "600" }}>—</Text>
            </If>
          </View>
          <View style={{ flex: 1, gap: 4 }}>
            <View style={{ flexDirection: "row", alignItems: "center", gap: 4 }}>
              <Icon name="arrowUp" size={13} color={colors().up} />
              <Label text={tr("上传", "Upload")} muted size={12} />
            </View>
            <If when={showRate()}>
              <View style={{ flexDirection: "row", alignItems: "baseline", gap: 4 }}>
                <Text style={{ color: colors().up, fontSize: 26, fontWeight: "600", fontVariant: "tabular-nums" }}>{upParts().num}</Text>
                <Text style={{ color: colors().up, fontSize: 12, fontWeight: "500" }}>{upParts().unit}</Text>
              </View>
            </If>
            <If when={!showRate()}>
              <Text style={{ color: colors().muted, fontSize: 24, fontWeight: "600" }}>—</Text>
            </If>
          </View>
        </View>
        <View style={{ height: 1, backgroundColor: colors().border }} />
        <View style={{ flexDirection: "row", gap: 12 }}>
          <View style={{ flex: 1, gap: 2 }}>
            <Label text={tr("当前连接", "Connections")} faint size={11} />
            <Label text={String(status()?.traffic.connections ?? 0)} bold size={14} tabular />
          </View>
          <View style={{ flex: 1, gap: 2 }}>
            <Label text={tr("累计下载", "Downloaded")} faint size={11} />
            <Label text={bytes(status()?.traffic.downTotal ?? 0)} bold size={14} tabular />
          </View>
          <View style={{ flex: 1, gap: 2 }}>
            <Label text={tr("累计上传", "Uploaded")} faint size={11} />
            <Label text={bytes(status()?.traffic.upTotal ?? 0)} bold size={14} tabular />
          </View>
        </View>
      </Panel>

      <MeshGlanceCard onOpen={() => openSubpage("mesh")} />

      <If when={!profiles().length && loaded()}>
        <Action testID="overview-add-profile" label={tr("添加订阅", "Add profile")} primary={!meshAvailable()} full onPress={() => { navigate("profiles"); openAddProfileSheet(); }} />
      </If>
    </Scroll>

    <BottomSheet
      testID="quick-switch-sheet"
      open={quickSwitchOpen()}
      onClose={() => quickSwitchOpen.set(false)}
      title={tr("切换配置", "Switch profile")}
      subtitle={vpnActive() ? tr("当前已连接 VPN，切换将先断开再重新连接。", "VPN is active. Switching disconnects first, then reconnects.") : tr("选择本次连接使用的配置。", "Choose the profile for your connection.")}
      scrollable>
      <Group>
        <Each of={[...profiles()].sort((a, b) => Number(b.active) - Number(a.active))} key={p => p.id}>{p => <GroupRow
          testID={`quick-profile-${p().id}`}
          title={p().name}
          subtitle={[p().kind === "file" || p().kind === "local" ? tr("本地配置", "Local profile") : p().source, formatUpdated(p().updated)].filter(Boolean).join(" · ")}
          trailing={() => <If when={p().active}><Tag text={status()?.running ? tr("使用中", "Active") : tr("已选择", "Selected")} tone={status()?.running ? "success" : "accent"} /></If>}
          chevron={!p().active}
          disabled={p().active || mutationBusy()}
          onPress={() => {
            const target = p();
            quickSwitchOpen.set(false);
            void requestSwitchProfile(target);
          }} />}</Each>
      </Group>
      <Action quiet full label={tr("管理全部订阅", "Manage all profiles")} disabled={false} onPress={() => { quickSwitchOpen.set(false); navigate("profiles"); }} />
    </BottomSheet>
  </View>;
}
