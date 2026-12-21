const sizes = [{ width: 1060, height: 720 }, { width: 840, height: 560 }];
for (const size of sizes) {
  await app.setViewport(size.width, size.height);
  for (const scheme of ["light", "dark"]) {
    await app.setColorScheme(scheme);
    await app.press("id:desktop-nav-settings");
    await app.press("id:desktop-tab-diagnostics");
    await app.scroll("id:settings-scroll", -2000);
    await app.wait(120);
    await app.screenshot(`native/ui/screenshots/desktop-settings-diagnostics-${scheme}-${size.width}x${size.height}.png`);
  }
}
