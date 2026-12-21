await app.setViewport(840, 560);
for (const scheme of ["light", "dark"]) {
  await app.setColorScheme(scheme);
  await app.press("id:desktop-nav-settings");
  await app.press("id:desktop-tab-diagnostics");
  await app.scroll("id:settings-scroll", -2000);
  await app.wait(100);
  await app.screenshot(`native/ui/screenshots/desktop-settings-diagnostics-en-${scheme}-840x560.png`);
}
