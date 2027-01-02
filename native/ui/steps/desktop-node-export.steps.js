// Single-node export modal captures at 1060x720 and 840x560 in light & dark.
// Run with DesktopPreview.tsx in its own invocation.
await app.setViewport(1060, 720);
await app.setColorScheme("light");
await app.press("id:desktop-nav-proxies");
await app.waitFor("id:proxy-menu-香港 01");
await app.press("id:proxy-menu-香港 01");
await app.press("id:proxy-menu-香港 01-export");
await app.waitFor("id:node-export-modal");
await app.waitFor("id:node-export-uri-preview");
await app.screenshot("native/ui/screenshots/desktop-node-export-uri-light-1060x720.png");

await app.setColorScheme("dark");
await app.press("id:node-export-tab-yaml");
await app.waitFor("id:node-export-yaml-preview");
await app.screenshot("native/ui/screenshots/desktop-node-export-yaml-dark-1060x720.png");

await app.setViewport(840, 560);
await app.screenshot("native/ui/screenshots/desktop-node-export-yaml-dark-840x560.png");

await app.setColorScheme("light");
await app.press("id:node-export-tab-uri");
await app.waitFor("id:node-export-uri-preview");
await app.screenshot("native/ui/screenshots/desktop-node-export-uri-light-840x560.png");
