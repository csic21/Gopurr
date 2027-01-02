import { expect, open, test } from "nsh/test";
import { fixtureTransport } from "./fixture";
import { buildOptionsFromDraft, draftFromNode } from "./mobile/node-editor";
import { parseAdvancedYaml } from "./mobile/proxy-helpers";

function host(empty = false) {
  const dispatch = fixtureTransport(empty);
  return { handlers: { "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true }, "android.file.save": { saved: true }, "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true }, "engine.dispatch": async (data: unknown) => {
    const request = data as { method: string; params: Record<string, unknown> };
    return { result: await dispatch(request.method, request.params) };
  } } };
}

test("mobile polling stops while hidden and resumes with fresh lists", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US", clock: {} });
  await app.waitFor("text:Local proxy running");
  // The initial status arrives before the profile/group promises. Establish
  // a completed initial refresh before measuring the background interval.
  await app.waitFor("text:日常使用 / Everyday");
  const count = () => app.host.calls().filter(c => c.name === "engine.dispatch").length;
  await app.setLifecycle("background");
  const hidden = count();
  await app.clock!.runFor(30000);
  expect(count()).toBe(hidden);
  await app.setLifecycle("active");
  await app.waitUntil(() => count() >= hidden + 3);
  expect(count()).toBe(hidden + 3);
  expect(app.host.calls().filter(c => c.name === "engine.dispatch").slice(hidden).map(c => (c.data as {method:string}).method).sort()).toEqual(["engine.status", "profiles.list", "proxies.groups"]);
  await app.setLifecycle("inactive");
  const inactive = count();
  await app.clock!.runFor(12000);
  expect(count()).toBe(inactive);
});

test("mobile profile export saves exported YAML through the system file dialog", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "zh-CN" });
  await app.waitFor("text:日常使用 / Everyday");
  await app.press("id:nav-profiles");
  await app.waitFor("text:日常使用 / Everyday");
  await app.press("id:more-fixture-profile");
  await app.waitFor("id:sheet-export-fixture-profile");
  await app.press("id:sheet-export-fixture-profile");
  await app.waitUntil(() => app.host.calls().some(c => c.name === "android.file.save"));
  const save = app.host.calls().find(c => c.name === "android.file.save")!;
  expect(String((save.data as { name?: string }).name).endsWith(".yaml")).toBe(true);
  expect(String((save.data as { content?: string }).content)).toContain("MATCH,DIRECT");
  expect(app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.export")).toBe(true);
  await app.waitFor("text:配置已导出");
});

test("mobile single-node export copies share URI and saves YAML", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "zh-CN" });
  await app.waitFor("text:日常使用 / Everyday");
  await app.press("id:nav-proxies");
  await app.waitFor("id:node-more-示例节点 / Example proxy");
  await app.press("id:node-more-示例节点 / Example proxy");
  await app.waitFor("id:node-action-export");
  await app.press("id:node-action-export");
  await app.waitFor("id:mobile-node-export-preview");
  await app.press("id:mobile-node-export-copy");
  await app.waitUntil(() => (app.clipboard() ?? "").includes("://"));
  expect(app.host.calls().some(c => (c.data as { method?: string })?.method === "proxies.exportNode")).toBe(true);
  await app.press("id:mobile-node-export-tab-yaml");
  await app.press("id:mobile-node-export-save");
  await app.waitUntil(() => app.host.calls().some(c => c.name === "android.file.save"));
  const save = app.host.calls().find(c => c.name === "android.file.save")!;
  expect(String((save.data as { name?: string }).name).endsWith(".yaml")).toBe(true);
  expect(String((save.data as { content?: string }).content)).toContain("proxies:");
});

test("mobile polls status less often away from Overview and refreshes only visible groups", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US", clock: {} });
  await app.waitFor("text:Local proxy running");
  await app.wait(100);
  const count = (method: string) => app.host.calls().filter(c => (c.data as { method?: string })?.method === method).length;
  let before = count("engine.status");
  await app.clock!.runFor(1600);
  await app.clock!.runFor(1600);
  expect(count("engine.status") - before).toBe(2);
  await app.press("id:nav-settings");
  await app.wait(100);
  before = count("engine.status");
  const profiles = count("profiles.list");
  const groups = count("proxies.groups");
  await app.clock!.runFor(6100);
  await app.clock!.runFor(6100);
  expect(count("engine.status") - before).toBe(2);
  expect(count("profiles.list")).toBe(profiles);
  expect(count("proxies.groups")).toBe(groups);
  await app.press("id:nav-proxies");
  await app.wait(100);
  const proxyProfiles = count("profiles.list");
  const proxyGroups = count("proxies.groups");
  await app.clock!.runFor(9100);
  await app.clock!.runFor(9100);
  expect(count("proxies.groups") - proxyGroups).toBe(2);
  expect(count("profiles.list")).toBe(proxyProfiles);
});

test("states local proxy and device routing independently", async () => {
  const app = await open("../App.tsx", { host: host(), width: 840, height: 560, locale: "en-US", platform: "macos" });
  await app.waitFor("text:Local proxy running");
  expect(app.texts()).toContain("Starting the local proxy does not route device traffic automatically.");
  expect(app.enabled("id:toggle-engine")).toBe(true);
  await app.press("id:toggle-engine");
  await app.waitFor("text:Disconnected");
});

test("first import is selected without starting; Overview connects and another profile explicitly activates", async () => {
  const app = await open("../App.tsx", { host: host(true), locale: "en-US" });
  await app.press("id:nav-profiles");
  expect(app.enabled("id:import-profile")).toBe(false);
  await app.type("id:profile-name", "Everyday");
  await app.type("id:profile-url", "https://example.invalid/profile.yaml");
  await app.press("id:import-profile");
  await app.waitFor("text:Selected");
  expect(app.host.calls().some((c) => (c.data as { method?: string })?.method === "profiles.activate")).toBe(false);
  expect(app.host.calls().some((c) => (c.data as { method?: string })?.method === "engine.start")).toBe(false);
  expect(app.shows("id:active-tag-imported")).toBe(true);
  expect(app.shows("id:activate-imported")).toBe(false);
  await app.press("id:nav-overview");
  await app.waitFor("text:Disconnected");
  await app.waitUntil(() => app.enabled("id:toggle-engine"));
  await app.press("id:toggle-engine");
  await app.waitFor("text:Local proxy running");
  await app.press("id:nav-profiles");
  await app.press("id:add-profile");
  await app.type("id:profile-name", "Second profile");
  await app.type("id:profile-url", "https://example.invalid/second.yaml");
  await app.press("id:import-profile");
  await app.waitFor("text:Second profile");
  await app.waitUntil(() => app.enabled("id:activate-imported-2"));
  await app.press("id:activate-imported-2");
  await app.waitUntil(() => app.host.calls().some((c) => (c.data as { method?: string; params?: { id?: string } })?.method === "profiles.activate" && (c.data as { params?: { id?: string } }).params?.id === "imported-2"));
  await app.press("id:nav-overview");
  await app.waitFor("text:Second profile");
});

test("latency testing does not switch a node; selection is explicit", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US" });
  await app.press("id:nav-proxies");
  await app.waitFor("id:delay-示例节点 / Example proxy");
  await app.press("id:delay-示例节点 / Example proxy");
  await app.waitFor("text:12 ms");
  expect(app.host.calls().some((c) => (c.data as { method?: string })?.method === "proxies.select")).toBe(false);
  await app.press("id:node-示例节点 / Example proxy");
  expect(app.host.calls().some((c) => (c.data as { method?: string })?.method === "proxies.select")).toBe(true);
  // DIRECT's selected helper changes back to its raw type only after the UI
  // has actually moved selection to the other node.
  await app.waitFor("text:Direct");
  await app.type("id:node-search", "no-match");
  await app.waitFor("text:No matching nodes");
  await app.press("text:Reset filter");
  await app.waitFor("id:node-DIRECT");
});

