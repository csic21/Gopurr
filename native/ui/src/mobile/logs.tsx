import { cleanup, computed, List, signal, Text, View } from "nsh";
import { call } from "../client";
import { colors } from "../theme";
import { tr } from "../i18n";
import { message, showToast, subpage } from "./store";
import { androidCall, androidHost, haptic } from "./platform";
import {
  Action, cardBorder, CardFrame, Empty, IconButton, Label, Notice, RADIUS,
  SearchField, Segmented, SubpageHeader, Tag,
} from "./ui";

export function LogsPage() {
  const logs = signal<{ at: string; level: string; text: string }[]>([]);
  const search = signal("");
  const levelFilter = signal<"all" | "warn" | "error">("all");
  const logError = signal("");
  const refreshing = signal(false);
  let disposed = false;
  let loadSeq = 0;
  cleanup(() => { disposed = true; loadSeq++; });

  const reload = () => {
    const seq = ++loadSeq;
    refreshing.set(true);
    void call<{ logs: { at: string; level: string; text: string }[] }>("logs.list")
      .then(r => { if (!disposed && seq === loadSeq) { logs.set(r.logs); logError.set(""); } })
      .catch(e => { if (!disposed && seq === loadSeq) logError.set(message(e)); })
      .finally(() => { if (!disposed && seq === loadSeq) refreshing.set(false); });
  };
  reload();

  const filtered = computed(() => {
    const lf = levelFilter();
    const q = search().trim().toLowerCase();
    return logs().filter(l => {
      const lv = l.level.toLowerCase();
      if (lf === "warn" && !lv.includes("warn")) return false;
      if (lf === "error" && !lv.includes("err") && !lv.includes("fatal")) return false;
      return !q || `${l.level} ${l.text}`.toLowerCase().includes(q);
    });
  });

  const copyLogs = () => {
    const text = filtered().map(l => `${l.at} [${l.level}] ${l.text}`).join("\n");
    if (!text) return;
    if (androidHost()) {
      void androidCall("android.clipboard.write", { text })
        .then(() => { haptic("confirm"); showToast(tr(`已复制 ${filtered().length} 条日志`, `Copied ${filtered().length} log entries`)); })
        .catch(() => { haptic("reject"); showToast(tr("当前环境无法写入剪贴板，请长按日志选中复制", "Clipboard unavailable; long-press log text to copy")); });
      return;
    }
    showToast(tr("请选中日志正文进行复制", "Select log text directly to copy"));
  };

  return <View style={{ flex: 1 }}>
    <SubpageHeader
      title={tr("诊断日志", "Diagnostic logs")}
      backTestID="logs-back"
      onBack={() => subpage.set("")}
      action={() => <View style={{ flexDirection: "row", alignItems: "center", gap: 4 }}>
        <Action testID="logs-copy" size="compact" quiet label={tr("复制", "Copy")} disabled={!filtered().length} onPress={copyLogs} />
        <IconButton testID="logs-refresh" icon="refresh" label={tr("刷新日志", "Refresh logs")} onPress={() => { haptic("impact"); reload(); }} />
      </View>} />
    <View style={{ flex: 1, padding: 16, gap: 10 }}>
      <SearchField testID="logs-search" value={search()} onChange={value => search.set(value)} placeholder={tr("搜索日志", "Search logs")} />
      <Segmented
        testIDPrefix="logs-level"
        value={levelFilter()}
        onChange={id => levelFilter.set(id as "all" | "warn" | "error")}
        items={[
          { id: "all", label: tr("全部", "All") },
          { id: "warn", label: tr("警告", "Warn") },
          { id: "error", label: tr("错误", "Error") },
        ]} />
      <If when={!!logError()}><Notice text={logError()} tone="danger" /></If>
      <CardFrame style={{ flex: 1, minHeight: 0 }}>
      <List
        testID="logs-list"
        each={filtered()}
        keyExtractor={(l, i) => `${i}-${l.at}`}
        refreshing={refreshing()}
        onRefresh={() => { haptic("impact"); reload(); }}
        keyboardDismissMode="on-drag"
        style={{ flex: 1, backgroundColor: colors().surface, borderRadius: RADIUS.surface, borderWidth: 1, borderColor: cardBorder(), overflow: "hidden" }}
        empty={<Empty
          icon={search().trim() || levelFilter() !== "all" ? "search" : "logs"}
          title={search().trim() || levelFilter() !== "all" ? tr("没有匹配的日志", "No matching logs") : tr("暂无日志", "No logs")}
          description={search().trim() || levelFilter() !== "all" ? tr("调整筛选条件或清空搜索。", "Adjust the filter or clear the search.") : tr("连接运行后将在此显示日志。", "Logs appear here when the connection runs.")}
          action={() => <If when={!!search().trim() || levelFilter() !== "all"}><Action label={tr("重置筛选", "Reset filter")} disabled={false} onPress={() => { search.set(""); levelFilter.set("all"); }} /></If>} />}>
        {l => {
          const lv = () => l().level.toLowerCase();
          const isErr = () => lv().includes("err") || lv().includes("fatal");
          const isWarn = () => lv().includes("warn");
          return <View selectable style={{
            padding: 12, gap: 4, borderBottomWidth: 1, borderColor: cardBorder(),
            borderLeftWidth: isErr() || isWarn() ? 3 : 0,
            borderLeftColor: isErr() ? colors().danger : colors().warn,
          }}>
            <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
              <Label text={l().at} faint size={11} tabular />
              <Tag text={l().level} tone={isErr() ? "danger" : isWarn() ? "warn" : "muted"} />
            </View>
            <Text style={{ fontSize: 12, lineHeight: 17, fontFamily: "monospace", color: colors().text }}>{l().text}</Text>
          </View>;
        }}
      </List>
      </CardFrame>
    </View>
  </View>;
}
