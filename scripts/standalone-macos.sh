#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

export GOPATH="${GOPATH:-$PWD/.cache/go}"
export GOMODCACHE="${GOMODCACHE:-$PWD/.cache/mod}"
export GOCACHE="${GOCACHE:-$PWD/.cache/build}"
export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.27.5}"
export MACOSX_DEPLOYMENT_TARGET=14.0

mode=${1:---lab}
options=()
case "$mode" in
  --lab)
    profile=lab
    app_id=io.github.gopurr.stdio.lab
    app_name=GopurrLab
    out=.cache/macos-lab-out
    ;;
  --production)
    profile=production
    app_id=io.github.gopurr.app
    app_name=Gopurr
    out=.cache/macos-production-out
    ;;
  --release)
    profile=production
    app_id=io.github.gopurr.app
    app_name=Gopurr
    out=.cache/release-macos
    # Keep native/ui/nsh.json's id as the shared updater manifestId;
    # --id sets the installed macOS bundle/app identity.
    options=(--id "$app_id" --name "$app_name")
    ;;
  *)
    echo "usage: $0 [--lab|--production|--release]" >&2
    exit 2
    ;;
esac

macos_arch="${MACOS_ARCH:-arm64}"
case "$macos_arch" in
  arm64)
    goarch=arm64
    nsh_arch=arm64
    ;;
  x86_64)
    goarch=amd64
    nsh_arch=x86_64
    ;;
  *)
    echo "Unsupported MACOS_ARCH: $macos_arch (expected arm64 or x86_64)" >&2
    exit 2
    ;;
esac

if [[ "$mode" == --release && "$nsh_arch" != arm64 ]]; then
  echo "Release packaging currently supports MACOS_ARCH=arm64 only (scripts/package-native-update requires macos-aarch64)" >&2
  exit 2
fi

sign_identity="${MACOS_SIGN_IDENTITY:--}"
nsh=".cache/nsh/nsh/bin/nsh"
if [[ ! -x "$nsh" ]]; then
  echo "Missing NSH CLI at $nsh; run make native-tools first" >&2
  exit 1
fi

version="$(python3 - <<'PY'
import json, re
version = json.load(open("native/ui/nsh.json", encoding="utf-8"))["version"]
if not re.fullmatch(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?", version):
    raise SystemExit(f"Invalid version in native/ui/nsh.json: {version}")
print(version)
PY
)"

dir=".cache/standalone-macos-${mode#--}"
pkg_out="$dir/pkg-out"
rm -rf "$dir"
mkdir -p "$dir" "$pkg_out" "$out"

# Build without -trimpath so debug/buildinfo keeps -ldflags for packager verification.
GOOS=darwin GOARCH="$goarch" CGO_ENABLED=1 \
  go build -tags with_gvisor \
  -ldflags="-s -w -X main.standaloneProfile=$profile -X gopurr/internal/buildinfo.Version=$version" \
  -o "$dir/gopurr-desktop" .

cp -r native/ui/{src,assets,theme.json,Standalone.tsx} "$dir/"
cp LICENSE THIRD_PARTY_NOTICES.md "$dir/"

python3 - "$dir" "$mode" "$app_id" "$app_name" <<'PY'
import json, pathlib, sys

stage = pathlib.Path(sys.argv[1])
mode, app_id, app_name = sys.argv[2:5]
config = json.loads(pathlib.Path("native/ui/nsh.json").read_text(encoding="utf-8"))

macos = dict(config.get("macos") or {})
macos["assets"] = ["gopurr-desktop", "LICENSE", "THIRD_PARTY_NOTICES.md"]
info_plist = dict(macos.get("infoPlist") or {})
info_plist["LSMinimumSystemVersion"] = "14.0"
info_plist["GopurrDataDirectory"] = "Gopurr" if mode in ("--production", "--release") else "GopurrLab"
macos["infoPlist"] = info_plist
config["macos"] = macos

if mode in ("--production", "--release"):
    config["dataDir"] = "${homeDir}/Library/Application Support/Gopurr/ui"

config["singleInstance"] = True
config["schemes"] = ["gopurr", "clash"]

capabilities = dict(config.get("capabilities") or {})
capabilities["picker"] = True
capabilities["clipboard"] = True
capabilities["process"] = {
    "env": [
        "HOME",
        "TMPDIR",
        "GOPURR_HOME",
        "GOPURR_NATIVE_HOME",
        "GOPURR_AUTOSTART",
        "GOPURR_BACKEND_MEM_LIMIT_MB",
    ]
}
config["capabilities"] = capabilities
config["application"] = {"quitMode": "explicit"}

