#!/usr/bin/env bash
# Build the shared NSH UI and Swift host with an in-process Go C archive.
set -euo pipefail

project_dir="$(cd "$(dirname "$0")/.." && pwd)"
cd "$project_dir"
python3 native/ui/sync-assets.py
target="${1:-catalyst}"
app_version="$(python3 -c 'import json; print(json.load(open("mygo.json"))["version"])')"
distribution="${GOPURR_NATIVE_DISTRIBUTION:-0}"
bundle_id="io.github.gopurr.native"
app_name="Gopurr Native"
data_directory="Gopurr Native"
if [[ "$distribution" == 1 ]]; then
  [[ "$target" == catalyst ]] || { echo 'Distribution requires the desktop Catalyst target' >&2; exit 1; }
  bundle_id="io.github.gopurr.app"
  app_name="Gopurr"
  data_directory="Gopurr"
fi
update_feed="${GOPURR_NATIVE_UPDATE_FEED:-}"
update_public_key=""
if [[ -n "$update_feed" ]]; then
  python3 - "$update_feed" <<'PY'
import sys
from urllib.parse import urlparse
url = urlparse(sys.argv[1])
if url.scheme != 'https' or not url.hostname or url.username or url.password or url.query or url.fragment or not url.path.endswith('/update-native-darwin-arm64.json') or any(c.isspace() for c in sys.argv[1]):
    raise SystemExit('Native releases require a separate HTTPS update-native-darwin-arm64.json feed')
PY
  update_public_key="$(python3 -c 'import json; print(json.load(open("mygo.json"))["updates"]["publicKey"])')"
fi
sdk_root="$project_dir/.cache/nsh/nsh"
nsh="$sdk_root/bin/nsh"
if [[ ! -x "$nsh" || ! -d "$sdk_root/embed/ios/NativeShell.xcframework" ]]; then
  NSH_BOOTSTRAP_EMBEDS=ios "$project_dir/scripts/bootstrap-nsh.sh" >/dev/null
fi

export GOPATH="$project_dir/.cache/go"
export GOMODCACHE="$project_dir/.cache/mod"
export GOCACHE="$project_dir/.cache/build"
export GOTOOLCHAIN=go1.27.4
export GOFLAGS="${GOFLAGS:--tags=with_gvisor}"
export CGO_ENABLED=1
export GOOS=ios
export GOARCH=arm64

case "$target" in
  catalyst)
    apple_sdk="macosx"
    triple="arm64-apple-ios15.0-macabi"
    framework_slice="ios-arm64-maccatalyst"
    app_path="$project_dir/bin/native/Gopurr Native.app"
    if [[ "$distribution" == 1 ]]; then app_path="${GOPURR_NATIVE_APP_PATH:-$project_dir/bin/darwin-arm64/Gopurr.app}"; fi
    device_family="<integer>6</integer>"
    ;;
  ios-simulator)
    apple_sdk="iphonesimulator"
    triple="arm64-apple-ios15.0-simulator"
    framework_slice="ios-arm64-simulator"
    app_path="$project_dir/bin/native/ios-simulator/Gopurr Native.app"
    device_family="<integer>1</integer><integer>2</integer>"
    ;;
  *) echo "Usage: $0 [catalyst|ios-simulator]" >&2; exit 1 ;;
esac

build_dir="$project_dir/bin/native/apple/$target"
mkdir -p "$build_dir" "$project_dir/.cache/clang"
final_app_path="$app_path"
mkdir -p "$(dirname "$final_app_path")"
bundle_work="$(mktemp -d "$(dirname "$final_app_path")/.native-bundle-XXXXXX")"
trap 'rm -rf "$bundle_work"' EXIT
app_path="$bundle_work/$app_name.app"
sdk_path="$(xcrun --sdk "$apple_sdk" --show-sdk-path)"
clang_path="$(xcrun --sdk "$apple_sdk" --find clang)"
cc_wrapper="$build_dir/clang-ios"
cat > "$cc_wrapper" <<EOF
#!/bin/sh
exec "$clang_path" -target "$triple" -isysroot "$sdk_path" "\$@"
EOF
chmod +x "$cc_wrapper"
export CC="$cc_wrapper"
export CGO_CFLAGS="-fmodules -fmodules-cache-path=$project_dir/.cache/clang"
export CGO_LDFLAGS="-target $triple -isysroot $sdk_path"

rm -rf "$build_dir/ui"

