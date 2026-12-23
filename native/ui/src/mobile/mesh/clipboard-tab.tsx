import { Scroll, View } from "nsh";
import { tr } from "../../i18n";
import { colors } from "../../theme";
import { directionFlags, formatClipBytes, peerDirection } from "../../shared/mesh";
import { androidHost } from "../platform";
import { Action, Empty, Group, GroupRow, Label, Notice, Panel, SectionLabel, Segmented, ToggleSwitch } from "../ui";
import type { MeshController } from "./state";

export function MeshClipboardTab(p: { ctrl: MeshController }) {
  return <Scroll testID="mesh-clipboard-scroll" style={{ flex: 1 }} contentStyle={{ paddingHorizontal: 16, paddingBottom: 24, gap: 14 }} keyboardShouldPersistTaps="handled">
    <Group>
      <GroupRow
        icon="copy"
        iconColor={p.ctrl.clipSnap()?.enabled ? colors().success : colors().muted}
        title={tr("共享剪贴板", "Clipboard sharing")}
        subtitle={tr("同组网均开启即自动互通；支持纯文本与图片，不保留历史", "Auto-syncs with mesh devices that also enable it; text & images, zero history")}
        trailing={() => <ToggleSwitch
          testID="mesh-clipboard-enable"
          checked={!!p.ctrl.clipSnap()?.enabled}
          disabled={p.ctrl.busy() || (!p.ctrl.status()?.running && !p.ctrl.clipSnap()?.enabled)}
          label={tr("共享剪贴板", "Clipboard sharing")}
          onChange={(next) => void p.ctrl.toggleClipboardEnabled(next)}
        />}
      />
      <GroupRow
        icon="arrowUp"
        iconColor={p.ctrl.clipSnap()?.enabled && p.ctrl.clipSnap()?.autoSend !== false ? colors().accent : colors().muted}
        title={tr("自动发送", "Auto-send")}
        subtitle={tr("开启后复制自动发送；关闭后用快捷磁贴、分享菜单或通知栏按钮手动发送", "When on, copies send automatically; when off, send manually via tile, Share sheet, or notification button")}
        trailing={() => <ToggleSwitch
          testID="mesh-clipboard-auto-send"
          checked={p.ctrl.clipSnap()?.autoSend !== false}
          disabled={p.ctrl.busy() || !p.ctrl.clipSnap()?.enabled}
          label={tr("自动发送", "Auto-send")}
          onChange={(next) => void p.ctrl.toggleClipboardAutoSend(next)}
        />}
      />
    </Group>

    <If when={!!p.ctrl.clipError() || !!p.ctrl.clipSnap()?.error}>
      <Notice
        testID="mesh-clipboard-error"
        tone="danger"
        text={p.ctrl.clipError() || p.ctrl.clipSnap()?.error || ""}
        action={p.ctrl.clipError() ? () => <Action quiet size="compact" label={tr("关闭", "Dismiss")} disabled={false} onPress={() => p.ctrl.clipError.set("")} /> : undefined}
      />
    </If>

    <If when={!!p.ctrl.clipSnap()?.enabled}>
      <View style={{ paddingHorizontal: 2 }}>
        <Label
          text={tr(
            "支持文本、图片与最高 500 MiB 文件（文件在后台接收完成后可直接粘贴）：文本/图片自动尝试后台同步，收到文件可点通知保存到 Download/Gopurr，也可在系统「分享」中发任意文件。",
            "Supports text, images, and files up to 500 MiB (files become pasteable after background receipt): tap file notifications to save to Download/Gopurr, or Share any file to Gopurr.",
          )}
          muted
          size={11.5}
        />
      </View>

      <If when={!!p.ctrl.clipSnap()?.pendingFile}>
        <SectionLabel title={tr("待接收文件", "Incoming file")} />
        <Group>
          <GroupRow
            testID="mesh-clip-pending-file"
            icon="profiles"
            iconColor={colors().accent}
            title={p.ctrl.clipSnap()!.pendingFile!.fileName || tr("待保存文件", "Pending file")}
            subtitle={p.ctrl.clipSnap()!.pendingFile!.ready
              ? tr(
                  `来自 ${p.ctrl.clipSnap()!.pendingFile!.fromDevice} · ${formatClipBytes(p.ctrl.clipSnap()!.pendingFile!.size)} · 已接收`,
                  `From ${p.ctrl.clipSnap()!.pendingFile!.fromDevice} · ${formatClipBytes(p.ctrl.clipSnap()!.pendingFile!.size)} · Received`,
                )
              : tr(
                  `来自 ${p.ctrl.clipSnap()!.pendingFile!.fromDevice} · ${formatClipBytes(p.ctrl.clipSnap()!.pendingFile!.size)} · 正在接收`,
                  `From ${p.ctrl.clipSnap()!.pendingFile!.fromDevice} · ${formatClipBytes(p.ctrl.clipSnap()!.pendingFile!.size)} · Receiving`,
                )}
          >
            <View style={{ flexDirection: "row", gap: 8, flexWrap: "wrap" }}>
              <Action
                testID="mesh-clip-save-file"
                primary
                size="compact"
                label={tr("保存到下载", "Save to Downloads")}
                disabled={p.ctrl.busy()}
                onPress={() => { const pf = p.ctrl.clipSnap()?.pendingFile; if (pf) void p.ctrl.savePendingClipboardFile(pf); }}
              />
              <Action
                testID="mesh-clip-dismiss-file"
                size="compact"
                label={tr("忽略", "Dismiss")}
                disabled={p.ctrl.busy()}
                onPress={() => { const pf = p.ctrl.clipSnap()?.pendingFile; if (pf) void p.ctrl.dismissPendingClipboardFile(pf.token); }}
              />
            </View>
          </GroupRow>
        </Group>
      </If>

      <If when={androidHost()}>
        <SectionLabel title={tr("后台自动同步与系统权限", "Background sync & permissions")} />
        <Group>
          <GroupRow
            testID="mesh-clip-bg-perm"
            icon="power"
            iconColor={p.ctrl.clipPerms()?.batteryIgnored ? colors().success : colors().warn}
            title={tr("忽略电池优化", "Ignore battery optimization")}
            subtitle={tr("允许后台持续接收并监听剪贴板变化，不被系统冻结", "Keeps background sync and clipboard listener active without freezing")}
            value={p.ctrl.clipPerms()?.batteryIgnored ? tr("已允许", "Allowed") : tr("去开启", "Allow")}
            valueTone={p.ctrl.clipPerms()?.batteryIgnored ? "success" : "accent"}
            chevron={!p.ctrl.clipPerms()?.batteryIgnored}
            onPress={() => void p.ctrl.requestClipboardBackgroundPermission()}
          />
          <GroupRow
            testID="mesh-clip-app-perm"
            icon="shield"
            title={tr("应用权限（剪贴板与后台）", "App permissions (clipboard & background)")}
            subtitle={tr("放行「始终允许读写剪贴板」与后台运行后，收发均可自动无感完成", "Allowing background clipboard read/write and background run here enables silent two-way sync")}
            value={tr("去设置", "Open")}
            valueTone="accent"
            chevron
            onPress={() => void p.ctrl.openClipboardAppPermissions()}
          />
        </Group>
      </If>

      <If when={!!p.ctrl.clipSnap()?.lastActivity}>
        <Notice testID="mesh-clipboard-activity" tone="info" text={p.ctrl.clipSnap()!.lastActivity!} />
      </If>

      <SectionLabel title={tr("组网设备", "Mesh devices")} trailing={String((p.ctrl.clipSnap()?.peers ?? []).length)} />
      <If when={(p.ctrl.clipSnap()?.peers ?? []).length === 0}>
        <Panel>
          <Empty
            icon="copy"
            title={tr("当前没有其他组网设备", "No other mesh devices")}
            description={tr("在其他设备登录同一组网并开启「共享剪贴板」后，即可直接互相收发。", "Sign in on another device and turn on Clipboard sharing to sync directly.")}
          />
        </Panel>
      </If>
      <If when={(p.ctrl.clipSnap()?.peers ?? []).length > 0}>
        <Each of={p.ctrl.clipSnap()?.peers ?? []} key={(peer) => peer.deviceId}>
          {(peer) => <Group>
            <GroupRow
              title={peer().name}
              subtitle={peer().pinMismatch
                ? tr("指纹不匹配，已拒绝同步，请重新配对", "Fingerprint mismatch · sync refused, please re-pair")
                : peer().fingerprint ? `${tr("指纹", "Fingerprint")} ${peer().fingerprint}` : undefined}
              value={peer().pinMismatch ? tr("指纹不匹配", "Mismatch") : peer().blocked ? tr("组网已封禁", "Blocked") : peer().online ? tr("在线", "Online") : tr("离线", "Offline")}
              valueTone={peer().pinMismatch || peer().blocked ? "danger" : peer().online ? "success" : "muted"}
            />
            <View style={{ paddingHorizontal: 12, paddingVertical: 10 }}>
              <Segmented
                testIDPrefix={`clip-dir-${peer().deviceId}`}
                value={peerDirection(peer())}
                disabled={p.ctrl.busy()}
                onChange={(v) => void p.ctrl.updateClipboardPeer(peer().deviceId, directionFlags(v))}
                items={[
                  { id: "both", label: tr("双向", "Two-way") },
                  { id: "send", label: tr("仅发给它", "Send") },
                  { id: "receive", label: tr("仅接收它", "Receive") },
                  { id: "paused", label: tr("暂停", "Paused") },
                ]}
              />
              <If when={peer().pinMismatch}>
                <View style={{ marginTop: 10 }}>
                  <Action
                    testID={`mesh-clip-repair-${peer().deviceId}`}
                    danger
                    size="compact"
                    label={tr("重新配对（重置指纹）", "Re-pair (reset fingerprint)")}
                    disabled={p.ctrl.busy()}
                    onPress={() => void p.ctrl.updateClipboardPeer(peer().deviceId, { resetPin: true })}
                  />
                </View>
              </If>
            </View>
          </Group>}
        </Each>
      </If>
    </If>
  </Scroll>;
}