test("saved nodes remain searchable after disconnect without starting or testing", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US", clock: {} });
  await app.waitFor("text:Local proxy running");
  await app.press("id:toggle-engine");
  await app.waitFor("text:Disconnected");
  await app.press("id:nav-proxies");
  await app.waitFor("id:node-示例节点 / Example proxy");
  expect(app.texts()).toContain("Disconnected · Browse saved nodes. Connect to switch or test.");
  expect(app.texts()).toContain("For next connection");
  expect(app.enabled("id:node-示例节点 / Example proxy")).toBe(false);
  expect(app.enabled("id:delay-示例节点 / Example proxy")).toBe(false);
  expect(app.enabled("id:test-group")).toBe(false);
  await app.type("id:node-search", "no-match");
  await app.waitFor("text:No matching nodes");
  await app.press("text:Reset filter");
  await app.waitFor("id:node-DIRECT");
  const groupCalls = () => app.host.calls().filter(c => (c.data as { method?: string })?.method === "proxies.groups").length;
  const before = groupCalls();
  await app.clock!.runFor(20000);
  expect(groupCalls()).toBe(before);
  const methods = app.host.calls().map(c => (c.data as { method?: string })?.method);
  expect(methods).not.toContain("engine.start");
  expect(methods).not.toContain("proxies.delay");
  expect(methods).not.toContain("proxies.select");
});

test("first import shows offline nodes, and missing provider cache is explained", async () => {
  const bridge = host(true), original = bridge.handlers["engine.dispatch"];
  bridge.handlers["engine.dispatch"] = async (data: unknown) => {
    const reply = await original(data);
    if ((data as { method: string }).method === "proxies.groups") {
      return { result: { ...(reply.result as object), incomplete: true } } as never;
    }
    return reply;
  };
  const app = await open("../App.tsx", { host: bridge, locale: "en-US" });
  await app.press("id:nav-proxies");
  await app.waitFor("text:No profile selected");
  await app.press("text:Open profiles");
  await app.type("id:profile-name", "Offline");
  await app.type("id:profile-url", "https://example.invalid/offline.yaml");
  await app.press("id:import-profile");
  await app.waitFor("text:Selected");
  await app.press("id:nav-proxies");
  await app.waitFor("id:node-示例节点 / Example proxy");
  expect(app.texts()).toContain("Some provider nodes have no local preview. Connect to load the full list.");
  expect(app.host.calls().some(c => ["engine.start", "android.connect", "profiles.activate"].includes((c.data as { method?: string })?.method ?? c.name))).toBe(false);
});

test("failed imports preserve the draft and never become successful", async () => {
  const bridge = host(true);
  const original = bridge.handlers["engine.dispatch"];
  bridge.handlers["engine.dispatch"] = async (data: unknown) => {
    if ((data as { method: string }).method === "profiles.import") return { error: { code: "invalid_config", message: "The profile was rejected." } } as never;
    return original(data);
  };
  const app = await open("../App.tsx", { host: bridge, locale: "en-US" });
  await app.press("id:nav-profiles");
  await app.type("id:profile-name", "Keep draft");
  await app.type("id:profile-url", "https://example.invalid/bad.yaml");
  await app.press("id:import-profile");
  await app.waitFor("text:The profile was rejected.");
  expect(app.value("id:profile-name")).toBe("Keep draft");
  expect(app.enabled("id:import-profile")).toBe(true);
});

test("language changes update page content and persisted preferences", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US" });
  await app.press("id:nav-settings");
  await app.press("text:简体中文");
  expect(app.texts()).toContain("外观");
  expect(app.storage().language).toBe("zh-Hans");
});

test("VPN support does not report a connection until the native tunnel starts", async () => {
  const dispatch = fixtureTransport();
  let tunnel = false;
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", host: { handlers: {
    "engine.dispatch": async (data: unknown) => {
      const request = data as { method: string; params: Record<string, unknown> };
      const result = await dispatch(request.method, request.params) as Record<string, unknown>;
      if (request.method === "engine.start") tunnel = true;
      if (request.method === "engine.stop") tunnel = false;
      if (request.method === "engine.status" || request.method === "engine.start" || request.method === "engine.stop") {
        return { result: { ...result, vpnSupported: true, tun: tunnel, capabilities: { systemProxy: false, tun: true } } };
      }
      return { result };
    },
  } } });
  await app.waitFor("text:Connect VPN");
  expect(app.texts()).not.toContain("Device VPN connected");
  await app.press("id:toggle-engine");
  await app.waitFor("text:Device VPN connected");
  await app.press("id:toggle-engine");
  await app.waitFor("text:Connect VPN");
});

test("waiting for VPN consent stays busy and prevents another start", async () => {
  const dispatch = fixtureTransport();
  let grantPermission: (() => void) | undefined;
  const consent = new Promise<void>((resolve) => { grantPermission = resolve; });
  let tunnel = false;
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", host: { handlers: {
    "engine.dispatch": async (data: unknown) => {
      const request = data as { method: string; params: Record<string, unknown> };
      if (request.method === "engine.start") { await consent; tunnel = true; }
      const result = await dispatch(request.method, request.params) as Record<string, unknown>;
      if (request.method === "engine.status" || request.method === "engine.start") {
        return { result: { ...result, vpnSupported: true, tun: tunnel, capabilities: { systemProxy: false, tun: true } } };
      }
      return { result };
    },
  } } });
  await app.waitFor("text:Connect VPN");
  const pendingPress = app.press("id:toggle-engine");
  await new Promise<void>((resolve) => setTimeout(resolve, 150));
  expect(app.enabled("id:toggle-engine")).toBe(false);
  expect(app.texts()).toContain("Working…");
  expect(app.host.calls().filter((c) => (c.data as { method?: string })?.method === "engine.start").length).toBe(1);
  grantPermission!();
  await pendingPress;
  await app.waitFor("text:Device VPN connected");
  await app.waitUntil(() => app.enabled("id:toggle-engine"));
  expect(app.enabled("id:toggle-engine")).toBe(true);
});


