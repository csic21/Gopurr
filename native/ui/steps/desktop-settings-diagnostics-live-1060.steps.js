await app.setViewport(1060, 720);
for (const scheme of ["light", "dark"]) {
  await app.setColorScheme(scheme);
  await app.press("id:desktop-nav-settings");
  await app.press("id:desktop-tab-diagnostics");
  await app.scroll("id:settings-scroll", -2000);
  await app.wait(80);
  await app.press("text:开始诊断");
  await app.wait(40);
  if (scheme === "light") {
    await app.screenshot(`native/ui/screenshots/desktop-settings-diagnostics-running-${scheme}-1060x720.png`);
  }
  await app.wait(220);
  await app.press("id:desktop-nav-overview");
  await app.wait(80);
  await app.press("id:desktop-nav-settings");
  await app.wait(100);
  await app.press("id:desktop-tab-diagnostics");
  await app.scroll("id:settings-scroll", -2000);
  await app.wait(100);
  await app.screenshot(`native/ui/screenshots/desktop-settings-diagnostics-result-${scheme}-1060x720.png`);
  await app.scroll("id:settings-scroll", 1200);
  await app.wait(120);
  await app.screenshot(`native/ui/screenshots/desktop-settings-diagnostics-sites-${scheme}-1060x720.png`);
}
