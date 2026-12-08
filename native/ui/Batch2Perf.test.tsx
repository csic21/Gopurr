import { computed, signal } from "nsh";
import { expect, open, test } from "nsh/test";
import { desktopFixtureTransport } from "./src/desktop/fixture";
import { connectionMatches } from "./src/desktop/connections";
import { filterRules } from "./src/desktop/rules";
import { fixtureTransport } from "./src/fixture";
import { usePreviewTransport } from "./src/client";
import {
  acceptStatus, flushLiveDelays, groups, liveDelays, refreshGroups,
  resetLiveDelays, status, testNodeDelay,
} from "./src/mobile/store";
import { buildBatchDeleteNodesEdits } from "./src/mobile/nodes";
import type { ProxyEditorPayload } from "./src/client";

function makeDesktopPerfHost(options: {
  page: "rules" | "conns" | "proxies" | "subs";
  effectiveRules?: any[];
  connections?: any[];
  editorOverride?: (baseEditor: any) => any;
  onSnapshot?: (params: any, snap: any) => any;
}) {
  const dispatch = desktopFixtureTransport("en");
  let baseSnap: any = null;
  let editorModel: any = null;
  const calls: { method: string; params: any }[] = [];

  const ensureInit = async () => {
    if (baseSnap) return;
    baseSnap = await dispatch("desktop.snapshot");
    baseSnap.prefs.language = "en";
    if (options.effectiveRules) baseSnap.effectiveRules = options.effectiveRules;
    if (options.connections) baseSnap.connections = options.connections;
    editorModel = await dispatch("desktop.proxies.editor", { id: "backup" });
    if (options.editorOverride) {
      editorModel = options.editorOverride(editorModel);
    }
  };

  return {
    calls,
    host: {
      params: { page: options.page },
      handlers: {
        "desktop.window.dirty": () => {},
        "desktop.dispatch": async (data: unknown) => {
          await ensureInit();
          const req = data as { method: string; params: any };
          calls.push(req);
          if (req.method === "desktop.snapshot") {
            const snap = JSON.parse(JSON.stringify(baseSnap));
            return { result: options.onSnapshot ? options.onSnapshot(req.params, snap) : snap };
          }
          if (req.method === "desktop.proxies.editor") {
            const id = String(req.params?.id || "daily");
            if (id === "backup" && options.editorOverride) {
              return { result: JSON.parse(JSON.stringify(editorModel)) };
            }
            const res = await dispatch(req.method, req.params);
            return { result: options.editorOverride ? options.editorOverride(res) : res };
          }
          return { result: (await dispatch(req.method, req.params)) ?? {} };
        },
        "desktop.clipboard.write": () => ({ written: true }),
      },
    },
  };
}

test("RulesPage filters 5,000 rules once per change and handles incremental unchanged ticks", async () => {
  const rules = Array.from({ length: 5000 }, (_, i) => ({
    type: i % 2 === 0 ? "DOMAIN-SUFFIX" : "IP-CIDR",
    payload: i === 4999 ? "special.target.example.org" : `rule-${i}.example.com`,
    adapter: i % 3 === 0 ? "DIRECT" : "节点选择",
  }));

  let tick = 0;
  const h = makeDesktopPerfHost({
    page: "rules",
    effectiveRules: rules,
    onSnapshot: (params, snap) => {
      tick++;
      snap.revisions = {
        profiles: "p-1",
        groups: "slim:g-1",
        effectiveRules: "r-1",
      };
      if (tick > 1 && params?.known?.effectiveRules === "r-1") {
        delete snap.effectiveRules;
        delete snap.groups;
        delete snap.profiles;
        snap.unchanged = ["effectiveRules", "groups", "profiles"];
      }
      return snap;
    },
  });

  const app = await open("./Desktop.tsx", {
    host: h.host,
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "en-US",
    clock: {},
  });

  await app.waitFor("id:rules-search");
  await app.waitFor("text:Showing 5000 / 5000 · Target is the strategy used after a match");

  const startMs = Date.now();
  await app.type("id:rules-search", "special.target");
  await app.waitFor("text:Showing 1 / 5000 · Target is the strategy used after a match");
  const filterElapsed = Date.now() - startMs;
  expect(app.texts()).toContain("special.target.example.org");
  expect(filterElapsed).toBeLessThan(800);

  // Trigger a refresh via polling / snapshot and verify incremental `known` skips re-sending effectiveRules
  const beforePollCalls = h.calls.filter(c => c.method === "desktop.snapshot").length;
  await app.clock!.runFor(1200);
  await app.waitUntil(() => h.calls.filter(c => c.method === "desktop.snapshot").length > beforePollCalls);
  const pollReq = h.calls.filter(c => c.method === "desktop.snapshot").at(-1)!;
  expect(pollReq.params.known).toMatchObject({
    effectiveRules: "r-1",
    groups: "slim:g-1",
    profiles: "p-1",
  });
  expect(app.texts()).toContain("special.target.example.org");

  // Direct unit check on filterRules + computed single-eval behavior over 10,000 rules
  const big = [...rules, ...rules];
  let evalCount = 0;
  const qSig = signal("");
  const memoVisible = computed(() => {
    evalCount++;
    return filterRules(big, qSig(), "");
  });
  expect(memoVisible().length).toBe(10000);
  expect(memoVisible().length).toBe(10000);
  expect(memoVisible().length).toBe(10000);
  expect(memoVisible().length).toBe(10000);
  expect(evalCount).toBe(1);

  const t0 = Date.now();
  qSig.set("special.target");
  expect(memoVisible().length).toBe(2);
  expect(memoVisible().length).toBe(2);
  expect(memoVisible().length).toBe(2);
  expect(memoVisible().length).toBe(2);
  expect(evalCount).toBe(2);
  expect(Date.now() - t0).toBeLessThan(100);
});

