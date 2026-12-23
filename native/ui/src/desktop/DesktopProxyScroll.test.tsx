import { expect, open, test } from "nsh/test";
import { desktopFixtureTransport } from "./fixture";

test("desktop proxy list keeps its visible rows through fresh snapshots", async () => {
  const fixture = desktopFixtureTransport();
  const base: any = await fixture("desktop.snapshot");
  const nodes = Array.from({ length: 120 }, (_, index) => ({
    name: `节点 ${String(index).padStart(3, "0")}`,
    type: "Vless",
    delay: 100,
    delayKnown: true,
  }));
  base.groups = [{ name: "节点选择", type: "Selector", now: "节点 060", hidden: false, members: nodes }];
  let revision = 0;
  const app = await open("../../Desktop.tsx", {
    width: 840,
    height: 560,
    platform: "macos",
    locale: "zh-CN",
    host: {
      params: { page: "proxies" },
      handlers: {
        "desktop.window.dirty": () => {},
        "desktop.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: any };
          if (request.method === "desktop.snapshot") {
            revision++;
            const next = JSON.parse(JSON.stringify(base));
            for (const node of next.groups[0].members) node.delay = 100 + revision * 7;
            return { result: next };
          }
          return { result: (await fixture(request.method, request.params)) ?? {} };
        },
      },
    },
  });
  await app.waitFor("id:proxy-节点 000");
  await app.scroll("id:proxies-list", 500);
  await app.waitFor("id:proxy-节点 009");
  const names = Array.from({ length: 120 }, (_, index) => `节点 ${String(index).padStart(3, "0")}`);
  const visible = () => names.filter((name) => app.shows(`id:proxy-${name}`));
  const before = visible();
  const beforeTexts = app.texts();
  await app.wait(2400);
  const after = visible();
  expect(before.length).toBeGreaterThan(0);
  expect(after).toEqual(before);
  expect(app.texts()).not.toEqual(beforeTexts);
});

test("desktop proxy rows show the item each recycled cell now holds", async () => {
  const fixture = desktopFixtureTransport();
  const base: any = await fixture("desktop.snapshot");
  const nodes = Array.from({ length: 142 }, (_, index) => ({
    name: `节点 ${String(index).padStart(3, "0")}`,
    type: "Vless",
    delay: 100,
    delayKnown: true,
  }));
  base.groups = [{ name: "节点选择", type: "Selector", now: "节点 000", hidden: false, members: nodes }];
  const app = await open("../../Desktop.tsx", {
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
    host: {
      params: { page: "proxies" },
      handlers: {
        "desktop.window.dirty": () => {},
        "desktop.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: any };
          if (request.method === "desktop.snapshot") return { result: base };
          return { result: (await fixture(request.method, request.params)) ?? {} };
        },
      },
    },
  });
  await app.waitFor("id:proxy-节点 000");
  const seen = new Set<string>();
  for (let step = 0; step < 6; step++) {
    for (const text of app.texts()) if (/^节点 \d{3}$/.test(text)) seen.add(text);
    await app.scroll("id:proxies-list", 1200);
  }
  for (const text of app.texts()) if (/^节点 \d{3}$/.test(text)) seen.add(text);
  expect(seen.size).toBeGreaterThan(60);
  expect(seen.has("节点 141")).toBe(true);
}, 60_000);

test("desktop text tooltips follow the current node name", async () => {
  const fixture = desktopFixtureTransport();
  const base: any = await fixture("desktop.snapshot");
  base.groups = [{
    name: "节点选择",
    type: "Selector",
    now: "节点 000",
    hidden: false,
    members: [
      { name: "节点 000", type: "Vless", delay: 100, delayKnown: true },
      { name: "节点 001", type: "Vless", delay: 120, delayKnown: true },
    ],
  }];
  let revision = 0;
  const app = await open("../../Desktop.tsx", {
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
    host: {
      params: { page: "proxies" },
      handlers: {
        "desktop.window.dirty": () => {},
        "desktop.dispatch": async (data: unknown) => {
          const request = data as { method: string; params: any };
          if (request.method === "desktop.snapshot") {
            revision++;
            const next = JSON.parse(JSON.stringify(base));
            if (revision >= 2) {
              next.groups[0].now = "节点 002";
              next.groups[0].members[0].name = "节点 002";
            }
            return { result: next };
          }
          return { result: (await fixture(request.method, request.params)) ?? {} };
        },
      },
    },
  });
  await app.waitFor("id:proxy-节点 000");
  await app.waitFor("id:proxy-节点 002");
  const before = app.texts().filter((text) => text === "节点 002").length;
  await app.hover("id:proxy-节点 002 >> text:节点 002");
  await app.wait(900);
  const after = app.texts().filter((text) => text === "节点 002").length;
  expect(after).toBe(before + 1);
  expect(app.texts()).not.toContain("节点 000");
});