test("profile edits, refresh staging and deletion stay explicit", async () => {
  const app = await open("../App.tsx", { host: host(true), locale: "en-US" });
  await app.press("id:nav-profiles");
  await app.type("id:profile-name", "Daily");
  await app.type("id:profile-url", "https://example.invalid/profile.yaml");
  await app.press("id:import-profile");
  await app.waitFor("text:Selected");
  await app.press("id:edit-imported");
  await app.waitFor("id:edit-profile-name");
  await app.type("id:edit-profile-name", "Renamed");
  await app.press("id:save-profile");
  await app.waitFor("text:DailyRenamed");
  await app.press("id:nav-overview");
  await app.press("id:toggle-engine");
  await app.waitFor("text:Local proxy running");
  await app.press("id:nav-profiles");
  await app.press("id:refresh-imported");
  await app.waitFor("text:Saved · reconnect to apply");
  await app.press("id:more-imported");
  await app.waitFor("id:delete-imported");
  expect(app.enabled("id:delete-imported")).toBe(false);
  await app.press("id:profile-actions-close");
  await app.waitFor("id:delete-imported", { state: "gone" });
  await app.press("id:nav-overview");
  await app.waitFor("id:reconnect-required");
  await app.press("id:toggle-engine");
  await app.waitFor("text:Disconnected");
  await app.press("id:nav-profiles");
  await app.press("id:more-imported");
  await app.waitFor("id:delete-imported");
  app.onDialog(() => "Cancel");
  await app.press("id:delete-imported");
  expect(app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.delete")).toBe(false);
  await app.press("id:more-imported");
  await app.waitFor("id:delete-imported");
  app.onDialog(() => "Delete profile");
  await app.press("id:delete-imported");
  await app.waitFor("id:import-profile");
  expect(app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.delete")).toBe(true);
});

test("Android consent can be cancelled and stale session events cannot reconnect", async () => {
  const bridge = host();
  let session = { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } };
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", host: {
    params: { android: true }, handlers: {
      ...bridge.handlers,
      "android.session": () => session,
      "android.connect": () => session = { ...session, phase: "awaitingPermission", generation: 1, busy: true },
      "android.disconnect": () => session = { ...session, phase: "idle", generation: 2, busy: false },
    },
  } });
  await app.waitFor("id:toggle-engine");
  await app.waitUntil(() => app.enabled("id:toggle-engine"));
  await app.press("id:toggle-engine");
  await app.waitFor("text:Waiting for VPN permission");
  await app.waitFor("text:Cancel connection");
  expect(app.enabled("id:toggle-engine")).toBe(true);
  await app.press("id:toggle-engine");
  await app.waitFor("text:Disconnected");
  await app.host.send("android.session", { ...session, phase: "connected", connected: true, generation: 1 });
  expect(app.texts()).not.toContain("Device VPN connected");
  expect(app.host.calls().filter(c => c.name === "android.connect").length).toBe(1);
  expect(app.host.calls().filter(c => c.name === "android.disconnect").length).toBe(1);
});

test("Android app include mode refuses an empty selection and saves package identity", async () => {
  const bridge = host();
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", width: 390, height: 844, host: {
    params: { android: true }, handlers: {
      ...bridge.handlers,
      "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
      "android.apps": { apps: [{ packageName: "com.example.browser", name: "Example browser", system: false }] },
      "android.scope.get": { mode: "all", packages: [], excludeSelf: true },
      "android.scope.set": (value: unknown) => value,
    },
  } });
  await app.press("id:nav-settings");
  await app.press("id:open-app-scope");
  await app.waitFor("text:Selected only");
  await app.press("text:Selected only");
  expect(app.enabled("id:save-app-scope")).toBe(false);
  await app.press("id:scope-app-com.example.browser");
  expect(app.enabled("id:save-app-scope")).toBe(true);
  await app.press("id:save-app-scope");
  await app.waitFor("id:open-app-scope");
  const saved = app.host.calls().find(c => c.name === "android.scope.set");
  expect((saved?.data as { packages: string[] }).packages[0]).toBe("com.example.browser");
});


test("global mode exposes the global selector without changing selection implicitly", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US" });
  await app.press("id:mode-global");
  await app.press("id:nav-proxies");
  await app.waitFor("text:GLOBAL");
  expect(app.host.calls().some(c => (c.data as { method?: string })?.method === "proxies.select")).toBe(false);
  await app.press("id:node-示例节点 / Example proxy");
  const selected = app.host.calls().find(c => (c.data as { method?: string })?.method === "proxies.select");
  expect((selected?.data as { params: { group: string } }).params.group).toBe("GLOBAL");
});


test("Android cancel stays available while engine status is waiting for startup", async () => {
  const dispatch = fixtureTransport();
  let blocked = false, waitingForStatus = false, statusReleased = false, cancelledWhileStatusBlocked = false;
  let releaseStatus: (() => void) | undefined;
  let markStatusStarted: (() => void) | undefined;
  const statusBarrier = new Promise<void>(resolve => { releaseStatus = resolve; });
  const statusStarted = new Promise<void>(resolve => { markStatusStarted = resolve; });
  let session = { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } };
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", clock: {}, host: {
    params: { android: true }, handlers: {
      "engine.dispatch": async (data: unknown) => {
        const request = data as { method: string; params: Record<string, unknown> };
        if (blocked && request.method === "engine.status") {
          waitingForStatus = true;
          markStatusStarted!();
          await statusBarrier;
        }
        return { result: await dispatch(request.method, request.params) };
      },
      "android.session": () => session,
      "android.connect": () => session = { ...session, phase: "connecting", generation: 1, busy: true },
      "android.disconnect": () => {
        cancelledWhileStatusBlocked = waitingForStatus && !statusReleased;
        blocked = false;
        statusReleased = true;
        releaseStatus!();
        return session = { ...session, phase: "idle", generation: 2, busy: false };
      },
    },
  } });
  await app.waitUntil(() => app.enabled("id:toggle-engine"));
  await app.press("id:toggle-engine");
  await app.waitFor("text:Cancel connection");
  blocked = true;
  const polling = app.clock!.runFor(1600);
  await statusStarted;
  expect(statusReleased).toBe(false);
  expect(app.enabled("id:toggle-engine")).toBe(true);
  await app.press("id:toggle-engine");
  await polling;
  expect(cancelledWhileStatusBlocked).toBe(true);
  await app.waitFor("text:Disconnected");
  expect(app.host.calls().filter(c => c.name === "android.disconnect").length).toBe(1);
});

test("same-name nodes do not retain a latency result from another profile", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US" });
  await app.press("id:nav-proxies");
  await app.press("id:delay-示例节点 / Example proxy");
  await app.waitFor("text:12 ms");
  await app.press("id:nav-profiles");
  await app.press("id:add-profile");
  await app.type("id:profile-name", "Another source");
  await app.type("id:profile-url", "https://example.invalid/another.yaml");
  await app.press("id:import-profile");
  await app.waitFor("text:Another source");
  await app.press("id:activate-imported-2");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.activate"));
  await app.press("id:nav-proxies");
  await app.waitFor("id:delay-示例节点 / Example proxy");
  expect(app.texts()).not.toContain("12 ms");
});


test("Android window chrome follows the effective appearance", async () => {
  const bridge = host();
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", colorScheme: "light", host: {
    params: { android: true }, handlers: {
      ...bridge.handlers,
      "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
      "android.appearance": { ok: true },
    },
  } });
  await app.waitUntil(() => app.host.calls().some(c => c.name === "android.appearance" && (c.data as { scheme: string }).scheme === "light"));
  await app.press("id:nav-settings");
  await app.press("text:Dark");
  await app.waitUntil(() => app.host.calls().some(c => c.name === "android.appearance" && (c.data as { scheme: string }).scheme === "dark"));
  expect(app.storage().appearance).toBe("dark");
});

test("Android update checks, downloads and installs only through explicit actions", async () => {
  const bridge = host();
  let state = { supported: true, phase: "idle", currentVersion: "0.6.27", currentVersionCode: 1000060, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true };
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", width: 390, height: 844, host: {
    params: { android: true }, handlers: {
      ...bridge.handlers,
      "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
      "android.update": () => state,
      "android.update.check": () => state = { ...state, phase: "available", version: "0.6.28", notes: "Mobile update notes.", total: 1000 },
      "android.update.download": () => state = { ...state, phase: "downloading", downloaded: 100 },
      "android.update.cancel": () => state = { ...state, phase: "available", downloaded: 0 },
      "android.update.install": () => state = { ...state, phase: "installing", detail: "Confirm in the system installer." },
    },
  } });
  await app.press("id:nav-settings");
  await app.waitFor("id:open-update");
  await app.press("id:open-update");
  await app.waitFor("id:update-check");
  expect(app.texts()).toContain("Version 0.6.27");
  await app.press("id:update-check");
  await app.waitFor("id:update-download");
  expect(app.texts()).toContain("Gopurr 0.6.28 is available");
  expect(app.host.calls().some(c => c.name === "android.update.download")).toBe(false);
  await app.press("id:update-download");
  await app.waitFor("id:update-cancel");
  expect(app.texts()).toContain("Downloading Gopurr 0.6.28");
  expect(app.host.calls().filter(c => c.name === "android.update.download").length).toBe(1);
  await app.host.send("android.update", { ...state, phase: "ready", downloaded: 1000, total: 1000, canInstall: true });
  await app.waitFor("id:update-install");
  await app.press("id:update-install");
  expect(app.host.calls().filter(c => c.name === "android.update.install").length).toBe(1);
});