test("ConnectionsPage short-circuits blank query with 0 per-row property/string allocations", async () => {
  // 1. Direct short-circuit verification: a Proxy throwing on any property read proves 0 per-row allocations on blank query.
  let propertyReads = 0;
  const guardedConn = new Proxy(
    { host: "api.github.com", process: "curl", chains: ["Proxy"] },
    {
      get(target, prop) {
        propertyReads++;
        return (target as any)[prop];
      },
    },
  );
  expect(connectionMatches(guardedConn, "")).toBe(true);
  expect(connectionMatches(guardedConn, "   ")).toBe(true);
  expect(propertyReads).toBe(0);
  expect(connectionMatches(guardedConn, "github")).toBe(true);
  expect(propertyReads).toBeGreaterThan(0);

  // 2. Full ConnectionsPage with 2,000 connections & blank search query
  const conns = Array.from({ length: 2000 }, (_, i) => ({
    id: `conn-${i}`,
    host: i === 1999 ? "needle.special.internal" : `host-${i}.example.com`,
    process: "curl",
    processPath: "/usr/bin/curl",
    network: "TCP",
    source: "127.0.0.1:51000",
    destination: "1.1.1.1:443",
    rule: "DOMAIN-SUFFIX",
    rulePayload: "example.com",
    chain: "Proxy",
    chains: ["Proxy"],
    up: 100 + i,
    down: 200 + i,
    start: "2026-11-07T08:35:00Z",
  }));

  const h = makeDesktopPerfHost({ page: "conns", connections: conns });
  const app = await open("./Desktop.tsx", {
    host: h.host,
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "en-US",
  });

  await app.waitFor("id:connections-search");
  await app.waitFor("text:2000 total");

  const t0 = Date.now();
  await app.type("id:connections-search", "needle.special");
  await app.waitFor("text:1 total");
  expect(app.shows("id:connection-conn-1999")).toBe(true);
  expect(Date.now() - t0).toBeLessThan(800);

  await app.press("id:connections-search-clear");
  await app.waitFor("text:2000 total");
});

