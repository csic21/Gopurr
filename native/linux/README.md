# Gopurr for Linux

The Rust host mounts the same `native/ui/Desktop.tsx` bundle as the other desktop clients through NSH 0.10.0 (GTK 4 and Pango). The existing Go backend owns profiles, rules, proxy settings and the core. The host communicates over an authenticated Unix socket in a private session directory.

## Build and run

Use Linux x86_64 with the Go version from go.mod, a current Rust toolchain, Python 3, pkg-config, GTK 4.14+ development files, a C/C++ toolchain and libclang. Run `make native-linux`. The build verifies the pinned NSH toolchain and uses the checked-in Cargo lockfile. Keep the full `bin/linux` directory together and run `bin/linux/gopurr` as your desktop user.

Data lives under `$XDG_CONFIG_HOME/Gopurr` (normally `~/.config/Gopurr`). For MCP use `bin/linux/gopurr-desktop --mcp`. A second launch activates the existing session. Use the tray menu to quit or run `bin/linux/gopurr-desktop --native-activate --native-quit`.

Plasma 6 uses kreadconfig6, kwriteconfig6 and dbus-send for KIO. Other desktops use GSettings and need the GNOME proxy schemas and a writable session dconf database. Applications ignoring these settings need an explicit proxy or TUN. Install kdialog on KDE or zenity elsewhere for file selection, wl-clipboard on Wayland or xclip on X11 for copying text, and xdg-utils for opening external links.

Linux does not yet ship a signed updater feed, global shortcuts or a distribution package. The tray provides show and quit actions. Features requiring platform services need verification on each desktop.

## Signed desktop updates

The Linux host uses the official `nsh/updater` module for checks, downloads, verification and staging. Installation runs on clean exit, after the backend has restored the proxy. The host handles relaunch because NSH is embedded in an AppView. Developer builds without a trusted key have application updates disabled. Subscription refresh is independent.

For a release, build from a clean checkout with `GOPURR_NSH_PUBLIC_KEY` set to the contents of the release public key file. Never bundle the secret key. Archive the complete application directory and publish the archive and both files produced by NSH together in the GitHub release.

```sh
version=$(python3 -c 'import json; print(json.load(open("native/ui/nsh.json"))["version"])')
archive="Gopurr-$version-linux-x86_64.tar.gz"
tar -czf "$archive" -C bin linux
.cache/nsh/nsh/bin/nsh update-manifest --entry bin/native/linux-release/Desktop.tsx --base-url "https://github.com/csic21/Gopurr/releases/download/v$version" --key "$NSH_SIGNING_KEY_FILE" "$archive"
```

Publish `latest.json` and `latest.json.sig` alongside the archive. This updates the user-owned application only. Systemd uses a separate administrator-installed core.

## Optional systemd core

Only use this with a trusted build and the default home directory. The system service runs as your UID with CAP_NET_ADMIN. The account controls its configuration and can change machine-wide routing and DNS. Use a local account with a home available at boot. Do not run the desktop as root.

After the first launch install the reviewed binary and template as administrator.

```sh
sudo install -Dm755 bin/linux/gopurr-desktop /usr/local/lib/gopurr/gopurr-desktop
sudo install -Dm644 native/linux/gopurr@.service /etc/systemd/system/gopurr@.service
sudo systemctl daemon-reload
```

Choose the service installation action in the overview and authorize systemd via polkit. Then enable TUN. The service starts at boot and can keep running after the window exits. To remove it, turn off TUN and uninstall the service, or run `sudo systemctl disable --now "gopurr@$(id -u).service"`. Update the installed core separately when upgrading the desktop.
