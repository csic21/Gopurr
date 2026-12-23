import { Scroll } from "nsh";
import { tr } from "../../i18n";
import { deviceIP } from "../../shared/mesh";
import { Action, Group, GroupRow, Notice, SectionLabel, ToggleSwitch } from "../ui";
import type { MeshController } from "./state";

export function MeshSettingsTab(p: { ctrl: MeshController }) {
  return <Scroll testID="mesh-settings-scroll" style={{ flex: 1 }} contentStyle={{ paddingHorizontal: 16, paddingBottom: 24, gap: 14 }}>
    <SectionLabel title={tr("连接行为", "Connection behavior")} />
    <Group>
      <GroupRow
        icon="power"
        title={tr("启动时自动连接组网", "Connect mesh on startup")}
        subtitle={tr("使用已保存授权在启动时重连，不自动开放入站端口", "Reconnect on startup using saved credentials; inbound ports remain closed")}
        trailing={() => <ToggleSwitch
          testID="mesh-autoconnect"
          checked={!!p.ctrl.snap()?.autoConnect}
          disabled={p.ctrl.busy()}
          label={tr("启动时自动连接组网", "Connect mesh on startup")}
          onChange={() => void p.ctrl.toggleAutoConnect()}
        />}
      />
      <GroupRow
        icon="route"
        title={tr("组网路由模式", "Mesh routing")}
        subtitle={p.ctrl.routingSummary().text}
        value={p.ctrl.routingSummary().badge}
        valueTone={p.ctrl.routingSummary().tone}
      />
    </Group>

    <SectionLabel title={tr("已封禁设备", "Blocked devices")} trailing={String(p.ctrl.blocked().length)} />
    <If when={p.ctrl.blocked().length === 0}>
      <Group>
        <GroupRow
          icon="shield"
          title={tr("暂无封禁设备", "No blocked devices")}
          subtitle={tr("封禁仅在本机生效，不会把设备移出官方网络。", "Blocks apply on this device only; devices remain in your tailnet.")}
        />
      </Group>
    </If>
    <If when={p.ctrl.blocked().length > 0}>
      <Group>
        <Each of={p.ctrl.blocked()} key={(id) => id}>
          {(id) => {
            const match = () => p.ctrl.devices().find((d) => d.id === id());
            return <GroupRow
              title={match()?.name ?? id()}
              subtitle={match() ? (deviceIP(match()) || match()!.os || id()) : tr("当前不在设备列表中", "Not in current device list")}
              trailing={() => <Action
                testID={`mesh-unblock-${id()}`}
                size="compact"
                label={tr("解除封禁", "Unblock")}
                disabled={p.ctrl.busy()}
                onPress={() => void p.ctrl.toggleBlock(id(), false)}
              />}
            />;
          }}
        </Each>
      </Group>
    </If>

    <If when={(p.ctrl.status()?.health ?? []).length > 0}>
      <SectionLabel title={tr("运行诊断", "Health notices")} />
      <Notice tone="warn" text={(p.ctrl.status()?.health ?? []).join("\n")} />
    </If>
  </Scroll>;
}