test("Desktop ProxyEditorPanel virtualizes 1,000 nodes & group members cleanly at 1060x720 and 840x560", async () => {
  const manyNodes = Array.from({ length: 1000 }, (_, i) => ({
    source: `Node-${String(i).padStart(4, "0")}`,
    name: `Node-${String(i).padStart(4, "0")}`,
    type: "vless",
    server: `s${i}.example.com`,
    port: 443,
    edited: i === 0,
    missing: false,
    options: { type: "vless" },
  }));
  const manyNames = manyNodes.map(n => n.name);
  const h = makeDesktopPerfHost({
    page: "subs",
    editorOverride: (base) => ({
      ...base,
      nodes: manyNodes,
      groups: [
        {
          source: "节点选择",
          name: "节点选择",
          type: "select",
          members: manyNames,
          inheritedMembers: manyNames,
          appendMembers: [],
          explicit: true,
          explicitMembers: true,
          edited: true,
          missing: false,
          deleted: false,
        },
      ],
    }),
  });

  const app = await open("./Desktop.tsx", {
    host: h.host,
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "en-US",
  });

  await app.waitFor("id:overlay-pill-backup");
  await app.press("id:overlay-pill-backup");
  await app.waitFor("id:profile-proxy-manager-dialog");
  await app.waitFor("id:profile-manager-nodes-list");

  const largeLayout = app.layout("id:profile-manager-nodes-list");
  expect(largeLayout).toBeTruthy();
  expect(largeLayout!.height).toBeGreaterThan(150);
  expect(app.texts()).toContain("Node-0000");

  // Search filters down to Node-0999
  await app.type("id:profile-manager-search", "Node-0999");
  await app.waitFor("text:Node-0999");
  expect(app.texts()).not.toContain("Node-0000");
  await app.clear("id:profile-manager-search");
  await app.waitFor("text:Node-0000");

  // Verify 840x560 compact layout keeps list non-collapsed and within modal bounds
  await app.setViewport(840, 560);
  const compactLayout = app.layout("id:profile-manager-nodes-list");
  expect(compactLayout).toBeTruthy();
  expect(compactLayout!.height).toBeGreaterThan(120);
  expect(compactLayout!.height).toBeLessThanOrEqual(210);

  // Switch to Groups tab and open GroupEditorFields with 1,000 explicit members
  await app.press("text:Groups (1)");
  await app.waitFor("id:profile-manager-groups-list");
  const groupsLayout = app.layout("id:profile-manager-groups-list");
  expect(groupsLayout).toBeTruthy();
  expect(groupsLayout!.height).toBeGreaterThan(45);

  await app.press("text:Edit");
  await app.waitFor("id:group-editor-members-list");
  const membersLayout = app.layout("id:group-editor-members-list");
  expect(membersLayout).toBeTruthy();
  expect(membersLayout!.height).toBeGreaterThan(150);
});

test("mobile store 1,000-node batch delay runs without O(N*G*M) cloning and reconciles on refreshGroups", async () => {
  const count = 1000;
  const members = Array.from({ length: count }, (_, i) => ({
    name: `MNode-${String(i).padStart(4, "0")}`,
    type: "VLESS",
  }));
  const multiGroups = Array.from({ length: 10 }, (_, gIdx) => ({
    name: `Group-${gIdx}`,
    type: "Selector",
    now: members[0].name,
    hidden: false,
    members: members.map(m => ({ ...m })),
  }));

  usePreviewTransport(async (method, params) => {
    if (method === "proxies.delay") {
      const name = String(params.name ?? "");
      const idx = Number(name.split("-")[1]);
      return { name, delay: 10 + (idx % 200) };
    }
    if (method === "proxies.groups") {
      return {
        groups: multiGroups.map(g => ({
          ...g,
          members: g.members.slice(0, 500).map((m, i) => ({
            ...m,
            ...(i === 0 ? { delay: 77 } : {}),
          })),
        })),
      };
    }
    return {};
  });

  acceptStatus({
    apiVersion: 1,
    running: true,
    activeProfile: "p1",
    mixedPort: 7890,
    mode: "rule",
    systemProxy: false,
    tun: false,
    vpnSupported: false,
    capabilities: { systemProxy: false, tun: false },
    traffic: { up: 0, down: 0, upTotal: 0, downTotal: 0, connections: 0, memory: 0, at: 0 },
  });
  resetLiveDelays();
  groups.set(multiGroups);
  const initialGroupsIdentity = groups();

  const startedAt = Date.now();
  await Promise.all(
    members.map(m => testNodeDelay(m.name, { buffered: true })),
  );
  flushLiveDelays();
  const elapsedMs = Date.now() - startedAt;

  // groups() reference must NEVER have been cloned or replaced across 1,000 node completions!
  expect(groups()).toBe(initialGroupsIdentity);
  expect(Object.keys(liveDelays()).length).toBe(count);
  expect(liveDelays()["MNode-0000"]).toBe(10);
  expect(liveDelays()["MNode-0999"]).toBe(10 + (999 % 200));
  expect(elapsedMs).toBeLessThan(500);

  // refreshGroups() reconciles: drops removed nodes (500..999) and drops nodes where server returned a delay (0)
  await refreshGroups();
  expect(liveDelays()["MNode-0000"]).toBeUndefined();
  expect(liveDelays()["MNode-0001"]).toBe(11);
  expect(liveDelays()["MNode-0500"]).toBeUndefined();

  // Switching activeProfile clears liveDelays so same-name nodes never retain old delays
  acceptStatus({
    ...status()!,
    activeProfile: "p2",
  });
  expect(liveDelays()).toEqual({});
});

