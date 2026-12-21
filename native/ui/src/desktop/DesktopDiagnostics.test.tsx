import { expect, open, test } from "nsh/test";
import { desktopFixtureTransport } from "./fixture";

function fixture(language: "zh-Hans" | "en" = "zh-Hans") {
  const dispatch = desktopFixtureTransport(language);
  const calls: { method: string; params: any }[] = [];
  const clipboard: string[] = [];
  const initialized = dispatch("desktop.snapshot");
  const host = {
    params: { page: "settings" },
    handlers: {
      "desktop.window.dirty": () => {},
      "desktop.dispatch": async (data: unknown) => {
        const request = data as { method: string; params: any };
        calls.push(request);
        if (request.method === "desktop.snapshot") return { result: await initialized };
        return { result: await dispatch(request.method, request.params) };
      },
      "desktop.clipboard.write": (data: any) => {
        clipboard.push(String(data?.text ?? ""));
        return { written: true };
      },
    },
  };
  return { host, calls, clipboard };
}

test("desktop diagnostics run common sites and copy the redacted report", async () => {
  const f = fixture();
  const app = await open("../../Desktop.tsx", { host: f.host, width: 840, height: 560, platform: "macos", locale: "zh-CN" });
  await app.press("id:desktop-nav-settings");
  await app.press("id:desktop-tab-diagnostics");
  await app.waitFor("text:准备就绪");
  expect(app.enabled("text:复制诊断报告")).toBe(false);
  await app.press("text:开始诊断");
  await app.waitUntil(() => f.calls.some((call) => call.method === "desktop.diagnostics.start" && call.params?.url === "https://www.gstatic.com/generate_204"));
  await app.waitFor("text:正在诊断…");
  expect(app.enabled("text:复制诊断报告")).toBe(false);
  expect(app.enabled("text:取消")).toBe(true);
  await app.wait(1100);
  await app.waitFor("text:常用站点");
  expect(app.texts()).toContain("站点返回 HTTP 403；线路已连通，但站点限制或拒绝了请求");
  expect(app.texts()).toContain("4 通过 · 1 受限 · 1 失败");
  await app.press("text:复制诊断报告");
  await app.waitUntil(() => f.clipboard.length === 1);
  expect(f.clipboard[0]).toContain("Google: 通过");
  expect(f.clipboard[0]).toContain("ChatGPT: 受限");
  expect(f.clipboard[0]).toContain("Google: 通过 · 168 ms");
  expect(f.clipboard[0]).not.toContain("https://");
});

test("desktop diagnostics cancel keeps completed and canceled site rows explicit", async () => {
  const f = fixture();
  const app = await open("../../Desktop.tsx", { host: f.host, width: 840, height: 560, platform: "macos", locale: "zh-CN" });
  await app.press("id:desktop-nav-settings");
  await app.press("id:desktop-tab-diagnostics");
  await app.press("text:开始诊断");
  await app.waitFor("text:取消");
  await app.press("text:取消");
  await app.waitUntil(() => f.calls.some((call) => call.method === "desktop.diagnostics.cancel"));
  await app.waitFor("text:开始诊断");
  await app.waitFor("text:常用站点");
  expect(app.texts()).toContain("已取消");
  expect(app.texts()).toContain("1 通过 · 5 跳过");
});

test("desktop diagnostics common sites follow the English language", async () => {
  const f = fixture("en");
  const app = await open("../../Desktop.tsx", { host: f.host, width: 840, height: 560, platform: "macos", locale: "en-US" });
  await app.press("id:desktop-nav-settings");
  await app.press("id:desktop-tab-diagnostics");
  await app.waitFor("text:Ready to diagnose");
  await app.press("text:Run diagnostics");
  await app.wait(1100);
  await app.waitFor("text:Common sites");
  expect(app.texts()).toContain("4 passed · 1 restricted · 1 failed");
  expect(app.texts()).toContain("Site returned HTTP 403; the connection works, but the site restricted or refused the request");
});