test("Android update explains install permission and keeps a failed check retryable", async () => {
  const bridge = host();
  let state = { supported: true, phase: "ready", currentVersion: "0.6.27", currentVersionCode: 1000060, version: "0.6.28", notes: "", downloaded: 1000, total: 1000, error: "", detail: "", canInstall: false };
  const app = await open("../App.tsx", { locale: "en-US", platform: "android", width: 390, height: 844, host: {
    params: { android: true }, handlers: {
      ...bridge.handlers,
      "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
      "android.update": () => state,
      "android.update.install": () => state,
      "android.update.check": () => state = { ...state, phase: "checking", error: "", detail: "" },
    },
  } });
  await app.press("id:nav-settings");
  await app.waitFor("id:open-update");
  await app.press("id:open-update");
  await app.waitFor("id:update-install");
  expect(app.texts()).toContain("Gopurr 0.6.28 is downloaded. Allow app installs to continue.");
  expect(app.texts()).toContain("Allow install");
  await app.press("id:update-install");
  expect(app.host.calls().filter(c => c.name === "android.update.install").length).toBe(1);
  await app.host.send("android.update", { ...state, phase: "failed", error: "The update server is unavailable.", canInstall: true });
  await app.waitFor("text:The update server is unavailable.");
  await app.waitFor("id:update-check");
  await app.press("id:update-check");
  expect(app.host.calls().filter(c => c.name === "android.update.check").length).toBe(1);
});

test("mobile Mesh page connects, authorizes ports, probes/blocks peers, and enables mesh-only direct VPN", async () => {
  const dispatch = fixtureTransport(true);
  let session = { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } };
  let tunnel = false;
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": () => session,
        "android.connect": () => {
          tunnel = true;
          return session = { ...session, phase: "connected", generation: session.generation + 1, busy: false, connected: true };
        },
        "android.disconnect": () => {
          tunnel = false;
          return session = { ...session, phase: "idle", generation: session.generation + 1, busy: false, connected: false };
        },
        "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "android.clipboard.read": { kind: "text", text: "mobile-secret-1" },
        "engine.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: Record<string, unknown> };
          const result = await dispatch(request.method, request.params) as Record<string, unknown>;
          if (request.method === "engine.status") {
            return { result: { ...result, vpnSupported: true, tun: tunnel, running: tunnel || !!result.running, capabilities: { systemProxy: false, tun: true } } };
          }
          return { result };
        },
      },
    },
  });

  await app.waitFor("text:Add your first profile");
  expect(app.enabled("id:toggle-engine")).toBe(false);

  await app.press("id:nav-settings");
  await app.waitFor("id:open-mesh");
  await app.press("id:open-mesh");
  await app.waitFor("id:mesh-connect");

  await app.press("id:mesh-connect");
  await app.waitFor("text:Connected to Tailscale");
  await app.waitFor("id:mesh-device-peer-1");
  expect(app.texts()).toContain("Android Phone");
  expect(app.texts()).toContain("This device");
  expect(app.texts()).toContain("MacBook Pro");

  await app.press("id:mesh-tab-settings");
  await app.waitFor("id:mesh-autoconnect");
  await app.press("id:mesh-autoconnect");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string; params?: { enabled?: boolean } })?.method === "mesh.autoConnect" && (c.data as { params?: { enabled?: boolean } }).params?.enabled === true));

  await app.press("id:mesh-tab-sharing");
  await app.waitFor("id:mesh-services-edit");
  await app.press("id:mesh-services-edit");
  await app.waitFor("id:mesh-services-input");
  await app.type("id:mesh-services-input", "8080/tcp, 5555/tcp");
  await app.press("id:mesh-services-open");
  await app.waitFor("text:8080/tcp, 5555/tcp");
  await app.press("id:mesh-inbound-switch");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string; params?: { action?: string } })?.method === "mesh.action" && (c.data as { params?: { action?: string } }).params?.action === "block"));

  await app.press("id:mesh-tab-devices");
  await app.waitFor("id:mesh-copy-peer-1");
  await app.press("id:mesh-copy-peer-1");
  expect(app.clipboard()).toBe("100.64.0.1");

  await app.press("id:mesh-device-peer-1");
  await app.waitFor("id:mesh-probe-port-peer-1");
  await app.clear("id:mesh-probe-port-peer-1");
  await app.type("id:mesh-probe-port-peer-1", "8080");
  await app.press("id:mesh-probe-peer-1");
  await app.waitFor("id:mesh-probe-result-peer-1");
  const probeCall = app.host.calls().find(c => (c.data as { method?: string })?.method === "mesh.probe");
  expect((probeCall?.data as { params?: { id: string; port: number } }).params).toMatchObject({ id: "peer-1", port: 8080 });

  app.onDialog(() => "Block device");
  await app.press("id:mesh-block-peer-1");
  await app.waitFor("text:Unblock device");
  expect(app.enabled("id:mesh-probe-peer-1")).toBe(false);
  await app.press("id:mesh-device-sheet-close");

  await app.type("id:mesh-device-search", "Home Server");
  await app.waitFor("id:mesh-device-peer-2");
  expect(app.shows("id:mesh-device-peer-1")).toBe(false);
  await app.clear("id:mesh-device-search");
  await app.waitFor("id:mesh-device-peer-1");

  await app.press("id:mesh-back");
  await app.waitFor("id:open-mesh");
  await app.press("id:nav-overview");
  await app.waitFor("text:Mesh direct mode");
  await app.waitFor("id:overview-mesh-card");
  await app.waitUntil(() => app.enabled("id:toggle-engine"));

  await app.press("id:toggle-engine");
  await app.waitFor("text:Device VPN connected");
});