ui_entry="native/ui/App.tsx"
helper_ldflags=""
if [[ "$target" == catalyst ]]; then
  ui_entry="native/ui/Desktop.tsx"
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
fi

# Compile independent Go targets, NSH UI, Objective-C host glue, and icons concurrently.
# The Catalyst archive only carries the desktop process bridge; the engine stays
# in gopurr-desktop. Keep the iOS simulator on the full engine bridge.
bridge_tags="$GOFLAGS"
if [[ "$target" == catalyst ]]; then
  if [[ "$bridge_tags" == *"-tags="* ]]; then
    bridge_tags="${bridge_tags/-tags=/-tags=desktoponly,}"
  else
    bridge_tags="$bridge_tags -tags=desktoponly"
  fi
fi
GOFLAGS="$bridge_tags" go build -buildmode=c-archive -ldflags="-s -w" -o "$build_dir/libgopurr.a" ./cmd/gopurr-bridge &
pid_bridge=$!

"$nsh" build "$ui_entry" --release --out "$build_dir/ui" &
pid_ui=$!

(
  "$cc_wrapper" -fobjc-arc -fmodules -fmodules-cache-path="$project_dir/.cache/clang" \
    -c native/apple/DesktopWindow.m -o "$build_dir/DesktopWindow.o"
  "$cc_wrapper" -fobjc-arc -fmodules -fmodules-cache-path="$project_dir/.cache/clang" \
    -c native/apple/DesktopTray.m -o "$build_dir/DesktopTray.o"
) &
pid_objc=$!

pid_helper=""
pid_icons=""
if [[ "$target" == catalyst ]]; then
  # This executable also implements --core and the privileged service flags.
  # The NSH window never loads the legacy desktop UI.
  (
    env GOOS=darwin CGO_LDFLAGS="-isysroot $sdk_path" CGO_CFLAGS="-isysroot $sdk_path" CC="$clang_path" \
      go build -ldflags "$helper_ldflags -s -w" \
      -o "$build_dir/gopurr-desktop" .
  ) &
  pid_helper=$!

  (
    iconset="$build_dir/AppIcon.iconset"
    mkdir -p "$iconset"
    sips_pids=()
    for size in 16 32 128 256 512; do
      sips -z "$size" "$size" internal/brand/icon-master.png --out "$iconset/icon_${size}x${size}.png" >/dev/null &
      sips_pids+=($!)
      retina_size=$((size * 2))
      sips -z "$retina_size" "$retina_size" internal/brand/icon-master.png --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null &
      sips_pids+=($!)
    done
    for p in "${sips_pids[@]}"; do
      wait "$p"
    done
    python3 - "$iconset" "$build_dir/AppIcon.icns" <<'PY'
import pathlib
import struct
import sys

source = pathlib.Path(sys.argv[1])
entries = {
    b"icp4": "icon_16x16.png", b"icp5": "icon_32x32.png",
    b"icp6": "icon_32x32@2x.png", b"ic07": "icon_128x128.png",
    b"ic08": "icon_256x256.png", b"ic09": "icon_512x512.png",
    b"ic10": "icon_512x512@2x.png",
}
payload = b""
for kind, filename in entries.items():
    image = (source / filename).read_bytes()
    payload += kind + struct.pack(">I", len(image) + 8) + image
pathlib.Path(sys.argv[2]).write_bytes(b"icns" + struct.pack(">I", len(payload) + 8) + payload)
PY
  ) &
  pid_icons=$!
fi

set +e
wait "$pid_bridge"; status_bridge=$?
wait "$pid_ui"; status_ui=$?
wait "$pid_objc"; status_objc=$?
status_helper=0
status_icons=0
if [[ -n "$pid_helper" ]]; then
  wait "$pid_helper"; status_helper=$?
fi
if [[ -n "$pid_icons" ]]; then
  wait "$pid_icons"; status_icons=$?
fi
set -e
if (( status_bridge != 0 || status_ui != 0 || status_objc != 0 || status_helper != 0 || status_icons != 0 )); then
  echo "Apple native build workers failed (bridge=$status_bridge, ui=$status_ui, objc=$status_objc, helper=$status_helper, icons=$status_icons)" >&2
  exit 1
fi

