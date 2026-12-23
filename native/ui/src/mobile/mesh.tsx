import { Text, View } from "nsh";
import { tr } from "../i18n";
import { colors } from "../theme";
import { androidHost, haptic } from "./platform";
import { awaitingMeshPermission, connected, meshTunnel, status as engineStatus } from "./store";
import {
  Action, Group, GroupRow, IconButton, Notice, Panel, PressableRow,
  Segmented, StatusPill, SubpageHeader, Tag,
} from "./ui";
import type { Tone } from "./ui";
import { createMeshController, type MeshTab } from "./mesh/state";
import { MeshDeviceSheet, MeshDevicesTab } from "./mesh/devices-tab";
import { MeshClipboardTab } from "./mesh/clipboard-tab";
import { MeshPortsSheet, MeshSharingTab } from "./mesh/sharing-tab";
import { MeshSettingsTab } from "./mesh/settings-tab";

export type {
  ClipboardPeer,
  ClipboardPermissions,
  ClipboardStatus,
  MeshDevice,
  MeshProbeResult,
  MeshService,
  MeshSnapshot,
  MeshVisit,
  PendingClipboardFile,
} from "../shared/mesh";

export function MeshGlanceCard(props: { onOpen: () => void }) {
  const mesh = () => engineStatus()?.mesh;

  const tone = (): Tone => {
    const m = mesh();
    if (awaitingMeshPermission()) return "warn";
    if (m?.error && !m?.running) return "danger";
    if (m?.state === "NeedsLogin" || !!m?.authURL) return "accent";
    if (m?.state === "NeedsMachineAuth") return "warn";
    if (m?.state === "Starting") return "accent";
    if (m?.running) {
      if (m.error) return "warn";
      if (connected() || meshTunnel() || m.accessReady) return "success";
      return "warn";
    }
    return "muted";
  };

  const iconColor = () => {
    const t = tone();
    if (t === "success") return colors().success;
    if (t === "warn") return colors().warn;
    if (t === "danger") return colors().danger;
    if (t === "accent") return colors().accent;
    return colors().muted;
  };

  const badge = () => {
    const m = mesh();
    if (awaitingMeshPermission()) return tr("待授权", "Permission");
    if (m?.error && !m?.running) return tr("异常", "Error");
    if (m?.state === "NeedsLogin" || !!m?.authURL) return tr("去登录", "Sign in");
    if (m?.state === "NeedsMachineAuth") return tr("待审批", "Approval");
    if (m?.state === "Starting") return tr("连接中", "Connecting");
    if (m?.running) {
      if (connected() || meshTunnel() || m.accessReady) return tr("已连接", "Connected");
      return tr("待路由", "Pending");
    }
    return tr("未连接", "Disconnected");
  };

  const subtitle = () => {
    const m = mesh();
    if (awaitingMeshPermission()) {
      return tr("等待授予组网 VPN 权限以启用设备互通", "Waiting for mesh VPN permission to route device traffic");
    }
    if (m?.error && !m?.running) return m.error;
    if (m?.state === "NeedsLogin" || !!m?.authURL) {
      return tr("等待浏览器授权登录 Tailscale", "Waiting for Tailscale browser sign-in");
    }
    if (m?.state === "NeedsMachineAuth") {
      return tr("等待网络管理员审批此设备", "Waiting for tailnet administrator approval");
    }
    if (m?.state === "Starting") {
      return tr("正在连接 Tailscale 组网…", "Connecting to Tailscale mesh…");
    }
    if (m?.running) {
      const identity = m.selfIP || m.tailnet || "Tailscale";
      const peers = m.peerCount > 0 ? tr(`${m.peerCount} 台设备`, `${m.peerCount} peers`) : "";
      const routeText = m.error
        ? m.error
        : connected()
          ? tr("经 VPN 协同路由", "Routed with active VPN")
          : meshTunnel()
            ? tr("仅接管组网流量", "Mesh traffic only")
            : m.accessReady
              ? tr("组网路由已就绪", "Mesh routing ready")
              : tr("路由未就绪，点此查看", "Routing not ready, tap to view");
      return [identity, peers, routeText].filter(Boolean).join(" · ");
    }
    return tr("互联自己的设备，独立于代理", "Connect your own devices, independent of proxy");
  };

  return <Group>
    <GroupRow
      testID="overview-mesh-card"
      icon="network"
      iconColor={iconColor()}
      title={tr("设备组网", "Mesh")}
      subtitle={subtitle()}
      value={badge()}
      valueTone={tone()}
      chevron
      onPress={props.onOpen}
    />
  </Group>;
}