test("mobile Mesh clipboard requires opt-in, prompts for background permission, updates direction and retains no history", async () => {
  const dispatch = fixtureTransport(true);
  let batteryIgnored = false;
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.connect": { phase: "connected", generation: 1, busy: false, connected: true, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.disconnect": { phase: "idle", generation: 2, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "android.clipboard.read": { kind: "text", text: "mobile-clipboard-text" },
        "android.clipboard.permissions": () => ({ batteryIgnored, notificationsGranted: true, notificationsCanRequest: false }),
        "android.clipboard.requestBackground": () => {
          batteryIgnored = true;
          return { batteryIgnored: true, notificationsGranted: true, notificationsCanRequest: false };
        },
        "android.clipboard.openPermissions": () => ({ batteryIgnored, notificationsGranted: true, notificationsCanRequest: false }),
        "engine.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: Record<string, unknown> };
          return { result: await dispatch(request.method, request.params) };
        },
      },
    },
  });

  await app.press("id:nav-settings");
  await app.waitFor("id:open-mesh");
  await app.press("id:open-mesh");
  await app.waitFor("id:mesh-connect");
  await app.press("id:mesh-connect");
  await app.waitFor("text:Connected to Tailscale");

  await app.press("id:mesh-tab-clipboard");
  await app.waitFor("id:mesh-clipboard-enable");
  expect(app.shows("id:mesh-clipboard-send")).toBe(false);
  expect(app.shows("id:clip-dir-peer-1-both")).toBe(false);

  await app.press("id:mesh-clipboard-enable");
  await app.waitFor("id:clip-dir-peer-1-both");
  await app.waitFor("id:mesh-clip-bg-perm");
  expect(app.host.calls().some(c => c.name === "android.clipboard.requestBackground")).toBe(true);
  expect(app.texts()).toContain("Allowed");
  expect(app.shows("id:mesh-clipboard-send")).toBe(false);
  expect(app.texts()).not.toContain("Clipboard history");

  await app.press("id:mesh-clip-app-perm");
  await app.waitUntil(() => app.host.calls().some(c => c.name === "android.clipboard.openPermissions"));

  await app.press("id:clip-dir-peer-1-receive");
  await app.waitUntil(() => app.host.calls().some(c => {
    const d = c.data as { method?: string; params?: { deviceId?: string; allowSend?: boolean; allowReceive?: boolean } };
    return d?.method === "clipboard.peer.update" && d.params?.deviceId === "peer-1" && d.params?.allowSend === false && d.params?.allowReceive === true;
  }));
  await app.press("id:clip-dir-peer-1-both");
  await app.waitUntil(() => app.host.calls().some(c => {
    const d = c.data as { method?: string; params?: { deviceId?: string; allowSend?: boolean; allowReceive?: boolean } };
    return d?.method === "clipboard.peer.update" && d.params?.deviceId === "peer-1" && d.params?.allowSend === true && d.params?.allowReceive === true;
  }));
});

test("mobile Mesh clipboard shows incoming pending file card and triggers saveFile or dismiss", async () => {
  const dispatch = fixtureTransport(true);
  let hasPendingFile = true;
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "android.clipboard.permissions": { batteryIgnored: true, notificationsGranted: true, notificationsCanRequest: false },
        "android.clipboard.saveFile": { started: true },
        "engine.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: Record<string, unknown> };
          const result = await dispatch(request.method, request.params) as Record<string, unknown>;
          if (request.method === "clipboard.status" || request.method === "clipboard.enable") {
            result.enabled = true;
            if (hasPendingFile) {
              result.pendingFile = {
                token: "file-tok-1",
                fromDeviceId: "peer-1",
                fromDevice: "MacBook Pro",
                kind: "file",
                size: 4 * 1024 * 1024,
                fileName: "presentation.pdf",
                mime: "application/pdf",
                expiresAt: "2026-12-04T18:00:00Z",
              };
            }
          }
          if (request.method === "clipboard.dismiss") {
            hasPendingFile = false;
          }
          return { result };
        },
      },
    },
  });

  await app.press("id:nav-settings");
  await app.waitFor("id:open-mesh");
  await app.press("id:open-mesh");
  await app.waitFor("id:mesh-tab-clipboard");
  await app.press("id:mesh-tab-clipboard");
  await app.waitFor("id:mesh-clip-save-file");
  expect(app.texts()).toContain("presentation.pdf");

  await app.press("id:mesh-clip-save-file");
  await app.waitUntil(() => app.host.calls().some(c => c.name === "android.clipboard.saveFile" && (c.data as { token?: string }).token === "file-tok-1"));

  await app.press("id:mesh-clip-dismiss-file");
  await app.waitUntil(() => !app.shows("id:mesh-clip-save-file"));
});

test("mobile Mesh login opens Android browser URL and falls back cleanly without Android host", async () => {
  const dispatch = fixtureTransport(true);
  let pendingLogin = false;
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.notifications": { granted: false, enabled: false, canRequest: true, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "engine.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: Record<string, unknown> };
          if (request.method === "mesh.action" && request.params.action === "connect") {
            pendingLogin = true;
            const base = await dispatch("mesh.status", {}) as Record<string, unknown>;
            const st = base.status as Record<string, unknown>;
            return { result: { ...base, managed: true, started: true, status: { ...st, running: false, state: "NeedsLogin", authURL: "https://login.tailscale.com/a/test-node" } } };
          }
          if (request.method === "mesh.status" && pendingLogin) {
            const base = await dispatch("mesh.status", {}) as Record<string, unknown>;
            const st = base.status as Record<string, unknown>;
            return { result: { ...base, managed: true, started: true, status: { ...st, running: false, state: "NeedsLogin", authURL: "https://login.tailscale.com/a/test-node" } } };
          }
          if (request.method === "mesh.action" && request.params.action === "login") {
            return { result: { url: "https://login.tailscale.com/a/test-node" } };
          }
          return { result: await dispatch(request.method, request.params) };
        },
      },
    },
  });

  await app.press("id:nav-settings");
  await app.press("id:open-mesh");
  await app.press("id:mesh-connect");
  await app.waitFor("id:mesh-login");
  await app.press("id:mesh-login");
  expect(app.openedUrls()).toContain("https://login.tailscale.com/a/test-node");
});

test("mobile Mesh page falls back gracefully when Android clipboard/URL bridge is unavailable", async () => {
  const dispatch = fixtureTransport(true);
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "ios",
    width: 390,
    height: 844,
    host: {
      handlers: {
        "engine.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: Record<string, unknown> };
          if (request.method === "mesh.action" && request.params.action === "login") {
            return { result: { url: "https://login.tailscale.com/a/fallback" } };
          }
          if (request.method === "mesh.action" && request.params.action === "connect") {
            const connected = await dispatch("mesh.action", { action: "connect" }) as Record<string, unknown>;
            const st = connected.status as Record<string, unknown>;
            return { result: { ...connected, status: { ...st, authURL: "https://login.tailscale.com/a/fallback" } } };
          }
          if (request.method === "mesh.status") {
            const snap = await dispatch("mesh.status", {}) as Record<string, unknown>;
            const st = snap.status as Record<string, unknown>;
            if (st.running) {
              return { result: { ...snap, status: { ...st, authURL: "https://login.tailscale.com/a/fallback" } } };
            }
            return { result: snap };
          }
          return { result: await dispatch(request.method, request.params) };
        },
      },
    },
  });

  await app.press("id:nav-settings");
  await app.press("id:open-mesh");
  await app.press("id:mesh-connect");
  await app.waitFor("id:mesh-copy-peer-1");
  await app.press("id:mesh-copy-peer-1");
  await app.waitFor("text:Mesh IP: 100.64.0.1");
  await app.press("id:mesh-login");
  await app.waitFor("text:Open sign-in URL in browser: https://login.tailscale.com/a/fallback");
});

