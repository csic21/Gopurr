package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/buildinfo"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestCompleteArchiveUsesNSHSingleDirectoryLayout(t *testing.T) {
	var c config
	c.Name, c.Version = "Gopurr", "0.6.24"
	c.Updater.GitHub = "csic21/Gopurr"
	c.Updater.PublicKey = "test-public-key"
	root, out := t.TempDir(), t.TempDir()
	files := map[string]string{"Gopurr.exe": "NSH host", "gopurr-desktop.exe": "backend", "Uninstall.exe": "graceful NSH uninstaller", "tray-windows-light.ico": "light tray", "tray-windows-dark.ico": "dark tray", "nsh/bundle.nshc": "UI"}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := packageDirectory(root, out, c); err != nil {
		t.Fatal(err)
	}
	name := "Gopurr-0.6.24-windows-x86_64.tar.gz"
	archive, err := os.ReadFile(filepath.Join(out, name))
	if err != nil {
		t.Fatal(err)
	}
	zipped, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer zipped.Close()
	tr := tar.NewReader(zipped)
	seen := map[string]string{}
	top := map[string]bool{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(header.Name, "Gopurr/") {
			t.Fatalf("archive entry outside Gopurr/: %q", header.Name)
		}
		top["Gopurr/"] = true
		if header.Typeflag == tar.TypeDir {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		seen[strings.TrimPrefix(header.Name, "Gopurr/")] = string(body)
	}
	if len(top) != 1 {
		t.Fatalf("archive must have one top-level directory: %v", top)
	}
	for name, body := range files {
		if seen[name] != body {
			t.Fatalf("changed or missing archive resource %s: %q", name, seen[name])
		}
	}
	if len(seen) != len(files) {
		t.Fatalf("incomplete update: %v", seen)
	}
	if err := packageDirectory(root, out, c); err == nil {
		t.Fatal("overwrote existing published archive")
	}
}
func TestReadActualGoLinkerSettings(t *testing.T) {
	symbols, err := linkSymbols(`-s -w -H=windowsgui -X gopurr/internal/buildinfo.Version=0.6.24`)
	if err != nil {
		t.Fatal(err)
	}
	if symbols["gopurr/internal/buildinfo.Version"] != "0.6.24" {
		t.Fatal(symbols)
	}
	if _, err := linkSymbols(`-X "unterminated`); err == nil {
		t.Fatal("accepted invalid linker metadata")
	}
}

func writeFixtureFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fakeWindowsInspectors(desc, version string) payloadInspectors {
	return payloadInspectors{
		checkPE: func(string, uint16) error { return nil },
		readBuildInfo: func(string) (*buildinfo.BuildInfo, error) {
			return &buildinfo.BuildInfo{
				Path: "gopurr",
				Settings: []debug.BuildSetting{
					{Key: "GOOS", Value: "windows"},
					{Key: "GOARCH", Value: "amd64"},
					{Key: "-ldflags", Value: "-s -w -X main.standaloneProfile=production -X gopurr/internal/buildinfo.Version=" + version},
				},
			}, nil
		},
		readResource: func(_ []byte, key string) string {
			if key == "FileDescription" {
				return desc
			}
			if key == "ProductVersion" {
				return version
			}
			return ""
		},
	}
}

