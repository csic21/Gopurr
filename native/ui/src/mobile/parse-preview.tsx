import { cleanup, computed, List, Scroll, signal, View } from "nsh";
import { BackHandler } from "nsh/mobile";
import { call } from "../client";
import type { ParsedProxyNode, ParseFailure, ParseResult, ProfileMutation } from "../client";
import { tr } from "../i18n";
import { colors } from "../theme";
import { haptic } from "./platform";
import {
  acceptStatus, loadProxyEditor, message, openSubpage, popSubpage,
  profiles, proxyEditorData, refreshLists, saveProxyEdits, selectedGroup,
  showToast, status,
} from "./store";
import { buildBatchAddNodesEdits, findDefaultTargetGroups, protocolLabel } from "./proxy-helpers";
import {
  Action, Group, GroupRow, groupTypeLabel, Label, MobileCheckbox,
  Notice, Panel, SectionLabel, SubpageHeader,
} from "./ui";

const parsedNodes = signal<ParsedProxyNode[]>([]);
const parsedFailures = signal<ParseFailure[]>([]);
const parsedSelectedIndices = signal<number[]>([]);
const parsedTargetGroups = signal<string[]>([]);
const parsedFailuresExpanded = signal(false);
const parsedImporting = signal(false);
const parsedError = signal("");

export function openParsePreview(result: ParseResult): void {
  const nodes = result.nodes ?? [];
  parsedNodes.set(nodes);
  parsedFailures.set(result.failures ?? []);
  parsedSelectedIndices.set(nodes.map((_, idx) => idx));
  parsedTargetGroups.set(findDefaultTargetGroups(proxyEditorData(), selectedGroup()?.name));
  parsedFailuresExpanded.set(false);
  parsedError.set("");
  openSubpage("parse-preview");
}