test("connected Android VPN confirms profile switch and strictly disconnects before activating", async () => {
  const dispatch = fixtureTransport();
  let session = { phase: "connected", generation: 1, busy: false, connected: true, scope: { mode: "all", packages: [], excludeSelf: true } };
  let failDisconnect = true;
  const order: string[] = [];
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": () => session,
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.scope.get": { mode: "all", packages: [], excludeSelf: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "android.disconnect": () => {
          order.push("disconnect");
          if (failDisconnect) {
            session = { ...session, phase: "failed", generation: session.generation + 1, busy: false, connected: true, error: { code: "stop_failed", message: "Stop VPN failed" } } as typeof session;
            return session;
          }
          session = { ...session, phase: "disconnecting", generation: session.generation + 1, busy: true, connected: true };
          setTimeout(() => {
            session = { ...session, phase: "idle", generation: session.generation + 1, busy: false, connected: false };
            void app.host.send("android.session", session);
          }, 20);
          return session;
        },
        "android.connect": () => {
          order.push("connect");
          session = { ...session, phase: "connected", generation: session.generation + 1, busy: false, connected: true };
          return session;
        },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          if (req.method === "profiles.activate") order.push(`activate:${String(req.params.id)}`);
          const res = await dispatch(req.method, req.params) as Record<string, unknown>;
          if (req.method === "engine.status") {
            return { result: { ...res, vpnSupported: true, tun: session.connected, running: session.connected, capabilities: { systemProxy: false, tun: true } } };
          }
          return { result: res };
        },
      },
    },
  });

  await app.press("id:nav-profiles");
  await app.press("id:add-profile");
  await app.type("id:profile-name", "Backup");
  await app.type("id:profile-url", "https://example.invalid/backup.yaml");
  await app.press("id:import-profile");
  await app.waitFor("id:activate-imported-2");

  // Cancelling dialog performs no disconnect or activation.
  app.onDialog(() => "Cancel");
  await app.press("id:activate-imported-2");
  expect(order).toEqual([]);

  // Disconnect failure aborts before profiles.activate.
  app.onDialog(() => "Disconnect & switch");
  await app.press("id:activate-imported-2");
  await app.waitFor("text:Stop VPN failed");
  expect(order).toEqual(["disconnect"]);

  // Confirming with successful async disconnect strictly runs disconnect -> activate -> connect.
  failDisconnect = false;
  session = { phase: "connected", generation: session.generation + 1, busy: false, connected: true, scope: { mode: "all", packages: [], excludeSelf: true } };
  await app.host.send("android.session", session);
  order.length = 0;
  await app.press("id:activate-imported-2");
  await app.waitUntil(() => order.length === 3);
  expect(order).toEqual(["disconnect", "activate:imported-2", "connect"]);
});

test("Overview and MeshGlanceCard reflect meshTunnel and awaitingMeshPermission dual-track states", async () => {
  const dispatch = fixtureTransport();
  let session: Record<string, unknown> = {
    phase: "idle",
    generation: 1,
    busy: false,
    connected: false,
    meshTunnel: true,
    awaitingMeshPermission: false,
    scope: { mode: "all", packages: [], excludeSelf: true },
  };
  await dispatch("mesh.action", { action: "connect" });
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": () => session,
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.scope.get": { mode: "all", packages: [], excludeSelf: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          const res = await dispatch(req.method, req.params) as Record<string, unknown>;
          if (req.method === "engine.status") {
            return { result: { ...res, running: false, tun: false, vpnSupported: true, capabilities: { systemProxy: false, tun: true } } };
          }
          return { result: res };
        },
      },
    },
  });

  await app.waitFor("text:Proxy off");
  await app.waitFor("id:overview-mesh-card");
  expect(app.texts()).not.toContain("Disconnected");

  session = { ...session, generation: 2, meshTunnel: false, awaitingMeshPermission: true };
  await app.host.send("android.session", session);
  await app.waitFor("text:Waiting for mesh VPN permission to route device traffic");
  await app.press("id:overview-mesh-card");
  await app.waitFor("id:mesh-permission-notice");
});

test("Mesh shieldsKnown=false keeps defensive block path, block confirmation cancels cleanly, and auto-login opens once", async () => {
  const dispatch = fixtureTransport(true);
  let shieldsKnown = false;
  let phase: "idle" | "needsLogin" | "connected" = "idle";
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.scope.get": { mode: "all", packages: [], excludeSelf: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          if (req.method === "mesh.action" && req.params.action === "login") {
            return { result: { url: "https://login.tailscale.com/a/dedup" } };
          }
          if (req.method === "mesh.action" && req.params.action === "connect") {
            phase = "needsLogin";
            const base = await dispatch("mesh.status", {}) as Record<string, unknown>;
            const st = base.status as Record<string, unknown>;
            return { result: { ...base, managed: true, started: true, status: { ...st, running: false, state: "NeedsLogin", shieldsKnown, authURL: "https://login.tailscale.com/a/dedup" } } };
          }
          if (req.method === "mesh.action" && req.params.action === "block") {
            shieldsKnown = true;
            return { result: await dispatch(req.method, req.params) };
          }
          if (req.method === "mesh.status") {
            if (phase === "needsLogin") {
              const base = await dispatch("mesh.status", {}) as Record<string, unknown>;
              const st = base.status as Record<string, unknown>;
              return { result: { ...base, managed: true, started: true, status: { ...st, running: false, state: "NeedsLogin", shieldsKnown, authURL: "https://login.tailscale.com/a/dedup" } } };
            }
            const snap = await dispatch("mesh.status", {}) as Record<string, unknown>;
            const st = snap.status as Record<string, unknown>;
            return { result: { ...snap, status: { ...st, shieldsKnown } } };
          }
          return { result: await dispatch(req.method, req.params) };
        },
      },
    },
  });

  await app.press("id:nav-settings");
  await app.press("id:open-mesh");
  await app.press("id:mesh-connect");
  // Auto-open fires exactly once for the same authURL even after refresh.
  await app.waitUntil(() => app.openedUrls().length === 1);
  await app.press("id:mesh-refresh");
  await app.wait(100);
  expect(app.openedUrls()).toEqual(["https://login.tailscale.com/a/dedup"]);

  // Transition to connected with shieldsKnown=false.
  await dispatch("mesh.action", { action: "connect" });
  phase = "connected";
  await app.press("id:mesh-refresh");
  await app.waitFor("id:mesh-device-peer-1");

  // Cancelling block confirmation leaves peer unblocked.
  await app.press("id:mesh-device-peer-1");
  await app.waitFor("id:mesh-block-peer-1");
  app.onDialog(() => "Cancel");
  await app.press("id:mesh-block-peer-1");
  expect(app.host.calls().some(c => (c.data as { method?: string })?.method === "mesh.block")).toBe(false);
  await app.press("id:mesh-device-sheet-close");

  // !shieldsKnown exposes defensive Close inbound access action alongside Authorize ports.
  await app.press("id:mesh-tab-sharing");
  await app.waitFor("id:mesh-services-block");
  expect(app.enabled("id:mesh-services-block")).toBe(true);
  await app.press("id:mesh-services-block");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string; params?: { action?: string } })?.method === "mesh.action" && (c.data as { params?: { action?: string } }).params?.action === "block"));
});

test("Android UI keeps navigation and session controls responsive without legacy haptic host posts", async () => {
  const dispatch = fixtureTransport();
  let session: Record<string, unknown> = { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } };
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": () => session,
        "android.connect": () => session = { ...session, phase: "connecting", generation: 1, busy: true },
        "android.disconnect": () => session = { ...session, phase: "disconnecting", generation: 2, busy: true },
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.scope.get": { mode: "all", packages: [], excludeSelf: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          return { result: await dispatch(req.method, req.params) };
        },
      },
    },
  });

  await app.waitFor("id:toggle-engine");
  // NSH plays Android haptics natively; the app must not keep its old host channel.
  const legacyHaptics = () => app.host.posts().filter(p => p.name === "android.haptic");

  await app.press("id:nav-overview");
  expect(legacyHaptics()).toEqual([]);

  await app.press("id:nav-proxies");
  await app.waitFor("id:node-示例节点 / Example proxy");
  await app.press("id:node-示例节点 / Example proxy");
  await app.press("id:nav-overview");
  await app.waitFor("id:mode-global");
  await app.press("id:mode-global");
  await app.press("id:nav-settings");
  await app.waitFor("id:open-mesh");
  await app.press("id:nav-overview");
  await app.waitFor("id:toggle-engine");

  await app.press("id:toggle-engine");
  session = { ...session, phase: "connected", generation: 1, busy: false, connected: true };
  await app.host.send("android.session", session);

  session = { ...session, phase: "failed", generation: 2, busy: false, connected: false, error: { code: "vpn_failed", message: "VPN failed" } };
  await app.host.send("android.session", session);

  session = { ...session, phase: "connected", generation: 3, busy: false, connected: true };
  await app.host.send("android.session", session);
  session = { ...session, phase: "idle", generation: 4, busy: false, connected: false };
  await app.host.send("android.session", session);

  expect(legacyHaptics()).toEqual([]);
  expect(app.shows("id:nav-overview")).toBe(true);
});

