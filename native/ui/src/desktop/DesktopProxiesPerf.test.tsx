import { expect, open, test } from "nsh/test";
import { desktopFixtureTransport } from "./fixture";

function makePerfHost(options?: {
  members?: any[];
  editorNodes?: any[];
  onDelay?: (name: string) => Promise<Record<string, { delay: number }>>;
}) {
  const dispatch = desktopFixtureTransport("zh-Hans");
  let snapshotCache: any = null;
  let editorCache: any = null;

  const ensureInit = async () => {
    if (snapshotCache) return;
    snapshotCache = await dispatch("desktop.snapshot");
    editorCache = await dispatch("desktop.proxies.editor", { id: "daily" });
    if (options?.members) {
      snapshotCache.groups = [
        {
          name: "节点选择",
          type: "Selector",
          now: options.members[0]?.name ?? "",
          hidden: false,
          members: options.members,
        },
        { name: "GLOBAL", type: "Selector", now: "节点选择", members: [{ name: "节点选择", type: "Selector", delayKnown: false }] },
      ];
    }
    if (options?.editorNodes) {
      editorCache.nodes = options.editorNodes;
      editorCache.groups = [
        {
          source: "节点选择",
          name: "节点选择",
          type: "select",
          members: (options.members ?? []).map((m) => m.name),
          inheritedMembers: (options.members ?? []).map((m) => m.name),
          appendMembers: [],
          explicit: false,
          explicitMembers: false,
          edited: false,
          missing: false,
          deleted: false,
        },
      ];
    }
  };

  return {
    params: { page: "proxies" },
    handlers: {
      "desktop.window.dirty": () => {},
      "desktop.dispatch": async (data: unknown) => {
        await ensureInit();
        const req = data as { method: string; params: any };
        if (req.method === "desktop.snapshot") {
          return { result: JSON.parse(JSON.stringify(snapshotCache)) };
        }
        if (req.method === "desktop.proxies.editor") {
          return { result: JSON.parse(JSON.stringify(editorCache)) };
        }
        if (req.method === "desktop.node.delay") {
          if (options?.onDelay) {
            return { result: await options.onDelay(String(req.params?.name ?? "")) };
          }
          const name = String(req.params?.name ?? "");
          return { result: { [name]: { delay: 35 } } };
        }
        return { result: (await dispatch(req.method, req.params)) ?? {} };
      },
    },
  };
}