test("mobile handleBatchDelete deletes multiple local nodes in ONE proxies.save RPC call", async () => {
  // 1. Unit check buildBatchDeleteNodesEdits merges N deletions into one compact ProxyEdits
  const editorPayload: ProxyEditorPayload = {
    id: "p1",
    profileId: "p1",
    profileName: "Sub",
    profileKind: "url",
    isPureLocal: false,
    edits: {
      nodes: Array.from({ length: 20 }, (_, i) => ({
        source: "",
        localId: `loc-${i}`,
        name: `Local-${i}`,
        server: `l${i}.example.com`,
        port: 443,
        options: { type: "vless" },
      })),
      groups: [
        { source: "Select", appendMembers: Array.from({ length: 20 }, (_, i) => `Local-${i}`) },
      ],
    },
    nodes: Array.from({ length: 20 }, (_, i) => ({
      source: "",
      localId: `loc-${i}`,
      name: `Local-${i}`,
      type: "vless",
      server: `l${i}.example.com`,
      port: 443,
      options: { type: "vless" },
      edited: false,
      missing: false,
    })),
    groups: [
      {
        source: "Select",
        name: "Select",
        type: "select",
        members: ["DIRECT", ...Array.from({ length: 20 }, (_, i) => `Local-${i}`)],
        inheritedMembers: ["DIRECT"],
        appendMembers: Array.from({ length: 20 }, (_, i) => `Local-${i}`),
        explicit: false,
        explicitMembers: false,
        edited: true,
        missing: false,
        deleted: false,
        use: [],
        includeAll: false,
      },
    ],
    options: [],
    availableNames: [],
    providerNodes: [],
  };
  const mergedDelete = buildBatchDeleteNodesEdits(editorPayload, editorPayload.nodes.slice(0, 15));
  expect(mergedDelete?.nodes?.length).toBe(5);
  expect(mergedDelete?.groups?.[0]?.appendMembers?.length).toBe(5);

  // 2. End-to-end UI batch delete in App.tsx sends exactly ONE proxies.save RPC
  const dispatch = fixtureTransport();
  const saveCalls: any[] = [];
  const bridge = {
    handlers: {
      "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true },
      "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
      "engine.dispatch": async (data: unknown) => {
        const req = data as { method: string; params: Record<string, unknown> };
        if (req.method === "proxies.save") saveCalls.push(req.params);
        return { result: await dispatch(req.method, req.params) };
      },
    },
  };

  const app = await open("./App.tsx", { host: bridge, locale: "en-US", width: 390, height: 844 });
  await app.press("id:nav-proxies");
  await app.waitFor("id:nodes-add-btn");

  // Add 3 local nodes in one parse batch
  await app.press("id:nodes-add-btn");
  await app.waitFor("id:add-node-paste");
  await app.press("id:add-node-paste");
  await app.waitFor("id:paste-links-input");
  await app.type(
    "id:paste-links-input",
    [
      "vless://11111111-2222-3333-4444-555555555555@a.example.com:443#LocalA",
      "vless://11111111-2222-3333-4444-555555555555@b.example.com:443#LocalB",
      "vless://11111111-2222-3333-4444-555555555555@c.example.com:443#LocalC",
    ].join("\n"),
  );
  await app.press("id:paste-links-parse");
  await app.waitFor("id:parse-preview-confirm");
  await app.press("id:parse-preview-confirm");
  await app.waitFor("id:node-LocalA");

  saveCalls.length = 0;

  // Enter batch select mode, pick LocalA, LocalB, LocalC, and batch delete
  await app.press("id:all-groups-trigger");
  await app.waitFor("id:nodes-batch-toggle");
  await app.press("id:nodes-batch-toggle");
  await app.waitFor("id:nodes-batch-bar");

  await app.press("id:node-LocalA");
  await app.press("id:node-LocalB");
  await app.press("id:node-LocalC");
  await app.waitFor("text:3 selected");

  app.onDialog(() => "Delete local");
  await app.press("id:nodes-batch-bar >> text:Delete");
  await app.waitFor("id:nodes-batch-bar", { state: "gone" });

  expect(saveCalls.length).toBe(1);
  expect(app.shows("id:node-LocalA")).toBe(false);
  expect(app.shows("id:node-LocalB")).toBe(false);
  expect(app.shows("id:node-LocalC")).toBe(false);
});