func TestValidateStandalonePayload(t *testing.T) {
	var c config
	c.ID, c.Name, c.Version = "io.github.gopurr.nsh.preview", "Gopurr", "0.6.155"
	c.Updater.GitHub = "csic21/Gopurr"
	c.Updater.PublicKey = "test-public-key"

	makeRoot := func(manifestID, appID string) string {
		root := t.TempDir()
		appJSON, _ := json.Marshal(map[string]string{"id": appID})
		feedJSON, _ := json.Marshal(updaterConfig{
			ID:         appID,
			ManifestID: manifestID,
			Version:    c.Version,
			Name:       "Gopurr",
			GitHub:     c.Updater.GitHub,
			PublicKey:  c.Updater.PublicKey,
		})
		writeFixtureFiles(t, root, map[string]string{
			"Gopurr.exe":                        "host",
			"Uninstall.exe":                     "uninstaller",
			"nsh/bundle.nshc":                   "ui",
			"nsh/app.json":                      string(appJSON),
			"nsh/capabilities.json":             "{}",
			"nsh/icon.ico":                      "icon",
			"nsh/assets/gopurr-desktop.exe":     "backend",
			"nsh/assets/LICENSE":                "license",
			"nsh/assets/THIRD_PARTY_NOTICES.md": "notices",
			"nsh/assets/nsh-updater.json":       string(feedJSON),
		})
		return root
	}

	root := makeRoot(c.ID, "io.github.gopurr.app")
	inspect := fakeWindowsInspectors("Gopurr", c.Version)
	if err := validateWith(root, c, true, inspect); err != nil {
		t.Fatalf("expected valid standalone release payload, got: %v", err)
	}
	if err := validateWith(root, c, true, fakeWindowsInspectors("Gopurr NSH Desktop", c.Version)); err == nil {
		t.Fatal("accepted legacy FileDescription for standalone payload")
	}
	if err := validateWith(makeRoot("wrong.manifest.id", "io.github.gopurr.app"), c, true, inspect); err == nil {
		t.Fatal("accepted mismatched standalone manifestId")
	}
	if err := validateWith(makeRoot(c.ID, "io.github.gopurr.nsh.preview"), c, true, inspect); err == nil {
		t.Fatal("accepted legacy app.id for standalone payload")
	}
	if err := os.Remove(filepath.Join(root, "nsh/assets/nsh-updater.json")); err != nil {
		t.Fatal(err)
	}
	if err := validateWith(root, c, true, inspect); err == nil {
		t.Fatal("accepted standalone release missing nsh-updater.json")
	}
	if err := validateWith(root, c, false, inspect); err != nil {
		t.Fatalf("expected non-release standalone payload without updater config to pass, got: %v", err)
	}
	if err := os.Symlink("nsh/assets/gopurr-desktop.exe", filepath.Join(root, "gopurr-desktop.exe")); err != nil {
		t.Fatal(err)
	}
	if err := validateWith(root, c, false, inspect); err == nil {
		t.Fatal("accepted symlink inside Windows payload")
	}

	// Ensure standalone archive packaging preserves the Gopurr/ root layout.
	out := t.TempDir()
	if err := packageDirectory(makeRoot(c.ID, "io.github.gopurr.app"), out, c); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(out, "Gopurr-0.6.155-windows-x86_64.tar.gz")
	if info, err := os.Stat(archivePath); err != nil || info.Size() == 0 {
		t.Fatalf("missing standalone archive %s: %v", archivePath, err)
	}
}

func TestValidateLegacyPayloadStillAccepted(t *testing.T) {
	var c config
	c.ID, c.Name, c.Version = "io.github.gopurr.nsh.preview", "Gopurr", "0.6.154"
	c.Updater.GitHub = "csic21/Gopurr"
	c.Updater.PublicKey = "test-public-key"

	root := t.TempDir()
	markerJSON, _ := json.Marshal(marker{Schema: 1, UI: "nsh-desktop", Backend: "desktop-v2", Platform: target, Version: c.Version, DataDirectory: "Gopurr"})
	feedJSON, _ := json.Marshal(updaterConfig{ID: c.ID, Version: c.Version, Name: "Gopurr", GitHub: c.Updater.GitHub, PublicKey: c.Updater.PublicKey})
	writeFixtureFiles(t, root, map[string]string{
		"Gopurr.exe":                  "host",
		"gopurr-desktop.exe":          "backend",
		"Uninstall.exe":               "uninstaller",
		"Gopurr.ico":                  "icon",
		"tray-windows-light.ico":      "light",
		"tray-windows-dark.ico":       "dark",
		"native-build.json":           string(markerJSON),
		"nsh/bundle.nshc":             "ui",
		"nsh/app.json":                `{"id":"io.github.gopurr.nsh.preview"}`,
		"nsh/capabilities.json":       "{}",
		"nsh/assets/nsh-updater.json": string(feedJSON),
		"LICENSE":                     "license",
		"THIRD_PARTY_NOTICES.md":      "notices",
	})
	if err := validateWith(root, c, true, fakeWindowsInspectors("Gopurr NSH Desktop", c.Version)); err != nil {
		t.Fatalf("expected valid legacy release payload, got: %v", err)
	}
}
