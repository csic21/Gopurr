import { PressableRow } from "./ui";
import { cleanup, computed, effect, List, Scroll, signal, Text, View } from "nsh";
import { BackHandler } from "nsh/mobile";

import { call } from "../client";
import type { GroupEdit, Member, NodeExport, ParseResult, ProfileMutation, ProxyEditorNode, ProxyEditorPayload, ProxyEdits } from "../client";
import { tr } from "../i18n";
import { colors } from "../theme";
import { androidHost, haptic, pickImportFile } from "./platform";
import {
  acceptStatus, action, ALL_NODES_GROUP, busy, changeMode, flushLiveDelays, groupName, groups,
  groupsIncomplete, liveDelays, loadProxyEditor, message, mutationBusy, navigate,
  nodeFilterLocalOnly, openSubpage, popSubpage, profiles, proxyEditorData,
  query, reconnectVpn, refreshLists, saveProxyEdits, selectedGroup, showToast,
  status, tasks, testingNodes, testNodeDelay, visibleGroups,
} from "./store";
import {
  buildAssignGroupsEdits, buildBatchAddNodesEdits, buildDeleteNodeEdits,
  buildResetNodeEdits, findDefaultTargetGroups, isBuiltinProxy,
  normalizeProtocolId, protocolLabel,
} from "./proxy-helpers";
import { runConcurrentPool } from "../shared/proxy-common";
import { buildBatchDeleteNodesEdits as sharedBuildBatchDeleteNodesEdits } from "../shared/proxy-edits";
import { NodeEditorBody, nodeEditorIsDirty, openNodeEditor } from "./node-editor";
import { NodeExportSheet } from "./node-export-sheet";
import { openGroupsManager } from "./group-editor";
import { openParsePreview, ParsePreviewPage } from "./parse-preview";
export { openParsePreview, ParsePreviewPage };
import {
  Action, BottomSheet, CardFrame, confirmDialog, delayTone, elevation, Empty, Field, Group, GroupRow,
  groupTypeLabel, Icon, IconButton, Label, MobileCheckbox, MoreButton, Notice,
  Panel, SearchField, Segmented, Tag, tint,
  wideMasterDetail,
} from "./ui";

// Module-level UI state (survives appearance switches)
const groupPickerOpen = signal(false);
const filterSheetOpen = signal(false);
const addNodeSheetOpen = signal(false);
const pasteSheetOpen = signal(false);
const pasteText = signal("");
const pasteParsing = signal(false);
const pasteError = signal("");

const sortBy = signal<"default" | "delay" | "name">("default");
const filterAvailableOnly = signal(false);
const filterProtocol = signal("all");

const nodeActionTarget = signal<DisplayNode | null>(null);
const exportOpen = signal(false);
const exportLoading = signal(false);
const exportData = signal<NodeExport | null>(null);
const exportError = signal("");
let exportSeq = 0;
const assignTargetNodes = signal<string[]>([]);
const assignSelectedGroups = signal<string[]>([]);
const assignSheetMode = signal<"set" | "add">("set");
const assignSheetOpen = signal(false);

const batchSelectMode = signal(false);
const batchSelectedNames = signal<string[]>([]);

// Concurrent delay test pool state
const batchProgress = signal<{ done: number; total: number } | null>(null);
let batchCancelToken = 0;

// Wide Master-Detail (>=904px) right pane state
const inspectedNodeName = signal("");
const inlineEditing = signal(false);

interface DisplayNode {
  name: string;
  type: string;
  delay?: number;
  server?: string;
  port?: number;
  isLocal: boolean;
  isEdited: boolean;
  isMissing: boolean;
  isProvider: boolean;
  isBuiltin: boolean;
  isGroup: boolean;
  editorNode?: ProxyEditorNode;
}

export function buildBatchDeleteNodesEdits(editor: ProxyEditorPayload, targets: ProxyEditorNode[]): ProxyEdits | null {
  const res = sharedBuildBatchDeleteNodesEdits(editor, targets);
  if (res.error) throw new Error(res.error);
  return res.edits as ProxyEdits | null;
}

function cancelBatchTest(): void {
  batchCancelToken++;
  flushLiveDelays();
  batchProgress.set(null);
}

async function runConcurrentDelayPool(names: string[], concurrency = 6): Promise<void> {
  const filtered = names.filter((n) => !isBuiltinProxy(n));
  if (!filtered.length) return;
  const token = ++batchCancelToken;
  flushLiveDelays();
  try {
    await runConcurrentPool(
      filtered,
      concurrency,
      async (name) => {
        if (token !== batchCancelToken || !status()?.running) return;
        await testNodeDelay(name, { buffered: true, isCancelled: () => token !== batchCancelToken });
      },
      () => token !== batchCancelToken || !status()?.running,
      (done, total) => batchProgress.set({ done, total }),
    );
  } finally {
    if (token === batchCancelToken) {
      flushLiveDelays();
      batchProgress.set(null);
    }
  }
}