export function ParsePreviewPage() {
  const editor = computed(() => proxyEditorData());
  const activeGroups = computed(() => (editor()?.groups ?? []).filter((g) => !g.deleted && !g.missing));
  const selectedIndexSet = computed(() => new Set(parsedSelectedIndices()));
  const selectedNodes = computed(() => {
    const set = selectedIndexSet();
    return parsedNodes().filter((_, idx) => set.has(idx));
  });
  const selectedTargetSet = computed(() => new Set(parsedTargetGroups()));

  cleanup(BackHandler.on("press", () => {
    if (parsedImporting()) return true;
    popSubpage();
    return true;
  }));

  const toggleNode = (idx: number) => {
    haptic("selection");
    if (selectedIndexSet().has(idx)) {
      parsedSelectedIndices.set(parsedSelectedIndices().filter((i) => i !== idx));
    } else {
      parsedSelectedIndices.set([...parsedSelectedIndices(), idx]);
    }
  };

  const toggleGroup = (name: string) => {
    haptic("selection");
    if (selectedTargetSet().has(name)) {
      parsedTargetGroups.set(parsedTargetGroups().filter((x) => x !== name));
    } else {
      parsedTargetGroups.set([...parsedTargetGroups(), name]);
    }
  };

  const confirmImport = async () => {
    const chosen = selectedNodes();
    if (!chosen.length) return;
    parsedImporting.set(true);
    parsedError.set("");
    try {
      if (!status()?.activeProfile || profiles().length === 0) {
        const res = await call<ProfileMutation>("profiles.createLocal", {
          name: tr("本地节点", "Local Nodes"),
          nodes: chosen,
          activate: true,
        });
        if (res.status) acceptStatus(res.status);
        await refreshLists();
        if (res.profile?.id) await loadProxyEditor(res.profile.id).catch(() => {});
        haptic("confirm");
        showToast(tr(`已创建「本地节点」并导入 ${chosen.length} 个节点`, `Created Local Nodes with ${chosen.length} nodes`));
        popSubpage();
        return;
      }

      let ed = editor();
      if (!ed) ed = await loadProxyEditor(status()!.activeProfile);
      if (!ed) throw new Error(tr("无法加载当前配置", "Could not load active profile"));

      const edits = buildBatchAddNodesEdits(ed, chosen, parsedTargetGroups());
      const res = await saveProxyEdits(ed.profileId || ed.id, edits);
      haptic("confirm");
      showToast(res.reconnectRequired
        ? tr(`已添加 ${chosen.length} 个自建节点，重新连接后生效`, `Added ${chosen.length} local nodes. Reconnect to apply.`)
        : tr(`已添加 ${chosen.length} 个自建节点`, `Added ${chosen.length} local nodes`));
      popSubpage();
    } catch (e) {
      haptic("reject");
      parsedError.set(message(e));
    } finally {
      parsedImporting.set(false);
    }
  };

  return <View testID="parse-preview-page" style={{ flex: 1, backgroundColor: colors().bg }}>
    <SubpageHeader
      title={tr("导入节点预览", "Import nodes preview")}
      subtitle={tr(`已选 ${selectedNodes().length} / ${parsedNodes().length} 个节点`, `${selectedNodes().length} / ${parsedNodes().length} selected`)}
      backTestID="parse-preview-back"
      backDisabled={parsedImporting()}
      onBack={() => popSubpage()} />

    <Scroll style={{ flex: 1 }} contentStyle={{ padding: 16, paddingBottom: 24, gap: 14 }}>
      <Notice
        tone="info"
        text={profiles().length === 0
          ? tr("将自动创建「本地节点」档案并添加所选节点。", "Creates a \"Local Nodes\" profile automatically with the selected nodes.")
          : tr("将作为自建节点附加到当前订阅，更新订阅不会删除，保留原订阅规则。", "Added as local nodes to your current profile. Subscription updates preserve them and keep original rules.")} />

      <If when={parsedFailures().length > 0}>
        <Panel padding={12} gap={8}>
          <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
            <Label text={tr(`有 ${parsedFailures().length} 条链接解析失败（可继续导入有效节点）`, `${parsedFailures().length} lines failed to parse (valid nodes can still be imported)`)} color={colors().warn} bold size={12.5} />
            <Action size="compact" quiet label={parsedFailuresExpanded() ? tr("收起", "Hide") : tr("查看详情", "Details")} disabled={false} onPress={() => parsedFailuresExpanded.set(!parsedFailuresExpanded())} />
          </View>
          <If when={parsedFailuresExpanded()}>
            <View style={{ gap: 4 }}>
              <Each of={parsedFailures()} key={(f) => `${f.line}-${f.raw}`}>{(f) => (
                <Label text={tr(`第 ${f().line} 行：${f().reason}`, `Line ${f().line}: ${f().reason}`)} muted size={11.5} />
              )}</Each>
            </View>
          </If>
        </Panel>
      </If>

      <SectionLabel title={tr("已识别节点", "Parsed nodes")} trailing={`${selectedNodes().length}/${parsedNodes().length}`} />
      <Group>
        <List
          testID="parse-preview-list"
          viewport="parent"
          each={parsedNodes()}
          keyExtractor={(n, i) => `${i}-${n.name}-${n.server}`}
          estimatedItemSize={56}
          separator={<View style={{ height: 1, backgroundColor: colors().border }} />}
        >
          {(n, idx) => {
            const checked = () => selectedIndexSet().has(idx());
            return <GroupRow
              testID={`parsed-node-${idx()}`}
              title={n().name || `${protocolLabel(n().type)}-${n().server}`}
              subtitle={`${protocolLabel(n().type)} · ${n().server}:${n().port}`}
              trailing={() => <MobileCheckbox checked={checked()} onChange={() => toggleNode(idx())} />}
              onPress={() => toggleNode(idx())} />;
          }}
        </List>
      </Group>

      <If when={activeGroups().length > 0}>
        <SectionLabel title={tr("追加到策略组", "Append to policy groups")} trailing={String(parsedTargetGroups().length)} />
        <Group>
          <Each of={activeGroups()} key={(g) => g.name}>{(g) => {
            const checked = () => selectedTargetSet().has(g().name);
            return <GroupRow
              testID={`parsed-target-group-${g().name}`}
              title={g().name}
              subtitle={`${groupTypeLabel(g().type)} · ${g().members.length} ${tr("成员", "members")}`}
              trailing={() => <MobileCheckbox checked={checked()} onChange={() => toggleGroup(g().name)} />}
              onPress={() => toggleGroup(g().name)} />;
          }}</Each>
        </Group>
      </If>

      <If when={!!parsedError()}><Notice text={parsedError()} tone="danger" /></If>
    </Scroll>

    <View style={{
      paddingHorizontal: 16, paddingVertical: 12,
      backgroundColor: colors().surface, borderTopWidth: 1, borderColor: colors().border,
    }}>
      <Action
        testID="parse-preview-confirm"
        primary
        full
        label={parsedImporting()
          ? tr("正在导入…", "Importing…")
          : tr(`导入 ${selectedNodes().length} 个节点`, `Import ${selectedNodes().length} nodes`)}
        disabled={parsedImporting() || !selectedNodes().length}
        onPress={() => void confirmImport()} />
    </View>
  </View>;
}
