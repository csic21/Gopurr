package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"debug/buildinfo"
	"debug/macho"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func testConfig(t *testing.T) config {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var c config
	c.ID, c.Name, c.Version = "io.github.gopurr.nsh.preview", "Gopurr", "1.2.3"
	c.Updater.GitHub = "csic21/Gopurr"
	c.Updater.PublicKey = base64.StdEncoding.EncodeToString(pub)
	return c
}

func TestReadConfigRequiresUpdaterTrust(t *testing.T) {
	c := testConfig(t)
	body, _ := json.Marshal(c)
	path := filepath.Join(t.TempDir(), "nsh.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readConfig(path)
	if err != nil || got.Updater.PublicKey != c.Updater.PublicKey || got.Version != c.Version {
		t.Fatalf("readConfig = %+v, %v", got, err)
	}
	c.Updater.PublicKey = "not-a-key"
	body, _ = json.Marshal(c)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(path); err == nil {
		t.Fatal("accepted invalid updater key")
	}
}

func TestPackageWritesOfficialSingleAppArchive(t *testing.T) {
	work := t.TempDir()
	app := filepath.Join(work, "Gopurr.app")
	files := map[string]string{
		"Contents/Info.plist":                            "plist",
		"Contents/MacOS/Gopurr":                          "host",
		"Contents/Resources/nsh/assets/nsh-updater.json": "{}",
	}
	for name, body := range files {
		path := filepath.Join(app, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := testConfig(t)
	out := filepath.Join(work, "dist")
	archive, size, err := packageBundle(options{app: app, out: out, compressionLevel: gzip.BestSpeed}, c)
	if err != nil {
		t.Fatal(err)
	}
	if size <= 0 || filepath.Base(archive) != "Gopurr-1.2.3-macos-aarch64.tar.gz" {
		t.Fatalf("archive = %q (%d)", archive, size)
	}
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(hdr.Name, "Gopurr.app/") && hdr.Name != "Gopurr.app" {
			t.Fatalf("archive entry outside Gopurr.app: %q", hdr.Name)
		}
		seen[strings.TrimPrefix(hdr.Name, "Gopurr.app/")] = true
	}
	for name := range files {
		if !seen[name] {
			t.Fatalf("archive is missing %s", name)
		}
	}
	if _, _, err := packageBundle(options{app: app, out: out}, c); err == nil {
		t.Fatal("overwrote an existing archive")
	}
}

func TestValidateHelperRejectsLegacyUpdaterFlags(t *testing.T) {
	c := testConfig(t)
	good := &debug.BuildInfo{
		Path: "gopurr",
		Settings: []debug.BuildSetting{
			{Key: "GOOS", Value: "darwin"},
			{Key: "GOARCH", Value: "arm64"},
			{Key: "-ldflags", Value: "-X gopurr/internal/buildinfo.Version=1.2.3"},
		},
	}
	if err := validateHelper(good, c); err != nil {
		t.Fatal(err)
	}
	legacy := *good
	legacy.Settings = append(append([]debug.BuildSetting{}, good.Settings...), debug.BuildSetting{
		Key: "-ldflags", Value: "-X gopurr/internal/buildinfo.Version=1.2.3 -X gopurr/internal/update.feed=https://example.com/update.json",
	})
	if err := validateHelper(&legacy, c); err == nil {
		t.Fatal("accepted legacy updater linker setting")
	}
}

func syntheticArm64MachO(withMacOSBuildVersion bool) []byte {
	// 32-byte mach_header_64 (little-endian) + optional 24-byte LC_BUILD_VERSION.
	var loadSize uint32
	var ncmds uint32
	if withMacOSBuildVersion {
		ncmds = 1
		loadSize = 24
	}
	buf := make([]byte, 32+loadSize)
	binary.LittleEndian.PutUint32(buf[0:4], macho.Magic64)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(macho.CpuArm64))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(macho.TypeExec))
	binary.LittleEndian.PutUint32(buf[16:20], ncmds)
	binary.LittleEndian.PutUint32(buf[20:24], loadSize)
	if withMacOSBuildVersion {
		binary.LittleEndian.PutUint32(buf[32:36], 0x32)     // LC_BUILD_VERSION
		binary.LittleEndian.PutUint32(buf[36:40], 24)       // cmdsize
		binary.LittleEndian.PutUint32(buf[40:44], 1)        // PLATFORM_MACOS
		binary.LittleEndian.PutUint32(buf[44:48], 0x0e0000) // minos 14.0
		binary.LittleEndian.PutUint32(buf[48:52], 0x0e0000) // sdk 14.0
	}
	return buf
}

