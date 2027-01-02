#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
smoke_dir="$(mktemp -d)"
export HOME="$smoke_dir"
export XDG_CONFIG_HOME="$HOME/.config" XDG_DATA_HOME="$HOME/.local/share" XDG_CACHE_HOME="$HOME/.cache" XDG_STATE_HOME="$HOME/.local/state"
export XDG_RUNTIME_DIR="$HOME/run" GOPURR_AUTOSTART=0
mkdir -m 700 "$XDG_RUNTIME_DIR"
unset WAYLAND_DISPLAY
mkdir -p "$XDG_CONFIG_HOME/GopurrLab"
echo '{"checkAppUpdates":false,"systemProxyStartup":"off","autoUpdateHours":0}' > "$XDG_CONFIG_HOME/GopurrLab/prefs.json"
chmod 600 "$XDG_CONFIG_HOME/GopurrLab/prefs.json"
export GDK_BACKEND=x11
xvfb-run -a -s "-screen 0 1280x900x24" dbus-run-session -- timeout 20 \
  "${GOPURR_LAB_APP:-.cache/lab-out/GopurrLab/GopurrLab}" --gopurr-page rules --smoke 2>&1 | tee "$HOME/run.log"
grep -q 'initial page rules' "$HOME/run.log"
grep -q 'Go version ' "$HOME/run.log"
grep -q "large request true" "$HOME/run.log"
grep -q "application scan true" "$HOME/run.log"
grep -q "show events 1" "$HOME/run.log"
grep -q 'snapshot loaded true *$' "$HOME/run.log"
grep -q 'backend exit 0' "$HOME/run.log"
