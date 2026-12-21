package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"debug/buildinfo"
	"encoding/base64"
	"encoding/json"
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
	c.Name, c.Version = "Gopurr", "1.2.3"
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
		t.Fatal("accepted legacy mygo updater linker setting")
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
