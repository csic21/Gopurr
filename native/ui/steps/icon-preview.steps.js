// Brand review sheet at 2x, then the actual Windows tray PNGs at both desktop sizes.
await app.setViewport(1840, 900);
await app.setColorScheme("light");
await app.screenshot("docs/logo-preview.png");
for (const size of [{ width: 1060, height: 720 }, { width: 840, height: 560 }]) {
  await app.setViewport(size.width, size.height);
  await app.screenshot(`docs/tray-windows-preview-${size.width}x${size.height}.png`);
}
