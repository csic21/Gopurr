# Native releases

## Android APK releases

`.github/workflows/android.yml` is shared by ordinary CI and the existing
Release workflow. CI builds development APKs for `arm64-v8a` without
production secrets. Pushing a `vX.Y.Z` tag (including prereleases), or
dispatching Release with a tag, builds the signed release APK:

- `gopurr-X.Y.Z-android-arm64-v8a.apk` for modern ARM phones/tablets.

The tag must contain the Android sources and match `native/ui/nsh.json`.
Android APK releases start at v0.6.22; v0.6.20 and earlier contain desktop
packages only. The APKs target Android 9/API 28 and later. Release waits for
Android, macOS and Windows to succeed, requires the `arm64-v8a` APK, and
includes it in `SHA256SUMS` before publishing. Already-public releases retain
their assets.

The publish job also writes `update-android.json`, the Android in-app update
feed, and uploads it with the release. It contains the release version, the
`versionCode` used by the APK, the summary from `docs/release-notes.md`, and
the `arm64-v8a` URL, size and SHA-256 values. Its stable address is:

```text
https://github.com/csic21/Gopurr/releases/latest/download/update-android.json
```

Installed release builds read this feed from the Settings update panel. They
accept only HTTPS GitHub release URLs, download the APK for the device ABI,
and verify its manifest SHA-256, application ID, version code, version name
and signing certificate before opening the system `PackageInstaller` prompt.
Debug builds show the update panel as unavailable and never install a release
APK. The release job validates the feed before creating `SHA256SUMS`; its
regressions run with `python3 scripts/test-android-update.py`.

### Signing configuration

Set these repository Actions secrets before the first release:

| Secret | Value |
| --- | --- |
| `ANDROID_KEYSTORE_BASE64` | Base64 of the Android release keystore, on one line |
| `ANDROID_KEY_ALIAS` | Private-key alias in that keystore |
| `ANDROID_STORE_PASSWORD` | Keystore password |
| `ANDROID_KEY_PASSWORD` | Private-key password (can equal store password) |

The repository's public signing certificate is
[`android/release-certificate.pem`](android/release-certificate.pem), SHA-256
`a6e1761ada485214bae924e252c3723bf1a1a4246611c02e5060eaa1010584e1`.
Release builds require that certificate, preventing an accidental secret
replacement from shipping APKs with a different signing identity.

Use a dedicated, backed-up Android signing key. Keep the same certificate for
all subsequent APKs so installed apps can upgrade. The desktop Ed25519 key
(`MYGO_UPDATER_PRIVATE_KEY`, historical name kept because GitHub secrets are
write-only and cannot be exported; mapped to `GOPURR_UPDATER_PRIVATE_KEY` in the
publish job) is unrelated and must not be replaced or reused. Release fails if
signing configuration is absent; it never creates a temporary production key
or uses the debug keystore. PR/CI jobs receive no release key. The release job
decodes the keystore into a mode-0600 runner temporary file, passes passwords
through environment variables, and removes the key after building (also on
failure). Only the final APK is uploaded.

The generated release manifest has `android:debuggable="false"`; the source
manifest and development package remain debuggable for instrumentation. The
build checks the signed APK's application ID, version, debuggable flag, native
libraries, pinned signing certificate, 16 KB ZIP alignment and ELF load
alignment. The package remains `io.github.gopurr.nativeapp`; uninstall an
existing debug-signed build before the first release install (uninstalling
deletes its data). Subsequent official APKs install over earlier official APKs
without changing signing identity.

`versionName` comes from `native/ui/nsh.json`. CI release `versionCode` is
`1000000 + github.run_number` from the parent **Release** workflow, so stable
and prerelease runs share an increasing sequence and reruns keep their code.
Keep that workflow's run-number sequence when moving/renaming workflows; if it
resets, raise the baseline above the highest previously shipped code. This
pipeline distributes APKs on GitHub; it does not publish to Google Play.

For a local build, export `GOPURR_ANDROID_KEYSTORE` (keystore file path),
`GOPURR_ANDROID_KEY_ALIAS`, `GOPURR_ANDROID_STORE_PASSWORD`,
`GOPURR_ANDROID_KEY_PASSWORD` and `GOPURR_ANDROID_VERSION_CODE` (a positive
integer greater than previous shipped codes, at most 2100000000), then run:

