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
key = os.getenv("GOPURR_NSH_PUBLIC_KEY", "").strip()
if key:
    app = json.loads(Path("native/ui/nsh.json").read_text())
    config = dict(id=app["id"], version=app["version"], name=app["name"],
                  github="csic21/Gopurr", publicKey=key)
    (assets / "nsh-updater.json").write_text(json.dumps(config))
    # update-manifest reads the signing configuration beside its entry.
    release = Path("bin/native/linux-release")
    release.mkdir(parents=True, exist_ok=True)
    app["updater"] = {"github": config["github"], "publicKey": key}
    (release / "nsh.json").write_text(json.dumps(app))
    shutil.copyfile("native/ui/Desktop.tsx", release / "Desktop.tsx")