export function MeshPage(props: { onBack: () => void }) {
  const ctrl = createMeshController(props.onBack);

  return <View style={{ flex: 1, minHeight: 0, backgroundColor: colors().bg }}>
    <SubpageHeader
      title={tr("组网", "Mesh")}
      onBack={ctrl.goBack}
      backTestID="mesh-back"
      action={() => <IconButton testID="mesh-refresh" icon="refresh" label={tr("刷新", "Refresh")} disabled={ctrl.working()} onPress={() => { haptic("impact"); void ctrl.runAction("refresh"); }} />}
    />

    <View style={{ paddingHorizontal: 16, paddingTop: 12, paddingBottom: 10, gap: 10 }}>
      <Panel padding={14} gap={10}>
        <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
          <StatusPill testID="mesh-status-pill" label={ctrl.connectionStatusText()} tone={ctrl.connectionStatusTone()} />
          <View style={{ flexDirection: "row", alignItems: "center", gap: 6, flexShrink: 0 }}>
            <If when={!ctrl.status()?.running && !ctrl.snap()?.busy && !ctrl.status()?.authURL}>
              <Action testID="mesh-connect" primary size="compact" label={tr("连接组网", "Connect mesh")} disabled={ctrl.working()} onPress={() => void ctrl.beginConnect()} />
            </If>
            <If when={!!ctrl.status()?.authURL}>
              <Action testID="mesh-login" primary={!ctrl.status()?.running} size="compact" label={tr("浏览器登录", "Sign in via browser")} disabled={ctrl.working()} onPress={() => void ctrl.openLogin()} />
            </If>
            <If when={!!ctrl.status()?.running || !!ctrl.snap()?.busy || !!ctrl.status()?.authURL}>
              <Action testID="mesh-disconnect" size="compact" label={ctrl.status()?.running ? tr("断开", "Disconnect") : tr("取消", "Cancel")} onPress={() => { haptic("impact"); void ctrl.runAction("disconnect"); }} />
            </If>
          </View>
        </View>

        <If when={!!ctrl.status()?.self?.name || !!ctrl.selfIdentity()}>
          <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
            <PressableRow
              testID="mesh-copy-self"
              disabled={!ctrl.selfIP()}
              onPress={() => void ctrl.copyIP(ctrl.selfIP())}
              style={{ flex: 1, minWidth: 0, minHeight: 36, justifyContent: "center", borderRadius: 8 }}
              hitSlop={{ top: 4, bottom: 4, left: 4, right: 4 }}
              hoverStyle={{ backgroundColor: colors().hover }}
              activeStyle={{ opacity: 0.75 }}>
              <View style={{ gap: 2 }}>
                <If when={!!ctrl.status()?.self?.name}>
                  <Text style={{ fontSize: 15, fontWeight: "600", color: colors().text, numberOfLines: 1, textOverflow: "ellipsis" }}>{ctrl.status()!.self.name}</Text>
                </If>
                <If when={!!ctrl.selfIdentity()}>
                  <Text style={{ fontSize: 12, color: colors().muted, fontVariant: "tabular-nums", numberOfLines: 1, textOverflow: "ellipsis" }}>{ctrl.selfIdentity()}</Text>
                </If>
              </View>
            </PressableRow>
            <If when={!!ctrl.routeTag()}>
              <Tag text={ctrl.routeTag()!.label} tone={ctrl.routeTag()!.tone} />
            </If>
          </View>
        </If>
      </Panel>

      <If when={!!ctrl.combinedError()}>
        <Notice
          testID="mesh-error"
          tone="danger"
          text={ctrl.combinedError()}
          action={ctrl.meshError() ? () => <Action quiet size="compact" label={tr("关闭", "Dismiss")} disabled={false} onPress={() => ctrl.meshError.set("")} /> : undefined}
        />
      </If>

      <If when={!ctrl.combinedError() && !!ctrl.fallbackAuthNotice()}>
        <Notice
          testID="mesh-auth-fallback"
          tone="info"
          text={ctrl.fallbackAuthNotice()}
          action={() => <Action quiet size="compact" label={tr("关闭", "Dismiss")} disabled={false} onPress={() => ctrl.fallbackAuthNotice.set("")} />}
        />
      </If>

      <If when={!ctrl.combinedError() && awaitingMeshPermission()}>
        <Notice
          testID="mesh-permission-notice"
          tone="warn"
          text={tr("系统正在请求 VPN 权限，用于仅转发组网设备 IP（不接管普通上网）。", "Waiting for system VPN permission to route mesh IPs only (proxy stays off).")}
        />
      </If>

      <If when={!ctrl.combinedError() && !awaitingMeshPermission() && !!ctrl.status()?.running && !ctrl.snap()?.accessReady}>
        <Notice
          testID="mesh-route-notice"
          tone={androidHost() ? "warn" : "info"}
          text={androidHost()
            ? tr("组网已连，但设备路由尚未就绪。可重新请求 VPN 权限，或检查应用范围设置。", "Mesh connected, but device routing is not ready. Retry VPN permission or check App scope.")
            : tr("组网已连；在连接页启动本地代理后可转发设备组网流量。", "Mesh connected. Start the local proxy from Connect to route mesh traffic.")}
          action={androidHost() ? () => <Action testID="mesh-retry-route" size="compact" label={tr("重试路由", "Retry route")} disabled={ctrl.working()} onPress={() => { haptic("impact"); void ctrl.runAction("refresh"); }} /> : undefined}
        />
      </If>

      <Segmented items={ctrl.tabItems()} value={ctrl.tab()} onChange={(id) => ctrl.tab.set(id as MeshTab)} />
    </View>

    <If when={ctrl.tab() === "devices"}><MeshDevicesTab ctrl={ctrl} /></If>
    <If when={ctrl.tab() === "clipboard"}><MeshClipboardTab ctrl={ctrl} /></If>
    <If when={ctrl.tab() === "sharing"}><MeshSharingTab ctrl={ctrl} /></If>
    <If when={ctrl.tab() === "settings"}><MeshSettingsTab ctrl={ctrl} /></If>

    <MeshDeviceSheet ctrl={ctrl} />
    <MeshPortsSheet ctrl={ctrl} />
  </View>;
}
