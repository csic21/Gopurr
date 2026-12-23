# Gopurr NSH interface

`AndroidPreview.tsx` adds fixture Android notification settings for native visual review. Run `.cache/nsh/nsh/bin/nsh test native/ui/previews/AndroidPreview.tsx --target macos < native/ui/steps/android-notifications.steps.js` to refresh the light/dark notification settings captures at 1060×720, 840×560 and 390×844. The real `App.tsx` never installs preview transports.

The Android update panel has its own fixture path because the real host only
offers it in signed release builds. Refresh the available/downloading states
at phone and tablet widths with:

```sh
.cache/nsh/nsh/bin/nsh test native/ui/previews/AndroidPreview.tsx --target macos < native/ui/steps/android-update.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/AndroidPreview.tsx --target macos < native/ui/steps/android-update-progress.steps.js
```

The UI targets **NSH v0.11.0**. `Desktop.tsx` is the full eight-page desktop
entry; it uses `desktop.dispatch` and the existing desktop business model in a
private helper process. `App.tsx` is the four-page mobile entry. It calls the native host's `engine.dispatch` handler and never
falls back to a demo or remote desktop connection. The host returns the SDK JSON
envelope (`result` or `error`); `src/client.ts` unwraps it.

Run commands from the repository root with the pinned CLI:

```sh
python3 native/ui/sync-assets.py
.cache/nsh/nsh/bin/nsh check native/ui
.cache/nsh/nsh/bin/nsh test native/ui/src/App.test.tsx
.cache/nsh/nsh/bin/nsh build native/ui/App.tsx --release --out native/ui/.nsh/release
```

The application needs the native host to operate. Running `nsh run App.tsx` by
itself shows an engine-unavailable error; it cannot start a VPN by itself.

`Preview.tsx` is a separate entry for visual review. Its deterministic fixtures
have an always-visible preview label and contain no real credentials or proxy
traffic. The screenshot batches capture the four pages in both themes at
1060×720, 840×560 and 390×844, plus import, editing and diagnostic pages in
English. Each runs separately within the native step runner's 30-second budget:

```sh
mkdir -p native/ui/screenshots
.cache/nsh/nsh/bin/nsh test native/ui/previews/Preview.tsx --target macos < native/ui/steps/render.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/Preview.tsx --target macos < native/ui/steps/mobile-compact.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/Preview.tsx --target macos < native/ui/steps/mobile-phone.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/Preview.tsx --target macos < native/ui/steps/mobile-details.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/Preview.tsx --target macos < native/ui/steps/offline-nodes.steps.js
```

These screenshots are actual **AppKit renders at phone and desktop widths**;
phone-width AppKit images do not establish Android or iOS VPN acceptance.

`sync-assets.py` generates colors from `internal/app/theme.go` and copies the
existing Lucide assets (license in `assets/icons/LICENSE`) and the app mark
from `internal/brand/icon-master.png`. The desktop sidebar uses its exact
`internal/brand/sidebar.png` runtime derivative, matching the original window
at both 32-point and compact 24-point sizes. Run it before builds; those files remain
the shared source of palette and branding.

The native preview uses its own application ID and storage so installing it
does not replace the existing desktop client's subscriptions or update setup.
UI preferences use NSH's private `Storage`; imported credentials remain in the
Go engine's private data directory, not UI storage.

Mobile business state and task coordination live in `src/mobile/store.ts`;
`platform.ts` describes Android session, document and application-scope calls.
The host publishes connection intent and progress independently of engine
queries. A connection command never waits for a traffic refresh before making
Cancel available. Latency values come from the engine's current group snapshot,
so a same-name node in a new profile does not inherit a UI-only cached result.
Page motion uses ordinary view opacity/translation with a finite animation;
mobile pages do not require a ShaderView/Vulkan transition surface.

The desktop entry includes subscription/aggregate and proxy editors, connections,
mesh, rules and template library, logs, and seven settings categories. It keeps
unsaved drafts and filters across navigation and supports reduced motion. An
input-free 280 ms (`[0.32, 0.72, 0, 1]`) overlay slides the sidebar curtain
(with a fading edge shadow and footer) while flying each single-copy icon +
label and morphing the selected pill cleanly between the left sidebar and the
title bar, and the content region commits its final width once and glides 1:1
with the curtain edge in both collapse (`184 → 0`) and expand (`-184 → 0`). Do
not animate the content tree's layout: AppKit interpolates
the parent width without reflowing descendant cards and group rows, exposing the
group separator at the cropped edge. The overlay ends on the same label positions
as the resting navigation, and the real labels take over only then, so the text
does not shift sideways when the animation finishes. The page stays visible
throughout the transition instead of fading the whole surface. Traffic history
interpolates for 400 ms. It does not substitute fixture data when the host is
unavailable.

Finite opacity, transform and progress motion uses `createAnimatedValue` or CSS
style transitions, so it runs on NSH's native animation clock. The traffic chart
draws with the official NSH Plot marks (the `TrafficPlot` wrapper in
`desktop/ui.tsx` over `nsh/base/plot`): retained samples keep stable sequence
numbers inside a fixed 72-sample window ending at the newest sample, and its x
domain slides for at most 400 ms on the native animator after a sample arrives,
without a JavaScript frame loop or layout animation. Lines and areas draw a
dense monotone cubic (Fritsch-Carlson) resampling of the recorded rows, so the
curve stays smooth without overshooting or dipping below zero beside isolated
spikes; the hover inspector still reads only the original samples.

`DesktopPreview.tsx` and `DesktopMotionPreview.tsx` are separate visual fixtures.
Run the real native AppKit renderer (one instance at a time):

