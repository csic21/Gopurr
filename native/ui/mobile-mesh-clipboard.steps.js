await app.setViewport(390, 844);
await app.setColorScheme("light");
await app.press("id:nav-settings");
await app.waitFor("id:open-mesh");
await app.press("id:open-mesh");
await app.waitFor("id:mesh-connect");
await app.press("id:mesh-connect");
await app.waitFor("text:已连接 Tailscale");
await app.press("id:mesh-tab-clipboard");
await app.waitFor("id:mesh-clipboard-enable");
await app.press("id:mesh-clipboard-enable");
await app.waitFor("id:mesh-clipboard-send");
await app.press("id:mesh-clipboard-pair");
await app.waitFor("id:mesh-clip-pair-start");
await app.press("id:mesh-clip-pair-start");
await app.waitFor("id:mesh-clip-code");
await app.screenshot("native/ui/screenshots/mobile-mesh-clipboard-pair-light-390x844.png");
await app.press("id:mesh-clip-pair-close");
await app.press("id:mesh-clipboard-pair");
await app.waitFor("id:mesh-clip-mode-join");
await app.press("id:mesh-clip-mode-join");
await app.waitFor("id:mesh-clip-code-input");
await app.type("id:mesh-clip-code-input", "123456");
await app.press("id:mesh-clip-pair-join");
await app.waitFor("id:mesh-clip-sas");
await app.press("id:mesh-clip-pair-confirm");
await app.waitFor("id:mesh-clip-sas", { state: "gone" });
await app.wait(2800);
for (const size of [{ width: 390, height: 844 }, { width: 840, height: 560 }]) {
  await app.setViewport(size.width, size.height);
  for (const scheme of ["light", "dark"]) {
    await app.setColorScheme(scheme);
    await app.waitFor("id:mesh-tab-clipboard");
    await app.press("id:mesh-tab-clipboard");
    await app.waitFor("id:mesh-clipboard-send");
    await app.screenshot(`native/ui/screenshots/mobile-mesh-clipboard-${scheme}-${size.width}x${size.height}.png`);
  }
}