test("Nodes tab pastes VPS URIs with partial error tolerance, appends safely, and hides DIRECT delay button", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US", width: 390, height: 844 });
  await app.press("id:nav-proxies");
  await app.waitFor("id:nodes-add-btn");
  expect(app.shows("id:delay-DIRECT")).toBe(false);
  expect(app.shows("id:delay-示例节点 / Example proxy")).toBe(true);

  await app.press("id:nodes-add-btn");
  await app.waitFor("id:add-node-paste");
  await app.press("id:add-node-paste");
  await app.waitFor("id:paste-links-input");
  await app.type("id:paste-links-input", "vless://11111111-2222-3333-4444-555555555555@vps1.example.com:443#MyVPS\ninvalid-line\nhysteria2://secret@jp.example.com:443#JP-Hy2");
  await app.press("id:paste-links-parse");
  await app.waitFor("id:parse-preview-confirm");
  expect(app.texts().some(t => t.includes("1 lines failed"))).toBe(true);
  await app.press("id:parse-preview-confirm");
  await app.waitFor("id:node-MyVPS");

  const saveCall = app.host.calls().find(c => (c.data as { method?: string })?.method === "proxies.save");
  expect(saveCall).toBeTruthy();
  const edits = (saveCall?.data as { params?: { edits?: { nodes?: unknown[]; groups?: Array<{ appendMembers?: string[] }> } } }).params?.edits;
  expect(edits?.nodes?.length).toBe(2);
  expect(edits?.groups?.[0]?.appendMembers).toEqual(["MyVPS", "JP-Hy2"]);
});

test("Zero-profile manual node editor auto-creates Local Nodes profile and protects dirty drafts", async () => {
  const app = await open("../App.tsx", { host: host(true), locale: "en-US", width: 390, height: 844 });
  await app.press("id:nav-proxies");
  await app.waitFor("id:empty-add-node");
  await app.press("id:empty-add-node");
  await app.waitFor("id:add-node-manual");
  await app.press("id:add-node-manual");
  await app.waitFor("id:node-editor-server");

  await app.type("id:node-editor-server", "zero.example.com");
  await app.type("id:node-editor-uuid", "11111111-2222-3333-4444-555555555555");
  await app.press("id:node-editor-uuid-reveal");

  // Dirty draft prompts confirmation when tapping back; cancelling stays in editor.
  app.onDialog(() => "Keep editing");
  await app.press("id:node-editor-back");
  expect(app.shows("id:node-editor-save")).toBe(true);

  await app.press("id:node-editor-save");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.createLocal"));
  await app.waitFor("id:node-VLESS-zero.example.com");
});

test("Connected Android VPN node edit shows reconnect banner and strictly runs disconnect -> wait idle -> connect", async () => {
  const dispatch = fixtureTransport();
  let session: Record<string, unknown> = { phase: "connected", generation: 1, busy: false, connected: true, scope: { mode: "all", packages: [], excludeSelf: true } };
  const order: string[] = [];
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": () => session,
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.scope.get": { mode: "all", packages: [], excludeSelf: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "android.disconnect": () => {
          order.push("disconnect");
          session = { ...session, phase: "disconnecting", generation: Number(session.generation) + 1, busy: true, connected: true };
          setTimeout(() => {
            session = { ...session, phase: "idle", generation: Number(session.generation) + 1, busy: false, connected: false };
            void app.host.send("android.session", session);
          }, 20);
          return session;
        },
        "android.connect": () => {
          order.push("connect");
          session = { ...session, phase: "connected", generation: Number(session.generation) + 1, busy: false, connected: true };
          return session;
        },
        "engine.dispatch": async (data: unknown) => {
          const req = data as { method: string; params: Record<string, unknown> };
          const res = await dispatch(req.method, req.params) as Record<string, unknown>;
          if (req.method === "engine.status") {
            return { result: { ...res, vpnSupported: true, tun: !!session.connected, running: !!session.connected, capabilities: { systemProxy: false, tun: true } } };
          }
          return { result: res };
        },
      },
    },
  });

  await app.press("id:nav-proxies");
  await app.waitFor("id:nodes-add-btn");
  await app.press("id:nodes-add-btn");
  await app.press("id:add-node-manual");
  await app.waitFor("id:node-editor-server");
  await app.type("id:node-editor-name", "SafeVPNNode");
  await app.type("id:node-editor-server", "safe.example.com");
  await app.type("id:node-editor-uuid", "11111111-2222-3333-4444-555555555555");
  await app.press("id:node-editor-save");

  await app.waitFor("id:nodes-reconnect-banner");
  expect(order).toEqual([]); // Never silently hot-reloads or reconnects on save!

  await app.press("id:nodes-reconnect-btn");
  await app.waitUntil(() => order.length === 2);
  expect(order).toEqual(["disconnect", "connect"]);
});

test("Policy groups manager supports dual-mode AppendMembers vs custom Members and Subscriptions support quota, optional name & full settings", async () => {
  const app = await open("../App.tsx", { host: host(), locale: "en-US", width: 390, height: 844 });

  // Verify traffic quota progress bar & full profile settings on Subscriptions tab
  await app.press("id:nav-profiles");
  await app.waitFor("id:quota-fixture-profile");
  await app.waitFor("id:quota-bar-fixture-profile");

  await app.press("id:edit-fixture-profile");
  await app.waitFor("id:profile-overlay-summary");
  await app.press("id:edit-profile-use-proxy");
  await app.press("id:edit-update-6");
  await app.press("id:save-profile");
  await app.waitUntil(() => app.host.calls().some(c => {
    const req = c.data as { method?: string; params?: { useProxy?: boolean; updateHours?: number } };
    return req?.method === "profiles.update" && req.params?.useProxy === true && req.params?.updateHours === 6;
  }));

  // Smart import with blank name + HTTP ambiguity toggle + advanced options
  await app.press("id:add-profile");
  await app.waitFor("id:profile-url");
  await app.type("id:profile-url", "https://auto.example.invalid/sub");
  await app.waitFor("id:import-http-toggle");
  await app.press("id:import-advanced-toggle");
  await app.press("id:import-use-proxy");
  await app.press("id:import-profile");
  await app.waitUntil(() => app.host.calls().some(c => {
    const req = c.data as { method?: string; params?: { url?: string; useProxy?: boolean; name?: string } };
    return req?.method === "profiles.import" && req.params?.url === "https://auto.example.invalid/sub" && req.params?.useProxy === true && !req.params?.name;
  }));

  // Policy Groups Manager & Dual-Mode Editor
  await app.press("id:nav-proxies");
  await app.waitFor("id:nodes-groups-btn");
  await app.press("id:nodes-groups-btn");
  await app.waitFor("id:manage-group-代理选择");
  await app.press("id:manage-group-代理选择");
  await app.waitFor("id:group-inherited-toggle");
  await app.press("id:group-switch-explicit");
  await app.waitFor("id:group-add-member");
  await app.press("id:group-switch-append");
  await app.waitFor("id:group-inherited-toggle");
  await app.press("id:group-editor-back");
  await app.waitFor("id:groups-manager-back");
});