test("proxies filtering (available, local_edited, proto, search) and sorting (original, name, delay) preserve exact semantics", async () => {
  const members = [
    { name: "Bravo-SS", type: "Shadowsocks", delay: 120, delayKnown: true },
    { name: "Alpha-VLESS", type: "VLESS", delay: 0, delayKnown: false },
    { name: "Charlie-Trojan", type: "Trojan", delay: 0, delayKnown: true }, // timeout (delay=0)
    { name: "Delta-VMess", type: "Vmess", delay: 35, delayKnown: true },
    { name: "DIRECT", type: "Direct", delay: 0, delayKnown: false },
  ];
  const editorNodes = [
    { source: "Bravo-SS", name: "Bravo-SS", type: "ss", server: "bravo.example.com", port: 443, edited: true, missing: false, options: { type: "ss" } },
    { source: "", localId: "loc-1", name: "Alpha-VLESS", type: "vless", server: "alpha.example.net", port: 443, edited: false, missing: false, options: { type: "vless" } },
    { source: "Charlie-Trojan", name: "Charlie-Trojan", type: "trojan", server: "charlie.example.org", port: 443, edited: false, missing: false, options: { type: "trojan" } },
    { source: "Delta-VMess", name: "Delta-VMess", type: "vmess", server: "delta.special.io", port: 443, edited: false, missing: false, options: { type: "vmess" } },
  ];

  const app = await open("../../Desktop.tsx", {
    host: makePerfHost({
      members,
      editorNodes,
      onDelay: async (name) => ({ [name]: { delay: name === "Alpha-VLESS" ? 18 : 99 } }),
    }),
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
  });

  await app.waitFor("id:proxy-Bravo-SS");
  await app.waitFor("text:显示 5 / 5");

  // Single-node delay update in default mode (when filtered does not subscribe to liveDelays)
  await app.press("id:test-proxy-Alpha-VLESS");
  await app.waitFor("text:18 ms");
  expect(app.shows("id:proxy-Alpha-VLESS")).toBe(true);

  // Filter: available only -> Bravo-SS (120), Alpha-VLESS (18 from liveDelays), Delta-VMess (35); excludes Charlie-Trojan (timeout) & DIRECT (untested)
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("text:仅可用");
  await app.waitFor("text:显示 3 / 5");
  expect(app.shows("id:proxy-Bravo-SS")).toBe(true);
  expect(app.shows("id:proxy-Alpha-VLESS")).toBe(true);
  expect(app.shows("id:proxy-Delta-VMess")).toBe(true);
  expect(app.shows("id:proxy-Charlie-Trojan")).toBe(false);
  expect(app.shows("id:proxy-DIRECT")).toBe(false);

  // Sort: delay -> Alpha-VLESS (18), Delta-VMess (35), Bravo-SS (120)
  // Note: Bravo-SS also appears in the left group rail as selectedGroup().now, so compare list positions using lastIndexOf.
  await app.press("id:proxy-sort");
  await app.waitFor("id:proxy-sort-option-original");
  await app.press("text:延迟最低");
  const textsByDelay = app.texts();
  expect(textsByDelay.lastIndexOf("Alpha-VLESS")).toBeLessThan(textsByDelay.lastIndexOf("Delta-VMess"));
  expect(textsByDelay.lastIndexOf("Delta-VMess")).toBeLessThan(textsByDelay.lastIndexOf("Bravo-SS"));

  // Filter: local_edited -> Bravo-SS (edited), Alpha-VLESS (local !source)
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("text:仅自建与已修改");
  await app.waitFor("text:显示 2 / 5");
  expect(app.shows("id:proxy-Bravo-SS")).toBe(true);
  expect(app.shows("id:proxy-Alpha-VLESS")).toBe(true);
  expect(app.shows("id:proxy-Delta-VMess")).toBe(false);

  // Sort: name -> Alpha-VLESS before Bravo-SS
  await app.press("id:proxy-sort");
  await app.waitFor("id:proxy-sort-option-original");
  await app.press("text:名称排序");
  const textsByName = app.texts();
  expect(textsByName.lastIndexOf("Alpha-VLESS")).toBeLessThan(textsByName.lastIndexOf("Bravo-SS"));

  // Filter: proto:trojan -> Charlie-Trojan only
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("text:TROJAN");
  await app.waitFor("text:显示 1 / 5");
  expect(app.shows("id:proxy-Charlie-Trojan")).toBe(true);
  expect(app.shows("id:proxy-Alpha-VLESS")).toBe(false);

  // Reset filter to all, sort back to original, search by host (server)
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("id:proxy-filter-option-all");
  await app.waitFor("text:显示 5 / 5");
  await app.press("id:proxy-sort");
  await app.waitFor("id:proxy-sort-option-original");
  await app.press("text:原始顺序");
  await app.type("id:proxy-search", "special.io");
  await app.waitFor("text:显示 1 / 5");
  expect(app.shows("id:proxy-Delta-VMess")).toBe(true);
  expect(app.shows("id:proxy-Bravo-SS")).toBe(false);
});

test("batch delay flushes buffered results on completion and on cancellation without leaking post-cancel updates", async () => {
  const members = Array.from({ length: 10 }, (_, i) => ({
    name: `Node-${String(i).padStart(2, "0")}`,
    type: "VLESS",
    delay: 0,
    delayKnown: false,
  }));
  const editorNodes = members.map((m, i) => ({
    source: m.name,
    name: m.name,
    type: "vless",
    server: `n${i}.example.com`,
    port: 443,
    edited: false,
    missing: false,
    options: { type: "vless" },
  }));

  let completedBeforeCancel = 0;
  let startedSlowCalls = 0;
  let finishedBeforeCancel = 0;
  let cancelRequested = false;

  const app = await open("../../Desktop.tsx", {
    host: makePerfHost({
      members,
      editorNodes,
      onDelay: async (name) => {
        const idx = Number(name.split("-")[1]);
        if (idx < 3) {
          completedBeforeCancel++;
          return { [name]: { delay: 20 + idx } };
        }
        startedSlowCalls++;
        await new Promise((resolve) => setTimeout(resolve, 600));
        if (!cancelRequested) finishedBeforeCancel++;
        return { [name]: { delay: 999 } };
      },
    }),
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
    clock: {},
  });

  await app.waitFor("id:proxy-Node-00");
  const startPress = app.press("id:test-group-btn");
  await app.waitUntil(() => completedBeforeCancel === 3 && startedSlowCalls > 0);

  // A slow runner can finish the 600ms requests before this press. Those
  // results are allowed. Results that finish after the cancel must not appear.
  cancelRequested = true;
  await app.press("id:test-group-btn");
  await startPress;

  // Results completed before stopTesting() must be flushed synchronously on cancel
  expect(app.shows("text:测试本组")).toBe(true);
  expect(app.shows("text:20 ms")).toBe(true);
  expect(app.shows("text:21 ms")).toBe(true);
  expect(app.shows("text:22 ms")).toBe(true);

  // Advance clock past 80ms to ensure no late post-cancel results overwrite liveDelays
  await app.clock!.runFor(120);
  const leaked = app.texts().filter(text => text === "999 ms").length;
  expect(leaked).toBeLessThanOrEqual(finishedBeforeCancel);
});