if [[ "$target" == catalyst ]]; then
  exported="$(nm -gU "$build_dir/libgopurr.a" 2>/dev/null || true)"
  if grep -q 'GopurrOpen\|GopurrCall\|GopurrStartVPN' <<<"$exported"; then
    echo 'Catalyst bridge unexpectedly exports the Go engine API' >&2
    exit 1
  fi
  if ! grep -q 'GopurrDesktopOpen' <<<"$exported"; then
    echo 'Catalyst bridge is missing GopurrDesktopOpen' >&2
    exit 1
  fi
fi

if [[ "$target" == catalyst ]]; then
  executable_dir="$app_path/Contents/MacOS"
  resource_dir="$app_path/Contents/Resources"
  plist_path="$app_path/Contents/Info.plist"
else
  executable_dir="$app_path"
  resource_dir="$app_path"
  plist_path="$app_path/Info.plist"
fi
mkdir -p "$executable_dir" "$resource_dir/nsh"
cp -R "$build_dir/ui/." "$resource_dir/nsh/"
if [[ "$target" == catalyst ]]; then
  cp "$build_dir/gopurr-desktop" "$resource_dir/gopurr-desktop"
  codesign --force --sign - "$resource_dir/gopurr-desktop"
  cp "$build_dir/AppIcon.icns" "$resource_dir/AppIcon.icns"
  python3 - "$resource_dir/native-build.json" "$app_version" "$update_feed" "$update_public_key" "$data_directory" <<'PY'
import json, pathlib, sys
path, version, feed, key, home = sys.argv[1:]
pathlib.Path(path).write_text(json.dumps(dict(schema=1,ui='nsh-desktop',backend='desktop-v2',version=version,updateFeed=feed,updatePublicKey=key,updateEnabled=bool(feed),dataDirectory=home),indent=2)+'\n')
PY
fi
cp internal/brand/tray.png "$resource_dir/TrayTemplate.png"
cp LICENSE THIRD_PARTY_NOTICES.md "$resource_dir/"
cp -R licenses "$resource_dir/"
framework_dir="$sdk_root/embed/ios/NativeShell.xcframework/$framework_slice"
cat > "$build_dir/host.h" <<EOF
#include "libgopurr.h"
#include "$project_dir/native/apple/DesktopWindow.h"
EOF
swift_args=(
  -parse-as-library -swift-version 5 -O -target "$triple" -sdk "$sdk_path"
  -module-cache-path "$project_dir/.cache/clang"
  -F "$framework_dir" -framework NativeShell -framework UIKit
  -framework Foundation -framework CoreText -framework CoreGraphics
  -framework QuartzCore -framework Security -framework SystemConfiguration
  -framework Network -framework Metal -framework CoreVideo -framework AVFoundation -lresolv
  -import-objc-header "$build_dir/host.h"
)
if [[ "$target" == catalyst ]]; then
  swift_args+=(
    -F "$sdk_path/System/iOSSupport/System/Library/Frameworks"
    -I "$sdk_path/System/iOSSupport/usr/include"
    -L "$sdk_path/System/iOSSupport/usr/lib"
  )
fi
xcrun swiftc "${swift_args[@]}" native/apple/BridgeError.swift native/apple/EngineBridge.swift native/apple/DesktopBridge.swift native/apple/App.swift \
  "$build_dir/libgopurr.a" "$build_dir/DesktopWindow.o" "$build_dir/DesktopTray.o" -o "$executable_dir/$app_name"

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
<key>LSMinimumSystemVersion</key><string>12.0</string>
<key>MinimumOSVersion</key><string>15.0</string>
<key>UIDeviceFamily</key><array>$device_family</array>
<key>UILaunchScreen</key><dict/>
<key>UIApplicationSceneManifest</key><dict>
  <key>UIApplicationSupportsMultipleScenes</key><false/>
  <key>UISceneConfigurations</key><dict>
    <key>UIWindowSceneSessionRoleApplication</key><array><dict>
      <key>UISceneConfigurationName</key><string>Gopurr</string>
      <key>UISceneDelegateClassName</key><string>GopurrSceneDelegate</string>
    </dict></array>
  </dict>
</dict>
<key>CADisableMinimumFrameDurationOnPhone</key><true/>
<key>NSHighResolutionCapable</key><true/>
<key>CFBundleDevelopmentRegion</key><string>en</string>
<key>CFBundleLocalizations</key><array><string>en</string><string>zh-Hans</string></array>
</dict></plist>
EOF
codesign --force --sign - "$app_path"
python3 - "$app_path" "$final_app_path" "$bundle_work/previous.app" <<'PY'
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
