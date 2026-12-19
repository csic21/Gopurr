//go:build !android

package autostart

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxDesktopEntry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "autostart", "io.github.csic21.Gopurr.desktop")
	if err := set(true, "/opt/100% Gopurr/gopurr"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "Exec=\"/opt/100%% Gopurr/gopurr\" --autostart\n") {
		t.Fatal(err, string(data))
	}
	if set(true, "/bad\nExec=extra") == nil {
		t.Fatal("accepted newline")
	}
	if err := set(false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