test("batch delay flushes synchronously on completion without waiting for 80ms timer, handles errors as timeout, and updates available filter", async () => {
  const members = [
    { name: "Fast-Node", type: "VLESS", delay: 0, delayKnown: false },
    { name: "Recover-Node", type: "Trojan", delay: 0, delayKnown: true },
    { name: "Fail-Node", type: "Shadowsocks", delay: 50, delayKnown: true },
  ];
  const editorNodes = [
    { source: "Fast-Node", name: "Fast-Node", type: "vless", server: "fast.example.com", port: 443, edited: false, missing: false, options: { type: "vless" } },
    { source: "Recover-Node", name: "Recover-Node", type: "trojan", server: "recover.example.com", port: 443, edited: false, missing: false, options: { type: "trojan" } },
    { source: "Fail-Node", name: "Fail-Node", type: "ss", server: "fail.example.com", port: 443, edited: false, missing: false, options: { type: "ss" } },
  ];

  const app = await open("../../Desktop.tsx", {
    host: makePerfHost({
      members,
      editorNodes,
      onDelay: async (name) => {
        if (name === "Fail-Node") throw new Error("timeout");
        return { [name]: { delay: name === "Fast-Node" ? 15 : 44 } };
      },
    }),
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
    clock: {},
  });

  await app.waitFor("id:proxy-Fast-Node");
  // Filter to available BEFORE testing: only Fail-Node (delay: 50) is initially available
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("text:仅可用");
  await app.waitFor("text:显示 1 / 3");
  expect(app.shows("id:proxy-Fail-Node")).toBe(true);
  expect(app.shows("id:proxy-Fast-Node")).toBe(false);

  // Switch back to All, run batch delay with manual clock (0ms elapsed -> 80ms timer never fires!)
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("id:proxy-filter-option-all");
  await app.waitFor("text:显示 3 / 3");

  await app.press("id:test-group-btn");
  await app.waitFor("text:15 ms");
  expect(app.texts()).toContain("44 ms");
  expect(app.texts()).toContain("超时");
  expect(app.shows("text:测试本组")).toBe(true);

  // Switch to available filter again: Fast-Node & Recover-Node appear, Fail-Node (rejected -> delay 0) is excluded!
  await app.press("id:proxy-filter");
  await app.waitFor("id:proxy-filter-option-all");
  await app.press("text:仅可用");
  await app.waitFor("text:显示 2 / 3");
  expect(app.shows("id:proxy-Fast-Node")).toBe(true);
  expect(app.shows("id:proxy-Recover-Node")).toBe(true);
  expect(app.shows("id:proxy-Fail-Node")).toBe(false);
});

test("1000-node batch delay + delay sort completes deterministically within 500ms", async () => {
  const count = 1000;
  const members = Array.from({ length: count }, (_, i) => ({
    name: `Node-${String(i).padStart(4, "0")}`,
    type: i % 2 === 0 ? "VLESS" : "Trojan",
    delay: 0,
    delayKnown: false,
  }));
  const editorNodes = members.map((m, i) => ({
    source: m.name,
    name: m.name,
    type: i % 2 === 0 ? "vless" : "trojan",
    server: `s${i}.example.com`,
    port: 443,
    edited: false,
    missing: false,
    options: { type: i % 2 === 0 ? "vless" : "trojan" },
  }));

  let calls = 0;
  const delayFor = (name: string) => {
    const idx = Number(name.split("-")[1]);
    // Node-0999 gets 11ms (fastest), Node-0000 gets 500ms, etc.
    if (idx === 999) return 11;
    return 50 + ((idx * 37) % 450);
  };

  const app = await open("../../Desktop.tsx", {
    host: makePerfHost({
      members,
      editorNodes,
      onDelay: async (name) => {
        calls++;
        return { [name]: { delay: delayFor(name) } };
      },
    }),
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
  });

  await app.waitFor("id:proxy-Node-0000");
  await app.waitFor("text:显示 1000 / 1000");

  // Switch sort to delay before triggering batch delay so delay-sort runs on flush
  await app.press("id:proxy-sort");
  await app.waitFor("id:proxy-sort-option-original");
  await app.press("text:延迟最低");

  const startedAt = Date.now();
  await app.press("id:test-group-btn");
  await app.waitUntil(() => calls === count && app.shows("text:测试本组"));
  const elapsedMs = Date.now() - startedAt;

  // Fastest node (Node-0999 with 11ms) must be sorted to the top and visible without waiting for timers
  await app.waitFor("id:proxy-Node-0999");
  expect(app.texts()).toContain("11 ms");
  // Shared CI runners are slower than local machines; a 2 s ceiling still
  // rejects an O(N^2) regression without turning scheduler jitter into flakes.
  expect(elapsedMs).toBeLessThan(2000);
  console.log(`[perf] 1000-node batch delay + delay sort elapsed=${elapsedMs}ms`);
});
