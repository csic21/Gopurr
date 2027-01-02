#!/usr/bin/env bash
# Build the shared NSH UI, Go desktop backend helper, and prebuilt NSH runner.
set -euo pipefail

project_dir="$(cd "$(dirname "$0")/.." && pwd)"
cd "$project_dir"

python3 native/ui/sync-assets.py

app_version="$(python3 -c 'import json; print(json.load(open("native/ui/nsh.json"))["version"])')"
distribution="${GOPURR_NATIVE_DISTRIBUTION:-0}"
bundle_id="io.github.gopurr.native"
app_name="Gopurr"
data_directory="Gopurr Native"
app_path="$project_dir/bin/native/$app_name.app"

if [[ "$distribution" == 1 ]]; then
  bundle_id="io.github.gopurr.app"
  app_name="Gopurr"
  data_directory="Gopurr"
  app_path="${GOPURR_NATIVE_APP_PATH:-$project_dir/bin/darwin-arm64/Gopurr.app}"
fi

updates_enabled=0
if [[ "$distribution" == 1 && "${GOPURR_NATIVE_UPDATES:-0}" == 1 ]]; then
  updates_enabled=1
  python3 - <<'PY'
import json
updater = json.load(open("native/ui/nsh.json")).get("updater", {})
if not updater.get("github") or not updater.get("publicKey"):
    raise SystemExit("native/ui/nsh.json must declare updater.github and updater.publicKey")
PY
fi

# Bootstrap no-ops when the pinned SDK is already verified, and replaces a
# cached CLI from an older pin.
NSH_BOOTSTRAP_EMBEDS=none "$project_dir/scripts/bootstrap-nsh.sh" >/dev/null

export GOPATH="$project_dir/.cache/go"
export GOMODCACHE="$project_dir/.cache/mod"
export GOCACHE="$project_dir/.cache/build"
export GOTOOLCHAIN=go1.27.5
export GOFLAGS="${GOFLAGS:--tags=with_gvisor}"
export MACOSX_DEPLOYMENT_TARGET=14.0

build_dir="$project_dir/bin/native/macos"
mkdir -p "$build_dir"

final_app_path="$app_path"
mkdir -p "$(dirname "$final_app_path")"
bundle_work="$(mktemp -d "$(dirname "$final_app_path")/.native-bundle-XXXXXX")"
trap 'rm -rf "$bundle_work"' EXIT
staged_app_path="$bundle_work/$app_name.app"

(
  iconset="$build_dir/AppIcon.iconset"
  rm -rf "$iconset"
  mkdir -p "$iconset"
  for size in 16 32 128 256 512; do
    sips -z "$size" "$size" internal/brand/icon-master.png --out "$iconset/icon_${size}x${size}.png" >/dev/null
    double=$((size * 2))
    sips -z "$double" "$double" internal/brand/icon-master.png --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
  done
  iconutil -c icns "$iconset" -o "$build_dir/AppIcon.icns"
) &
pid_icon=$!

options=(--output "$staged_app_path" --version "$app_version")
if [[ "$distribution" == 1 ]]; then options+=(--production); fi
if [[ "$updates_enabled" == 1 ]]; then options+=(--updates); fi
python3 scripts/standalone-desktop.py "${options[@]}"
wait "$pid_icon"

executable_dir="$staged_app_path/Contents/MacOS"
resource_dir="$staged_app_path/Contents/Resources"
plist_path="$staged_app_path/Contents/Info.plist"
mkdir -p "$executable_dir" "$resource_dir/nsh"

if [[ "$updates_enabled" == 1 ]]; then
  python3 - "$resource_dir/nsh/app.json" "$app_version" "$resource_dir/nsh/assets/nsh-updater.json" <<'PY'
import json, pathlib, sys
app_path, version, out = sys.argv[1:]
app = json.loads(pathlib.Path(app_path).read_text())
updater = json.loads(pathlib.Path("native/ui/nsh.json").read_text())["updater"]
pathlib.Path(out).parent.mkdir(parents=True, exist_ok=True)
pathlib.Path(out).write_text(
    json.dumps(
        {
            "id": app["id"],
            "version": version,
            "name": "Gopurr",
            "github": updater["github"],
            "publicKey": updater["publicKey"],
        },
        indent=2,
    )
    + "\n"
)
PY
fi
cp "$build_dir/AppIcon.icns" "$resource_dir/AppIcon.icns"
cp internal/brand/tray.png "$resource_dir/TrayTemplate.png"
cp LICENSE THIRD_PARTY_NOTICES.md "$resource_dir/"
cp -R licenses "$resource_dir/"

python3 - "$resource_dir/native-build.json" "$app_version" "$data_directory" <<'PY'
import json, pathlib, sys
path, version, home = sys.argv[1:]
pathlib.Path(path).write_text(
    json.dumps(
        dict(
            schema=1,
            ui='nsh-desktop',
            backend='desktop-v2',
            version=version,
            dataDirectory=home,
        ),
        indent=2,
    )
    + '\n'
)
PY

cat > "$plist_path" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>$bundle_id</string>
<key>CFBundleName</key><string>$app_name</string>
<key>CFBundleDisplayName</key><string>$app_name</string>
<key>CFBundleExecutable</key><string>$app_name</string>
<key>GopurrDataDirectory</key><string>$data_directory</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleURLTypes</key><array><dict><key>CFBundleURLSchemes</key><array><string>gopurr</string><string>clash</string></array></dict></array>
<key>CFBundleShortVersionString</key><string>$app_version</string>
<key>CFBundleVersion</key><string>1</string>
<key>CFBundleIconFile</key><string>AppIcon</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>CFBundleDevelopmentRegion</key><string>en</string>
<key>CFBundleLocalizations</key><array><string>en</string><string>zh-Hans</string></array>
</dict></plist>
EOF

codesign --force --sign - "$staged_app_path"
codesign --verify --deep --strict "$staged_app_path"

python3 - "$staged_app_path" "$final_app_path" "$bundle_work/previous.app" <<'PY'
import os, pathlib, sys
source, destination, previous = map(pathlib.Path, sys.argv[1:])
if destination.exists():
    os.replace(destination, previous)
try:
    os.replace(source, destination)
except BaseException:
    if previous.exists():
        os.replace(previous, destination)
    raise
PY

printf 'Built %s\n' "$final_app_path"