window = dict(config.get("window") or {})
window.update(
    closeOnPress=False,
    defaultSize={"width": 1060, "height": 720},
    minSize={"width": 840, "height": 560},
)
config["window"] = window

if mode == "--release":
    updater = config.get("updater") or {}
    if not updater.get("publicKey") or not updater.get("github"):
        raise SystemExit("Missing trusted release feed in native/ui/nsh.json")
    # Keep the shared manifest ID; --id sets the macOS installation ID.
    (stage / "src/desktop/standalone-build.ts").write_text(
        "export const signedUpdates = true;\n", encoding="utf-8"
    )
else:
    config.update(name=app_name, id=app_id)
    config.pop("updater", None)

(stage / "nsh.json").write_text(json.dumps(config, indent=2) + "\n", encoding="utf-8")
PY

"$nsh" package --target macos --arch "$nsh_arch" --sign "$sign_identity" ${options[@]+"${options[@]}"} "$dir/Standalone.tsx" -o "$pkg_out"

staged_app="$pkg_out/$app_name.app"
if [[ ! -d "$staged_app" ]]; then
  echo "Expected packaged macOS bundle missing: $staged_app" >&2
  exit 1
fi

app="$out/$app_name.app"
rm -rf "$app"
mv "$staged_app" "$app"
if [[ "$mode" != --release ]]; then
  shopt -s nullglob
  for archive in "$pkg_out"/*.tar.gz; do
    mv -f "$archive" "$out/"
  done
  shopt -u nullglob
fi

test -x "$app/Contents/MacOS/$app_name"
test -x "$app/Contents/Resources/nsh/assets/gopurr-desktop"
codesign --verify --deep --strict "$app"

python3 - "$app" "$mode" "$app_id" "$version" <<'PY'
import json, pathlib, plistlib, sys

app = pathlib.Path(sys.argv[1])
mode, expected_id, version = sys.argv[2:5]
base = json.loads(pathlib.Path("native/ui/nsh.json").read_text(encoding="utf-8"))

with (app / "Contents/Info.plist").open("rb") as fh:
    plist = plistlib.load(fh)
if plist.get("CFBundleIdentifier") != expected_id:
    raise SystemExit(f"Info.plist CFBundleIdentifier mismatch: {plist.get('CFBundleIdentifier')!r} != {expected_id!r}")
if plist.get("CFBundleShortVersionString") != version:
    raise SystemExit(f"Info.plist CFBundleShortVersionString mismatch: {plist.get('CFBundleShortVersionString')!r} != {version!r}")
if plist.get("LSMinimumSystemVersion") != "14.0":
    raise SystemExit(f"Info.plist LSMinimumSystemVersion mismatch: {plist.get('LSMinimumSystemVersion')!r} != '14.0'")

app_json = json.loads((app / "Contents/Resources/nsh/app.json").read_text(encoding="utf-8"))
if app_json.get("id") != expected_id:
    raise SystemExit(f"app.json id mismatch: {app_json.get('id')!r} != {expected_id!r}")
if "version" in app_json and app_json.get("version") != version:
    raise SystemExit(f"app.json version mismatch: {app_json.get('version')!r} != {version!r}")

if mode == "--release":
    feed = json.loads((app / "Contents/Resources/nsh/assets/nsh-updater.json").read_text(encoding="utf-8"))
    expected = {
        "id": expected_id,
        "manifestId": base["id"],
        "publicKey": base["updater"]["publicKey"],
        "github": base["updater"]["github"],
        "version": version,
    }
    for key, value in expected.items():
        if feed.get(key) != value:
            raise SystemExit(f"nsh-updater.json {key} mismatch: {feed.get(key)!r} != {value!r}")
PY

if [[ "$mode" == --release ]]; then
  update_out="$dir/update-out"
  mkdir -p "$update_out"
  go run ./scripts/package-native-update -app "$app" -out "$update_out" -production
  archive_name="Gopurr-${version}-macos-aarch64.tar.gz"
  if [[ ! -s "$update_out/$archive_name" ]]; then
    echo "Expected update archive missing or empty: $update_out/$archive_name" >&2
    exit 1
  fi
  mv -f "$update_out/$archive_name" "$out/$archive_name"
  printf 'Built %s and %s/%s\n' "$app" "$out" "$archive_name"
else
  printf 'Built %s\n' "$app"
fi
