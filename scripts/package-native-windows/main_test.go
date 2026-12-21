package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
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
