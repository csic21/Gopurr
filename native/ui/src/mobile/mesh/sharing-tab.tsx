import { Scroll, View } from "nsh";
import { tr } from "../../i18n";
import { colors } from "../../theme";
import { appendServicePreset, INBOUND_PRESETS } from "../../shared/mesh";
import { haptic } from "../platform";
import { showToast } from "../store";
import { Action, BottomSheet, confirmDialog, Empty, Field, Group, GroupRow, Label, Notice, Panel, SectionLabel, ToggleSwitch } from "../ui";
import { formatMeshTime, type MeshController } from "./state";

export function MeshSharingTab(p: { ctrl: MeshController }) {
  async function confirmClearHistory() {
    const confirmed = await confirmDialog({
      title: tr("清空本机访问记录？", "Clear local access history?"),
      description: tr("清空后无法恢复；已授权端口与封禁设备设置保留。", "Cleared history cannot be recovered. Authorized ports and blocked devices are retained."),
      confirmLabel: tr("清空记录", "Clear history"),
      destructive: true,
    });
    if (!confirmed || p.ctrl.isDisposed()) return;
    await p.ctrl.runAction("clearHistory");
    if (!p.ctrl.isDisposed()) { haptic("confirm"); showToast(tr("访问记录已清空", "Access history cleared")); }
  }

  return <Scroll testID="mesh-sharing-scroll" style={{ flex: 1 }} contentStyle={{ paddingHorizontal: 16, paddingBottom: 24, gap: 14 }} keyboardShouldPersistTaps="handled">
    <SectionLabel title={tr("本机入站访问", "Local inbound access")} />
    <If when={!p.ctrl.status()?.shieldsKnown}>
      <Notice
        tone="warn"
        text={tr("入站防护状态待确认，请刷新或强制关闭入站访问。", "Inbound protection state is unknown. Refresh or force-close inbound access.")}
      />
      <Group>
        <GroupRow
          icon="shield"
          iconColor={colors().warn}
          title={tr("入站状态待确认", "Inbound state unknown")}
          subtitle={p.ctrl.servicesText() || tr("尚未授权端口", "No authorized ports")}
        >
          <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
            <Action testID="mesh-services-edit" label={tr("授权端口", "Authorize ports")} disabled={p.ctrl.busy()} onPress={p.ctrl.openPortsSheet} />
            <Action testID="mesh-services-block" danger label={tr("关闭入站访问", "Close inbound access")} disabled={p.ctrl.busy()} onPress={() => void p.ctrl.runAction("block")} />
          </View>
        </GroupRow>
      </Group>
    </If>
    <If when={!!p.ctrl.status()?.shieldsKnown}>
      <Group>
        <GroupRow
          icon="shield"
          iconColor={p.ctrl.allowed() ? colors().success : colors().muted}
          title={tr("允许组网设备访问本机", "Allow inbound mesh access")}
          subtitle={p.ctrl.allowed()
            ? (p.ctrl.servicesText() ? tr(`已开放 · ${p.ctrl.servicesText()}`, `Open · ${p.ctrl.servicesText()}`) : tr("已开放", "Open"))
            : tr("入站访问已关闭；仍可主动访问其他设备", "Inbound access closed; outbound access remains available")}
          trailing={() => <ToggleSwitch
            testID="mesh-inbound-switch"
            checked={p.ctrl.allowed()}
            disabled={p.ctrl.busy()}
            label={tr("允许组网设备访问本机", "Allow inbound mesh access")}
            onChange={(next) => { if (next) p.ctrl.openPortsSheet(); else void p.ctrl.runAction("block"); }}
          />}
        />
        <GroupRow
          testID="mesh-services-edit"
          icon="server"
          title={tr("授权端口", "Authorized ports")}
          subtitle={p.ctrl.servicesText() || tr("尚未配置授权端口", "No authorized ports configured")}
          value={p.ctrl.allowed() ? tr("编辑", "Edit") : tr("配置", "Configure")}
          valueTone="accent"
          chevron
          disabled={p.ctrl.busy()}
          onPress={p.ctrl.openPortsSheet}
        />
      </Group>
    </If>
    <Label text={tr("授权只放行指定端口的组网流量，不会自动启动对应服务；本地代理端口不可开放。", "Authorization permits mesh traffic on explicit ports only and does not start services. Local proxy ports cannot be opened.")} muted size={11.5} />

    <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", paddingTop: 4 }}>
      <SectionLabel title={tr("访问记录", "Access history")} trailing={(p.ctrl.snap()?.visits ?? []).length ? String((p.ctrl.snap()?.visits ?? []).length) : undefined} />
      <If when={(p.ctrl.snap()?.visits ?? []).length > 0}>
        <Action testID="mesh-clear-history" quiet danger size="compact" label={tr("清空记录", "Clear history")} disabled={p.ctrl.busy()} onPress={() => void confirmClearHistory()} />
      </If>
    </View>
    <If when={(p.ctrl.snap()?.visits ?? []).length > 0}>
      <Group>
        <Each of={p.ctrl.snap()?.visits ?? []} key={(v) => `${v.key}-${v.firstSeen}`}>
          {(v) => {
            const peer = () => p.ctrl.devices().find((d) => d.id === v().deviceId);
            return <GroupRow
              title={v().device || v().remote || tr("未知设备", "Unknown device")}
              subtitle={[v().owner || v().login, v().protocol, `${v().remote} → ${v().local}`].filter(Boolean).join(" · ")}
              value={v().active ? tr("活跃", "Active") : formatMeshTime(v().lastSeen)}
              valueTone={v().active ? "success" : "muted"}
              chevron={!!peer()}
              onPress={peer() ? () => p.ctrl.openDeviceSheet(peer()!) : undefined}
            />;
          }}
        </Each>
      </Group>
    </If>
    <If when={(p.ctrl.snap()?.visits ?? []).length === 0}>
      <Panel>
        <Empty
          icon="activity"
          title={tr("暂无访问记录", "No access history")}
          description={tr("记录显示到本机的组网连接，不代表远程登录成功。", "Records show inbound mesh connections, not successful remote login.")}
        />
      </Panel>
    </If>
  </Scroll>;
}

