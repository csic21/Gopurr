import { List, Text, View } from "nsh";
import { tr } from "../../i18n";
import { colors } from "../../theme";
import { deviceIP, formatPathShort, PROBE_PRESETS, type MeshDevice } from "../../shared/mesh";
import { androidHost, haptic } from "../platform";
import { awaitingMeshPermission } from "../store";
import {
  Action, BottomSheet, CardFrame, confirmDialog, Empty, Group, GroupRow,
  Icon, Label, Notice, PressableRow, SearchField, SectionLabel, StatusDot,
  StatusPill, Tag, TextInput, tint,
} from "../ui";
import { formatMeshTime, type MeshController } from "./state";

function SetupGuide(p: { ctrl: MeshController }) {
  const step1Done = () => !!p.ctrl.status()?.running;
  const step1Waiting = () =>
    !!p.ctrl.status()?.authURL ||
    p.ctrl.status()?.state === "NeedsLogin" ||
    p.ctrl.status()?.state === "NeedsMachineAuth" ||
    !!p.ctrl.snap()?.busy ||
    p.ctrl.status()?.state === "Starting";
  return <View class="px-4 py-3 gap-3">
    <Group>
      <GroupRow
        icon="network"
        iconColor={step1Done() ? colors().success : step1Waiting() ? colors().accent : colors().muted}
        title={tr("1 · 连接并授权 Tailscale 账号", "1 · Connect and sign in to Tailscale")}
        subtitle={
          p.ctrl.status()?.state === "NeedsMachineAuth"
            ? tr("正在等待网络管理员审批此设备，批准后自动上线。", "Waiting for your tailnet administrator to approve this device.")
            : !!p.ctrl.status()?.authURL || p.ctrl.status()?.state === "NeedsLogin"
              ? tr("请在浏览器完成账号授权，返回应用后自动连接。", "Finish signing in via your browser. Status updates automatically.")
              : tr("点击上方「连接组网」，用官方账号加入私有设备网络。", "Tap Connect mesh above to sign in with your official account and join your private tailnet.")
        }
        value={step1Done() ? tr("已完成", "Done") : step1Waiting() ? tr("进行中", "Active") : undefined}
        valueTone={step1Done() ? "success" : "accent"}
      >
        <If when={!!p.ctrl.status()?.authURL}>
          <View class="flex-row gap-2 flex-wrap">
            <Action testID="mesh-copy-auth-url" size="compact" label={tr("复制登录链接", "Copy sign-in URL")} disabled={p.ctrl.working()} onPress={() => void p.ctrl.copyAuthURL()} />
          </View>
        </If>
      </GroupRow>
      <GroupRow
        icon="route"
        iconColor={p.ctrl.snap()?.accessReady ? colors().success : awaitingMeshPermission() ? colors().warn : colors().muted}
        title={tr("2 · 自动启用设备组网路由", "2 · Automatic device mesh routing")}
        subtitle={
          androidHost()
            ? tr("未开代理时自动拉起仅组网隧道，仅转发组网虚拟 IP；首次使用可能请求系统 VPN 权限。", "Starts a mesh-only tunnel automatically when proxy is off; first use may request VPN permission.")
            : tr("切到直连或不开代理均不影响组网；启动本地代理即可转发设备组网流量。", "Works in Direct mode or without a proxy profile once local routing runs.")
        }
      />
      <GroupRow
        icon="shield"
        title={tr("3 · 默认保护本机入站访问", "3 · Inbound access closed by default")}
        subtitle={tr("首次连接自动关闭入站端口，仍可主动访问其他设备；需要共享本机服务时前往「本机共享」授权端口。", "Inbound ports stay closed on first connect while outbound access works. Authorize explicit ports in Sharing when needed.")}
      />
    </Group>
  </View>;
}