```sh
make native-android-release NATIVE_ANDROID_VERSION=vX.Y.Z
```

Outputs live in `dist/android-<ABI>/`. The pinned NSH compiler supports macOS
Apple Silicon and Linux x86_64; the workflow selects JDK 17, SDK 36, Build
Tools 36.1.0 and NDK 29.0.14206865. Native Android long-running VPN and
hardware/network handover acceptance still require real-device testing; these
build checks do not replace that work.

## Native desktop updates

Desktop updates on macOS, Windows and Linux use NSH's official `nsh/updater`
module (`nsh-updater` in Rust). The update source and trust live in
`native/ui/nsh.json`:

```json
"updater": {
  "github": "csic21/Gopurr",
  "publicKey": "<existing Ed25519 public key>"
}
```

`scripts/release` temporarily writes the tag version into `native/ui/nsh.json`
so the UI bundle, app metadata, Go helper and `nsh-updater.json` all report the
same version. Development and preview builds do not ship `nsh-updater.json`
and therefore keep in-app updates disabled. Production builds only include
`nsh/assets/nsh-updater.json` (with the bundle's NSH id, version, name,
repository and existing public key) when the release path enables updates.

The Release workflow builds three whole-app NSH archives:

- `Gopurr-<version>-macos-aarch64.tar.gz` with one top-level `Gopurr.app/`.
- `Gopurr-<version>-windows-x86_64.tar.gz` with one top-level `Gopurr/`.
- `Gopurr-<version>-linux-x86_64.tar.gz` with one top-level `linux/`.

Before signing the manifest, the publish job selects the previous published
release for the same channel, downloads its three platform archives and passes
them to `nsh update-manifest --previous`. NSH writes
`Gopurr-<version>-<platform>.from-<previous>.patch` beside the manifest and
records it under the platform's `deltas`. Apps built with NSH 0.11 download the
matching patch, rebuild the new app from the installed files and verify it
against the signed manifest; if the installed files differ or the patch fails,
`nsh-updater` downloads the whole archive. Both paths still stage the update
and swap it in on exit.

In the publish job, the official pinned NSH CLI converts the existing 64-byte
Go Ed25519 secret into a 32-byte NSH signing seed and runs
`nsh update-manifest` once for all three archives. It writes the unified
signed manifest `latest.json` and detached `latest.json.sig`, which are
uploaded with the archives and the Android feed. Installed apps read:

```text
https://github.com/csic21/Gopurr/releases/latest/download/latest.json
https://github.com/csic21/Gopurr/releases/latest/download/latest.json.sig
```

`scripts/verify-update` verifies the Ed25519 signature over NSH's
`nsh-updater-manifest\0` framing, the expected app id/version, absolute
tagged archive and patch URLs, sizes and SHA-256 digests before publication.
When all three previous archives were downloaded, the publish job also passes
`-require-deltas` so a release cannot silently lose patch updates.

On macOS and Windows the Rust NSH host enables the `updater` feature, exposes
`nshUpdates`/`signedUpdates` to the shared desktop UI, handles
`desktop.window.restart` by shutting the Go backend down gracefully, and calls
`nsh_core::restart::run_at_exit()` on normal exit. A staged update is swapped
in by `nsh-updater` on quit and the new host is started through
`nsh_core::restart::spawn_after_exit()`. Windows waits for `NSH_RESTART_AFTER`
before taking the home lock and retries the lock while the previous backend
finishes cleanup. macOS writes the one-shot `.relaunch-show` marker so an
update restart shows the window even with silent start enabled.

The old legacy update feeds (`update-*.json`), linker flags and Go updater were
removed. Clients on 0.6.140 and earlier, including the macOS 0.6.136–0.6.138
builds stranded by the earlier feed split, need a one-time manual install of a
0.6.141-or-newer build to adopt the NSH updater; macOS 12/13 clients that
cannot run the macOS 14 AppKit build should remain on 0.6.135 and must not
install a newer bundle. The pinned NSH updater does not carry a `minOS` field,
so keep `LSMinimumSystemVersion` at 14.0 until NSH or the host adds an
equivalent compatibility check.

### Windows build cache

Windows release tags restore Cargo and NSH dependencies from the default
branch. The `CI` workflow warms that cache after pushes to `main`; the key is
derived only from `native/windows/Cargo.lock`, `Cargo.toml` and `build.rs`, so
application-only changes reuse the dependency artifacts. Tag workflows may
read the default-branch cache but cannot populate it for future tags.

