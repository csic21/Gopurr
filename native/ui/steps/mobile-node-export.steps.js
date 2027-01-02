// Mobile single-node export sheet captures at 390x844 in light & dark.
// Run with Preview.tsx in its own invocation.
await app.setViewport(390, 844);
await app.setColorScheme("light");
await app.press("id:nav-proxies");
await app.waitFor("id:node-more-示例节点 / Example proxy");
await app.press("id:node-more-示例节点 / Example proxy");
await app.waitFor("id:node-action-export");
await app.press("id:node-action-export");
await app.waitFor("id:mobile-node-export-preview");
await app.screenshot("native/ui/screenshots/mobile-node-export-light-390x844.png");

await app.setColorScheme("dark");
await app.press("id:mobile-node-export-tab-yaml");
await app.waitFor("id:mobile-node-export-preview");
await app.screenshot("native/ui/screenshots/mobile-node-export-dark-390x844.png");
