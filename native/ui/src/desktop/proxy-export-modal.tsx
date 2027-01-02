import { effect, Scroll, signal, Text, View } from "nsh";

import type { NodeExport } from "../client";
import { tr } from "../i18n";
import { colors } from "../theme";
import { nativeCall } from "./client";
import { Action, Feedback, Label, Modal, Row, Tabs, Tag, YamlEditor } from "./ui";

export function NodeExportModal(p: {
  open: boolean;
  loading: boolean;
  data: NodeExport | null;
  error: string;
  onClose: () => void;
  onNotice: (msg: string) => void;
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
      await nativeCall("desktop.clipboard.write", { text });
      p.onNotice(isURI ? tr("已复制节点分享链接", "Proxy share URI copied") : tr("已复制节点 YAML", "Proxy YAML copied"));
    } catch (e) {
      localErr.set(e instanceof Error ? e.message : String(e));
    }
  };

  const saveYAML = async () => {
    const d = p.data;
    if (!d) return;
    localErr.set("");
    try {
      const res = await nativeCall<{ path?: string | null }>("desktop.file.save", {
        kind: "profile",
        name: d.fileName || `${d.name || "proxy"}.yaml`,
        content: d.yaml,
      });
      if (res?.path) {
        p.onNotice(tr("节点配置已导出", "Proxy exported"));
      }
    } catch (e) {
      localErr.set(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <Modal
      testID="node-export-modal"
      closeTestID="node-export-modal-close"
      title={tr("导出节点", "Export proxy")}
      open={p.open}
      onClose={p.onClose}
      width={560}
      error={localErr() || p.error}
      footer={() => (
        <Row justify="space-between" gap={8}>
          <Action
            testID="node-export-save-yaml"
            icon="download"
            label={tr("导出 .yaml…", "Export .yaml…")}
            disabled={p.loading || !p.data?.yaml}
            onPress={() => void saveYAML()}
          />
          <Action
            testID="node-export-copy"
            primary
            icon="copy"
            label={activeIsURI() ? tr("复制链接", "Copy URI") : tr("复制 YAML", "Copy YAML")}
            disabled={p.loading || !p.data || (tab() === "uri" && !p.data.uriSupported)}
            onPress={() => void copyActive()}
          />
        </Row>
      )}
    >
      <If when={p.loading && !p.data}>
        <View class="py-6 items-center justify-center">
          <Label text={tr("正在生成导出内容…", "Preparing export…")} muted size={12.5} />
        </View>
      </If>

      <If when={p.data}>
        {(d) => (
          <View class="gap-3">
            <Row justify="space-between" gap={8} style={{ minWidth: 0 }}>
              <Text class="flex-1 min-w-0 text-[14px] font-semibold text-text truncate">{d().name}</Text>
              <Tag text={d().type.toUpperCase()} tone="muted" />
            </Row>

            <Tabs
              testIDPrefix="node-export-tab"
              items={[
                { id: "uri", label: tr("分享链接", "Share URI") },
                { id: "yaml", label: tr("Clash YAML", "Clash YAML") },
              ]}
              value={tab()}
              onChange={(v) => tab.set(v as "uri" | "yaml")}
            />

            <If when={tab() === "uri"}>
              <If when={d().uriSupported}>
                <View class="gap-2">
                  <Scroll
                    class="rounded-[8px] border border-border bg-bg"
                    style={{ height: 104 }}
                    contentClass="p-3"
                  >
                    <Text
                      testID="node-export-uri-preview"
                      accessibilityLabel={tr("节点分享链接", "Proxy share URI")}
                      class="font-mono text-[12px] leading-[18px] text-text"
                    >
                      {d().uri ?? ""}
                    </Text>
                  </Scroll>
                  <If when={!!d().uriNote}>
                    <Label text={d().uriNote ?? ""} muted size={11.5} lines={2} />
                  </If>
                </View>
              </If>
              <If when={!d().uriSupported}>
                <View class="p-4 rounded-[12px] border border-border bg-bg gap-3 items-start">
                  <Label
                    text={d().uriNote || tr("该协议暂无通用分享链接格式，请使用 Clash YAML 导出", "This protocol has no standard share URI format. Use Clash YAML export instead.")}
                    muted
                    size={12.5}
                    lines={3}
                  />
                  <Action
                    size="small"
                    label={tr("查看 Clash YAML", "View Clash YAML")}
                    onPress={() => tab.set("yaml")}
                  />
                </View>
              </If>
            </If>

            <If when={tab() === "yaml"}>
              <YamlEditor
                testID="node-export-yaml-preview"
                readonly
                height={200}
                value={d().yaml}
                onChange={() => {}}
                accessibilityLabel={tr("节点 Clash YAML", "Proxy Clash YAML")}
              />
            </If>

            <If when={!!p.error && !!d()}>
              <Feedback text={p.error} danger />
            </If>

            <Text class="text-[11px]" style={{ color: colors().faint }}>
              {tr("导出内容包含节点密码或密钥，请仅分享给信任的人。", "Exported content contains credentials; share only with people you trust.")}
            </Text>
          </View>
        )}
      </If>
    </Modal>
  );
}
