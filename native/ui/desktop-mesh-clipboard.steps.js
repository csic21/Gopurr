await app.press('id:desktop-nav-mesh');
await app.press('id:desktop-tab-clipboard');
await app.waitFor('id:mesh-clipboard-send');
for (const size of [{ width: 1060, height: 720 }, { width: 840, height: 560 }]) {
  await app.setViewport(size.width, size.height);
  for (const scheme of ['light', 'dark']) {
    await app.setColorScheme(scheme);
    await app.screenshot(`native/ui/screenshots/desktop-mesh-clipboard-${scheme}-${size.width}x${size.height}.png`);
  }
}
await app.setViewport(840, 560);
await app.setColorScheme('light');
await app.press('id:mesh-clipboard-pair');
await app.waitFor('id:mesh-clip-pair-modal');
await app.press('id:mesh-clip-pair-start');
await app.waitFor('id:mesh-clip-code');
await app.screenshot('native/ui/screenshots/desktop-mesh-clipboard-pair-light-840x560.png');
await app.setColorScheme('dark');
await app.screenshot('native/ui/screenshots/desktop-mesh-clipboard-pair-dark-840x560.png');
