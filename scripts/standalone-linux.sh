#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export GOCACHE="$PWD/.cache/build" GOMODCACHE="$PWD/.cache/mod"
mode=${1:---lab}
options=()
case "$mode" in
  --lab) profile=lab; out=.cache/lab-out ;;
  --production) profile=production; out=.cache/production-out ;;
  --release)
    profile=production; out=.cache/release-linux
    options=(--id io.github.csic21.Gopurr --name gopurr)
    ;;
  *) echo "usage: $0 [--lab|--production|--release]" >&2; exit 2 ;;
esac
dir=".cache/standalone-${mode#--}"
mkdir -p "$dir"
CGO_ENABLED=1 go build -tags standalone,with_gvisor -ldflags="-s -w -X main.standaloneProfile=$profile" -o "$dir/gopurr-desktop" .
cp -r native/ui/{src,assets,theme.json,Standalone.tsx} "$dir/"
if [[ "$mode" == --release ]]; then
  cp packaging/linux/{README.md,gopurr@.service} internal/brand/{icon,tray}.png "$dir/"
fi
python3 - "$dir" "$mode" <<'PY'
import json,sys,pathlib
config=json.load(open("native/ui/nsh.json"))
config["assets"]=["gopurr-desktop"]
if sys.argv[2]=="--release":
    config["assets"] += ["README.md","gopurr@.service","icon.png","tray.png"]
    if not config["updater"].get("publicKey") or not config["updater"].get("github"):
        raise SystemExit("Missing trusted release feed")
    # Keep the shared manifest ID. --id sets the Linux installation ID.
    pathlib.Path(sys.argv[1],"src/desktop/standalone-build.ts").write_text(
        "export const signedUpdates = true;\n")
elif sys.argv[2]=="--production":
    config.update(name="Gopurr",id="io.github.csic21.Gopurr")
else:
    config.update(name="GopurrLab",id="io.github.gopurr.stdio.lab")
config["capabilities"]["picker"]=True
config["singleInstance"]=True
config["schemes"]=["gopurr","clash"]
# The child inherits only NSH's baseline environment and these session keys.
config["capabilities"]["process"]={"env":[
    "DISPLAY","WAYLAND_DISPLAY","XAUTHORITY","DBUS_SESSION_BUS_ADDRESS",
    "XDG_CURRENT_DESKTOP","XDG_SESSION_TYPE","XDG_RUNTIME_DIR","XDG_CONFIG_HOME",
    "XDG_DATA_HOME","XDG_CACHE_HOME","XDG_STATE_HOME","XDG_DATA_DIRS",
    "XDG_CONFIG_DIRS","GOPURR_AUTOSTART","GOPURR_BACKEND_MEM_LIMIT_MB"
]}
config["capabilities"]["clipboard"]=True
config["application"]={"quitMode":"explicit"}
config["window"].update(closeOnPress=False,defaultSize=dict(width=1060,height=720),minSize=dict(width=840,height=560))
if sys.argv[2]!="--release":
    config.pop("updater",None)
pathlib.Path(sys.argv[1],"nsh.json").write_text(json.dumps(config))
PY
.cache/nsh/nsh/bin/nsh package --target linux "${options[@]}" "$dir/Standalone.tsx" -o "$out"
if [[ "$mode" == --lab && -n "${NSH_LINUX_RUNNER:-}" ]]; then
  # Keep the upstream archive intact for fallback testing.
  install -m755 "$NSH_LINUX_RUNNER" "$out/GopurrLab/GopurrLab"
  tar -C "$out" -cf - GopurrLab | gzip -1 > "$out/GopurrLab-custom.tar.gz"
fi
if [[ "$mode" == --release ]]; then
  # The shared update-manifest command derives the archive prefix from
  # native/ui/nsh.json. Preserve the lowercase executable for existing installs.
  python3 - "$out" <<'PY'
import json
from pathlib import Path
import os
import sys
import tarfile

out = Path(sys.argv[1])
config = json.loads(Path("native/ui/nsh.json").read_text())
version = config["version"]
archive = out / f"gopurr-{version}-linux-x86_64.tar.gz"
with tarfile.open(archive, "r:gz") as tar:
    entries = {entry.name.removeprefix("./"): entry for entry in tar}
    for path in ("gopurr/gopurr", "gopurr/nsh/assets/gopurr-desktop"):
        if not entries[path].isfile() or not entries[path].mode & 0o111:
            raise SystemExit(f"Missing executable {path}")
    def read(path):
        return json.load(tar.extractfile(entries["gopurr/nsh/" + path]))
    app = read("app.json")
    feed = read("assets/nsh-updater.json")
    expected = dict(id="io.github.csic21.Gopurr", manifestId=config["id"],
                    publicKey=config["updater"]["publicKey"],
                    github=config["updater"]["github"], version=version)
    if any(feed.get(k) != v for k, v in expected.items()) or app["id"] != feed["id"]:
        raise SystemExit("Packaged Linux feed does not match the release configuration")
# Keep old MCP, service installation and activation paths. Generate the
# published archive with relative links so the extracted tree is relocatable.
root = out / "gopurr"
for name in ("gopurr-desktop", "README.md", "gopurr@.service", "icon.png", "tray.png"):
    link = root / name
    if link.is_symlink():
        link.unlink()
    link.symlink_to("nsh/assets/" + name)
target = out / f"Gopurr-{version}-linux-x86_64.tar.gz"
with tarfile.open(target.with_suffix(".tmp"), "w:gz", compresslevel=3) as tar:
    tar.add(root, arcname="gopurr")
os.replace(target.with_suffix(".tmp"), target)
PY
fi
