# Pure-TSX Standalone Migration Runbook

This runbook covers the architecture, build/release commands, upgrade checks,
and platform boundaries after retiring the legacy Rust desktop hosts
(`native/macos/`, `native/windows/src/`, `native/linux/src/`, and
`scripts/cargo-notices.py`) in favor of NSH 0.12.0 pure-TSX standalone
packaging.

---

## Architecture

- **Frontend**: NSH TSX desktop UI (`native/ui/Standalone.tsx` and shared
  `native/ui/src/desktop/*`) packaged via `nsh package --target <os>` using
  NSH 0.12.0's prebuilt runtime and Link Kit (`rust-lld` / `ld.lld`), compiling
  **0 Rust crates**.
- **Backend**: Go `gopurr-desktop` (`-tags with_gvisor`) launched as a child
  process via `process.spawn("asset:/gopurr-desktop", ["--native-backend", "--stdio", ...])`.
- **Transport**: Newline-delimited JSON over inherited anonymous stdio pipes
  (`native/ui/src/desktop/stdio.ts` + `native_stdio.go`):
  - Up to 32 MiB messages, 32 concurrent RPC slots, 15 s `host.events` long-poll
    plus reactive tray-menu updates.
  - Chunked UTF-16 stdin writes (working around NSH's 1 MiB stdin queue) and
    manual stdout `\n` reassembly (working around NSH's 8 MiB `lines` cap).
  - Zero loopback ports, zero bearer-token files, and avoids Windows' 107-byte
    `AF_UNIX` socket path limit.
- **No local Rust `ext/` nshm**: Adding any local Rust `ext/` nshm disables
  NSH 0.12.0's prebuilt runtime / Link Kit fast path and forces Rust toolchain,
  Cargo, and LLVM/libclang compilation back into every CI and release build —
  eliminating the core packaging-speed win (retiring **456** Linux, **368** macOS,
  and **413** Windows Cargo crates). Put platform gaps in Go or upstream NSH
  patches (see [nsh-upstream-patches.md](file:///Users/karl/workspace/ai/my-clash/docs/nsh-upstream-patches.md)).

### Identity Contract

| Platform | Installed App ID (`nsh/app.json`) | Updater `manifestId` | Update Archive |
| --- | --- | --- | --- |
| Linux | `io.github.csic21.Gopurr` | `io.github.gopurr.nsh.preview` | `Gopurr-<ver>-linux-x86_64.tar.gz` (`gopurr/` root, lowercase `gopurr` binary + relative `nsh/assets/*` links) |
| Windows | `io.github.gopurr.app` | `io.github.gopurr.nsh.preview` | `Gopurr-<ver>-windows-x86_64.tar.gz` (`Gopurr/` root, **no symlinks**) |
| macOS | `io.github.gopurr.app` | `io.github.gopurr.nsh.preview` | `Gopurr-<ver>-macos-aarch64.tar.gz` (`Gopurr.app/` root) |

All three platforms keep `native/ui/nsh.json`'s `id` (`io.github.gopurr.nsh.preview`)
as the shared updater `manifestId` so existing `0.6.155` installs upgrade
seamlessly without switching feeds.

---

## Build & Release Commands

### Linux (live in CI & releases)

```sh
# Lab build (isolated $XDG_CONFIG_HOME/GopurrLab, updater stripped)
scripts/standalone-linux.sh --lab

# Production-profile dev build (shares ~/.config/Gopurr, updater stripped)
scripts/standalone-linux.sh --production

# Release archive (.cache/release-linux/Gopurr-<ver>-linux-x86_64.tar.gz)
make native-linux-release
```

### Windows (live via `scripts/standalone-desktop.py` + `scripts/build-native-windows.ps1`)

```powershell
# Isolated check/package via the unified desktop packager
python scripts/standalone-desktop.py

# Production-profile local package (emits Uninstall.exe + setup exe, updater stripped)
./scripts/build-native-windows.ps1
./scripts/package-native-windows.ps1

# Release build (enables signedUpdates, NSIS installer + Uninstall.exe + Gopurr-<ver>-windows-x86_64.tar.gz)
go run ./scripts/release -platform windows/amd64 -release
```

Key Windows constraints and packaging speedups:
- **Keep `native/windows/installer.nsi` + `check-installer-processes.ps1`**; do
  not run Inno Setup (`Gopurr.iss`), which force-closes proxy owners and changes
  the uninstall registry key away from `HKCU\...\Uninstall\io.github.gopurr.app`.
- **Skip NSH's throwaway Inno Setup build**: `scripts/standalone-desktop.py`
  strips Inno Setup from `PATH` and points `ProgramFiles` / `ProgramFiles(x86)`
  at an empty temp dir during `nsh package --target windows`, avoiding compiling
  an unused `Gopurr-setup.exe`.
- **Cached `windows-linker`**: `scripts/bootstrap-nsh-windows.ps1` installs
  the `windows-linker` component into `.cache/nsh-windows/nsh`, and CI/Windows
  workflows cache it under `nsh-v2-0.12.0-windows` (with `nsh-v1-0.12.0-windows`
  restore fallback).
- **NSIS hard-link deduplication**: `native/windows/installer.nsi` compresses
  `nsh\assets\gopurr-desktop.exe` once and uses `CreateHardLinkW` to create
  `Gopurr.exe` and `gopurr-desktop.exe` (falling back to `CopyFiles` if
  hard-linking fails).
- **Gzip level 3**: `scripts/package-native-windows` writes update archives at
  gzip level 3 (matching `scripts/standalone-linux.sh`), cutting archive time
  compared with default level 6.
- **No symlinks** anywhere in the Windows payload (`nsh-updater` fails non-admin
  symlink creation with `ERROR_PRIVILEGE_NOT_HELD`). Keep the backend strictly
  at `nsh\assets\gopurr-desktop.exe` (hard-linked to `Gopurr.exe` and
  `gopurr-desktop.exe` for existing launcher/service contracts).
- **Environment allowlist**: `ProgramData` must be listed in
  `capabilities.process.env` so `internal/applications` scans all-users Start
  Menu entries.
- **Tray icon**: `scripts/generate-windows-tray.go` emits
  `internal/brand/tray-windows-knockout.svg` (monochrome Variant C `evenodd`
  knockout) so NSH 0.12 tints it automatically for light/dark taskbars.
- **Console subsystem**: NSH spawns children with `CREATE_NO_WINDOW`. Leaving
  the default console subsystem keeps anonymous stdio pipes and `--version` /
  `--mcp` reliable; verify handle inheritance on Windows before adding
  `-H=windowsgui` to standalone builds.

### macOS (live via `scripts/standalone-desktop.py` + `scripts/build-native-macos.sh`)

```sh
# Local preview (isolated io.github.gopurr.native identity)
make native-bundle

# Production bundle (io.github.gopurr.app, no DMG)
make bundle

# Production release (app, DMG, and Gopurr-<ver>-macos-aarch64.tar.gz)
go run ./scripts/release -release -version v<ver> -platform darwin/arm64
```

`scripts/package-native-update -production` validates the standalone `.app`
bundle (`Contents/MacOS/Gopurr` NSH runner,
`Contents/Resources/nsh/assets/gopurr-desktop` matching
`Contents/Resources/gopurr-desktop`, `bundle.nshc`, `TrayTemplate.png`,
`app.json.id == native/ui/nsh.json.id`, and `nsh-updater.json`). The release
workflow extracts the built archive and checks its version, helper binary, and
code signature without Cargo or Rust.

---

## Upgrade Verification Checklists (`0.6.155` → Standalone)

### Linux

- [ ] `scripts/smoke-standalone-linux.sh` and `dbus-run-session -- python3 scripts/smoke-native-desktop.py --stdio --bundle .cache/lab-out/GopurrLab` pass.
- [ ] `scripts/smoke-standalone-network.sh` passes (GSettings proxy restore, Meta TUN route, interface & policy rule cleanup).
- [ ] `python3 scripts/smoke-linux-update.py` passes (tampered manifest rejected, signed delta update installs, Go reconnects, user data preserved).
- [ ] Legacy upgrade matrix passes against an extracted Rust-host install:
  - `scripts/smoke-linux-legacy.sh <legacy-dir> full`
  - `scripts/smoke-linux-legacy.sh <legacy-dir> delta`
  - `scripts/smoke-linux-legacy.sh <legacy-dir> fallback`
- [ ] Relative root symlinks (`gopurr-desktop`, `gopurr@.service`, `README.md`, `icon.png`, `tray.png`) stay valid after update and MCP / systemd paths still resolve.

### Windows

- [ ] `go test ./scripts/package-native-windows ./scripts/release` passes.
- [ ] Live Win32 test confirms NSH 0.12 `<Dialog>` close/fade repaints cleanly without `desktop.window.repaint`.
- [ ] `scripts/build-native-windows.ps1 -Updates` and `scripts/package-native-windows.ps1 -Release` produce `gopurr-setup-<ver>-amd64.exe`, `Uninstall.exe`, and `Gopurr-<ver>-windows-x86_64.tar.gz` with zero symlinks and `nsh-updater.json` matching `native/ui/nsh.json`.
- [ ] Verify `0.6.155` → standalone **full** `.tar.gz`, **delta** `.patch`, and **fallback** upgrades over a loopback feed:
  - Running `0.6.155` exits cleanly before replacement; `nsh-updater` swaps running `.exe` files and cleans dropped top-level `gopurr-desktop.exe` / `tray-windows-*.ico`.
  - Uninstall/upgrade after migration invokes `nsh\assets\gopurr-desktop.exe --native-activate --native-quit` cleanly (legacy installs still hit `Gopurr.exe --native-quit`).
  - Window bounds migrate once from legacy `storage.json`; `ProgramData` Start Menu apps appear in application rules; Wintun/SCM service stays intact.
- [ ] After Patch #1 (`JOB_OBJECT_LIMIT_BREAKAWAY_OK`), forced kill of `Gopurr.exe` with system proxy enabled triggers `--sysproxy-watch-windows` cleanup.
- [ ] `tray-windows-knockout.svg` renders cleanly on both light and dark taskbars at 100%/150%/200% DPI.
- [ ] Update `docs/mcp.md` Windows binary path to `<install dir>\nsh\assets\gopurr-desktop.exe` once legacy releases retire.

### macOS

- [ ] `go test ./scripts/package-native-update ./scripts/release` passes.
- [ ] Verify `codesign --verify --deep --strict` on the standalone `.app` (including nested `Contents/Resources/nsh/assets/gopurr-desktop`), DMG launch, and `gopurr://` / `clash://` URL schemes.
- [ ] Verify `0.6.155` → standalone **full** `.tar.gz`, **delta** `.patch`, and **fallback** upgrades preserve `~/Library/Application Support/Gopurr`, LaunchAgent autostart (`--autostart`), LaunchDaemon helper, `nsh.window:main` bounds, concealed clipboard writes, and `.relaunch-show` (`host.startup.showWindow`).
- [ ] Verify Patch #2 (`disableSuddenTermination`) restores system proxy on logout/restart, Patch #3 (`shutdownGraceMs` + `child.drain()`) handles forced quit and >1 MiB RPCs, and Patch #4 (`setActivationPolicy`) toggles `dockVisibility` live.
- [ ] Confirm `lightMode` replacement decision (automatic `Lifecycle::Background` cache trimming + Go `debug.FreeOSMemory()`) via RSS measurement.

### Combined Release Manifest Check (all platforms)

- [ ] `nsh update-manifest --previous ...` generates `latest.json`, `latest.json.sig`, and per-platform `.patch` deltas against the prior release's `Gopurr-<prev>-<platform>.tar.gz`.
- [ ] `go run ./scripts/verify-update -manifest dist/latest.json -sig dist/latest.json.sig -dir dist -config native/ui/nsh.json -version <ver> -require-deltas` passes.

---

## Android & Remote Web Boundaries

- **Android (`native/android/`, `native/ui/App.tsx`)**: Already uses NSH 0.12.0's
  `android-link-kit` (`libnsh.so` + `nsh.aar`) with **zero Rust compilation**.
  Its thin Java + JNI host (`gopurr_jni.c` + `libgopurr.so`) is **permanently
  required** for Android-only OS contracts (`VpnService`, `VpnTileService`,
  `ClipboardTileService`, `ClipboardBridge` mesh sync, compact notification
  `RemoteViews`, `PackageInstaller` APK self-update, and navigation bar icon
  appearance) and cannot move to pure `nsh package --target android`.
- **Remote Web Console (`web/`)**: Independent Vite + React control plane
  embedded into `internal/remote/webui`. Leave outside the NSH desktop migration.

---

## Retirement Status

The custom Rust desktop hosts and notice generator have been retired:

| Path | Status |
| --- | --- |
| `native/macos/` | Deleted (`scripts/build-native-macos.sh` calls `scripts/standalone-desktop.py`). |
| `native/windows/` | Cargo project, `build.rs`, `src/`, and `examples/` deleted; **`installer.nsi` and `check-installer-processes.ps1` kept**. |
| `native/linux/` | Cargo project, `src/`, and `package.py` deleted; **`gopurr@.service` and `README.md` kept** for reference/legacy links (active Linux builds use `packaging/linux/` and `scripts/standalone-linux.sh`). |
| `scripts/cargo-notices.py` | Deleted alongside the Cargo hosts. |
| `scripts/standalone-macos.sh`, `scripts/standalone-windows.ps1` | Superseded by `scripts/standalone-desktop.py` + `scripts/build-native-{macos.sh,windows.ps1}`. |
| `.github/workflows/{ci,release,windows-nsh}.yml` | Removed `macos-build-cache`, `windows-build-cache`, `rustup`, Cargo caches/tests, and `verify_update` example runs; CI warms Windows Go `-tags standalone,with_gvisor` and `nsh-v2-0.12.0-windows` (with `windows-linker`) on `main`. |
