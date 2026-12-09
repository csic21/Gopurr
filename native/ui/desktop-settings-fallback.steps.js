// Auto-fallback (general tab) and MCP (network tab) rows, both window sizes.
for (const size of [{width:1060,height:720},{width:840,height:560}]) {
 await app.setViewport(size.width,size.height);
 for(const scheme of ['light','dark']) {
  await app.setColorScheme(scheme);
  await app.press('id:desktop-nav-settings');
  await app.press('id:desktop-tab-general');
  await app.wait(200);
  await app.screenshot(`native/ui/screenshots/desktop-settings-fallback-${scheme}-${size.width}x${size.height}.png`);
  await app.press('id:desktop-tab-network');
  await app.wait(200);
  await app.screenshot(`native/ui/screenshots/desktop-settings-mcp-${scheme}-${size.width}x${size.height}.png`);
 }
}
