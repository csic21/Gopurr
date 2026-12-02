#!/usr/bin/env bash
# Download the pinned NSH SDK into this checkout; never install globally.
set -euo pipefail

project_dir="$(cd "$(dirname "$0")/.." && pwd)"
version="0.8.0"
archive_name="nsh-macos-arm64.tar.gz"
expected_sha256="b1e2c66a6bc33ccfc46d32fddf1ff7c28afa4cb77634524b5e614a0cbb6d2dd9"
embed_ios_sha256="5a8bb1eaa257a5eaf6ad227092b60bd53b359b9f4d61db777774bdb5063032ec"
embed_android_sha256="d3a80d0992d620f0d249305ea82d5b90880e6057eb411a6d891f234c80f8835b"
cache_dir="$project_dir/.cache/nsh"
archive_path="$cache_dir/download/$archive_name"
cli_path="$cache_dir/nsh/bin/nsh"

if [[ "$(uname -s)" != Darwin || "$(uname -m)" != arm64 ]]; then
  echo "This bootstrap currently supports macOS Apple Silicon." >&2
  exit 1
fi

mkdir -p "$cache_dir/download"
fetch() {
  local asset="$1" out="$2" digest="$3"
  local path="$cache_dir/download/$out"
  if [[ -f "$path" ]] && [[ "$(shasum -a 256 "$path" | awk '{print $1}')" == "$digest" ]]; then
    return 0
  fi
  # The browser download redirect can return 504 even while the release API
  # serves the same immutable asset. Hosted jobs have a read-only GH_TOKEN;
  # keep curl available for local machines without an authenticated gh CLI.
  if command -v gh >/dev/null 2>&1 && \
     [[ -n "${GH_TOKEN:-${GITHUB_TOKEN:-}}" ]]; then
    GH_TOKEN="${GH_TOKEN:-${GITHUB_TOKEN:-}}" gh release download "v$version" --repo longbridge/nsh \
      --pattern "$asset" --output "$path.part" --clobber
  else
    curl --fail --location --retry 5 --retry-all-errors --connect-timeout 20 \
      "https://github.com/longbridge/nsh/releases/download/v$version/$asset" \
      --output "$path.part"
  fi
  mv "$path.part" "$path"
  if [[ "$(shasum -a 256 "$path" | awk '{print $1}')" != "$digest" ]]; then
    echo "NSH archive checksum mismatch: $asset" >&2
    exit 1
  fi
}

stamp="$cache_dir/verified-$version"
if [[ -x "$cli_path" ]] && [[ -f "$stamp" ]] &&
   [[ "$(cat "$stamp")" == "$expected_sha256 $embed_ios_sha256 $embed_android_sha256" ]] &&
   [[ -d "$cache_dir/nsh/embed/ios/NativeShell.xcframework" ]] &&
   [[ -f "$cache_dir/nsh/embed/android/nsh.aar" ]]; then
  printf '%s\n' "$cli_path"
  exit 0
fi

fetch "$archive_name" "$archive_name" "$expected_sha256"
fetch "nsh-embed-ios.zip" "nsh-embed-ios.zip" "$embed_ios_sha256"
fetch "nsh-embed-android.zip" "nsh-embed-android.zip" "$embed_android_sha256"

if [[ ! -f "$stamp" ]] || [[ "$(cat "$stamp")" != "$expected_sha256 $embed_ios_sha256 $embed_android_sha256" ]]; then
  rm -rf "$cache_dir/nsh"
  mkdir -p "$cache_dir/nsh"
  tar -xzf "$archive_path" -C "$cache_dir"
  mkdir -p "$cache_dir/nsh/embed/ios" "$cache_dir/nsh/embed/android"
  unzip -q -o "$cache_dir/download/nsh-embed-ios.zip" -d "$cache_dir/nsh/embed/ios-tmp"
  unzip -q -o "$cache_dir/download/nsh-embed-android.zip" -d "$cache_dir/nsh/embed/android-tmp"
  cp -R "$cache_dir/nsh/embed/ios-tmp/nsh-embed-ios/." "$cache_dir/nsh/embed/ios/"
  cp -R "$cache_dir/nsh/embed/android-tmp/nsh-embed-android/." "$cache_dir/nsh/embed/android/"
  rm -rf "$cache_dir/nsh/embed/ios-tmp" "$cache_dir/nsh/embed/android-tmp"
  printf '%s\n' "$expected_sha256 $embed_ios_sha256 $embed_android_sha256" > "$stamp"
fi
if [[ "$("$cli_path" --version)" != "nsh $version (9a8afff)" ]]; then
  echo "Unexpected NSH version in the downloaded SDK." >&2
  exit 1
fi
if [[ ! -d "$cache_dir/nsh/embed/ios/NativeShell.xcframework" ]] ||
   [[ ! -f "$cache_dir/nsh/embed/android/nsh.aar" ]]; then
  echo "The NSH embedding SDKs are incomplete." >&2
  exit 1
fi
printf '%s\n' "$cli_path"