test("Mobile node editor supports Reality ML-KEM-768 toggle and preserves unknown nested option sub-keys", async () => {
  const emptyEditor = { id: "p1", profileId: "p1", profileName: "Test", profileKind: "file", isPureLocal: true, nodes: [], groups: [], edits: null, options: [], availableNames: [], providerNodes: [] };

  // 1. Round-trip Reality support-x25519mlkem768 + unknown reality-opts & ws-opts sub-keys
  const wsRealityNode = {
    source: "n1",
    name: "VLESS-PQ",
    type: "vless",
    server: "pq.example.com",
    port: 443,
    options: {
      type: "vless",
      uuid: "11111111-2222-3333-4444-555555555555",
      tls: true,
      servername: "sni.example.com",
      network: "ws",
      "reality-opts": {
        "public-key": "pk-abc",
        "short-id": "ab12",
        "support-x25519mlkem768": true,
        "spider-x": "/test",
      },
      "ws-opts": {
        path: "/ws",
        headers: { Host: "cdn.example.com", "User-Agent": "CustomUA" },
        "max-early-data": 2048,
      },
    },
    edited: false,
    missing: false,
  };
  const draft1 = draftFromNode(wsRealityNode, emptyEditor);
  expect(draft1.realitySupportX25519Mlkem768).toBe(true);
  const adv1 = parseAdvancedYaml(draft1.advancedYaml);
  expect(adv1.ok).toBe(true);
  const rebuilt1 = buildOptionsFromDraft({ ...draft1, wsPath: "/v2" }, (adv1 as { ok: true; value: Record<string, unknown> }).value);
  expect(rebuilt1["reality-opts"]).toEqual({
    "public-key": "pk-abc",
    "short-id": "ab12",
    "support-x25519mlkem768": true,
    "spider-x": "/test",
  });
  expect(rebuilt1["ws-opts"]).toEqual({
    path: "/v2",
    headers: { Host: "cdn.example.com", "User-Agent": "CustomUA" },
    "max-early-data": 2048,
  });

  // Toggling ML-KEM-768 off omits support-x25519mlkem768 while preserving spider-x
  const rebuiltOff = buildOptionsFromDraft({ ...draft1, realitySupportX25519Mlkem768: false }, (adv1 as { ok: true; value: Record<string, unknown> }).value);
  expect(rebuiltOff["reality-opts"]).toEqual({
    "public-key": "pk-abc",
    "short-id": "ab12",
    "spider-x": "/test",
  });

  // 2. Unknown grpc-opts & h2-opts sub-keys survive editing
  const grpcNode = {
    source: "n2", name: "GRPC", type: "vless", server: "g.example.com", port: 443,
    options: { type: "vless", uuid: "u1", tls: true, network: "grpc", "grpc-opts": { "grpc-service-name": "svc", "idle-timeout": 30 } },
    edited: false, missing: false,
  };
  const grpcDraft = draftFromNode(grpcNode, emptyEditor);
  const grpcAdv = parseAdvancedYaml(grpcDraft.advancedYaml);
  expect(grpcAdv.ok).toBe(true);
  expect(buildOptionsFromDraft({ ...grpcDraft, grpcServiceName: "svc2" }, (grpcAdv as { ok: true; value: Record<string, unknown> }).value)["grpc-opts"]).toEqual({
    "grpc-service-name": "svc2",
    "idle-timeout": 30,
  });

  const h2Node = {
    source: "n3", name: "H2", type: "vless", server: "h2.example.com", port: 443,
    options: { type: "vless", uuid: "u2", tls: true, network: "h2", "h2-opts": { path: "/h2", host: ["h.example.com"], "keep-alive": true } },
    edited: false, missing: false,
  };
  const h2Draft = draftFromNode(h2Node, emptyEditor);
  const h2Adv = parseAdvancedYaml(h2Draft.advancedYaml);
  expect(h2Adv.ok).toBe(true);
  expect(buildOptionsFromDraft(h2Draft, (h2Adv as { ok: true; value: Record<string, unknown> }).value)["h2-opts"]).toEqual({
    path: "/h2",
    host: ["h.example.com"],
    "keep-alive": true,
  });

  // 3. Mobile UI toggle sets support-x25519mlkem768: true on save
  const app = await open("../App.tsx", { host: host(true), locale: "en-US", width: 390, height: 844 });
  await app.press("id:nav-proxies");
  await app.waitFor("id:empty-add-node");
  await app.press("id:empty-add-node");
  await app.press("id:add-node-manual");
  await app.waitFor("id:node-editor-server");
  await app.type("id:node-editor-server", "mlkem.example.com");
  await app.type("id:node-editor-uuid", "11111111-2222-3333-4444-555555555555");
  await app.press("id:node-editor-transport-toggle");
  await app.waitFor("id:node-editor-reality-pubkey");
  await app.type("id:node-editor-reality-pubkey", "pk-mobile");
  await app.press("id:node-editor-reality-mlkem");
  await app.press("id:node-editor-save");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.createLocal"));
  const createCall = app.host.calls().find(c => (c.data as { method?: string })?.method === "profiles.createLocal");
  const savedNodes = (createCall?.data as { params?: { nodes?: Array<{ options?: Record<string, unknown> }> } })?.params?.nodes;
  expect(savedNodes?.[0]?.options?.["reality-opts"]).toEqual({
    "public-key": "pk-mobile",
    "support-x25519mlkem768": true,
  });
});

test("parseAdvancedYaml preserves # in values and supports block lists", () => {
  const res = parseAdvancedYaml([
    "# leading comment",
    'quoted: "secret # not a comment" # trailing comment',
    "unquoted: pass#word # trailing comment",
    "alpn:",
    "  - h2",
    "  - http/1.1",
  ].join("\n"));
  expect(res).toEqual({
    ok: true,
    value: {
      quoted: "secret # not a comment",
      unquoted: "pass#word",
      alpn: ["h2", "http/1.1"],
    },
  });
});

test("mobile profile import uses native Picker.pickFiles and strips UTF-8 BOM", async () => {
  const dispatch = fixtureTransport(true);
  const app = await open("../App.tsx", {
    locale: "en-US",
    platform: "android",
    width: 390,
    height: 844,
    host: {
      params: { android: true },
      handlers: {
        "android.session": { phase: "idle", generation: 0, busy: false, connected: false, scope: { mode: "all", packages: [], excludeSelf: true } },
        "android.notifications": { granted: true, enabled: true, canRequest: false, traffic: true },
        "android.update": { supported: false, phase: "unsupported", currentVersion: "0.0.0", currentVersionCode: 0, version: "", notes: "", downloaded: 0, total: 0, error: "", detail: "", canInstall: true },
        "android.appearance": { ok: true },
        "engine.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: Record<string, unknown> };
          return { result: await dispatch(request.method, request.params) };
        },
      },
    },
  });
  app.onPick(() => [{
    name: "imported.yaml",
    type: "text/yaml",
    data: new TextEncoder().encode("\uFEFFproxies: []\nrules:\n  - MATCH,DIRECT\n"),
  }]);
  await app.press("id:nav-profiles");
  await app.waitFor("id:import-file");
  await app.press("id:import-file");
  await app.waitUntil(() => app.picks().length === 1);
  expect(app.picks()[0]).toMatchObject({ kind: "files", multiple: false, maxSize: 8 * 1024 * 1024 });
  await app.waitUntil(() => app.enabled("id:import-profile"));
  await app.press("id:import-profile");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as { method?: string })?.method === "profiles.import"));
  const req = app.host.calls().find(c => (c.data as { method?: string })?.method === "profiles.import")!;
  const params = (req.data as { params?: { name?: string; yaml?: string } }).params ?? {};
  expect(params.name).toBe("imported.yaml");
  expect(params.yaml).toBe("proxies: []\nrules:\n  - MATCH,DIRECT");
});
