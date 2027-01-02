# Upstream `longbridge/nsh` Patches for Pure-TSX Standalone Desktop

Gopurr targets pinned **`longbridge/nsh` `0.12.0` (`7b4d3a7`)** so desktop builds
use NSH's prebuilt runtimes and Link Kits with zero Rust compilation. Five small
upstream patches close the remaining safety and parity gaps needed to retire the
local `native/{linux,macos,windows}/` Rust hosts without introducing a local
`ext/` nshm crate.

Patches #3 (Unix teardown grace + `child.drain()`) and #5 (`Tray.supportsAvailability`)
have already been prototyped and tested on Linux against
`longbridge/nsh` **`0064e89a3be62702e178e30bb02a22e1f5b13005`** (see
[standalone-linux.md](file:///Users/karl/workspace/ai/my-clash/docs/standalone-linux.md)).

## Summary

| # | Patch | Priority | Platforms | Prototype |
| --- | --- | --- | --- | --- |
| 1 | Windows Job Object `JOB_OBJECT_LIMIT_BREAKAWAY_OK` | **Blocker** (proxy crash recovery) | Windows | Needed |
| 2 | macOS `NSProcessInfo.disableSuddenTermination()` when `quitRequestOptions.system` is enabled | High (logout proxy restore) | macOS | Needed |
| 3 | `process.spawn` `shutdownGraceMs` + `child.drain()` backpressure | High (clean teardown & >1 MiB RPCs) | Unix/Linux/macOS (Windows optional) | Linux `0064e89a` |
| 4 | Runtime `Application.setActivationPolicy("regular" \| "accessory")` | Medium (Dock visibility parity) | macOS | Needed |
| 5 | `Tray.supportsAvailability` + `onAvailable` / `onUnavailable` | Medium (drops Linux CGo GIO probe) | Linux (cross-platform optional) | Linux `0064e89a` |

---

## 1. Windows `JOB_OBJECT_LIMIT_BREAKAWAY_OK`

- **Problem**: `process.spawn` places spawned Windows children in a Job Object
  with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` and **without**
  `JOB_OBJECT_LIMIT_BREAKAWAY_OK`. When `gopurr-desktop.exe` enables the Windows
  system proxy, it spawns a detached watchdog
  (`gopurr-desktop.exe --sysproxy-watch-windows`, see
  `internal/sysproxy/controller_windows.go`) to restore Internet Settings if the
  backend dies. Because the Job Object forbids breakaway and terminates on close,
  crashing or Task-Manager-killing `Gopurr.exe` immediately kills both the
  backend and its recovery watchdog, stranding the user's system proxy.
- **Proposed Rust change**: Add `JOB_OBJECT_LIMIT_BREAKAWAY_OK` alongside
  `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` in the Job Object extended limit flags
  (`LimitFlags |= JOB_OBJECT_LIMIT_BREAKAWAY_OK`). Children still terminate with
  the job by default unless they explicitly opt out via
  `CREATE_BREAKAWAY_FROM_JOB`.
- **Affected files (upstream)**:
  - `nsh-core/src/runtime/process.rs` (Job Object setup around lines 1401–1410)
- **Gopurr follow-up**: Launch `--sysproxy-watch-windows` (and detached
  recovery helpers) with `CREATE_BREAKAWAY_FROM_JOB`.
- **Acceptance test**: Under the packaged `nsh-windows-app` runner, run
  `scripts/smoke-windows` plus a forced `TerminateProcess` on `Gopurr.exe` with
  system proxy enabled; confirm `--sysproxy-watch-windows` survives long enough
  to restore Windows Internet Settings.

---

## 2. macOS `NSProcessInfo.disableSuddenTermination()`

- **Problem**: On macOS, calling
  `Application.setQuitRequestOptions({ system: true })` installs quit-request
  interception so Gopurr can run `host.shutdown` and restore system proxy before
  exit. However, `nsh-platform-macos` never calls
  `NSProcessInfo.disableSuddenTermination()`. During macOS logout, restart, or
  system shutdown, the OS can still terminate the process immediately without
  waiting for `host.shutdown` to restore proxy settings.
- **Proposed API / Rust change**: Keep the existing TS API
  `Application.setQuitRequestOptions({ system })` unchanged. When `system`
  transitions from `false` to `true`, call
  `[[NSProcessInfo processInfo] disableSuddenTermination]`; when it transitions
  back to `false` (or once shutdown work is complete and teardown proceeds),
  balance the call with `enableSuddenTermination`. Track a boolean guard so
  enable/disable calls are always strictly balanced.
- **Affected files (upstream)**:
  - `nsh-platform-macos/src/app.rs` (quit-request options handler)
- **Acceptance test**: Enable system proxy in a standalone macOS build with
  `setQuitRequestOptions({ system: true })`, trigger a logout/restart AppleEvent
  (or `terminate:` via `NSApplication`), and verify `host.shutdown` finishes and
  clears the proxy before exit.

---

## 3. `process.spawn` `shutdownGraceMs` + `child.drain()`

- **Problem**:
  1. Stock `ChildProcess.kill()` and VM-exit teardown send `SIGTERM` on Unix
     followed by `SIGKILL` after only **250 ms** (and terminate the Job Object
     with **0 ms** grace on Windows). If the frontend exits without completing
     an explicit `host.shutdown` first, proxy/TUN teardown can be cut short.
  2. Stdin writes are capped at a **1 MiB** queue (`ERR_NSH_QUOTA_EXCEEDED`) with
     no backpressure notification, forcing `native/ui/src/desktop/stdio.ts` to
     poll with `delay(10)` retries up to 500× for multi-megabyte RPCs.
- **Proposed TS / Rust API**:
  - `SpawnOptions.shutdownGraceMs?: number` — grace period between `SIGTERM`
    and `SIGKILL` on Unix/Linux/macOS teardown (e.g. Gopurr passes `1800`).
    Windows can optionally honour the same field via a graceful close window
    before `TerminateJobObject` when paired with Patch #1.
  - `ChildProcess.drain(): Promise<void>` — resolves once the stdin pipe queue
    has capacity below its limit (or rejects/times out if the pipe closes).
- **Affected files (upstream)**:
  - `nsh-core/src/runtime/process.rs` (teardown grace timer + stdin queue waiter)
  - `nsh-engine` JS bindings for `process.spawn` / `ChildProcess`
  - `process.d.ts` (`SpawnOptions`, `ChildProcess`)
- **Acceptance test**:
  - `scripts/smoke-linux-teardown.sh` (private netns, D-Bus, Xvfb): confirms
    proxy restoration after `Application.quit()` without `host.shutdown`.
  - `dbus-run-session -- python3 scripts/smoke-native-desktop.py --stdio --bundle <dir>`:
    confirms >1 MiB Unicode RPC completes through `child.drain()` without retry
    polling or silent truncation (note: keep raw stdout chunk reassembly while
    `lines: true` remains capped at 8 MiB).

---

## 4. macOS Runtime `Application.setActivationPolicy`

- **Problem**: Gopurr's macOS settings expose `dockVisibility`
  (`"show" | "follow-window" | "hide"`). NSH 0.12.0 only supports static
  launch-time `macos.activationPolicy` (`LSUIElement`), so toggling Dock icon
  visibility at runtime without restarting is impossible in pure TSX.
- **Proposed TS / Rust API**:
  - `Application.setActivationPolicy(policy: "regular" | "accessory"): void`
    (macOS; no-op or capability-gated on other OSes).
  - Maps directly to `NSApp.setActivationPolicy:` with
    `NSApplicationActivationPolicyRegular` / `NSApplicationActivationPolicyAccessory`,
    preserving an active `NSStatusItem` tray menu when switching to `accessory`.
- **Affected files (upstream)**:
  - `nsh-platform-macos/src/app.rs`
  - `nsh-engine` desktop `Application` bindings
  - `nsh/desktop.d.ts`
- **Acceptance test**: Toggle `dockVisibility` between `show`, `follow-window`,
  and `hide` in a running standalone macOS bundle; confirm the Dock tile appears
  and disappears live while the menu-bar icon, popover/menu, and window focus
  keep working.

---

## 5. `Tray.supportsAvailability` + `onAvailable` / `onUnavailable`

- **Problem**: On Linux, stock NSH 0.12.0 does not report whether a
  `StatusNotifierItem` host actually registered this tray icon. Gopurr currently
  falls back to a CGo `gio-2.0` D-Bus probe (`host.tray.available` in
  `native_apps_linux.go`), which:
  1. Only probes on startup/close, so a hidden window is never reopened if the
     desktop panel crashes mid-session.
  2. Keeps `CGO_ENABLED=1` and `libgtk-4-dev` / GIO development headers in the
     Linux Go build even after application discovery moves to pure Go.
- **Proposed TS / Rust API**:
  - `Tray.supportsAvailability?: boolean` (static capability flag; feature-detected
    by `native/ui/Standalone.tsx`).
  - `TrayOptions.onAvailable?: () => void`
  - `TrayOptions.onUnavailable?: () => void`
  Emit `onAvailable` only after the icon itself registers with the watcher (not
  merely when a panel exists), and `onUnavailable` when registration is lost.
- **Affected files (upstream)**:
  - `nsh-platform-linux/src/tray.rs` (StatusNotifierItem registration callbacks)
  - `nsh-engine` desktop `Tray` bindings
  - `nsh/desktop.d.ts`
- **Acceptance test**:
  `NSH_TEST_LIFECYCLE=1 scripts/smoke-linux-tray.sh` — verifies close-to-tray
  waits for icon registration and automatically reopens a hidden window when the
  private `StatusNotifierWatcher` is stopped.
