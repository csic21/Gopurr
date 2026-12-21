#!/usr/bin/env bash
# Build the shared NSH UI, Go desktop backend helper, and native AppKit Rust host.
set -euo pipefail

project_dir="$(cd "$(dirname "$0")/.." && pwd)"
cd "$project_dir"

python3 native/ui/sync-assets.py

app_version="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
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

update_feed="${GOPURR_NATIVE_UPDATE_FEED:-}"
update_public_key=""
if [[ -n "$update_feed" ]]; then
  python3 - "$update_feed" <<'PY'
import sys
from urllib.parse import urlparse
url = urlparse(sys.argv[1])
if (
    url.scheme != 'https'
    or not url.hostname
    or url.username
    or url.password
    or url.query
    or url.fragment
    or not url.path.endswith('/update-appkit-darwin-arm64.json')
    or any(c.isspace() for c in sys.argv[1])
):
    raise SystemExit('Native releases require a separate HTTPS update-appkit-darwin-arm64.json feed')
PY
  update_public_key="$(python3 -c 'import json; print(json.load(open("mygo.json"))["updates"]["publicKey"])')"
fi

sdk_root="$project_dir/.cache/nsh/nsh"
nsh="$sdk_root/bin/nsh"
if [[ ! -x "$nsh" ]]; then
  NSH_BOOTSTRAP_EMBEDS=none "$project_dir/scripts/bootstrap-nsh.sh" >/dev/null
fi

export GOPATH="$project_dir/.cache/go"
export GOMODCACHE="$project_dir/.cache/mod"
export GOCACHE="$project_dir/.cache/build"
export GOTOOLCHAIN=go1.27.5
export GOFLAGS="${GOFLAGS:--tags=with_gvisor}"
export CARGO_HOME="$project_dir/.cache/cargo"
export MACOSX_DEPLOYMENT_TARGET=14.0

build_dir="$project_dir/bin/native/macos"
cargo_target_dir="$project_dir/.cache/cargo-target-macos"
mkdir -p "$build_dir" "$cargo_target_dir"

final_app_path="$app_path"
mkdir -p "$(dirname "$final_app_path")"
bundle_work="$(mktemp -d "$(dirname "$final_app_path")/.native-bundle-XXXXXX")"
trap 'rm -rf "$bundle_work"' EXIT
staged_app_path="$bundle_work/$app_name.app"

rm -rf "$build_dir/ui"

helper_ldflags="-X gopurr/internal/buildinfo.Version=$app_version"
if [[ -n "$update_feed" ]]; then
  helper_ldflags+=" -X github.com/egoist/mygo.production=1"
  helper_ldflags+=" -X github.com/egoist/mygo.packageName=Gopurr"
  helper_ldflags+=" -X github.com/egoist/mygo.packageIdentifier=$bundle_id"
  helper_ldflags+=" -X github.com/egoist/mygo.packageURLSchemes=gopurr,clash"
  helper_ldflags+=" -X github.com/egoist/mygo.packageVersion=$app_version"
  helper_ldflags+=" -X gopurr/internal/update.feed=$update_feed"
  helper_ldflags+=" -X gopurr/internal/update.publicKey=$update_public_key"
fi

# Build independent components concurrently: NSH UI bundle, Go backend helper,
# native AppKit Rust host, and macOS AppIcon.icns.
"$nsh" build native/ui/Desktop.tsx --release --out "$build_dir/ui" &
pid_ui=$!

(
  CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 \
    go build -ldflags="$helper_ldflags -s -w" -o "$build_dir/gopurr-desktop" .
) &
pid_helper=$!

(
  cargo build \
    --manifest-path "$project_dir/native/macos/Cargo.toml" \
    --locked \
    --release \
    --target-dir "$cargo_target_dir"
) &
pid_rust=$!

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

wait "$pid_ui"
wait "$pid_helper"
wait "$pid_rust"
wait "$pid_icon"

executable_dir="$staged_app_path/Contents/MacOS"
resource_dir="$staged_app_path/Contents/Resources"
plist_path="$staged_app_path/Contents/Info.plist"
mkdir -p "$executable_dir" "$resource_dir/nsh"

cp "$cargo_target_dir/release/$app_name" "$executable_dir/$app_name"
chmod +x "$executable_dir/$app_name"

cp -R "$build_dir/ui/." "$resource_dir/nsh/"
cp "$build_dir/gopurr-desktop" "$resource_dir/gopurr-desktop"
chmod +x "$resource_dir/gopurr-desktop"
cp "$build_dir/AppIcon.icns" "$resource_dir/AppIcon.icns"
cp internal/brand/tray.png "$resource_dir/TrayTemplate.png"
cp LICENSE THIRD_PARTY_NOTICES.md "$resource_dir/"
cp -R licenses "$resource_dir/"

metadata_path="$bundle_work/cargo-metadata.json"
cargo metadata \
  --manifest-path "$project_dir/native/macos/Cargo.toml" \
  --locked \
  --filter-platform aarch64-apple-darwin \
  --format-version 1 > "$metadata_path"
python3 "$project_dir/scripts/cargo-notices.py" \
  --metadata "$metadata_path" \
  --out "$resource_dir/licenses/rust" \
  --target-label macOS

python3 - "$resource_dir/native-build.json" "$app_version" "$update_feed" "$update_public_key" "$data_directory" <<'PY'
import json, pathlib, sys
path, version, feed, key, home = sys.argv[1:]
pathlib.Path(path).write_text(
    json.dumps(
        dict(
            schema=1,
            ui='nsh-desktop',
            backend='desktop-v2',
            version=version,
            updateFeed=feed,
            updatePublicKey=key,
            updateEnabled=bool(feed),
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

codesign --force --sign - "$resource_dir/gopurr-desktop"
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
