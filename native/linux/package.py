"""Assemble a Linux NSH application without retaining stale resources."""
import json
import os
from pathlib import Path
import shutil

source = Path("bin/native/desktop-ui")
target = Path("bin/linux/nsh")
target.mkdir(parents=True, exist_ok=True)
for name in ("app.json", "bundle.nshc", "capabilities.json"):
    shutil.copyfile(source / name, target / name)
assets = target / "assets"
if assets.exists():
    shutil.rmtree(assets)
shutil.copytree(source / "assets", assets)
# Only release builders with a pinned public key opt into self-update.
app = json.loads(Path("native/ui/nsh.json").read_text())
updater = app.get("updater", {})
key = os.getenv("GOPURR_NSH_PUBLIC_KEY", "").strip()
if key:
    if key != updater.get("publicKey") or not updater.get("github"):
        raise SystemExit("GOPURR_NSH_PUBLIC_KEY must match native/ui/nsh.json updater.publicKey")
    config = dict(id=app["id"], version=app["version"], name=app["name"],
                  github=updater["github"], publicKey=key)
    (assets / "nsh-updater.json").write_text(json.dumps(config))