func writeBundleFiles(t *testing.T, app string, files map[string][]byte, modes map[string]os.FileMode) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(app, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if m, ok := modes[name]; ok {
			mode = m
		}
		if err := os.WriteFile(path, body, mode); err != nil {
			t.Fatal(err)
		}
	}
}

func TestValidateStandaloneMacApp(t *testing.T) {
	c := testConfig(t)
	hostBytes := syntheticArm64MachO(true)
	helperBytes := syntheticArm64MachO(false)
	plist := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>io.github.gopurr.app</string>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>Gopurr</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
</dict></plist>`)
	inspect := inspectors{
		buildInfo: func(path string) (*debug.BuildInfo, error) {
			if strings.HasSuffix(path, "Contents/MacOS/Gopurr") {
				return nil, errors.New("not a Go binary")
			}
			return &debug.BuildInfo{
				Path: "gopurr",
				Settings: []debug.BuildSetting{
					{Key: "GOOS", Value: "darwin"},
					{Key: "GOARCH", Value: "arm64"},
					{Key: "-ldflags", Value: "-s -w -X main.standaloneProfile=production -X gopurr/internal/buildinfo.Version=" + c.Version},
				},
			}, nil
		},
		codeSign: func(string) error { return nil },
	}
	makeApp := func(appID, feedID, manifestID string, trayFile string) string {
		app := filepath.Join(t.TempDir(), "Gopurr.app")
		appJSON, _ := json.Marshal(map[string]string{"id": appID})
		feedJSON, _ := json.Marshal(updaterConfig{
			ID:         feedID,
			ManifestID: manifestID,
			Version:    c.Version,
			Name:       "Gopurr",
			GitHub:     c.Updater.GitHub,
			PublicKey:  c.Updater.PublicKey,
		})
		files := map[string][]byte{
			"Contents/Info.plist":                        plist,
			"Contents/MacOS/Gopurr":                      hostBytes,
			"Contents/Resources/nsh/app.json":            appJSON,
			"Contents/Resources/nsh/capabilities.json":   []byte(`{}`),
			"Contents/Resources/nsh/bundle.nshc":         []byte("bytecode"),
			"Contents/Resources/nsh/assets/gopurr-desktop": helperBytes,
			"Contents/Resources/nsh/assets/nsh-updater.json": feedJSON,
			"Contents/Resources/nsh/assets/LICENSE":          []byte("license"),
			"Contents/Resources/nsh/assets/THIRD_PARTY_NOTICES.md": []byte("notices"),
		}
		if trayFile != "" {
			files[trayFile] = []byte("<svg/>")
		}
		writeBundleFiles(t, app, files, map[string]os.FileMode{
			"Contents/MacOS/Gopurr":                        0o755,
			"Contents/Resources/nsh/assets/gopurr-desktop": 0o755,
		})
		return app
	}
	o := options{bundleID: "io.github.gopurr.app", nshID: "io.github.gopurr.nsh.preview", production: true}

	o.app = makeApp("io.github.gopurr.app", "io.github.gopurr.app", c.ID, "Contents/Resources/nsh/assets/assets/tray.svg")
	if err := validateBundle(o, c, inspect); err != nil {
		t.Fatalf("expected valid standalone macOS bundle with tray.svg, got: %v", err)
	}

	o.app = makeApp("io.github.gopurr.app", "io.github.gopurr.app", c.ID, "Contents/Resources/TrayTemplate.png")
	if err := validateBundle(o, c, inspect); err != nil {
		t.Fatalf("expected valid standalone macOS bundle with TrayTemplate.png, got: %v", err)
	}

	o.app = makeApp("io.github.gopurr.app", "io.github.gopurr.app", "wrong.manifest", "Contents/Resources/nsh/assets/assets/tray.svg")
	if err := validateBundle(o, c, inspect); err == nil {
		t.Fatal("accepted standalone macOS bundle with mismatched manifestId")
	}

	o.app = makeApp("io.github.gopurr.nsh.preview", "io.github.gopurr.nsh.preview", c.ID, "Contents/Resources/nsh/assets/assets/tray.svg")
	if err := validateBundle(o, c, inspect); err == nil {
		t.Fatal("accepted standalone macOS bundle with legacy app.id")
	}

	o.app = makeApp("io.github.gopurr.app", "io.github.gopurr.app", c.ID, "")
	if err := validateBundle(o, c, inspect); err == nil {
		t.Fatal("accepted standalone macOS bundle missing tray icon")
	}
}

func TestValidateLegacyMacAppStillAccepted(t *testing.T) {
	c := testConfig(t)
	hostBytes := syntheticArm64MachO(true)
	helperBytes := syntheticArm64MachO(false)
	plist := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>io.github.gopurr.app</string>
<key>CFBundleShortVersionString</key><string>1.2.3</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>Gopurr</string>
<key>GopurrDataDirectory</key><string>Gopurr</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
</dict></plist>`)
	markerJSON, _ := json.Marshal(nativeBuild{Schema: 1, UI: "nsh-desktop", Backend: "desktop-v2", Version: c.Version, DataDirectory: "Gopurr"})
	feedJSON, _ := json.Marshal(updaterConfig{ID: c.ID, Version: c.Version, Name: "Gopurr", GitHub: c.Updater.GitHub, PublicKey: c.Updater.PublicKey})
	app := filepath.Join(t.TempDir(), "Gopurr.app")
	writeBundleFiles(t, app, map[string][]byte{
		"Contents/Info.plist":                            plist,
		"Contents/MacOS/Gopurr":                          hostBytes,
		"Contents/Resources/gopurr-desktop":              helperBytes,
		"Contents/Resources/native-build.json":           markerJSON,
		"Contents/Resources/TrayTemplate.png":            []byte("png"),
		"Contents/Resources/LICENSE":                     []byte("license"),
		"Contents/Resources/THIRD_PARTY_NOTICES.md":      []byte("notices"),
		"Contents/Resources/nsh/app.json":                []byte(`{"id":"io.github.gopurr.nsh.preview"}`),
		"Contents/Resources/nsh/capabilities.json":       []byte(`{"host":["desktop.dispatch"]}`),
		"Contents/Resources/nsh/bundle.js":               []byte("desktop-nav- overview desktop.dispatch"),
		"Contents/Resources/nsh/bundle.nshc":             []byte("bytecode"),
		"Contents/Resources/nsh/assets/nsh-updater.json": feedJSON,
	}, map[string]os.FileMode{
		"Contents/MacOS/Gopurr":             0o755,
		"Contents/Resources/gopurr-desktop": 0o755,
	})
	inspect := inspectors{
		buildInfo: func(path string) (*debug.BuildInfo, error) {
			if strings.HasSuffix(path, "Contents/MacOS/Gopurr") {
				return nil, errors.New("not a Go binary")
			}
			return &debug.BuildInfo{
				Path: "gopurr",
				Settings: []debug.BuildSetting{
					{Key: "GOOS", Value: "darwin"},
					{Key: "GOARCH", Value: "arm64"},
					{Key: "-ldflags", Value: "-X gopurr/internal/buildinfo.Version=" + c.Version},
				},
			}, nil
		},
		codeSign: func(string) error { return nil },
	}
	o := options{app: app, bundleID: "io.github.gopurr.app", nshID: "io.github.gopurr.nsh.preview", production: true}
	if err := validateBundle(o, c, inspect); err != nil {
		t.Fatalf("expected valid legacy macOS bundle, got: %v", err)
	}
}

func TestRealNativeBundlePackaging(t *testing.T) {
	source := os.Getenv("GOPURR_NATIVE_PACKAGE_TEST_APP")
	if source == "" {
		t.Skip("set GOPURR_NATIVE_PACKAGE_TEST_APP to validate a disposable real native bundle")
	}
	source, err := filepath.Abs(source)
	if err != nil {
		t.Fatal(err)
	}
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	c, err := readConfig(filepath.Join(repo, "native", "ui", "nsh.json"))
	if err != nil {
		t.Fatal(err)
	}
	o := options{app: source, out: filepath.Join(t.TempDir(), "dist"), production: true}
	o.bundleID = "io.github.gopurr.app"
	if err := validateBundle(o, c, inspectors{buildinfo.ReadFile, verifyCodeSign}); err != nil {
		t.Fatal(err)
	}
	archive, size, err := packageBundle(o, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Complete NSH macOS archive: %s (%d bytes)", archive, size)
}