test("mobile ParsePreviewPage toggles 1,000 parsed nodes smoothly with O(1) lookups and virtualized List", async () => {
  const dispatch = fixtureTransport();
  const parsed1000 = Array.from({ length: 1000 }, (_, i) => ({
    name: `Parsed-${String(i).padStart(4, "0")}`,
    type: "vless",
    server: `p${i}.example.com`,
    port: 443,
    options: { type: "vless", uuid: "11111111-2222-3333-4444-555555555555", tls: true },
  }));

  const app = await open("./App.tsx", {
    host: {
      handlers: {
        "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          if (req.method === "proxies.parse") {
            return { result: { kind: "nodes", nodes: parsed1000 } };
          }
          return { result: await dispatch(req.method, req.params) };
        },
      },
    },
    locale: "en-US",
    width: 390,
    height: 844,
  });

  await app.press("id:nav-proxies");
  await app.waitFor("id:nodes-add-btn");
  await app.press("id:nodes-add-btn");
  await app.waitFor("id:add-node-paste");
  await app.press("id:add-node-paste");
  await app.waitFor("id:paste-links-input");
  await app.type("id:paste-links-input", "batch-1000");

  const openStart = Date.now();
  await app.press("id:paste-links-parse");
  await app.waitFor("id:parse-preview-confirm");
  const openElapsed = Date.now() - openStart;
  expect(app.texts()).toContain("1000 / 1000 selected");
  expect(openElapsed).toBeLessThan(1000);

  const toggleStart = Date.now();
  await app.press("id:parsed-node-0");
  await app.press("id:parsed-node-1");
  await app.press("id:parsed-node-2");
  await app.waitFor("text:997 / 1000 selected");
  const toggleElapsed = Date.now() - toggleStart;
  expect(toggleElapsed).toBeLessThan(500);

  await app.press("id:parse-preview-confirm");
  await app.waitFor("id:nodes-add-btn");
  const saveCall = app.host.calls().find(c => (c.data as { method?: string })?.method === "proxies.save");
  expect((saveCall?.data as { params?: { edits?: { nodes?: unknown[] } } }).params?.edits?.nodes?.length).toBe(997);
});

test("mobile Nodes page runs 1,000-node batch delay + latency sort smoothly and flushes synchronously on cancel", async () => {
  const count = 1000;
  const members = Array.from({ length: count }, (_, i) => ({
    name: `MNode-${String(i).padStart(4, "0")}`,
    type: "VLESS",
  }));
  const dispatch = fixtureTransport();
  let delayCalls = 0;

  const app = await open("./App.tsx", {
    host: {
      handlers: {
        "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          if (req.method === "proxies.groups") {
            return {
              result: {
                groups: [
                  { name: "代理选择", type: "Selector", now: members[0].name, hidden: false, members },
                  { name: "GLOBAL", type: "Selector", now: "代理选择", hidden: false, members: [{ name: "代理选择", type: "Selector" }] },
                ],
                preview: false,
              },
            };
          }
          if (req.method === "proxies.delay") {
            delayCalls++;
            const name = String(req.params.name ?? "");
            const idx = Number(name.split("-")[1]);
            return { result: { name, delay: idx === 999 ? 11 : 50 + (idx % 300) } };
          }
          return { result: await dispatch(req.method, req.params) };
        },
      },
    },
    locale: "en-US",
    width: 390,
    height: 844,
  });

  await app.press("id:nav-proxies");
  await app.waitFor("id:node-MNode-0000");

  // Sort by latency first so flush updates sorted order directly
  await app.press("id:nodes-filter-btn");
  await app.waitFor("id:nodes-sort-delay");
  await app.press("id:nodes-sort-delay");
  await app.press("id:filter-done-btn");

  const startedAt = Date.now();
  await app.press("id:test-group");
  await app.waitUntil(() => delayCalls === count && app.shows("text:Test group"));
  const elapsedMs = Date.now() - startedAt;

  await app.waitFor("id:node-MNode-0999");
  expect(app.texts()).toContain("11 ms");
  // Shared CI runners jitter well above local timings; keep the throughput
  // guard generous enough to reject an O(N^2) regression without flaking.
  expect(elapsedMs).toBeLessThan(2000);
});