export function MeshDevicesTab(p: { ctrl: MeshController }) {
  return <View class="flex-1 min-h-0">
    <If when={p.ctrl.devices().length > 0}>
      <View class="px-4 pb-[10px]">
        <SearchField
          testID="mesh-device-search"
          value={p.ctrl.search()}
          onChange={(v) => p.ctrl.search.set(v)}
          placeholder={tr("搜索设备、账号、系统或 IP", "Search devices, account, OS, or IP")}
        />
      </View>
    </If>
    <List
      testID="mesh-device-list"
      each={p.ctrl.filtered()}
      keyExtractor={(d) => d.id}
      refreshing={p.ctrl.working()}
      onRefresh={() => { haptic("impact"); void p.ctrl.runAction("refresh"); }}
      class="flex-1"
      empty={
        !p.ctrl.status()?.running && !p.ctrl.devices().length
          ? <SetupGuide ctrl={p.ctrl} />
          : !p.ctrl.devices().length
            ? <Empty
                icon="network"
                title={tr("暂无可显示的设备", "No devices to display")}
                description={tr("同一网络中有权限查看的设备会显示在这里。", "Authorized devices in your tailnet appear here.")}
              />
            : <Empty
                icon="search"
                title={tr("没有匹配的设备", "No matching devices")}
                description={tr("换个关键词，或清除搜索条件。", "Try another keyword or reset the filter.")}
                action={() => <If when={!!p.ctrl.search().trim()}><Action label={tr("重置筛选", "Reset filter")} disabled={false} onPress={() => p.ctrl.search.set("")} /></If>}
              />
      }>
      {(d) => {
        const isSelf = () => d().id === p.ctrl.status()?.self?.id;
        const ip = () => deviceIP(d());
        const blockedDevice = () => p.ctrl.isBlocked(d().id);
        const meta = () => [ip() || "—", d().os, formatPathShort(d().path)].filter(Boolean).join(" · ");
        return <View class="px-4 pb-2">
          <CardFrame radius={12}>
            <View class="flex-row items-center min-h-[64px] rounded-[12px] border border-card-border bg-surface overflow-hidden">
              <PressableRow
                testID={`mesh-device-${d().id}`}
                onPress={() => p.ctrl.openDeviceSheet(d())}
                class="flex-1 min-h-[64px] hover:bg-hover active:opacity-[0.82] focus-visible:outline-2 focus-visible:outline-accent">
                <View android={{ ripple: { color: tint(colors().accent, "1a") } }} class="flex-1 min-h-[64px] flex-row items-center gap-3 pl-[14px] pr-[6px] py-[10px]">
                  <StatusDot tone={blockedDevice() ? "danger" : d().online ? "success" : "muted"} size={8} />
                  <View class="flex-1 min-w-0 gap-[3px]">
                    <View class="flex-row items-center gap-[6px]">
                      <Text class="text-[14px] font-semibold text-text truncate shrink">{d().name}</Text>
                      <If when={isSelf()}><Tag text={tr("本机", "This device")} tone="accent" /></If>
                      <If when={blockedDevice()}><Tag text={tr("已封禁", "Blocked")} tone="danger" /></If>
                    </View>
                    <Text class="text-[12px] text-muted tabular-nums truncate">{meta()}</Text>
                  </View>
                </View>
              </PressableRow>
              <View class="flex-row items-center pr-2 gap-[2px] shrink-0">
                <Action testID={`mesh-copy-${d().id}`} quiet size="compact" label={tr("复制 IP", "Copy IP")} disabled={!ip()} onPress={() => void p.ctrl.copyIP(ip())} />
                <Icon name="chevronRight" size={16} color={colors().faint} />
              </View>
            </View>
          </CardFrame>
        </View>;
      }}
    </List>
  </View>;
}

