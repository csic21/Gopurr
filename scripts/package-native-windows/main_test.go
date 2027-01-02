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

func fakeWindowsInspectors(version string) payloadInspectors {
	return payloadInspectors{
		checkPE: func(string, uint16) error { return nil },
		readBuildInfo: func(path string) (*buildinfo.BuildInfo, error) {
			mod := "gopurr/cmd/gopurr-launcher"
			if strings.HasSuffix(filepath.ToSlash(path), "nsh/assets/gopurr-desktop.exe") {
				mod = "gopurr"
			}
			return &buildinfo.BuildInfo{
				Path: mod,
				Settings: []debug.BuildSetting{
					{Key: "GOOS", Value: "windows"},
					{Key: "GOARCH", Value: "amd64"},
					{Key: "-ldflags", Value: "-s -w -X main.standaloneProfile=production -X gopurr/internal/buildinfo.Version=" + version},
				},
			}, nil
		},
	}
}

func TestValidateWindowsPayload(t *testing.T) {
	var c config
	c.ID, c.Name, c.Version = "io.github.gopurr.nsh.preview", "Gopurr", "0.6.156"
	c.Updater.GitHub = "csic21/Gopurr"
	c.Updater.PublicKey = "test-public-key"

	makeRoot := func(appID, feedID string) string {
		root := t.TempDir()
		markerJSON, _ := json.Marshal(marker{Schema: 1, UI: "nsh-desktop", Backend: "desktop-v2", Platform: target, Version: c.Version, DataDirectory: "Gopurr"})
		appJSON, _ := json.Marshal(map[string]string{"id": appID})
		feedJSON, _ := json.Marshal(updaterConfig{
			ID:        feedID,
			Version:   c.Version,
			Name:      "Gopurr",
			GitHub:    c.Updater.GitHub,
			PublicKey: c.Updater.PublicKey,
		})
		writeFixtureFiles(t, root, map[string]string{
			"Gopurr.exe":                    "go-launcher",
			"GopurrUI.exe":                  "nsh-runner",
			"gopurr-desktop.exe":            "go-launcher",
			"Uninstall.exe":                 "uninstaller",
			"Gopurr.ico":                    "icon",
			"tray-windows-light.ico":        "light",
			"tray-windows-dark.ico":         "dark",
			"native-build.json":             string(markerJSON),
			"nsh/bundle.nshc":               "ui",
			"nsh/app.json":                  string(appJSON),
			"nsh/capabilities.json":         `{"process":{"env":["APPDATA"]}}`,
			"nsh/assets/gopurr-desktop.exe": "go-backend",
			"nsh/assets/nsh-updater.json":   string(feedJSON),
			"LICENSE":                       "license",
			"THIRD_PARTY_NOTICES.md":        "notices",
		})
		return root
	}

	root := makeRoot(c.ID, c.ID)
	inspect := fakeWindowsInspectors(c.Version)
	if err := validateWith(root, c, true, inspect); err != nil {
		t.Fatalf("expected valid Windows release payload, got: %v", err)
	}
	if err := validateWith(makeRoot("io.github.gopurr.app", "io.github.gopurr.app"), c, true, inspect); err == nil {
		t.Fatal("accepted unexpected app.id")
	}
	if err := validateWith(makeRoot(c.ID, "wrong.feed.id"), c, true, inspect); err == nil {
		t.Fatal("accepted mismatched updater feed id")
	}
	mismatch := makeRoot(c.ID, c.ID)
	if err := os.WriteFile(filepath.Join(mismatch, "gopurr-desktop.exe"), []byte("different"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateWith(mismatch, c, true, inspect); err == nil {
		t.Fatal("accepted inconsistent Go launcher gopurr-desktop.exe")
	}
	wrongBackend := fakeWindowsInspectors(c.Version)
	wrongBackend.readBuildInfo = func(string) (*buildinfo.BuildInfo, error) {
		return &buildinfo.BuildInfo{
			Path: "gopurr/cmd/gopurr-launcher",
			Settings: []debug.BuildSetting{
				{Key: "GOOS", Value: "windows"},
				{Key: "GOARCH", Value: "amd64"},
				{Key: "-ldflags", Value: "-s -w -X gopurr/internal/buildinfo.Version=" + c.Version},
			},
		}, nil
	}
	if err := validateWith(makeRoot(c.ID, c.ID), c, true, wrongBackend); err == nil {
		t.Fatal("accepted launcher mistakenly placed at nsh/assets/gopurr-desktop.exe")
	}
	missingRunner := makeRoot(c.ID, c.ID)
	if err := os.Remove(filepath.Join(missingRunner, "GopurrUI.exe")); err != nil {
		t.Fatal(err)
	}
	if err := validateWith(missingRunner, c, false, inspect); err == nil {
		t.Fatal("accepted payload missing GopurrUI.exe")
	}
	if err := os.Remove(filepath.Join(root, "nsh/assets/nsh-updater.json")); err != nil {
		t.Fatal(err)
	}
	if err := validateWith(root, c, true, inspect); err == nil {
		t.Fatal("accepted release missing nsh-updater.json")
	}
	if err := validateWith(root, c, false, inspect); err != nil {
		t.Fatalf("expected non-release payload without updater config to pass, got: %v", err)
	}
	if err := os.Symlink("nsh/assets/gopurr-desktop.exe", filepath.Join(root, "extra-link")); err != nil {
		t.Fatal(err)
	}
	if err := validateWith(root, c, false, inspect); err == nil {
		t.Fatal("accepted symlink inside Windows payload")
	}

	out := t.TempDir()
	if err := packageDirectory(makeRoot(c.ID, c.ID), out, c); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(out, "Gopurr-0.6.156-windows-x86_64.tar.gz")
	if info, err := os.Stat(archivePath); err != nil || info.Size() == 0 {
		t.Fatalf("missing archive %s: %v", archivePath, err)
	}
}
