import { cleanup, computed, List, signal, View } from "nsh";
import { BackHandler } from "nsh/mobile";
import { colors } from "../theme";
import { tr } from "../i18n";
import { connected, connecting, message, showToast, subpage, toggleEngine } from "./store";
import { androidCall, androidHost, haptic } from "./platform";
import type { AppScope, InstalledApp } from "./platform";
import {
  Action, cardBorder, CardFrame, confirmDialog, Empty, Icon, Label, Notice,
  PressableRow, RADIUS, SearchField, Segmented, SubpageHeader,
} from "./ui";
import { connectionDisabled } from "./overview";

export const appScopeSummary = signal<AppScope | null>(null);

export function scopeSummaryText(scope: AppScope | null): string {
  if (!scope) return tr("所有应用", "All apps");
  if (scope.mode === "include") return tr(`仅 ${scope.packages.length} 个应用`, `${scope.packages.length} selected`);
  if (scope.mode === "exclude") return tr(`排除 ${scope.packages.length} 个应用`, `${scope.packages.length} excluded`);
  return tr("所有应用", "All apps");
}

export async function refreshAppScopeSummary() {
  if (!androidHost()) return;
  try { appScopeSummary.set(await androidCall<AppScope>("android.scope.get")); }
  catch { /* Keep previous summary when host query is unavailable. */ }
}

