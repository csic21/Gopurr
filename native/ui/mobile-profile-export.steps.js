// Mobile profile actions sheet with the export entry. Run with Preview.tsx
// in its own invocation (30s step-runner budget).
await app.setViewport(390, 844);
await app.setColorScheme("light");
await app.press("id:nav-profiles");
await app.waitFor("id:more-fixture-profile");
await app.press("id:more-fixture-profile");
await app.waitFor("id:sheet-export-fixture-profile");
await app.screenshot("native/ui/screenshots/mobile-profile-export-sheet-light-390x844.png");