export function MeshDeviceSheet(p: { ctrl: MeshController }) {
  async function confirmToggleBlock(device: MeshDevice, nextBlocked: boolean) {
    if (nextBlocked) {
      const confirmed = await confirmDialog({
        title: tr("封禁此设备？", "Block this device?"),
        description: tr(
          `将仅在本机阻止「${device.name}」的组网通信，不会将其移出 Tailscale 网络。`,
          `Blocks mesh traffic with "${device.name}" on this device only. It remains in your tailnet.`,
        ),
        confirmLabel: tr("封禁设备", "Block device"),
        destructive: true,
      });
      if (!confirmed || p.ctrl.isDisposed()) return;
    }
    await p.ctrl.toggleBlock(device.id, nextBlocked, true);
  }

  return <BottomSheet
    testID="mesh-device-sheet"
    closeTestID="mesh-device-sheet-close"
    open={!!p.ctrl.selectedDevice()}
    onClose={() => { p.ctrl.selectedDeviceId.set(""); p.ctrl.deviceSheetError.set(""); }}
    scrollable
    title={p.ctrl.selectedDevice()?.name ?? tr("设备详情", "Device details")}
    subtitle={[p.ctrl.selectedDevice()?.owner || p.ctrl.selectedDevice()?.login, deviceIP(p.ctrl.selectedDevice() ?? undefined)].filter(Boolean).join(" · ")}
    error={p.ctrl.deviceSheetError()}>
    <If when={!!p.ctrl.selectedDevice()}>
      <View class="gap-[14px]">
        <View class="flex-row items-center justify-between gap-2">
          <View class="flex-row items-center gap-[6px]">
            <StatusPill
              label={p.ctrl.selBlocked() ? tr("已封禁", "Blocked") : p.ctrl.selectedDevice()?.online ? tr("在线", "Online") : tr("离线", "Offline")}
              tone={p.ctrl.selBlocked() ? "danger" : p.ctrl.selectedDevice()?.online ? "success" : "muted"}
            />
            <If when={p.ctrl.selIsSelf()}><Tag text={tr("本机", "This device")} tone="accent" /></If>
          </View>
          <Action testID={`mesh-sheet-copy-${p.ctrl.selectedDevice()?.id ?? ""}`} size="compact" label={tr("复制 IP", "Copy IP")} disabled={!p.ctrl.selIP()} onPress={() => void p.ctrl.copyIP(p.ctrl.selIP())} />
        </View>

        <If when={!p.ctrl.selIsSelf()}>
          <View class="gap-[10px]">
            <SectionLabel title={tr("端口连通性检测", "Port reachability check")} />
            <View class="flex-row gap-2 flex-wrap">
              <Each of={[...PROBE_PRESETS]} key={(pr) => pr.port}>
                {(pr) => {
                  const active = () => p.ctrl.selPort().trim() === pr().port;
                  return <PressableRow
                    disabled={!!p.ctrl.probing()[p.ctrl.selectedDevice()?.id ?? ""]}
                    hitSlop={{ top: 4, bottom: 4, left: 4, right: 4 }}
                    onPress={() => {
                      const dev = p.ctrl.selectedDevice();
                      if (!dev) return;
                      p.ctrl.deviceSheetError.set("");
                      p.ctrl.probePorts.set({ ...p.ctrl.probePorts(), [dev.id]: pr().port });
                    }}
                    class={`min-h-[36px] px-3 py-[6px] rounded-[10px] items-center justify-center border hover:bg-hover active:opacity-80 focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-40 ${active() ? "border-accent" : "bg-bg border-border"}`}
                    style={active() ? { backgroundColor: tint(colors().accent, "18") } : undefined}>
                    <Text class={`text-[12.5px] tabular-nums ${active() ? "font-semibold text-accent" : "font-medium text-text"}`}>{pr().label}</Text>
                  </PressableRow>;
                }}
              </Each>
            </View>
            <View class="gap-[6px]">
              <Label text={tr("目标端口", "Target port")} bold size={12} muted />
              <TextInput
                testID={`mesh-probe-port-${p.ctrl.selectedDevice()?.id ?? ""}`}
                value={p.ctrl.selPort()}
                onChange={({ value }) => {
                  const dev = p.ctrl.selectedDevice();
                  if (dev) p.ctrl.probePorts.set({ ...p.ctrl.probePorts(), [dev.id]: value });
                }}
                placeholder="22"
                keyboardType="number-pad"
                autoCapitalize="none"
                autoCorrect={false}
                autoComplete="off"
                accessibilityLabel={tr("检测端口", "Probe port")}
                class="min-h-[44px] px-3 py-[10px] border border-border rounded-[10px] text-text text-[14px] tabular-nums bg-bg focus:border-accent"
                style={{ placeholderColor: colors().faint }}
              />
            </View>
            <View class="flex-row gap-2 flex-wrap">
              <Action
                testID={`mesh-probe-${p.ctrl.selectedDevice()?.id ?? ""}`}
                primary
                label={p.ctrl.probing()[p.ctrl.selectedDevice()?.id ?? ""] ? tr("检测中…", "Probing…") : tr("检测连通性", "Check port")}
                disabled={!!p.ctrl.probing()[p.ctrl.selectedDevice()?.id ?? ""] || !p.ctrl.status()?.running || !p.ctrl.selectedDevice()?.online || p.ctrl.selBlocked()}
                onPress={() => { const dev = p.ctrl.selectedDevice(); if (dev) void p.ctrl.probeDevice(dev); }}
              />
              <Action
                testID={`mesh-copy-addr-${p.ctrl.selectedDevice()?.id ?? ""}`}
                label={tr("复制 IP:端口", "Copy IP:port")}
                disabled={!p.ctrl.selIP() || !p.ctrl.selPort().trim()}
                onPress={() => void p.ctrl.copyAddress(p.ctrl.selIP(), p.ctrl.selPort().trim())}
              />
            </View>
            <If when={!!p.ctrl.selProbe()}>
              <Notice
                testID={`mesh-probe-result-${p.ctrl.selectedDevice()?.id ?? ""}`}
                tone={p.ctrl.selProbeTone()}
                text={`${p.ctrl.selProbe()?.port ? `${p.ctrl.selProbe()?.port}: ` : ""}${p.ctrl.selProbe()?.message || p.ctrl.selProbe()?.state || ""}`}
              />
            </If>
          </View>
        </If>

        <View class="gap-2">
          <SectionLabel title={tr("设备信息", "Device details")} />
          <Group>
            <GroupRow
              title={tr("虚拟 IP", "Mesh IP")}
              subtitle={(p.ctrl.selectedDevice()?.ips ?? []).join("\n") || "—"}
              value={p.ctrl.selIP() ? tr("复制", "Copy") : undefined}
              valueTone="accent"
              onPress={p.ctrl.selIP() ? () => void p.ctrl.copyIP(p.ctrl.selIP()) : undefined}
            />
            <GroupRow title="DNS" subtitle={p.ctrl.selectedDevice()?.dnsName || "—"} />
            <GroupRow title={tr("账号", "Account")} subtitle={p.ctrl.selectedDevice()?.owner || p.ctrl.selectedDevice()?.login || "—"} />
            <GroupRow title={tr("系统", "OS")} subtitle={p.ctrl.selectedDevice()?.os || "—"} />
            <GroupRow title={tr("连接路径", "Connection path")} subtitle={formatPathShort(p.ctrl.selectedDevice()?.path) || "—"} />
            <GroupRow title={tr("最近在线", "Last seen")} subtitle={formatMeshTime(p.ctrl.selectedDevice()?.lastSeen)} />
            <If when={(p.ctrl.selectedDevice()?.tags ?? []).length > 0}>
              <GroupRow title={tr("标签", "Tags")} subtitle={(p.ctrl.selectedDevice()?.tags ?? []).join(", ")} />
            </If>
          </Group>
        </View>

        <If when={!p.ctrl.selIsSelf()}>
          <Action
            testID={`mesh-block-${p.ctrl.selectedDevice()?.id ?? ""}`}
            full
            danger={!p.ctrl.selBlocked()}
            label={p.ctrl.selBlocked() ? tr("解除封禁", "Unblock device") : tr("封禁此设备", "Block device")}
            disabled={p.ctrl.busy()}
            onPress={() => { const dev = p.ctrl.selectedDevice(); if (dev) void confirmToggleBlock(dev, !p.ctrl.selBlocked()); }}
          />
        </If>
      </View>
    </If>
  </BottomSheet>;
}
