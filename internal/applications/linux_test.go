package applications

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func writeExecutable(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func writeDesktopFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLinuxDesktopDirsPrecedenceAndExtras(t *testing.T) {
	env := map[string]string{
		"XDG_DATA_HOME": "/home/u/.data",
		"XDG_DATA_DIRS": "/opt/share:/usr/share:/var/lib/snapd/desktop",
	}
	got := linuxDesktopDirs(func(k string) string { return env[k] }, "/home/u")
	want := []string{
		filepath.FromSlash("/home/u/.data/applications"),
		filepath.FromSlash("/opt/share/applications"),
		filepath.FromSlash("/usr/share/applications"),
		filepath.FromSlash("/var/lib/snapd/desktop/applications"),
		filepath.FromSlash("/home/u/.local/share/flatpak/exports/share/applications"),
		filepath.FromSlash("/var/lib/flatpak/exports/share/applications"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("linuxDesktopDirs = %v, want %v", got, want)
	}

	gotDefault := linuxDesktopDirs(func(string) string { return "" }, "/home/u")
	wantDefault := []string{
		filepath.FromSlash("/home/u/.local/share/applications"),
		filepath.FromSlash("/usr/local/share/applications"),
		filepath.FromSlash("/usr/share/applications"),
		filepath.FromSlash("/home/u/.local/share/flatpak/exports/share/applications"),
		filepath.FromSlash("/var/lib/flatpak/exports/share/applications"),
		filepath.FromSlash("/var/lib/snapd/desktop/applications"),
	}
	if !reflect.DeepEqual(gotDefault, wantDefault) {
		t.Fatalf("default linuxDesktopDirs = %v, want %v", gotDefault, wantDefault)
	}
}

func TestParseDesktopExecProgram(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{`/usr/bin/firefox %u`, `/usr/bin/firefox`, true},
		{`"/opt/My App/bin/app" --flag %U`, `/opt/My App/bin/app`, true},
		{`'/opt/Single Quoted/app' %f`, `/opt/Single Quoted/app`, true},
		{`"/opt/Space\sDir/app" %F`, `/opt/Space Dir/app`, true},
		{`/opt/Space\\ Dir/app %F`, `/opt/Space Dir/app`, true},
		{`/opt/Space\sDir/app %F`, `/opt/Space`, true},
		{`"/opt/quote\"here/app" %u`, `/opt/quote"here/app`, true},
		{`"/opt/unterminated`, ``, false},
		{``, ``, false},
		{`   `, ``, false},
	}
	for _, tc := range cases {
		got, ok := parseDesktopExecProgram(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseDesktopExecProgram(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestScanLinuxDesktopDirsFilteringShadowingAndDedup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable bits")
	}
	root := t.TempDir()
	userDir := filepath.Join(root, "user")
	sysDir := filepath.Join(root, "system")
	flatpakDir := filepath.Join(root, "flatpak")
	binDir := filepath.Join(root, "bin")

	browserBin := writeExecutable(t, filepath.Join(binDir, "browser"))
	spacedBin := writeExecutable(t, filepath.Join(binDir, "My App", "launcher"))
	tryOKBin := writeExecutable(t, filepath.Join(binDir, "tryok"))
	flatpakDirectBin := writeExecutable(t, filepath.Join(binDir, "fp-app"))
	gnomeBin := writeExecutable(t, filepath.Join(binDir, "gnome-tool"))
	kdeBin := writeExecutable(t, filepath.Join(binDir, "kde-tool"))
	for _, launcher := range []string{"env", "sh", "flatpak", "snap", "python3", "electron28"} {
		writeExecutable(t, filepath.Join(binDir, launcher))
	}
	nonExec := filepath.Join(binDir, "readme")
	if err := os.WriteFile(nonExec, []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	browserLink := filepath.Join(binDir, "browser-alias")
	if err := os.Symlink(browserBin, browserLink); err != nil {
		t.Fatal(err)
	}

	lookPath := func(name string) (string, error) {
		p := filepath.Join(binDir, name)
		if _, err := os.Stat(p); err != nil {
			return "", errors.New("not found")
		}
		return p, nil
	}

	// Higher-priority user override hides system entry by desktop file ID.
	writeDesktopFile(t, filepath.Join(sysDir, "hidden-by-user.desktop"), "[Desktop Entry]\nType=Application\nName=Old App\nExec=browser\n")
	writeDesktopFile(t, filepath.Join(userDir, "hidden-by-user.desktop"), "[Desktop Entry]\nType=Application\nName=Old App\nExec=browser\nHidden=true\n")

	// Nested desktop ID shadowing (sub-app.desktop).
	writeDesktopFile(t, filepath.Join(sysDir, "sub", "app.desktop"), "[Desktop Entry]\nType=Application\nName=System Sub\nExec=tryok\n")
	writeDesktopFile(t, filepath.Join(userDir, "sub", "app.desktop"), "[Desktop Entry]\nType=Application\nName=Alpha Override\nName[zh_CN]=覆盖应用\nExec=tryok\nTryExec=tryok\n[Desktop Action New]\nName=Wrong Name\nExec=env\n")

	// Symlink deduplication keeps lexicographically smaller display name.
	writeDesktopFile(t, filepath.Join(sysDir, "b-browser.desktop"), "[Desktop Entry]\nType=Application\nName=Zebra Browser\nExec=browser\n")
	writeDesktopFile(t, filepath.Join(sysDir, "a-browser.desktop"), "[Desktop Entry]\nType=Application\nName=Aurora Browser\nExec="+browserLink+" %U\n")

	// Escaped/quoted Exec path with spaces, BOM, CRLF, and ignored Icon key.
	writeDesktopFile(t, filepath.Join(sysDir, "spaced.desktop"), "\ufeff[Desktop Entry]\r\nType=Application\r\nName=Space App\r\nIcon=space-app\r\nExec=\""+spacedBin+"\" --private %u\r\n")

	// Flatpak dir entry pointing to a real binary succeeds; wrapper Exec=flatpak is excluded.
	writeDesktopFile(t, filepath.Join(flatpakDir, "org.example.Direct.desktop"), "[Desktop Entry]\nType=Application\nName=Direct FP\nExec="+flatpakDirectBin+"\n")
	writeDesktopFile(t, filepath.Join(flatpakDir, "org.example.Wrapper.desktop"), "[Desktop Entry]\nType=Application\nName=Wrapped FP\nExec=flatpak run org.example.App\n")

	// Shared launchers, relative paths with slashes, TryExec failure, NoDisplay, non-Application, non-exec.
	writeDesktopFile(t, filepath.Join(sysDir, "env.desktop"), "[Desktop Entry]\nType=Application\nName=Env App\nExec=env FOO=1 browser\n")
	writeDesktopFile(t, filepath.Join(sysDir, "sh.desktop"), "[Desktop Entry]\nType=Application\nName=Shell App\nExec=sh -c echo\n")
	writeDesktopFile(t, filepath.Join(sysDir, "snap.desktop"), "[Desktop Entry]\nType=Application\nName=Snap App\nExec=snap run foo\n")
	writeDesktopFile(t, filepath.Join(sysDir, "py.desktop"), "[Desktop Entry]\nType=Application\nName=Py App\nExec=python3 app.py\n")
	writeDesktopFile(t, filepath.Join(sysDir, "el.desktop"), "[Desktop Entry]\nType=Application\nName=Electron App\nExec=electron28 app.asar\n")
	writeDesktopFile(t, filepath.Join(sysDir, "rel.desktop"), "[Desktop Entry]\nType=Application\nName=Rel App\nExec=./browser\n")
	writeDesktopFile(t, filepath.Join(sysDir, "badtry.desktop"), "[Desktop Entry]\nType=Application\nName=Missing Try\nTryExec=missing-bin\nExec=browser\n")
	writeDesktopFile(t, filepath.Join(sysDir, "nodisp.desktop"), "[Desktop Entry]\nType=Application\nName=NoDisplay App\nNoDisplay=true\nExec=browser\n")
	writeDesktopFile(t, filepath.Join(sysDir, "link.desktop"), "[Desktop Entry]\nType=Link\nName=Web Link\nURL=https://example.com\nExec=browser\n")
	writeDesktopFile(t, filepath.Join(sysDir, "noexec.desktop"), "[Desktop Entry]\nType=Application\nName=Readme\nExec="+nonExec+"\n")

	// OnlyShowIn / NotShowIn.
	writeDesktopFile(t, filepath.Join(sysDir, "gnome.desktop"), "[Desktop Entry]\nType=Application\nName=GNOME Tool\nExec=gnome-tool\nOnlyShowIn=GNOME;\n")
	writeDesktopFile(t, filepath.Join(sysDir, "notgnome.desktop"), "[Desktop Entry]\nType=Application\nName=KDE Tool\nExec=kde-tool\nNotShowIn=GNOME;\n")

	locales := linuxLocales(func(k string) string {
		if k == "LC_ALL" {
			return "zh_CN.UTF-8"
		}
		return ""
	})
	apps, err := scanLinuxDesktopDirs(context.Background(), []string{userDir, sysDir, flatpakDir}, lookPath, []string{"GNOME"}, locales)
	if err != nil {
		t.Fatal(err)
	}
	want := []Application{
		{Name: "Aurora Browser", Path: browserBin, Executable: browserBin},
		{Name: "Direct FP", Path: flatpakDirectBin, Executable: flatpakDirectBin},
		{Name: "GNOME Tool", Path: gnomeBin, Executable: gnomeBin},
		{Name: "Space App", Path: spacedBin, Executable: spacedBin},
		{Name: "覆盖应用", Path: tryOKBin, Executable: tryOKBin},
	}
	if !reflect.DeepEqual(apps, want) {
		t.Fatalf("apps =\n%+v\nwant\n%+v", apps, want)
	}

	// Empty XDG_CURRENT_DESKTOP hides OnlyShowIn entries while keeping NotShowIn entries.
	appsNoDesktop, err := scanLinuxDesktopDirs(context.Background(), []string{sysDir}, lookPath, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var gotNames []string
	for _, a := range appsNoDesktop {
		gotNames = append(gotNames, a.Name)
	}
	wantNames := []string{"Aurora Browser", "KDE Tool", "Space App", "System Sub"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("no-desktop names = %v, want %v (kdeBin=%s)", gotNames, wantNames, kdeBin)
	}

	// Cancelled context fails promptly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanLinuxDesktopDirs(ctx, []string{userDir, sysDir}, lookPath, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan err = %v, want context.Canceled", err)
	}
}