export function Proxies() {
  // Load proxy editor metadata lazily for active profile (for host/source badges & editing)
  effect(() => {
    const activeId = status()?.activeProfile;
    if (!activeId) return;
    const loaded = proxyEditorData();
    if (!loaded || (loaded.profileId || loaded.id) !== activeId) {
      void loadProxyEditor(activeId).catch(() => {});
    }
  });

  // Cancel active batch test immediately if disconnected
  effect(() => {
    if (!status()?.running && batchProgress()) {
      cancelBatchTest();
    }
  });

  cleanup(() => {
    cancelBatchTest();
    exportSeq++;
  });

  const editor = computed(() => {
    const data = proxyEditorData();
    const activeId = status()?.activeProfile;
    if (!data || !activeId) return null;
    if ((data.profileId || data.id) !== activeId) return null;
    return data;
  });

  const editorNodeByName = computed(() => {
    const map = new Map<string, ProxyEditorNode>();
    for (const n of editor()?.nodes ?? []) map.set(n.name, n);
    return map;
  });

  const providerNameSet = computed(() => {
    const set = new Set<string>();
    for (const pn of editor()?.providerNodes ?? []) set.add(pn.name);
    return set;
  });

  const groupNameSet = computed(() => new Set(groups().map(g => g.name)));

  // Build unified delay lookup across all runtime groups
  const delayMap = computed(() => {
    const map = new Map<string, Member>();
    for (const g of groups()) {
      for (const m of g.members) {
        const prev = map.get(m.name);
        if (!prev || (prev.delay === undefined && m.delay !== undefined)) {
          map.set(m.name, m);
        }
      }
    }
    return map;
  });

  // Virtual "All Nodes" list: combines editor nodes (including ungrouped dialer-proxy & missing orphans) + runtime/provider nodes
  const allNodesList = computed<DisplayNode[]>(() => {
    const ed = editor();
    const dMap = delayMap();
    const pSet = providerNameSet();
    const gSet = groupNameSet();
    const seen = new Set<string>();
    const out: DisplayNode[] = [];

    for (const n of ed?.nodes ?? []) {
      if (seen.has(n.name)) continue;
      seen.add(n.name);
      const rt = dMap.get(n.name);
      out.push({
        name: n.name,
        type: n.type || rt?.type || "Proxy",
        delay: rt?.delay,
        server: n.server,
        port: n.port,
        isLocal: !n.source,
        isEdited: !!n.source && n.edited && !ed?.isPureLocal,
        isMissing: !!n.missing,
        isProvider: false,
        isBuiltin: false,
        isGroup: false,
        editorNode: n,
      });
    }

    // Add provider & runtime nodes not in base proxies
    for (const [name, rt] of dMap.entries()) {
      if (seen.has(name) || isBuiltinProxy(name) || gSet.has(name)) continue;
      seen.add(name);
      out.push({
        name,
        type: rt.type,
        delay: rt.delay,
        isLocal: false,
        isEdited: false,
        isMissing: false,
        isProvider: pSet.has(name) || !!ed,
        isBuiltin: false,
        isGroup: false,
      });
    }
    return out;
  });

  const isAllNodesView = computed(() => groupName() === ALL_NODES_GROUP || (status()?.mode === "direct") || (!selectedGroup() && !!status()?.activeProfile));
  const isManualGroup = computed(() => !isAllNodesView() && selectedGroup()?.type === "Selector");

  const rawDisplayNodes = computed<DisplayNode[]>(() => {
    if (isAllNodesView()) return allNodesList();
    const group = selectedGroup();
    if (!group) return [];
    const ed = editor();
    const byName = editorNodeByName();
    const pSet = providerNameSet();
    const gSet = groupNameSet();

    return group.members.map(m => {
      const en = byName.get(m.name);
      const builtin = isBuiltinProxy(m.name);
      const isGrp = gSet.has(m.name);
      return {
        name: m.name,
        type: en?.type || m.type,
        delay: m.delay,
        server: en?.server,
        port: en?.port,
        isLocal: !!en && !en.source,
        isEdited: !!en && !!en.source && en.edited && !ed?.isPureLocal,
        isMissing: !!en?.missing,
        isProvider: !builtin && !isGrp && !en && (pSet.has(m.name) || !!ed),
        isBuiltin: builtin,
        isGroup: isGrp,
        editorNode: en,
      };
    });
  });

  const availableProtocols = computed(() => {
    const set = new Set<string>();
    for (const item of rawDisplayNodes()) {
      if (!item.isBuiltin && !item.isGroup && item.type) {
        set.add(normalizeProtocolId(item.type));
      }
    }
    return ["all", ...Array.from(set)];
  });

  const hasActiveFilterOrSort = computed(() =>
    sortBy() !== "default" || filterAvailableOnly() || nodeFilterLocalOnly() || filterProtocol() !== "all");

  const resetAllFilters = () => {
    query.set("");
    sortBy.set("default");
    filterAvailableOnly.set(false);
    nodeFilterLocalOnly.set(false);
    filterProtocol.set("all");
  };

  const filteredNodes = computed<DisplayNode[]>(() => {
    const q = query().trim().toLowerCase();
    const availOnly = filterAvailableOnly();
    const localOnly = nodeFilterLocalOnly();
    const proto = filterProtocol();
    const sort = sortBy();
    const delays = availOnly || sort === "delay" ? liveDelays() : null;
    const base = rawDisplayNodes();

    const list = !q && !availOnly && !localOnly && proto === "all"
      ? base
      : base.filter(item => {
          if (q) {
            const hay = `${item.name} ${item.type} ${protocolLabel(item.type)} ${item.server ?? ""}`.toLowerCase();
            if (!hay.includes(q)) return false;
          }
          if (availOnly) {
            if (item.isBuiltin) return true;
            const live = delays![item.name];
            const d = live !== undefined ? live : item.delay;
            if (d === undefined || d <= 0) return false;
          }
          if (localOnly && !item.isLocal && !item.isEdited && !item.isMissing) return false;
          if (proto !== "all" && normalizeProtocolId(item.type) !== proto) return false;
          return true;
        });

    if (sort === "name") {
      return [...list].sort((a, b) => a.name.localeCompare(b.name));
    }
    if (sort === "delay") {
      const decorated = list.map(item => {
        const live = delays![item.name];
        const d = live !== undefined ? live : item.delay;
        return { item, delay: d !== undefined && d > 0 ? d : Number.MAX_SAFE_INTEGER };
      });
      decorated.sort((a, b) => a.delay - b.delay);
      return decorated.map(entry => entry.item);
    }
    return list;
  });

  // Preserve item identities across refreshes so virtualized List keeps scroll position.
  const listNodes = computed<DisplayNode[]>((previous: DisplayNode[] | undefined): DisplayNode[] => {
    const next = filteredNodes();
    if (
      previous &&
      previous.length === next.length &&
      previous.every((item, i) => {
        const other = next[i];
        return !!other && item.name === other.name && item.type === other.type && item.isLocal === other.isLocal && item.isEdited === other.isEdited && item.isMissing === other.isMissing;
      })
    ) {
      return previous;
    }
    return next;
  });

  const hasTestableNodes = computed(() => filteredNodes().some(n => !n.isBuiltin));
  const batchSelectedSet = computed(() => new Set(batchSelectedNames()));
  const isMutBusy = computed(() => mutationBusy());

  const toggleBatchTest = () => {
    if (batchProgress()) {
      haptic("impact");
      cancelBatchTest();
      return;
    }
    const testable = filteredNodes().filter(n => !n.isBuiltin).map(n => n.name);
    if (!testable.length) return;
    haptic("impact");
    void runConcurrentDelayPool(testable, 6);
  };

  const batchLabel = () => {
    const p = batchProgress();
    if (p) return tr(`停止 (${p.done}/${p.total})`, `Stop (${p.done}/${p.total})`);
    return isAllNodesView() ? tr("测试全部", "Test all") : tr("测试本组", "Test group");
  };

  const openAssignGroups = (names: string[], mode: "set" | "add") => {
    const ed = editor();
    if (!ed) return;
    assignTargetNodes.set(names);
    assignSheetMode.set(mode);
    if (mode === "set" && names.length === 1) {
      const n = names[0];
      assignSelectedGroups.set(ed.groups.filter(g => !g.deleted && !g.missing && g.members.includes(n)).map(g => g.name));
    } else {
      assignSelectedGroups.set(findDefaultTargetGroups(ed, selectedGroup()?.name));
    }
    assignSheetOpen.set(true);
  };

  const saveAssignGroups = async () => {
    const ed = editor();
    if (!ed) return;
    const ok = await action("assign-groups", async () => {
      const edits = buildAssignGroupsEdits(ed, assignTargetNodes(), assignSelectedGroups(), assignSheetMode());
      const res = await saveProxyEdits(ed.profileId || ed.id, edits);
      assignSheetOpen.set(false);
      haptic("confirm");
      showToast(res.reconnectRequired ? tr("策略组已更新，重新连接后生效", "Groups updated. Reconnect to apply.") : tr("已更新所属策略组", "Policy groups updated"));
    }, false);
    if (!ok) showToast(tr("保存策略组失败", "Failed to update policy groups"));
  };

  const handleEditNode = async (item: DisplayNode, duplicate = false) => {
    let ed = editor();
    if (!ed && status()?.activeProfile) {
      ed = await loadProxyEditor(status()!.activeProfile);
    }
    const target = item.editorNode ?? ed?.nodes.find(n => n.name === item.name) ?? null;
    if (!target) {
      showToast(tr("该节点来自外部节点集，暂不支持单项编辑", "External provider node cannot be edited individually"));
      return;
    }
    if (wideMasterDetail()) {
      if (inlineEditing() && nodeEditorIsDirty()) {
        const discard = await confirmDialog({
          title: tr("放弃未保存的更改？", "Discard unsaved changes?"),
          description: tr("当前编辑器有未保存修改。", "You have unsaved changes in the editor."),
          confirmLabel: tr("放弃更改", "Discard"),
          cancelLabel: tr("继续编辑", "Keep editing"),
          destructive: true,
        });
        if (!discard) return;
      }
      inspectedNodeName.set(item.name);
      await openNodeEditor({ node: target, duplicate, currentGroup: selectedGroup()?.name, inlineOnly: true });
      inlineEditing.set(true);
      return;
    }
    await openNodeEditor({ node: target, duplicate, currentGroup: selectedGroup()?.name });
  };

  const openNodeExport = async (item: DisplayNode) => {
    const profileId = status()?.activeProfile;
    if (!profileId || item.isBuiltin || item.isGroup || item.isMissing) return;
    const seq = ++exportSeq;
    exportData.set(null);
    exportError.set("");
    exportLoading.set(true);
    exportOpen.set(true);
    try {
      const res = await call<NodeExport>("proxies.exportNode", {
        id: profileId,
        name: item.name,
        ...(item.editorNode?.source ? { source: item.editorNode.source } : {}),
        ...(item.editorNode?.localId ? { localId: item.editorNode.localId } : {}),
      });
      if (seq !== exportSeq) return;
      exportData.set(res);
    } catch (e) {
      if (seq !== exportSeq) return;
      exportError.set(message(e));
    } finally {
      if (seq === exportSeq) exportLoading.set(false);
    }
  };

  const closeNodeExport = () => {
    exportSeq++;
    exportOpen.set(false);
    exportLoading.set(false);
    exportData.set(null);
    exportError.set("");
  };

  const handleResetNode = async (item: DisplayNode) => {
    const ed = editor();
    if (!ed || !item.editorNode) return;
    const ok = await confirmDialog({
      title: tr(`恢复「${item.name}」为订阅原值？`, `Reset "${item.name}" to subscription defaults?`),
      description: tr("将移除本地覆写，保留订阅原始参数。", "Removes local overrides for this node."),
      confirmLabel: tr("恢复原值", "Reset"),
      cancelLabel: tr("取消", "Cancel"),
      destructive: true,
    });
    if (!ok) return;
    await action("reset-node", async () => {
      const edits = buildResetNodeEdits(ed, item.editorNode!);
      const res = await saveProxyEdits(ed.profileId || ed.id, edits);
      haptic("confirm");
      showToast(res.reconnectRequired ? tr("已恢复原值，重连后生效", "Node reset. Reconnect to apply.") : tr("已恢复订阅原值", "Reset to subscription"));
    }, false);
  };

  const handleDeleteNode = async (item: DisplayNode) => {
    const ed = editor();
    if (!ed || !item.editorNode) return;
    const ok = await confirmDialog({
      title: tr(`删除自建节点「${item.name}」？`, `Delete local node "${item.name}"?`),
      description: tr("将同时从相关策略组移除此节点，此操作无法撤销。", "Also removes references from policy groups. Cannot be undone."),
      confirmLabel: tr("删除节点", "Delete node"),
      cancelLabel: tr("取消", "Cancel"),
      destructive: true,
    });
    if (!ok) return;
    await action("delete-node", async () => {
      const edits = buildDeleteNodeEdits(ed, item.editorNode!);
      const res = await saveProxyEdits(ed.profileId || ed.id, edits);
      haptic("confirm");
      showToast(res.reconnectRequired ? tr("节点已删除，重连后生效", "Node deleted. Reconnect to apply.") : tr("节点已删除", "Node deleted"));
    }, false);
  };

  const handleBatchDelete = async () => {
    const ed = editor();
    if (!ed) return;
    const byName = editorNodeByName();
    const localTargets = batchSelectedNames()
      .map(name => byName.get(name))
      .filter((n): n is ProxyEditorNode => !!n && (!n.source || ed.isPureLocal));
    if (!localTargets.length) {
      showToast(tr("所选项中没有可删除的自建节点", "No deletable local nodes selected"));
      return;
    }
    const ok = await confirmDialog({
      title: tr(`删除 ${localTargets.length} 个自建节点？`, `Delete ${localTargets.length} local nodes?`),
      description: tr("订阅节点不会被删除；所选自建节点将从策略组中一并移除。", "Subscription nodes are kept; selected local nodes are removed from groups."),
      confirmLabel: tr("删除自建", "Delete local"),
      cancelLabel: tr("取消", "Cancel"),
      destructive: true,
    });
    if (!ok) return;
    await action("batch-delete", async () => {
      const edits = buildBatchDeleteNodesEdits(ed, localTargets);
      const res = await saveProxyEdits(ed.profileId || ed.id, edits);
      batchSelectedNames.set([]);
      batchSelectMode.set(false);
      haptic("confirm");
      showToast(res.reconnectRequired ? tr("已删除所选自建节点，重连后生效", "Deleted local nodes. Reconnect to apply.") : tr("已删除所选自建节点", "Deleted selected local nodes"));
    }, false);
  };

  let parseSeq = 0;
  cleanup(() => { parseSeq++; });
  const parseAndOpenPreview = async (raw: string) => {
    const trimmed = raw.trim();
    if (!trimmed) return;
    const seq = ++parseSeq;
    pasteParsing.set(true);
    pasteError.set("");
    try {
      const result = await call<ParseResult>("proxies.parse", { text: trimmed, mode: "nodes" });
      if (seq !== parseSeq) return;
      if (result.nodes && result.nodes.length > 0) {
        pasteSheetOpen.set(false);
        pasteText.set("");
        openParsePreview(result);
        return;
      }
      if (result.failures && result.failures.length > 0) {
        pasteError.set(tr(`解析失败：${result.failures[0].reason}`, `Parse failed: ${result.failures[0].reason}`));
        return;
      }
      pasteError.set(tr("未识别到有效的节点链接或 Clash 节点配置", "No valid proxy links or Clash nodes detected"));
    } catch (e) {
      if (seq === parseSeq) pasteError.set(message(e));
    } finally {
      if (seq === parseSeq) pasteParsing.set(false);
    }
  };

  const importNodesFromFile = async () => {
    addNodeSheetOpen.set(false);
    if (!androidHost()) {
      pasteSheetOpen.set(true);
      showToast(tr("请粘贴节点链接或 Clash YAML 配置", "Paste node links or Clash YAML"));
      return;
    }
    await action("pick-node-file", async () => {
      const file = await pickImportFile();
      if (file.cancelled || !file.content) return;
      const result = await call<ParseResult>("proxies.parse", { text: file.content, mode: "nodes" });
      if (result.nodes && result.nodes.length > 0) {
        openParsePreview(result);
      } else {
        showToast(tr("文件中未识别到有效节点", "No valid nodes found in file"));
      }
    }, false);
  };

  const toggleBatchSelectItem = (name: string) => {
    haptic("selection");
    const cur = batchSelectedNames();
    batchSelectedNames.set(cur.includes(name) ? cur.filter(x => x !== name) : [...cur, name]);
  };

  const switchGroup = (nextName: string) => {
    if (batchProgress()) cancelBatchTest();
    groupName.set(nextName);
    query.set("");
    if (nextName !== ALL_NODES_GROUP) nodeFilterLocalOnly.set(false);
  };

  const rowSubtitle = (item: DisplayNode, isSelected: boolean): string => {
    const parts: string[] = [];
    if (isSelected) {
      parts.push(status()?.running ? tr("当前出口", "Selected") : tr("下次连接使用", "For next connection"));
    }
    if (item.isLocal) parts.push(tr("自建", "Local"));
    else if (item.isMissing) parts.push(tr("来源已缺失", "Source missing"));
    else if (item.isEdited) parts.push(tr("已修改", "Edited"));
    else if (item.isProvider) parts.push(tr("外部节点集", "Provider"));

    if (item.isBuiltin) {
      if (!isSelected) parts.push(item.type);
    } else if (item.isGroup) {
      parts.push(groupTypeLabel(item.type));
    } else {
      parts.push(protocolLabel(item.type));
      if (item.server) parts.push(item.server);
    }
    return parts.filter(Boolean).join(" · ");
  };

  const inspectedNode = computed(() => {
    const name = inspectedNodeName();
    if (!name) return filteredNodes()[0] ?? null;
    return filteredNodes().find(n => n.name === name) ?? allNodesList().find(n => n.name === name) ?? null;
  });
  const activeInspectedName = computed(() => inspectedNode()?.name ?? "");

  const primaryTestIsFilled = () => !(wideMasterDetail() && inlineEditing());

  const renderListColumn = () => <View class="flex-1 min-h-0 gap-[10px]">
    {/* Header: Nodes title + shared routing-mode Segmented + Policy Groups + Add Node */}
    <View class="flex-row items-center justify-between min-h-[44px] gap-2">
      <View class="flex-row items-center gap-[10px] flex-1 min-w-0">
        <Text role="header" class="text-[22px] font-semibold tracking-[-0.4px] text-text line-clamp-1 shrink-0">{tr("节点", "Nodes")}</Text>
        <View class="flex-1 min-w-0 max-w-[214px]">
          <Segmented
            testIDPrefix="nodes-mode"
            value={status()?.mode ?? "rule"}
            disabled={!status()?.running || mutationBusy()}
            onChange={id => void changeMode(id as "rule" | "global" | "direct")}
            items={[
              { id: "rule", label: tr("规则", "Rule") },
              { id: "global", label: tr("全局", "Global") },
              { id: "direct", label: tr("直连", "Direct") },
            ]} />
        </View>
      </View>
      <View class="flex-row items-center gap-[2px] shrink-0">
        <IconButton
          testID="nodes-groups-btn"
          icon="layers"
          label={tr("管理策略组", "Policy groups")}
          disabled={!status()?.activeProfile || mutationBusy()}
          onPress={() => { haptic("selection"); void openGroupsManager({ profileId: status()?.activeProfile }); }} />
        <IconButton
          testID="nodes-add-btn"
          icon="plus"
          color={colors().accent}
          label={tr("新增节点", "Add node")}
          disabled={mutationBusy()}
          onPress={() => { haptic("selection"); addNodeSheetOpen.set(true); }} />
      </View>
    </View>

    {/* Reconnect Required Banner (Android VPN Safety Iron Law) */}
    <If when={!!status()?.reconnectRequired}>
      <Notice
        testID="nodes-reconnect-banner"
        tone="warn"
        text={tr("节点配置已更新，重新连接后生效", "Node configuration updated. Reconnect to apply.")}
        action={() => <Action
          testID="nodes-reconnect-btn"
          size="compact"
          label={tr("重新连接", "Reconnect")}
          disabled={mutationBusy() || !!tasks().connection}
          onPress={() => void reconnectVpn()} />} />
    </If>

    {/* Empty state when no profile exists */}
    <If when={!status()?.activeProfile}>
      <Panel>
        <Empty
          icon="proxies"
          title={tr("尚未选择配置", "No profile selected")}
          description={tr("可直接新增自建节点（自动创建本地档案），或前往订阅页导入配置。", "Add a node directly to create a local profile, or import a subscription.")}
          action={() => <View class="flex-row gap-[10px] flex-wrap justify-center">
            <Action testID="empty-add-node" primary icon="plus" label={tr("新增节点", "Add node")} disabled={mutationBusy()} onPress={() => addNodeSheetOpen.set(true)} />
            <Action label={tr("查看订阅", "Open profiles")} disabled={false} onPress={() => navigate("profiles")} />
          </View>} />
      </Panel>
    </If>

    <If when={!!status()?.activeProfile}>
      {/* Group Pills + Virtual All Nodes + All Groups Trigger */}
      <View class="flex-row items-center gap-2">
        <Scroll horizontal scrollbar={false} class="flex-1 h-11" contentClass="flex-row items-center gap-2">
          <Each of={visibleGroups()} key={g => g.name}>{g => {
            const active = () => !isAllNodesView() && selectedGroup()?.name === g().name;
            return <PressableRow
              testID={`group-${g().name}`}
              selected={active()}
              onPress={() => { if (!active()) haptic("selection"); switchGroup(g().name); }}
              class={`min-h-[40px] px-[14px] rounded-full items-center justify-center border active:opacity-[0.78] focus-visible:outline-2 focus-visible:outline-accent ${active() ? "bg-selected border-selected-border" : "bg-surface border-card-border hover:bg-hover"}`}
              hitSlop={{ top: 2, bottom: 2 }}>
              <Text class={`text-[13px] line-clamp-1 ${active() ? "font-semibold text-accent" : "font-medium text-text"}`}>{g().name}</Text>
            </PressableRow>;
          }}</Each>
          <PressableRow
            testID={`group-${ALL_NODES_GROUP}`}
            selected={isAllNodesView()}
            onPress={() => { if (!isAllNodesView()) haptic("selection"); switchGroup(ALL_NODES_GROUP); }}
            class={`min-h-[40px] px-[14px] rounded-full items-center justify-center border active:opacity-[0.78] focus-visible:outline-2 focus-visible:outline-accent ${isAllNodesView() ? "bg-selected border-selected-border" : "bg-surface border-card-border hover:bg-hover"}`}
            hitSlop={{ top: 2, bottom: 2 }}>
            <Text class={`text-[13px] line-clamp-1 ${isAllNodesView() ? "font-semibold text-accent" : "font-medium text-text"}`}>
              {tr(`全部节点 (${allNodesList().length})`, `All nodes (${allNodesList().length})`)}
            </Text>
          </PressableRow>
        </Scroll>
        <If when={visibleGroups().length >= 1}>
          <PressableRow
            testID="all-groups-trigger"
            onPress={() => groupPickerOpen.set(true)}
            class="flex-row items-center gap-1 min-h-[40px] px-3 rounded-full bg-surface border border-card-border hover:bg-hover active:opacity-[0.78]"
            hitSlop={{ top: 2, bottom: 2 }}>
            <Text class="text-[12.5px] font-medium text-muted">{tr("全部", "All")}</Text>
            <Icon name="chevronDown" size={14} color={colors().muted} />
          </PressableRow>
        </If>
      </View>

      {/* SearchField + Filter/Sort Button */}
      <View class="flex-row items-center gap-2">
        <View class="flex-1 min-w-0">
          <SearchField
            testID="node-search"
            value={query()}
            onChange={v => query.set(v)}
            placeholder={tr("搜索节点 / 协议 / 地址", "Search nodes")} />
        </View>
        <IconButton
          testID="nodes-filter-btn"
          icon="sliders"
          dot={hasActiveFilterOrSort()}
          color={hasActiveFilterOrSort() ? colors().accent : colors().muted}
          label={tr("筛选与排序", "Filter & sort")}
          onPress={() => { haptic("selection"); filterSheetOpen.set(true); }} />
      </View>

      {/* Current summary + Sole Filled Primary Button [测试本组] */}
      <View class="flex-row items-center justify-between gap-2">
        <View class="flex-1 min-w-0 flex-row items-center gap-[6px]">
          <Text class="shrink text-[12px] text-muted truncate">
            {isAllNodesView()
              ? tr(`全部节点 · ${filteredNodes().length} 项`, `All nodes · ${filteredNodes().length}`)
              : tr(`当前: ${selectedGroup()?.now || "—"} · ${filteredNodes().length} 项`, `Now: ${selectedGroup()?.now || "—"} · ${filteredNodes().length}`)}
          </Text>
          <If when={hasActiveFilterOrSort()}>
            <PressableRow
              testID="nodes-clear-filter-chip"
              onPress={resetAllFilters}
              class="px-2 min-h-[26px] rounded-full items-center justify-center"
              style={{ backgroundColor: tint(colors().accent, "16") }}>
              <Text class="text-[11px] font-semibold text-accent">{tr("清除筛选", "Clear")}</Text>
            </PressableRow>
          </If>
        </View>
        <View class="flex-row items-center gap-[6px] shrink-0">
          <If when={batchSelectMode()}>
            <Action
              testID="nodes-batch-done"
              size="compact"
              quiet
              label={tr("取消多选", "Cancel")}
              disabled={false}
              onPress={() => { batchSelectMode.set(false); batchSelectedNames.set([]); }} />
          </If>
          <Action
            testID="test-group"
            primary={primaryTestIsFilled()}
            size="compact"
            icon={batchProgress() ? "stop" : "radar"}
            label={batchLabel()}
            disabled={!status()?.running || (!batchProgress() && (!hasTestableNodes() || isMutBusy()))}
            onPress={toggleBatchTest} />
        </View>
      </View>

      {/* Notices */}
      <If when={status()?.mode === "direct"}>
        <Notice
          tone="info"
          text={tr("当前为直连模式 · 仍可在此浏览、新增和编辑所有节点。", "Direct mode active · You can still browse, add, and edit all nodes here.")} />
      </If>
      <If when={!status()?.running}>
        <Notice
          tone="info"
          text={tr("未连接 · 浏览已保存的节点，连接后可切换和测速。", "Disconnected · Browse saved nodes. Connect to switch or test.")}
          action={() => <Action size="compact" quiet label={tr("去连接", "Connect")} disabled={false} onPress={() => navigate("overview")} />} />
      </If>
      <If when={!status()?.running && groupsIncomplete()}>
        <Label text={tr("部分提供器节点尚无可用本地预览，连接后加载完整列表。", "Some provider nodes have no local preview. Connect to load the full list.")} muted size={12} />
      </If>
      <If when={!!status()?.running && !isAllNodesView() && !!selectedGroup() && !isManualGroup()}>
        <Notice
          tone="info"
          text={tr(`${groupTypeLabel(selectedGroup()!.type)} · 由系统自动调度出口，单节点测速仍可用。`, `${groupTypeLabel(selectedGroup()!.type)} · Outbound is managed automatically; individual testing stays available.`)} />
      </If>

      {/* Virtualized 60px Node List in a card with a count footer */}
      <CardFrame style={{ flex: 1, minHeight: 0 }}>
      <View class="flex-1 min-h-0 rounded-2xl bg-surface border border-card-border overflow-hidden" style={{ boxShadow: elevation("surface") }}>
      <List
        testID="node-list"
        each={listNodes()}
        keyExtractor={item => item.name}
        keyboardDismissMode="on-drag"
        class="flex-1 bg-surface"
        empty={<Empty
          icon={query().trim() || hasActiveFilterOrSort() ? "search" : "proxies"}
          title={!query().trim() && !hasActiveFilterOrSort() && !status()?.running && groupsIncomplete() ? tr("节点等待加载", "Nodes not loaded yet") : tr("没有匹配的节点", "No matching nodes")}
          description={!query().trim() && !hasActiveFilterOrSort() && !status()?.running && groupsIncomplete() ? tr("连接后可加载此策略组的提供器节点。", "Connect to load provider nodes for this group.") : tr("调整搜索或筛选条件，或添加新节点。", "Try another name, reset filters, or add a node.")}
          action={() => <If when={!!query().trim() || hasActiveFilterOrSort()}><Action label={tr("重置筛选", "Reset filter")} disabled={false} onPress={resetAllFilters} /></If>} />}>
        {m => {
          const isSelected = () => !isAllNodesView() && selectedGroup()?.now === m().name;
          const isInspected = () => wideMasterDetail() && activeInspectedName() === m().name;
          const testing = () => !!testingNodes()[m().name];
          const nodeDelay = () => {
            const live = liveDelays()[m().name];
            return live !== undefined ? live : m().delay;
          };
          const hasDelay = () => !!status()?.running && nodeDelay() !== undefined;
          const checked = () => batchSelectedSet().has(m().name);
          const canSelectRow = () => batchSelectMode() || wideMasterDetail() || (!!status()?.running && !isMutBusy() && isManualGroup());

          return <View class={`flex-row min-h-[60px] items-center gap-[2px] border-b border-card-border pr-1 ${isSelected() ? "bg-selected" : isInspected() ? "bg-hover" : "bg-surface"}`}>
            <If when={isSelected() || isInspected()}><View class={`pointer-events-none absolute left-[3px] top-[10px] bottom-[10px] w-[3px] rounded-[2px] ${isSelected() ? "bg-accent" : "bg-selected-border"}`} /></If>
            <PressableRow
              testID={`node-${m().name}`}
              selected={isSelected()}
              disabled={!canSelectRow()}
              onPress={() => {
                if (batchSelectMode()) {
                  toggleBatchSelectItem(m().name);
                  return;
                }
                if (wideMasterDetail()) {
                  inspectedNodeName.set(m().name);
                }
                if (status()?.running && !isMutBusy() && isManualGroup()) {
                  if (!isSelected()) haptic("selection");
                  void action("select", async () => { await call("proxies.select", { group: selectedGroup()?.name, member: m().name }); });
                }
              }}
              class={`flex-1 min-w-0 flex-row items-center gap-[10px] min-h-[60px] pl-[15px] pr-[6px] py-2 hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent ${status()?.running ? "disabled:opacity-[0.85]" : "disabled:opacity-100"}`}>
              <If when={batchSelectMode()}>
                <MobileCheckbox checked={checked()} onChange={() => toggleBatchSelectItem(m().name)} />
              </If>
              <If when={!batchSelectMode() && !isAllNodesView()}>
                <If when={isSelected()}><Icon name="circleCheck" selected size={19} /></If>
                <If when={!isSelected()}><View class="w-[19px] h-[19px] rounded-[10px] border-[1.5px] border-faint shrink-0" /></If>
              </If>
              <View class="flex-1 min-w-0 gap-[2px]">
                <Text class={`text-[13.5px] text-text line-clamp-2 ${isSelected() ? "font-semibold" : "font-medium"}`}>{m().name}</Text>
                <Label text={rowSubtitle(m(), isSelected())} muted size={11.5} lines={1} />
              </View>
            </PressableRow>

            {/* Hide latency button on DIRECT / REJECT* built-in policies */}
            <If when={!m().isBuiltin && !batchSelectMode()}>
              <PressableRow
                testID={`delay-${m().name}`}
                accessibilityLabel={tr(`测速 ${m().name}`, `Test ${m().name}`)}
                disabled={!status()?.running || (!batchProgress() && !!busy())}
                onPress={() => { haptic("selection"); void testNodeDelay(m().name); }}
                class="min-w-[56px] min-h-[44px] px-2 rounded-[8px] items-center justify-center bg-transparent hover:bg-hover active:bg-selected active:opacity-[0.78] focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-40">
                <If when={testing()}>
                  <Text class="text-[11.5px] text-muted">{tr("测速中…", "Testing…")}</Text>
                </If>
                <If when={!testing() && hasDelay()}>
                  <Tag text={nodeDelay()! > 0 ? `${nodeDelay()} ms` : tr("超时", "Timeout")} tone={delayTone(nodeDelay()!)} />
                </If>
                <If when={!testing() && !hasDelay()}>
                  <Text class="text-[12px] font-medium text-muted">{tr("测速", "Test")}</Text>
                </If>
              </PressableRow>
            </If>

            <If when={!batchSelectMode()}>
              <MoreButton
                testID={`node-more-${m().name}`}
                label={tr(`更多操作 ${m().name}`, `More actions for ${m().name}`)}
                disabled={isMutBusy()}
                onPress={() => { haptic("selection"); nodeActionTarget.set(m()); }} />
            </If>
          </View>;
        }}
      </List>
      <If when={filteredNodes().length > 0}>
        <View class="h-[30px] px-[14px] border-t border-card-border justify-center bg-surface">
          <Text class="text-[11px] text-faint tabular-nums line-clamp-1">{tr(`显示 ${filteredNodes().length} / ${isAllNodesView() ? allNodesList().length : selectedGroup()?.members.length ?? filteredNodes().length} 项`, `Showing ${filteredNodes().length} / ${isAllNodesView() ? allNodesList().length : selectedGroup()?.members.length ?? filteredNodes().length}`)}</Text>
        </View>
      </If>
      </View>
      </CardFrame>

      {/* Batch Select Bottom Action Bar */}
      <If when={batchSelectMode()}>
        <View testID="nodes-batch-bar" class="flex-row items-center justify-between gap-2 px-3 py-[10px] rounded-[10px] bg-surface border border-card-border">
          <Label text={tr(`已选 ${batchSelectedNames().length}`, `${batchSelectedNames().length} selected`)} bold size={12.5} tabular />
          <View class="flex-row items-center gap-[6px]">
            <Action
              size="compact"
              label={tr("加入组", "Add to group")}
              disabled={!batchSelectedNames().length || mutationBusy()}
              onPress={() => openAssignGroups(batchSelectedNames(), "add")} />
            <Action
              size="compact"
              label={tr("测速", "Test")}
              disabled={!batchSelectedNames().length || !status()?.running}
              onPress={() => void runConcurrentDelayPool(batchSelectedNames(), 6)} />
            <Action
              size="compact"
              danger
              quiet
              label={tr("删自建", "Delete")}
              disabled={!batchSelectedNames().length || mutationBusy()}
              onPress={() => void handleBatchDelete()} />
          </View>
        </View>
      </If>
    </If>
  </View>;

  // Right pane for wide >=904px Master-Detail (1060x720)
  const renderDetailPane = () => <CardFrame style={{ flex: 1, minWidth: 348, minHeight: 0 }}>
  <View testID="nodes-detail-pane" class="flex-1 min-h-0 rounded-2xl bg-surface border border-card-border overflow-hidden">
    <If when={inlineEditing()}>
      <View class="flex-1 min-h-0">
        <View class="flex-row items-center justify-between px-4 py-3 border-b border-border">
          <Label text={tr("节点编辑", "Node editor")} bold size={15} />
          <IconButton icon="x" label={tr("关闭编辑", "Close editor")} onPress={() => inlineEditing.set(false)} />
        </View>
        <NodeEditorBody inline onSaved={() => inlineEditing.set(false)} onClosed={() => inlineEditing.set(false)} />
      </View>
    </If>
    <If when={!inlineEditing()}>
      <Scroll class="flex-1" contentClass="p-5 gap-[14px]">
        <If when={!inspectedNode()}>
          <Empty
            icon="server"
            title={tr("选择一个节点查看详情", "Select a node for details")}
            description={tr("点击左侧节点查看协议参数，或点击右上角 + 新增自建节点。", "Pick a node on the left to inspect or edit it, or tap + to add one.")}
            action={() => <Action icon="plus" label={tr("新增节点", "Add node")} disabled={mutationBusy()} onPress={() => addNodeSheetOpen.set(true)} />} />
        </If>
        <If when={inspectedNode()}>
          {item => {
            const detailDelay = () => {
              const live = liveDelays()[item().name];
              return live !== undefined ? live : item().delay;
            };
            return <View class="gap-[14px]">
              <View class="flex-row items-start justify-between gap-[10px]">
                <View class="flex-1 min-w-0 gap-1">
                  <Text class="text-[18px] font-semibold text-text line-clamp-2">{item().name}</Text>
                  <Label text={rowSubtitle(item(), false)} muted size={12.5} />
                </View>
                <If when={item().isLocal}><Tag text={tr("自建", "Local")} tone="accent" /></If>
                <If when={item().isEdited}><Tag text={tr("已修改", "Edited")} tone="warn" /></If>
              </View>
              <Group>
                <GroupRow title={tr("协议类型", "Protocol")} value={protocolLabel(item().type)} />
                <If when={!!item().server}>
                  <GroupRow title={tr("服务器", "Server")} value={`${item().server}:${item().port ?? ""}`} />
                </If>
                <If when={!item().isBuiltin}>
                  <GroupRow
                    title={tr("连通延迟", "Latency")}
                    value={detailDelay() !== undefined ? (detailDelay()! > 0 ? `${detailDelay()} ms` : tr("超时", "Timeout")) : tr("未测速", "Not tested")}
                    valueTone={detailDelay() !== undefined ? delayTone(detailDelay()!) : "muted"} />
                </If>
              </Group>
              <View class="flex-row flex-wrap gap-2">
                <If when={!item().isBuiltin && !item().isGroup && !item().isProvider}>
                  <Action icon="pencil" label={tr("编辑节点", "Edit node")} disabled={isMutBusy()} onPress={() => void handleEditNode(item())} />
                </If>
                <If when={!item().isBuiltin && !!status()?.running}>
                  <Action icon="radar" label={tr("测试延迟", "Test latency")} disabled={isMutBusy()} onPress={() => void testNodeDelay(item().name)} />
                </If>
                <If when={!item().isBuiltin && !item().isGroup}>
                  <Action icon="layers" label={tr("所属策略组", "Groups")} disabled={isMutBusy()} onPress={() => openAssignGroups([item().name], "set")} />
                </If>
                <If when={!item().isBuiltin && !item().isGroup && !item().isProvider}>
                  <Action icon="copy" label={tr("复制为新节点", "Duplicate")} disabled={isMutBusy()} onPress={() => void handleEditNode(item(), true)} />
                </If>
                <If when={!item().isBuiltin && !item().isGroup && !item().isMissing}>
                  <Action testID="detail-export-node" icon="download" label={tr("导出节点", "Export")} disabled={isMutBusy()} onPress={() => void openNodeExport(item())} />
                </If>
              </View>
            </View>;
          }}
        </If>
      </Scroll>
    </If>
  </View>
  </CardFrame>;

  return <View class="flex-1 min-h-0">
    <View class="flex-1 min-h-0 px-4 py-3">
      <If when={!wideMasterDetail()}>{renderListColumn()}</If>
      <If when={wideMasterDetail()}>
        <View class="flex-1 min-h-0 flex-row gap-4">
          <View class="w-[360px] min-h-0 shrink-0">{renderListColumn()}</View>
          {renderDetailPane()}
        </View>
      </If>
    </View>

    {/* All Groups Picker BottomSheet (includes virtual All Nodes + Batch Select + Manage Groups) */}
    <BottomSheet
      testID="all-groups-sheet"
      open={groupPickerOpen()}
      onClose={() => groupPickerOpen.set(false)}
      title={tr("选择策略组", "Select group")}
      scrollable>
      <If when={groupPickerOpen()}>
        <>
          <Group>
            <GroupRow
              testID="all-groups-virtual-all"
              icon="server"
              title={tr(`全部节点 (${allNodesList().length})`, `All nodes (${allNodesList().length})`)}
              subtitle={tr("查看所有订阅与自建节点，包含未入组跳板节点", "View every subscription & local node including ungrouped relays")}
              trailing={() => <If when={isAllNodesView()}><Tag text={tr("当前", "Current")} tone="accent" /></If>}
              chevron={!isAllNodesView()}
              onPress={() => { haptic("selection"); switchGroup(ALL_NODES_GROUP); groupPickerOpen.set(false); }} />
            <Each of={visibleGroups()} key={g => g.name}>{g => <GroupRow
              title={g().name}
              subtitle={`${groupTypeLabel(g().type)} · ${g().now || "—"}`}
              trailing={() => <If when={!isAllNodesView() && selectedGroup()?.name === g().name}><Tag text={tr("当前", "Current")} tone="accent" /></If>}
              chevron={isAllNodesView() || selectedGroup()?.name !== g().name}
              onPress={() => {
                if (isAllNodesView() || selectedGroup()?.name !== g().name) haptic("selection");
                switchGroup(g().name);
                groupPickerOpen.set(false);
              }} />}</Each>
          </Group>
          <Group>
            <GroupRow
              testID="nodes-batch-toggle"
              icon="check"
              title={batchSelectMode() ? tr("退出批量选择", "Exit batch select") : tr("批量选择节点", "Batch select nodes")}
              subtitle={tr("批量加入策略组、测速或删除自建节点", "Assign groups, test latency, or delete local nodes")}
              onPress={() => {
                groupPickerOpen.set(false);
                batchSelectMode.set(!batchSelectMode());
                batchSelectedNames.set([]);
              }} />
            <GroupRow
              icon="layers"
              title={tr("管理策略组", "Manage policy groups")}
              chevron
              onPress={() => {
                groupPickerOpen.set(false);
                void openGroupsManager({ profileId: status()?.activeProfile });
              }} />
          </Group>
        </>
      </If>
    </BottomSheet>

    {/* Filter & Sort BottomSheet */}
    <BottomSheet
      testID="filter-sort-sheet"
      open={filterSheetOpen()}
      onClose={() => filterSheetOpen.set(false)}
      title={tr("筛选与排序", "Filter & sort")}
      scrollable
      footer={() => <View class="flex-row gap-[10px]">
        <View class="flex-1">
          <Action testID="filter-reset-btn" full label={tr("重置", "Reset")} disabled={!hasActiveFilterOrSort()} onPress={resetAllFilters} />
        </View>
        <View class="flex-1">
          <Action testID="filter-done-btn" primary full label={tr("完成", "Done")} disabled={false} onPress={() => filterSheetOpen.set(false)} />
        </View>
      </View>}>
      <If when={filterSheetOpen()}>
        <>
          <View class="gap-2">
            <Label text={tr("排序方式", "Sort by")} bold size={12} muted />
            <Segmented
              testIDPrefix="nodes-sort"
              value={sortBy()}
              onChange={id => sortBy.set(id as "default" | "delay" | "name")}
              items={[
                { id: "default", label: tr("默认", "Default") },
                { id: "delay", label: tr("延迟最低", "Latency") },
                { id: "name", label: tr("名称", "Name") },
              ]} />
          </View>
          <Group>
            <GroupRow
              testID="filter-available-row"
              title={tr("仅显示可用节点", "Available only")}
              subtitle={tr("隐藏超时或尚未测速的节点", "Hide timed-out or untested nodes")}
              trailing={() => <MobileCheckbox checked={filterAvailableOnly()} onChange={v => filterAvailableOnly.set(v)} />}
              onPress={() => filterAvailableOnly.set(!filterAvailableOnly())} />
            <GroupRow
              testID="filter-local-row"
              title={tr("仅显示自建与已修改", "Local & edited only")}
              subtitle={tr("快速定位本地新增和局部覆写节点", "Focus on locally added and modified nodes")}
              trailing={() => <MobileCheckbox checked={nodeFilterLocalOnly()} onChange={v => nodeFilterLocalOnly.set(v)} />}
              onPress={() => nodeFilterLocalOnly.set(!nodeFilterLocalOnly())} />
          </Group>
          <If when={availableProtocols().length > 2}>
            <View class="gap-2">
              <Label text={tr("协议筛选", "Protocol")} bold size={12} muted />
              <View class="flex-row flex-wrap gap-2">
                <Each of={availableProtocols()} key={p => p}>{p => {
                  const active = () => filterProtocol() === p();
                  return <PressableRow
                    testID={`filter-proto-${p()}`}
                    onPress={() => { haptic("selection"); filterProtocol.set(p()); }}
                    class={`min-h-[38px] px-[14px] rounded-full items-center justify-center border ${active() ? "bg-selected border-selected-border" : "bg-bg border-border"}`}>
                    <Text class={`text-[12.5px] ${active() ? "font-semibold text-accent" : "font-medium text-text"}`}>
                      {p() === "all" ? tr("全部协议", "All") : protocolLabel(p())}
                    </Text>
                  </PressableRow>;
                }}</Each>
              </View>
            </View>
          </If>
        </>
      </If>
    </BottomSheet>

    {/* Single-Node Actions BottomSheet */}
    <BottomSheet
      testID="node-actions-sheet"
      open={!!nodeActionTarget()}
      onClose={() => nodeActionTarget.set(null)}
      title={nodeActionTarget()?.name ?? ""}
      subtitle={nodeActionTarget() ? rowSubtitle(nodeActionTarget()!, false) : ""}>
      <If when={nodeActionTarget()}>
        {target => {
          const editable = () => !target().isBuiltin && !target().isGroup && !target().isProvider;
          const deletable = () => !target().isBuiltin && !target().isGroup && (target().isLocal || !!editor()?.isPureLocal);
          return <Group>
            <If when={!target().isBuiltin && !!status()?.running}>
              <GroupRow
                testID="node-action-test"
                icon="radar"
                title={tr("测试延迟", "Test latency")}
                onPress={() => { const name = target().name; nodeActionTarget.set(null); void testNodeDelay(name); }} />
            </If>
            <If when={!target().isBuiltin && !target().isGroup}>
              <GroupRow
                testID="node-action-edit"
                icon="pencil"
                title={tr("编辑节点", "Edit node")}
                subtitle={target().isProvider ? tr("来自外部节点集，暂不支持单项编辑", "External provider node is read-only") : undefined}
                disabled={!editable()}
                onPress={() => { const t = target(); nodeActionTarget.set(null); void handleEditNode(t, false); }} />
              <GroupRow
                testID="node-action-groups"
                icon="layers"
                title={tr("加入 / 移出策略组", "Add / remove policy groups")}
                onPress={() => { const name = target().name; nodeActionTarget.set(null); openAssignGroups([name], "set"); }} />
              <If when={editable()}>
                <GroupRow
                  testID="node-action-duplicate"
                  icon="copy"
                  title={tr("复制为新节点", "Duplicate as new node")}
                  onPress={() => { const t = target(); nodeActionTarget.set(null); void handleEditNode(t, true); }} />
              </If>
              <If when={!target().isMissing}>
                <GroupRow
                  testID="node-action-export"
                  icon="download"
                  title={tr("导出节点", "Export node")}
                  subtitle={tr("分享链接或 Clash YAML", "Share URI or Clash YAML")}
                  onPress={() => { const t = target(); nodeActionTarget.set(null); void openNodeExport(t); }} />
              </If>
            </If>
            <If when={target().isEdited}>
              <GroupRow
                testID="node-action-reset"
                icon="rotateCcw"
                title={tr("恢复订阅原值", "Reset to subscription")}
                onPress={() => { const t = target(); nodeActionTarget.set(null); void handleResetNode(t); }} />
            </If>
            <If when={deletable()}>
              <GroupRow
                testID="node-action-delete"
                icon="trash"
                danger
                title={tr("删除节点", "Delete node")}
                onPress={() => { const t = target(); nodeActionTarget.set(null); void handleDeleteNode(t); }} />
            </If>
          </Group>;
        }}
      </If>
    </BottomSheet>

    {/* Assign Policy Groups BottomSheet */}
    <BottomSheet
      testID="assign-groups-sheet"
      open={assignSheetOpen()}
      onClose={() => assignSheetOpen.set(false)}
      title={tr("所属策略组", "Policy groups")}
      subtitle={tr("自建节点将通过追加方式加入订阅策略组，更新订阅不会删除。", "Local nodes append safely without breaking subscription refreshes.")}
      scrollable
      footer={() => <View class="flex-row gap-[10px]">
        <View class="flex-1"><Action full label={tr("取消", "Cancel")} disabled={isMutBusy()} onPress={() => assignSheetOpen.set(false)} /></View>
        <View class="flex-1"><Action testID="assign-groups-save" primary full label={tr("保存", "Save")} disabled={isMutBusy()} onPress={() => void saveAssignGroups()} /></View>
      </View>}>
      <If when={assignSheetOpen()}>
        <Group>
          <Each of={(editor()?.groups ?? []).filter(g => !g.deleted && !g.missing)} key={g => g.name}>{g => {
            const checked = () => assignSelectedGroups().includes(g().name);
            const toggle = () => {
              const cur = assignSelectedGroups();
              assignSelectedGroups.set(cur.includes(g().name) ? cur.filter(x => x !== g().name) : [...cur, g().name]);
            };
            return <GroupRow
              title={g().name}
              subtitle={`${groupTypeLabel(g().type)} · ${g().members.length} ${tr("成员", "members")}`}
              trailing={() => <MobileCheckbox checked={checked()} onChange={toggle} />}
              onPress={toggle} />;
          }}</Each>
        </Group>
      </If>
    </BottomSheet>

    {/* Add Node Entry BottomSheet */}
    <BottomSheet
      testID="add-node-sheet"
      open={addNodeSheetOpen()}
      onClose={() => addNodeSheetOpen.set(false)}
      title={tr("新增节点", "Add node")}
      subtitle={profiles().length === 0 ? tr("将自动创建「本地节点」档案", "Creates a Local Nodes profile automatically") : tr("自建节点将附加到当前配置，更新订阅不会删除", "Added as local nodes; preserved when refreshing subscription")}>
      <If when={addNodeSheetOpen()}>
        <Group>
          <GroupRow
            testID="add-node-paste"
            icon="copy"
            iconColor={colors().accent}
            title={tr("粘贴链接 / 配置", "Paste link / config")}
            subtitle={tr("支持 VLESS / VMess / Trojan / SS / Hysteria2 / TUIC / WireGuard、Base64 与 Clash YAML", "Supports VPS URIs, Base64, and Clash YAML")}
            chevron
            onPress={() => {
              addNodeSheetOpen.set(false);
              pasteError.set("");
              pasteSheetOpen.set(true);
            }} />
          <GroupRow
            testID="add-node-manual"
            icon="sliders"
            title={tr("手动填写", "Manual form")}
            subtitle={tr("逐项填写协议、地址、端口与安全传输参数", "Configure protocol, server, auth, and transport")}
            chevron
            onPress={() => {
              addNodeSheetOpen.set(false);
              void openNodeEditor({ currentGroup: selectedGroup()?.name });
            }} />
          <GroupRow
            testID="add-node-file"
            icon="profiles"
            title={tr("从文件导入", "Import from file")}
            subtitle={tr("选择本地 YAML 或节点列表文件（≤8 MiB）", "Pick a local YAML or node list file (≤8 MiB)")}
            chevron
            onPress={() => void importNodesFromFile()} />
        </Group>
      </If>
    </BottomSheet>

    {/* Paste Node Links BottomSheet */}
    <BottomSheet
      testID="paste-links-sheet"
      open={pasteSheetOpen()}
      onClose={() => pasteSheetOpen.set(false)}
      title={tr("粘贴节点链接或配置", "Paste node links or config")}
      subtitle={tr("可一次粘贴多行节点链接、Base64 订阅内容或 Clash YAML 片段。", "Paste one or more proxy URIs, Base64 text, or Clash YAML.")}
      scrollable
      error={pasteError()}
      footer={() => <View class="flex-row gap-[10px]">
        <View class="flex-1"><Action full label={tr("取消", "Cancel")} disabled={pasteParsing()} onPress={() => pasteSheetOpen.set(false)} /></View>
        <View class="flex-1"><Action testID="paste-links-parse" primary full label={pasteParsing() ? tr("正在解析…", "Parsing…") : tr("解析预览", "Parse & preview")} disabled={pasteParsing() || !pasteText().trim()} onPress={() => void parseAndOpenPreview(pasteText())} /></View>
      </View>}>
      <If when={pasteSheetOpen()}>
        <Field
          testID="paste-links-input"
          multiline
          height={160}
          value={pasteText()}
          onChange={v => { pasteText.set(v); if (pasteError()) pasteError.set(""); }}
          placeholder={"vless://uuid@example.com:443?security=tls#MyVPS\nhysteria2://pass@jp.example.com:443#JP-Hy2"}
          disabled={pasteParsing()} />
      </If>
    </BottomSheet>

    <NodeExportSheet
      open={exportOpen()}
      loading={exportLoading()}
      data={exportData()}
      error={exportError()}
      onClose={closeNodeExport}
    />
  </View>;
}
