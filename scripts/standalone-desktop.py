"""Build Windows and macOS apps with the pinned NSH CLI."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
UI = ROOT / "native/ui"


def has_iscc(entry):
    try:
        return (Path(entry) / "ISCC.exe").is_file()
    except OSError:
        return False


def windows_package_env(work):
    """Hide Inno Setup so nsh package skips building a throwaway setup exe."""
    env = os.environ.copy()
    empty_pf = Path(work) / "empty-program-files"
    empty_pf.mkdir(exist_ok=True)
    path_key = next((k for k in env if k.upper() == "PATH"), "PATH")
    entries = [
        entry for entry in env.get(path_key, "").split(os.pathsep)
        if entry
        and "inno setup" not in entry.lower()
        and "iscc.exe" not in entry.lower()
        and not has_iscc(entry)
    ]
    env[path_key] = os.pathsep.join(entries)
    for key in list(env):
        if key.upper() in ("PROGRAMFILES", "PROGRAMFILES(X86)"):
            del env[key]
    # Keep LOCALAPPDATA intact so nsh resolves its cached windows-linker SDK.
    env["ProgramFiles"] = str(empty_pf)
    env["ProgramFiles(x86)"] = str(empty_pf)
    return env


def stage(directory, target, backend, args):
    for name in ("src", "assets"):
        shutil.copytree(UI / name, directory / name)
    for name in ("theme.json", "Standalone.tsx"):
        shutil.copy2(UI / name, directory)
    shutil.copy2(backend, directory / backend.name)
    config = json.loads((UI / "nsh.json").read_text())
    if not args.updates:
        config.pop("updater", None)
    config.update(id=config["id"] if args.output else "io.github.gopurr.stdio.lab", assets=[backend.name],
                  singleInstance=True, application={"quitMode": "explicit"})
    if args.version:
        config.update(version=args.version)
    if args.production:
        config.update(schemes=["gopurr", "clash"])
    if args.updates:
        (directory / "src/desktop/standalone-build.ts").write_text("export const signedUpdates = true;\n")
    config["window"].update(closeOnPress=False, defaultSize=dict(width=1060, height=720),
                            minSize=dict(width=840, height=560))
    keys = ["GOPURR_AUTOSTART", "GOPURR_BACKEND_MEM_LIMIT_MB"]
    if target == "windows":
        keys += ["APPDATA", "LOCALAPPDATA", "USERPROFILE", "ProgramData", "SystemRoot", "TEMP", "TMP",
                 "GOPURR_HOME", "GOPURR_NATIVE_HOME"]
    else:
        keys += ["HOME", "TMPDIR", "LANG", "GOPURR_HOME", "GOPURR_NATIVE_HOME"]
    config["capabilities"].update(clipboard=True, picker=True, process={"env": keys})
    (directory / "nsh.json").write_text(json.dumps(config))


def run(*args, **kwargs):
    subprocess.run(args, check=True, **kwargs)


def smoke(backend, version):
    # Only run on disposable CI machines. Keep the pipe open through shutdown.
    # Darwin limits Unix socket paths to 104 bytes including the terminator.
    with tempfile.TemporaryDirectory(dir="/tmp" if sys.platform == "darwin" else None) as home:
        env = dict(os.environ, HOME=home, APPDATA=home, GOPURR_AUTOSTART="0")
        proc = subprocess.Popen([backend, "--native-backend", "--stdio"],
                                stdin=subprocess.PIPE, stdout=subprocess.PIPE, env=env)
        try:
            for i, method in enumerate(["host.ping", "host.startup", "host.shutdown"], 1):
                line = json.dumps(dict(id=i, method=method, params={})) + "\n"
                proc.stdin.write(line.encode())
                proc.stdin.flush()
                reply = json.loads(proc.stdout.readline())
                if reply.get("id") != i or reply.get("error"):
                    raise RuntimeError(reply)
                if i == 1 and reply["result"] != dict(ready=True, version=version):
                    raise RuntimeError(reply)
            if proc.wait(timeout=15):
                raise RuntimeError("Backend shutdown failed")
        finally:
            if proc.poll() is None:
                proc.kill()
            proc.wait()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", type=Path)
    parser.add_argument("--version")
    parser.add_argument("--production", action="store_true")
    parser.add_argument("--updates", action="store_true")
    args = parser.parse_args()
    os.chdir(ROOT)
    target = {"win32": "windows", "darwin": "macos"}[sys.platform]
    windows = target == "windows"
    cli = ROOT / (".cache/nsh-windows/nsh/bin/nsh.exe" if windows else ".cache/nsh/nsh/bin/nsh")
    out = ROOT / ".cache" / ("preview-" + target)
    out.mkdir(parents=True, exist_ok=True)
    version = args.version or json.loads((UI / "nsh.json").read_text())["version"]
    flags = "-s -w -X gopurr/internal/buildinfo.Version=" + version
    if args.production:
        flags += " -X main.standaloneProfile=production"
    if windows:
        flags += " -H=windowsgui"
    with tempfile.TemporaryDirectory(dir=out) as work:
        if args.output:
            out = Path(work) / "package"
            out.mkdir()
        backend = Path(work) / ("gopurr-desktop.exe" if windows else "gopurr-desktop")
        run("go", "build", "-tags", "standalone,with_gvisor", "-ldflags", flags,
            "-o", backend, ".", env=dict(os.environ, CGO_ENABLED="0" if windows else "1"))
        launcher = None
        if windows:
            launcher = Path(work) / "gopurr-launcher.exe"
            launcher_flags = "-s -w -H=windowsgui -X gopurr/internal/buildinfo.Version=" + version
            run("go", "build", "-ldflags", launcher_flags,
                "-o", launcher, "./cmd/gopurr-launcher", env=dict(os.environ, CGO_ENABLED="0"))
        src = Path(work) / "ui"
        stage(src, target, backend, args)
        pkg_env = windows_package_env(work) if windows else None
        run(cli, "package", "--target", target, src / "Standalone.tsx", "-o", out, env=pkg_env)
        if windows:
            root = out / "Gopurr"
            runner = root / "Gopurr.exe"
            runner.replace(root / "GopurrUI.exe")
            helper = root / "nsh/assets" / backend.name
            runner.unlink(missing_ok=True)
            shutil.copy2(launcher, runner)
            compat = root / backend.name
            compat.unlink(missing_ok=True)
            os.link(runner, compat)
            if args.output:
                shutil.copytree(root, args.output, dirs_exist_ok=True)
                return
            run(runner, "--version")
            # The NSH archive predates the launcher rename. Rebuild it from
            # the final directory so extracted previews retain both entries.
            shutil.make_archive(str(out / "Gopurr"), "zip", out, root.name)
        else:
            app = out / "Gopurr.app"
            resources = app / "Contents/Resources"
            helper = resources / "nsh/assets" / backend.name
            helper.chmod(0o755)
            run("codesign", "--force", "--sign", "-", helper)
            compat = resources / backend.name
            if compat.exists() or compat.is_symlink():
                compat.unlink()
            compat.symlink_to("nsh/assets/" + backend.name)
            if args.output:
                shutil.copytree(app, args.output, symlinks=True)
                return
            run("codesign", "--force", "--sign", "-", app)
            run("codesign", "--verify", "--deep", "--strict", app)
            image = out / "Gopurr.dmg"
            size = sum(f.stat().st_size for f in app.rglob("*") if f.is_file() and not f.is_symlink())
            run("hdiutil", "create", "-ov", "-size", f"{size // (1 << 20) + 128}m", "-format", "UDZO", "-srcfolder", app, image)
            run("hdiutil", "verify", image)
        if os.environ.get("GITHUB_ACTIONS") == "true":
            smoke(helper, version)


if __name__ == "__main__":
    main()
