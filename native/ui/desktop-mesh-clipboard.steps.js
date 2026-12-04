await app.press('id:desktop-nav-mesh');
await app.press('id:desktop-tab-clipboard');
await app.waitFor('id:clip-dir-peer-2');
for (const size of [{ width: 1060, height: 720 }, { width: 840, height: 560 }]) {
  await app.setViewport(size.width, size.height);
  for (const scheme of ['light', 'dark']) {
    await app.setColorScheme(scheme);
    await app.screenshot(`native/ui/screenshots/desktop-mesh-clipboard-${scheme}-${size.width}x${size.height}.png`);
  }
}
