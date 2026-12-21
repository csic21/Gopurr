// Subscription export preview in the profile settings dialog (the row-level
// export action is covered by the desktop-subs baselines). Run with
// DesktopPreview.tsx in its own invocation.
await app.setViewport(1060, 720);
await app.setColorScheme('light');
await app.press('id:desktop-nav-subs');
await app.waitFor('id:quota-bar-daily');
await app.press('id:edit-profile-daily');
await app.waitFor('id:profile-edit-dialog');
await app.press('text:查看导出内容');
await app.screenshot('native/ui/screenshots/desktop-profile-export-preview-light-1060x720.png');
await app.press('id:profile-edit-close');
await app.setViewport(840, 560);
await app.press('id:edit-profile-daily');
await app.waitFor('id:profile-edit-dialog');
await app.press('text:查看导出内容');
await app.screenshot('native/ui/screenshots/desktop-profile-export-preview-light-840x560.png');