export function MeshPortsSheet(p: { ctrl: MeshController }) {
  return <BottomSheet
    testID="mesh-ports-sheet"
    closeTestID="mesh-ports-sheet-close"
    open={p.ctrl.portsSheetOpen()}
    onClose={() => { p.ctrl.portsSheetOpen.set(false); p.ctrl.portsSheetError.set(""); }}
    scrollable
    title={tr("授权本机服务端口", "Authorize local service ports")}
    subtitle={tr("仅放行指定端口的组网流量，不会自动启动服务。", "Permits mesh traffic on explicit ports only; does not start services.")}
    error={p.ctrl.portsSheetError()}
    footer={() => <View style={{ flexDirection: "row", gap: 8, justifyContent: "flex-end", flexWrap: "wrap" }}>
      <Action label={tr("取消", "Cancel")} disabled={p.ctrl.busy()} onPress={() => { p.ctrl.portsSheetOpen.set(false); p.ctrl.portsSheetError.set(""); }} />
      <Action
        testID="mesh-services-open"
        primary
        label={tr("确认开放并保存", "Save & allow access")}
        disabled={p.ctrl.busy() || !p.ctrl.servicesDraft().trim()}
        onPress={() => void p.ctrl.openServices()}
      />
    </View>}>
    <View style={{ gap: 12 }}>
      <View style={{ gap: 6 }}>
        <Label text={tr("常用端口预设", "Quick port presets")} bold size={12} muted />
        <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
          <Each of={[...INBOUND_PRESETS]} key={(pr) => pr}>
            {(pr) => <Action
              size="compact"
              label={pr()}
              disabled={p.ctrl.busy()}
              onPress={() => {
                p.ctrl.servicesDirty.set(true);
                p.ctrl.servicesDraft.set(appendServicePreset(p.ctrl.servicesDraft(), pr()));
              }}
            />}
          </Each>
        </View>
      </View>
      <Field
        label={tr("授权端口", "Authorized ports")}
        testID="mesh-services-input"
        value={p.ctrl.servicesDraft()}
        onChange={(value) => { p.ctrl.servicesDirty.set(true); p.ctrl.servicesDraft.set(value); }}
        placeholder="8080/tcp, 5555/tcp"
        helper={tr("多个端口用逗号分隔（支持 tcp / udp）；本地代理保留端口不可开放。", "Separate ports with commas (tcp / udp). Reserved local proxy ports cannot be opened.")}
        disabled={p.ctrl.busy()}
      />
    </View>
  </BottomSheet>;
}