```sh
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-render.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-render-compact.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-dialogs.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-editors.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-editors-dark.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-editors-large.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-editors-large-inspectors.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-editors-large-inspectors-dark.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-collapsed-pages.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-collapsed-pages-compact.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopExpandedPreview.tsx --target macos < native/ui/steps/desktop-expanded.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopCollapsedPreview.tsx --target macos < native/ui/steps/desktop-collapsed.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopMotionPreview.tsx --target macos < native/ui/steps/desktop-motion.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopMotionEnglishPreview.tsx --target macos < native/ui/steps/desktop-motion.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopEmptyPreview.tsx --target macos < native/ui/steps/desktop-empty.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-settings-tabs.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-settings-more.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-settings-diagnostics.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-settings-diagnostics-live-1060.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-settings-diagnostics-live-840.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopEnglishPreview.tsx --target macos < native/ui/steps/desktop-settings-diagnostics-en.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopEnglishPreview.tsx --target macos < native/ui/steps/desktop-settings-diagnostics-en-live.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-settings-fallback.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-rules-tabs.steps.js
```

Liquid Glass needs the window server's composited picture: run the probe with
`--foreground`, since the default background test host may fall back to
in-process drawing, which does not show glass or backdrop blur. The probe
compares solid, blur-only and native glass surfaces over a deliberately busy
background; the modal probe checks the shared dialog's text contrast.

```sh
.cache/nsh/nsh/bin/nsh test native/ui/previews/GlassProbePreview.tsx --target macos --foreground < native/ui/steps/glass-probe.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/GlassModalPreview.tsx --target macos --foreground < native/ui/steps/glass-modal.steps.js
```

`Desktop.test.tsx` and `DesktopEditors.test.tsx` exercise draft preservation,
failed saves, explicit authorization of mesh ports, and animation reversal.
`make native-desktop-smoke` verifies the shipped desktop helper with a real core,
loopback traffic, rollback and backup validation in an isolated directory.

`DesktopMesh.test.tsx` covers connection tabs, draft parameters, preparation
cancellation and client errors. Run `nsh test native/ui/previews/DesktopMeshPreview.tsx
--target macos < native/ui/steps/desktop-mesh.steps.js` (and
`DesktopMeshEnglishPreview.tsx`) to refresh both sizes and themes for SSH, RDP,
VNC, long device names, unprepared access and connection feedback. These
fixtures never change system settings or open real clients.

The macOS AppKit Rust host renders desktop point sizes natively (matching the
`--target macos` preview renderer) and owns the menu-bar status item; its fresh
menu and commands come from the existing desktop model.
`DesktopUpdatePreview.tsx` and `desktop-updates.steps.js` capture checking
animation frames, release notes, download progress and ready-to-restart states.
For the large matrix, replace the script's 840×560 viewport with 1060×720.

`DesktopSelect.test.tsx` replays fresh snapshot objects every second and checks
that open menus retain keyboard selection across macOS, Windows and iOS
fallbacks. `SelectInitializationPreview.tsx` delays frame initialization to verify
that an early direction key is retained, including when reopening a selection.
The shared desktop selector uses NSH's `Select` with `presentation="popover"`;
NSH owns the listbox, typeahead, search and combobox accessibility semantics,
while the trigger and popup keep Gopurr's tokens. The Overview policy selects
open upward so the menu stays inside the minimum window. YAML overrides,
runtime YAML, rule lines and template YAML use NSH's `Editor`; release notes
render Markdown with `TextView`; mobile status messages use
`ToastManager`/`ToastStack`; mobile haptics use `nsh/mobile`'s `Haptics`.
The desktop hosts enable `nsh-platform-*`'s `editor` and `highlight` features
so the Editor and TextView code highlighting load in production bundles.
Refresh the selector captures with:

```sh
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopSelectPreview.tsx --target macos < native/ui/steps/desktop-select.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopSelectPreview.tsx --target macos < native/ui/steps/desktop-select-dialog.steps.js
```

`Traffic.test.tsx` covers sequence-stable sliding and growing histories,
skipped samples, reset histories, stable scaling, the fixed 72-sample window and
monotone resampling. Capture the hover inspector at both sizes with:

```sh
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopPreview.tsx --target macos < native/ui/steps/desktop-traffic-hover.steps.js
```

`DesktopTrafficPreview.tsx` is an isolated visual replay that settles at zero;
`desktop-traffic.steps.js` records native intermediate frames in
`.cache/traffic-frames/` and a zero-rate screenshot. Production data is never
replaced with this fixture.

`DesktopTrafficStartupPreview.tsx` and `DesktopTrafficSparsePreview.tsx` cover
the first seconds inside the fixed window: two recorded samples and seven
samples with an isolated spike. Refresh both sizes and themes with:

```sh
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopTrafficStartupPreview.tsx --target macos < native/ui/steps/desktop-traffic-startup.steps.js
.cache/nsh/nsh/bin/nsh test native/ui/previews/DesktopTrafficSparsePreview.tsx --target macos < native/ui/steps/desktop-traffic-sparse.steps.js
```

## Styling & token convention

All theme colors originate in `internal/app/theme.go` and are synced into
`theme.json` and `src/theme.ts` via `sync-assets.py` (including chrome roles
consumed by `src/ui/foundation.ts`). New pages and rewritten controls should
prefer Tailwind semantic token classes backed by `theme.json` (e.g.
`bg-surface`, `border-border`, `hover:bg-hover`, `flex-1 min-w-0`), keeping
inline `style={{}}` for dynamic values, shadows, and platform material roles.
`src/desktop/logs.tsx` is the first pilot using this convention.
