import { effect, Scroll, signal, Text, View } from "nsh";

import type { NodeExport } from "../client";
import { tr } from "../i18n";
import { colors } from "../theme";
import { androidCall, copyText, haptic } from "./platform";
import { protocolLabel } from "./proxy-helpers";
import { showToast } from "./store";
import { Action, BottomSheet, Label, Notice, Segmented, YamlEditor } from "./ui";

export function NodeExportSheet(p: {
  open: boolean;
  loading: boolean;
  data: NodeExport | null;
  error: string;
  onClose: () => void;
}) {
  const tab = signal<"uri" | "yaml">("uri");
  const localErr = signal("");
  let lastDataKey = "";

  effect(() => {
    const d = p.data;
    if (!p.open) {
      lastDataKey = "";
      localErr.set("");
      return;
    }
    if (!d) return;
    const key = `${d.name}|${d.type}|${d.uriSupported}|${d.yaml.length}`;
    if (key !== lastDataKey) {
      lastDataKey = key;
      tab.set(d.uriSupported ? "uri" : "yaml");
      localErr.set("");
    }
  });

  const activeIsURI = () => tab() === "uri" && !!p.data?.uriSupported;

  const copyActive = async () => {
    const d = p.data;
    if (!d) return;
    const isURI = activeIsURI();
    const text = isURI ? (d.uri ?? "") : d.yaml;
    if (!text) return;
    localErr.set("");
    try {
      const ok = await copyText(text);
      if (!ok) {
        localErr.set(tr("无法写入剪贴板", "Failed to copy to clipboard"));
        return;
      }
      haptic("confirm");
      showToast(isURI ? tr("已复制节点分享链接", "Proxy share URI copied") : tr("已复制节点 YAML", "Proxy YAML copied"));
    } catch (e) {
      localErr.set(e instanceof Error ? e.message : String(e));
    }
  };

  const saveYAML = async () => {
    const d = p.data;
    if (!d) return;
    localErr.set("");
    try {
      const res = await androidCall<{ saved?: boolean; cancelled?: boolean }>("android.file.save", {
        name: d.fileName || `${d.name || "proxy"}.yaml`,
        content: d.yaml,
      });
      if (!res?.cancelled) {
        haptic("confirm");
        showToast(tr("节点配置已导出", "Node exported"));
      }
    } catch (e) {
      localErr.set(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <BottomSheet
      testID="node-export-sheet"
      open={p.open}
      onClose={p.onClose}
      title={tr("导出节点", "Export node")}
      subtitle={p.data ? `${p.data.name} · ${protocolLabel(p.data.type)}` : ""}
      scrollable
      error={localErr() || p.error}
      footer={() => (
        <View class="flex-row gap-[10px]">
          <View class="flex-1">
            <Action
              testID="mobile-node-export-save"
              full
              icon="download"
              label={tr("导出 YAML", "Export YAML")}
              disabled={p.loading || !p.data?.yaml}
              onPress={() => void saveYAML()}
            />
          </View>
          <View class="flex-1">
            <Action
              testID="mobile-node-export-copy"
              primary
              full
              icon="copy"
              label={activeIsURI() ? tr("复制链接", "Copy URI") : tr("复制 YAML", "Copy YAML")}
              disabled={p.loading || !p.data || (tab() === "uri" && !p.data.uriSupported)}
              onPress={() => void copyActive()}
            />
          </View>
        </View>
      )}
    >
      <If when={p.loading && !p.data}>
        <View class="py-6 items-center justify-center">
          <Label text={tr("正在生成导出内容…", "Preparing export…")} muted size={13} />
        </View>
      </If>

      <If when={p.data}>
        {(d) => (
          <View class="gap-3">
            <Segmented
              testIDPrefix="mobile-node-export-tab"
              value={tab()}
              onChange={(id) => tab.set(id as "uri" | "yaml")}
              items={[
                { id: "uri", label: tr("分享链接", "Share URI") },
                { id: "yaml", label: tr("Clash YAML", "Clash YAML") },
              ]}
            />

            <If when={tab() === "uri"}>
              <If when={d().uriSupported}>
                <View class="gap-2">
                  <Scroll
                    class="rounded-[10px] border border-card-border bg-input-bg"
                    style={{ height: 116 }}
                    contentClass="p-3"
                  >
                    <Text
                      testID="mobile-node-export-preview"
                      accessibilityLabel={tr("节点分享链接", "Proxy share URI")}
                      class="font-mono text-[12px] leading-[18px] text-text"
                    >
                      {d().uri ?? ""}
                    </Text>
                  </Scroll>
                  <If when={!!d().uriNote}>
                    <Notice tone="info" text={d().uriNote ?? ""} />
                  </If>
                </View>
              </If>
              <If when={!d().uriSupported}>
                <View class="gap-3 p-4 rounded-[12px] bg-bg border border-card-border items-start">
                  <Label
                    text={d().uriNote || tr("该协议暂无通用分享链接格式，请使用 Clash YAML 导出", "This protocol has no standard share URI format. Use Clash YAML export instead.")}
                    muted
                    size={13}
                    lines={3}
                  />
                  <Action
                    size="compact"
                    label={tr("查看 Clash YAML", "View Clash YAML")}
                    onPress={() => tab.set("yaml")}
                  />
                </View>
              </If>
            </If>

            <If when={tab() === "yaml"}>
              <YamlEditor
                testID="mobile-node-export-preview"
                readonly
                height={196}
                value={d().yaml}
                onChange={() => {}}
                accessibilityLabel={tr("节点 Clash YAML", "Proxy Clash YAML")}
              />
            </If>

            <Text class="text-[11.5px]" style={{ color: colors().faint }}>
              {tr("导出内容包含节点密码或密钥，请仅分享给信任的人。", "Exported content contains credentials; share only with people you trust.")}
            </Text>
          </View>
        )}
      </If>
    </BottomSheet>
  );
}