test("mobile Nodes page batch delay flushes synchronously on cancellation without leaking post-cancel results", async () => {
  const members = Array.from({ length: 12 }, (_, i) => ({
    name: `CNode-${String(i).padStart(2, "0")}`,
    type: "VLESS",
  }));
  const dispatch = fixtureTransport();
  let completedFast = 0;
  let startedSlow = 0;
  let finishedBeforeCancel = 0;
  let cancelRequested = false;

  const app = await open("./App.tsx", {
    host: {
      handlers: {
        "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          if (req.method === "proxies.groups") {
            return {
              result: {
                groups: [
                  { name: "代理选择", type: "Selector", now: members[0].name, hidden: false, members },
                ],
                preview: false,
              },
            };
          }
          if (req.method === "proxies.delay") {
            const name = String(req.params.name ?? "");
            const idx = Number(name.split("-")[1]);
            if (idx < 3) {
              completedFast++;
              return { result: { name, delay: 20 + idx } };
            }
            startedSlow++;
            await new Promise(resolve => setTimeout(resolve, 600));
            if (!cancelRequested) finishedBeforeCancel++;
            return { result: { name, delay: 999 } };
          }
          return { result: await dispatch(req.method, req.params) };
        },
      },
    },
    locale: "en-US",
    width: 390,
    height: 844,
    clock: {},
  });

  await app.press("id:nav-proxies");
  await app.waitFor("id:node-CNode-00");

  const startPress = app.press("id:test-group");
  await app.waitUntil(() => completedFast === 3 && startedSlow > 0);

  // A slow runner can finish the 600ms requests before this press. Those
  // results are allowed. Results that finish after the cancel must not appear.
  cancelRequested = true;
  await app.press("id:test-group");
  await startPress;

  expect(app.shows("text:Test group")).toBe(true);
  expect(app.texts()).toContain("20 ms");
  expect(app.texts()).toContain("21 ms");
  expect(app.texts()).toContain("22 ms");

  await app.clock!.runFor(700);
  const leaked = app.texts().filter(text => text === "999 ms").length;
  expect(leaked).toBeLessThanOrEqual(finishedBeforeCancel);
});

test("desktop client drops slim groups revision when navigating from overview to proxies and sends full revision afterwards", async () => {
  const h = makeDesktopPerfHost({
    page: "rules",
    onSnapshot: (params, snap) => {
      const p = params?.page ?? "overview";
      if (p === "overview") {
        snap.revisions = { profiles: "p-1", groups: "slim:g-1" };
        snap.groups = snap.groups.map((g: any) => ({ ...g, members: [] }));
      } else if (p === "proxies") {
        snap.revisions = { profiles: "p-1", groups: "full:g-1" };
        if (params?.known?.groups === "full:g-1") {
          delete snap.groups;
          snap.unchanged = ["groups"];
        }
      }
      return snap;
    },
  });
  h.host.params = { page: "overview" as any };

  const app = await open("./Desktop.tsx", {
    host: h.host,
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "en-US",
    clock: {},
  });

  await app.waitFor("id:desktop-overview");
  await app.press("id:desktop-nav-proxies");
  await app.waitFor("id:proxy-香港 01");

  const snapCalls = () => h.calls.filter(c => c.method === "desktop.snapshot");
  const navProxiesReq = snapCalls().find(c => c.params?.page === "proxies")!;
  expect(navProxiesReq.params.known?.profiles).toBe("p-1");
  expect(navProxiesReq.params.known?.groups).toBeUndefined();

  // Subsequent poll on proxies sends full:g-1
  const before = snapCalls().length;
  await app.clock!.runFor(1200);
  await app.waitUntil(() => snapCalls().length > before);
  const pollProxiesReq = snapCalls().at(-1)!;
  expect(pollProxiesReq.params.known?.groups).toBe("full:g-1");
  expect(app.shows("id:proxy-香港 01")).toBe(true);
});