export function AppsPage() {
  const apps = signal<InstalledApp[]>([]);
  const scope = signal<AppScope>({ mode: "all", packages: [], excludeSelf: true });
  const initialScope = signal("");
  const search = signal("");
  const saving = signal(false);
  const ready = signal(false);
  const scopeError = signal("");

  const serialize = (s: AppScope) => `${s.mode}:${[...s.packages].sort().join(",")}`;
  const isDirty = () => ready() && serialize(scope()) !== initialScope();

  let disposed = false;
  cleanup(() => { disposed = true; });
  void Promise.all([androidCall<{ apps: InstalledApp[] }>("android.apps"), androidCall<AppScope>("android.scope.get")])
    .then(([list, value]) => {
      if (disposed) return;
      apps.set(list.apps);
      scope.set(value);
      appScopeSummary.set(value);
      initialScope.set(serialize(value));
      ready.set(true);
    })
    .catch(e => { if (!disposed) scopeError.set(message(e)); });

  const selectedSet = computed(() => new Set(scope().packages));
  const filtered = computed(() => {
    const q = search().trim().toLowerCase();
    const selected = selectedSet();
    return apps()
      .filter(a => !q || `${a.name} ${a.packageName}`.toLowerCase().includes(q))
      .sort((a, b) => Number(selected.has(b.packageName)) - Number(selected.has(a.packageName)) || a.name.localeCompare(b.name));
  });

  const toggle = (pkg: string) => {
    haptic("selection");
    scope.set({
      ...scope(),
      packages: scope().packages.includes(pkg) ? scope().packages.filter(p => p !== pkg) : [...scope().packages, pkg],
    });
  };

  const handleBack = () => {
    if (!isDirty()) { subpage.set(""); return; }
    void confirmDialog({
      title: tr("放弃未保存的更改？", "Discard unsaved changes?"),
      description: tr("当前应用范围修改尚未保存，返回将丢失已选变更。", "Your app scope edits have not been saved."),
      confirmLabel: tr("放弃更改", "Discard"),
      cancelLabel: tr("继续编辑", "Keep editing"),
      destructive: true,
    }).then(discard => { if (discard) subpage.set(""); });
  };

  cleanup(BackHandler.on("press", () => {
    if (saving()) return true;
    handleBack();
    return true;
  }));

  const saveScope = () => {
    saving.set(true); scopeError.set("");
    void androidCall<AppScope>("android.scope.set", { mode: scope().mode, packages: scope().packages })
      .then(saved => {
        appScopeSummary.set(saved ?? scope());
        haptic("confirm");
        showToast(tr("应用范围已保存", "App scope saved"));
        subpage.set("");
      })
      .catch(e => { haptic("reject"); scopeError.set(message(e)); })
      .finally(() => saving.set(false));
  };

  return <View style={{ flex: 1 }}>
    <SubpageHeader title={tr("应用范围", "App scope")} backTestID="apps-back" backDisabled={saving()} onBack={handleBack} />
    <View style={{ flex: 1, padding: 16, gap: 12 }}>
      <Label text={tr("决定哪些应用参与 VPN，不改变代理组；Gopurr 自身始终排除。", "Choose which apps use VPN without changing proxy groups. Gopurr itself is always excluded.")} muted size={12} />
      <If when={connected() || connecting()}>
        <Notice
          tone="warn"
          text={tr("VPN 连接中无法保存修改，请先断开连接。", "Disconnect VPN before saving app scope changes.")}
          action={() => <Action size="compact" quiet label={tr("断开", "Disconnect")} disabled={connectionDisabled()} onPress={toggleEngine} />} />
      </If>
      <If when={!!scopeError()}><Notice text={scopeError()} tone="danger" /></If>

      <Segmented
        testIDPrefix="scope-mode"
        value={scope().mode}
        disabled={!ready() || saving()}
        onChange={id => scope.set({ ...scope(), mode: id as AppScope["mode"] })}
        items={[
          { id: "all", label: tr("所有应用", "All apps") },
          { id: "include", label: tr("仅选中", "Selected only") },
          { id: "exclude", label: tr("排除选中", "Exclude selected") },
        ]} />

      <If when={scope().mode !== "all"}>
        <SearchField testID="scope-search" value={search()} onChange={value => search.set(value)} placeholder={tr("搜索应用名称或包名", "Search app name or package")} />
        <Label text={tr(`已选 ${scope().packages.length} 个应用（已选项自动置顶）`, `${scope().packages.length} apps selected (selected shown first)`)} size={12} muted />
        <CardFrame style={{ flex: 1, minHeight: 0 }}>
        <List
          each={filtered()}
          keyExtractor={a => a.packageName}
          keyboardDismissMode="on-drag"
          style={{ flex: 1, borderRadius: RADIUS.surface, backgroundColor: colors().surface, borderWidth: 1, borderColor: cardBorder(), overflow: "hidden" }}
          empty={<Empty icon="search" title={tr("没有匹配的应用", "No matching apps")} description={tr("可选择系统可见且已安装的应用。", "Choose from installed apps visible to Gopurr.")} />}>
          {a => {
            const checked = () => selectedSet().has(a().packageName);
            return <PressableRow
              testID={`scope-app-${a().packageName}`}
              selected={checked()}
              disabled={saving()}
              onPress={() => toggle(a().packageName)}
              style={{
                flexDirection: "row", alignItems: "center", gap: 12, paddingHorizontal: 14, paddingVertical: 10, minHeight: 60,
                borderBottomWidth: 1, borderColor: cardBorder(),
                backgroundColor: checked() ? colors().selected : colors().surface,
              }}
              hoverStyle={{ backgroundColor: colors().hover }}
              activeStyle={{ opacity: 0.8 }}>
              <Icon name={checked() ? "circleCheck" : "circle"} selected={checked()} size={18} />
              <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
                <Label text={a().name} bold lines={1} />
                <Label text={a().packageName} muted size={11.5} lines={1} />
              </View>
            </PressableRow>;
          }}
        </List>
        </CardFrame>
      </If>

      <If when={scope().mode === "all"}><View style={{ flex: 1 }} /></If>

      <Action
        testID="save-app-scope"
        primary
        full
        label={saving() ? tr("正在保存…", "Saving…") : tr("保存应用范围", "Save app scope")}
        disabled={!ready() || saving() || connected() || connecting() || (scope().mode === "include" && !scope().packages.length)}
        onPress={saveScope} />
    </View>
  </View>;
}