`windows-nsh` runs the Rust tests in the release profile and produces the
installer and NSH update archive once. The Release workflow does not build a
second Windows package: it publishes the artifacts from the same job that ran
the migration, archive install, core, service and UI acceptance checks.

### macOS production entry point

`scripts/release` / `make bundle` builds `bin/darwin-arm64/Gopurr.app` with the
established `io.github.gopurr.app` identity, `Contents/MacOS/Gopurr` native
AppKit Rust host and `Application Support/Gopurr` data directory.
`make native-bundle` remains an isolated preview. The macOS deployment target
is macOS 14.0; production validation enforces `LSMinimumSystemVersion = 14.0`
and requires an arm64 native macOS Rust Mach-O host while rejecting retired
Mac Catalyst and legacy Go hosts.

The built app keeps a private atomic `migration-nsh-v1/` snapshot before the
desktop model loads existing data. Paths and schemas remain unchanged. The
legacy single-instance lock protects the canonical home from the old GUI; the
home lock protects native backends, including explicit test homes. Damaged
JSON or linked snapshot inputs fail startup without changing the original
files. Previews do not automatically merge into the production home.

### Validation

The macOS build job runs `scripts/package-native-update -production`, which
checks app identity/version, the macOS 14 AppKit host, helper build metadata
with only the trusted version linker setting, desktop NSH capabilities and
bytecode, safe symlinks, full `codesign --verify --deep --strict`, and the
signed `nsh-updater.json` asset. It writes
`Gopurr-<version>-macos-aarch64.tar.gz` without reading any signing key.
The build job then installs that archive into a disposable copy using the real
`nsh-updater` crate (`cargo run --example verify_update`) and verifies the
resulting version and code signature.

The Windows build validates the PE host/helper, NSIS uninstaller, desktop
bundle, `nsh-updater.json` and helper version with
`scripts/package-native-windows`; its update archive uses the single
top-level `Gopurr/` layout. `TestWindowsNativeMigrationRoundtrip` installs the
0.0.2 archive into a disposable 0.0.1 installation with the Rust
`verify_update` example, then launches the new host and checks retained data,
proxy traffic, login registration, silent launch and native UI.

The publish job runs `scripts/verify-update` after generating `latest.json`
and `latest.json.sig` with the official NSH CLI, including any delta patches.
No build job receives the
production private key; only the publish job's
`GOPURR_UPDATER_PRIVATE_KEY` environment (preferring a secret of that name and
falling back to the historical, non-exportable `MYGO_UPDATER_PRIVATE_KEY` GitHub secret) is used
for manifest signing.

Use the workspace Go cache settings from `Makefile`:

```sh
GOPATH="$PWD/.cache/go" GOMODCACHE="$PWD/.cache/mod" \
GOCACHE="$PWD/.cache/build" GOTOOLCHAIN=go1.27.5 \
GOFLAGS=-tags=with_gvisor go test ./scripts/package-native-update ./scripts/verify-update ./scripts/package-native-windows
```

To validate and package an existing production macOS bundle locally:

```sh
go run ./scripts/package-native-update -production \
  -app 'bin/darwin-arm64/Gopurr.app' -out dist/darwin-arm64
```

To exercise the real updater crate against the built archive without modifying
the source bundle:

```sh
work="$(mktemp -d)"
ditto bin/darwin-arm64/Gopurr.app "$work/Gopurr.app"
CARGO_TARGET_DIR="$PWD/.cache/cargo-target-macos" cargo run --locked --release \
  --manifest-path native/macos/Cargo.toml --example verify_update -- \
  "$work/Gopurr.app" dist/darwin-arm64/Gopurr-<version>-macos-aarch64.tar.gz
```

Optional `GOPURR_NATIVE_PACKAGE_TEST_APP=$PWD/bin/darwin-arm64/Gopurr.app`
lets `go test ./scripts/package-native-update -run TestRealNativeBundlePackaging`
validate a disposable real bundle too. These checks never modify an installed
user application, real profiles or system proxy settings.

Apple Developer ID/notarization remains separate from NSH's Ed25519 update
trust; an ad hoc signature passing local validation does not establish
Developer ID or notarization.
