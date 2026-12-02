// Light 840x560 batch; dark runs in desktop-editors-dark.steps.js to stay well under NSH's 30s step budget.
for(const size of [{width:840,height:560}]) {
 await app.setViewport(size.width,size.height);
 for(const scheme of ['light']) {
  await app.setColorScheme(scheme);
  await app.press('id:desktop-nav-overview');
  await app.press('id:feature-settings-dns');
  await app.screenshot(`native/ui/screenshots/desktop-overview-dns-${scheme}-${size.width}x${size.height}.png`);
  await app.press('id:feature-settings-dialog-close');
  await app.press('id:desktop-nav-subs');
  await app.press('id:edit-profile-daily');
  await app.screenshot(`native/ui/screenshots/desktop-profile-editor-${scheme}-${size.width}x${size.height}.png`);
  await app.press('id:profile-edit-close');
  await app.press('id:add-aggregate');
  await app.screenshot(`native/ui/screenshots/desktop-aggregate-${scheme}-${size.width}x${size.height}.png`);
  await app.press('id:aggregate-dialog-close');
  await app.press('id:desktop-nav-conns');
  await app.press('id:connection-conn-0');
  await app.screenshot(`native/ui/screenshots/desktop-connection-detail-${scheme}-${size.width}x${size.height}.png`);
  await app.press('id:connection-detail-modal-close');
 }
}
