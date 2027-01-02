# Windows NSH migration acceptance

> Historical acceptance record. The custom host has been removed. See [current build instructions](README.md).

Status: Windows NSH is accepted by [run 42488199190](https://github.com/csic21/Gopurr/actions/runs/42488199190), including the in-app replacement uninstaller, production-key verification and actual Win32 lifecycle. Native screenshots were visually reviewed at both sizes/themes, including hover states. The release builder selects NSH; publication requires complete CI and the official Release gates.

The Rust-bridge replacement described below has not yet been through that
Windows host run. Treat the linked run as evidence for the earlier DLL bridge
only until the checks in [Performance checks](#performance-checks) and the
Windows workflow have been repeated on the new payload.

The Win32 frontend (`native/windows`) embeds NSH 0.12.0 at upstream commit `7b4d3a743925613d6b709ed111032741c7f49383`, with `nsh-platform-windows` using `default-features = false, features = ["js", "svg", "net", "plot", "updater", "editor", "highlight"]`. It runs the shared eight-page desktop (`native/ui/Windows.tsx` hosting `Desktop.tsx`). A Rust bridge (`native/windows/src/bridge.rs`) starts the existing Go `gopurr-desktop.exe` backend in its own process and speaks its private authenticated Unix-socket JSON protocol; the UI process does not load a Go DLL or run a second Go runtime. The host, backend, UI assets and graceful NSH uninstaller ship in the same installation directory so the official NSH updater replaces the complete payload. NSIS emits the replacement uninstaller without installing files or writing registry entries on the builder.

NSH 0.7+ uses `AppOptions::data_dir` as given, while 0.4 appended the app id.
The host names `.../nsh/io.github.gopurr.nsh.preview` explicitly so an update
keeps reading the existing `storage.json`; the UI bundle also grants
`application`, now required when capabilities are declared.

## Preserved contracts

- Executable `Gopurr.exe`, default installation `%LOCALAPPDATA%\Programs\Gopurr`, application identifier `io.github.gopurr.app`, existing shortcuts and protocol schemes.
- Data `%APPDATA%\Gopurr`. Profiles, cached subscriptions, credentials, overrides, preferences, remote access and mesh identity remain in place. Before opening the model, the first NSH start creates a private atomic `migration-nsh-v1` snapshot. Invalid JSON or linked data stops migration without overwriting the original files. Directory identity checks preserve singleton locking for case aliases.
- The existing Ed25519 public key in `native/ui/nsh.json`'s `updater` block. Production release builds ship `nsh/assets/nsh-updater.json` and the whole-app archive `Gopurr-<version>-windows-x86_64.tar.gz` with one top-level `Gopurr/` directory. The Release publish job signs the unified `latest.json` with the existing release secret; no fallback key file or key rotation is accepted.
- Existing core, service, Wintun, proxy recovery and shortcut implementations. Privileged operations use the Go helper and its protected service executable. Since the legacy toolkit was retired, the Win32 frontend owns the notification-area icon; it keeps the historical `main` icon number, light/dark 16/20/24/32 px ICO assets, left-click activation, right-click state menu and `TaskbarCreated` recovery.
- First-close confirmation, tray activation, silent launch and light-mode view release. Unsaved drafts prevent releasing the view. RPC replies are complete JSON values; event polling retries with sequenced IDs and a bounded transport timeout, without waiting for connection teardown.
- NSH updater owns download, manifest trust, staging and replacement. On `desktop.window.restart` the host gracefully shuts down the backend, calls `nsh_core::restart::run_at_exit()` to swap in the staged update, and `spawn_after_exit()` starts the new `Gopurr.exe`; the new host waits for `NSH_RESTART_AFTER` and retries the data lock before opening the new backend.
- The complete update includes `Uninstall.exe`, replacing the legacy force-stop uninstaller. The NSH uninstaller requests graceful network/core shutdown and preserves user data, migration snapshots and the managed service.

The NSH Windows runtime requires Windows 10 1809 or later. This minimum must appear in release notes before production selection. Validation runs on disposable Windows x64 GitHub runners, independently of macOS.

## Build and validate on Windows

```powershell
./scripts/build-native-windows.ps1
./scripts/package-native-windows.ps1
# Release build enables NSH updates and writes the official update archive:
./scripts/build-native-windows.ps1 -Updates
./scripts/package-native-windows.ps1 -Release
# The release driver runs both and stages dist/windows-amd64:
go run ./scripts/release -platform windows/amd64 -release
```

The build verifies the pinned NSH SDK archive SHA-256, uses Rust 1.99.1 and the checked-in Cargo lock, and bundles Rust dependency notices. Go and Rust caches remain inside `.cache`. Runtime fixtures restrict PATH to the Windows system directory so developer toolchain DLLs cannot satisfy a missing runtime dependency. The NSH Win32 acceptance run must be repeated for 0.8 before this document claims 0.8-specific dialog, partial-redraw, tray-hide trim and lifecycle evidence.

## Acceptance evidence

Historical [run 42488199190](https://github.com/csic21/Gopurr/actions/runs/42488199190) covered the old DLL-bridge payload and old legacy updater; it is not evidence for the current NSH updater migration. The current `TestWindowsNativeMigrationRoundtrip` builds isolated NSH 0.0.1/0.0.2 fixtures, installs the 0.0.2 NSH archive into a disposable 0.0.1 installation with the real `nsh-updater` crate (`cargo run --example verify_update`), launches the updated host, and retains seeded credentials/profiles/preferences while exercising the migrated mixed proxy, login registration, silent launch and native UI. A fresh Windows workflow run is required before publication.

Native window navigation is verified through Windows UI Automation before every screenshot. The 32 actual-host images, Windows SDK page renders, collapsed navigation, editors and dialogs were reviewed at 1060×720 and 840×560, light and dark. The minimum overview keeps system proxy, TUN, DNS and sniffing controls visible. Screenshots alone do not replace the real core/update checks.

## Performance checks

The frontend accepts no Go DLL and opens one authenticated socket per backend
session. Bridge calls run off the UI thread; the UI still requests a page
snapshot once a second. Snapshot merging reuses unchanged arrays and objects
and keeps traffic sampling, connection counts and history out of non-Overview
pages, so an idle static page does not commit every second.

NSH 0.8.0 brings Win32 partial redraw (`Damage` / `Present1` dirty rects,
reported as `drawn X% whole Y` in `nsh::fps`), automatic GPU/swap-chain
trimming and idle timer pausing when hidden or minimized to the tray
(`gfx::trim`), RichEdit D2D command-list caching with offscreen `<Input>`
culling, and O(n) keyed list reconciliation. The updater-enabled Windows host
now uses `nsh-platform-windows` features `["js", "svg", "net", "updater"]`
so NSH's official updater has HTTP access and manifest/install support.

For a same-machine A/B run, keep a disposable session and set both
`GOPURR_NATIVE_PERF=1` and `GOPURR_NATIVE_SESSION_OUTPUT`. The host writes
`session.host.log` with one `nsh::perf` / `nsh::fps` line per second:

```text
fps <measured>/<refresh> frame <mean/p50/p95/max> gap <…> over <dropped %>
tick … drain … paint … present … canvas … commits <n> js … core …
items <n> engine …% cpu … mem …
```

Compare HEAD and the bridge patch at 1060×720 and 840×560 while idle, during
traffic changes, scrolling a 120+ node Proxies list, and on long Logs and
Settings pages. Check `fps`, `over`, frame `p95`, `paint`, `commits`, `items`,
CPU and working set. Recheck light/dark screenshots at both sizes after UI
changes; test results alone do not establish visual quality.

- [ ] Windows x64 host build, Rust bridge, clean runtime PATH and actual startup.
- [x] Private ACL rejection, authenticated IPC, canonical-home locking and durable migration snapshots.
- [x] Eight pages, collapsed navigation, long text, hover, selected/disabled controls, editors and dialogs visually reviewed in both sizes/themes.
- [x] Windows dialog rendering in 0.6.43: the shared Modal uses a plain scrim instead of NSH 0.4.0's back-buffer blur and asks the host for `desktop.window.repaint` after closing, because the Win32 backend stops drawing once a dialog's exit animation ends. On a live Windows host running the 0.6.43 UI bundle, the built-in DNS and domain-sniffing dialogs opened through Windows UI Automation at 1060×720 in light theme rendered without blurred-background boxes, disappeared when closed, and normal traffic updates resumed after the whole-window frame.
- [x] First close, backend continuity, background activation, light-mode release/reopen, login entry and silent launch. Shared interaction tests also preserve hidden-page drafts and dirty transitions.
- [x] Real core traffic, Wintun/service operations and proxy recovery.
- [x] Production-key old-client signed update verification and seeded-data migration into the actual NSH frontend.
- [x] NSH-to-NSH update exits both processes, starts the new frontend and retains the old data.
- [x] Invalid signature leaves the installed frontend unchanged; wrong/malformed signing keys are rejected. The packager requires the full native payload before signing.
- [x] Per-user installer, protocol commands, registry identity, graceful fresh-install uninstall and data retention.
- [x] Replacement uninstaller delivered by an in-app update gracefully uninstalls the running upgraded app and retains old data.
- [x] Select the accepted NSH host as the Windows release default; reject legacy formal builds and gate publication on the reusable Windows acceptance suite, macOS and Android release jobs.

## Release policy

Complete macOS/Windows/Android CI, including NSH type checking, must pass before merge; the current results are linked from [PR #1 checks](https://github.com/csic21/Gopurr/pull/1/checks). The official Release workflow builds the default Windows package and invokes this acceptance workflow at the exact release tag. Publication depends on Windows NSH acceptance, desktop signed-update verification, macOS migration and both signed Android APK jobs. Both Windows manifest aliases must be identical. Existing public release assets remain immutable.

The user authorized source push and [PR #1](https://github.com/csic21/Gopurr/pull/1). No acceptance command publishes a release or changes the production feed.
