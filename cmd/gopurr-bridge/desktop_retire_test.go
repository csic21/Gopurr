//go:build cgo && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopurr/internal/nativehost"
	"gopurr/internal/securefs"
)

// fakeLegacyBackend stands in for a pre-0.6.112 backend that wrote a
// session record and stayed resident after its frontend exited.
func fakeLegacyBackend(t *testing.T, version string) (home, socket, token string, stopped *atomic.Bool) {
	t.Helper()
	home = t.TempDir()
	if err := securefs.PrivateDir(home); err != nil {
		t.Fatal(err)
	}
	// Keep the socket path short enough for sun_path (macOS limit ~104).
	temporaryRoot := ""
	if runtime.GOOS == "darwin" {
		temporaryRoot = "/tmp"
	}
	sockDir, err := os.MkdirTemp(temporaryRoot, "gp-retire-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	if err := securefs.PrivateDir(sockDir); err != nil {
		t.Fatal(err)
	}
	socket = filepath.Join(sockDir, "rpc")
	token = strings.Repeat("a", 64)
	stopped = &atomic.Bool{}
	server, err := nativehost.Listen(socket, token, func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "host.ping":
			// Once asked to shut down, the legacy backend stops answering
			// ready so retireStaleBackend's wait loop can finish.
			return map[string]any{"ready": !stopped.Load(), "version": version}, nil
		case "host.shutdown":
			stopped.Store(true)
			return map[string]bool{"ok": true}, nil
		default:
			return map[string]bool{"ok": true}, nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if err := nativehost.WriteSession(home, nativehost.Session{Socket: socket, Token: token, BackendPID: 424242, Version: version}); err != nil {
		t.Fatal(err)
	}
	return home, socket, token, stopped
}

func fakeBundle(t *testing.T, version string) string {
	t.Helper()
	root := t.TempDir()
	macos := filepath.Join(root, "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleShortVersionString</key><string>` + version + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(root, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(macos, "Gopurr")
}

func TestRetireRecordedBackendRetiresPreviousVersion(t *testing.T) {
	home, _, _, stopped := fakeLegacyBackend(t, "0.0.1")
	sess, err := nativehost.ReadSession(home)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		retireRecordedBackend(home, fakeBundle(t, "9.9.9"), sess)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("retiring a previous-version backend did not finish")
	}
	if !stopped.Load() {
		t.Fatal("previous-version backend was not asked to shut down")
	}
	if _, err := nativehost.ReadSession(home); err == nil {
		t.Fatal("retired backend's session record was left behind")
	}
}

func TestRetireRecordedBackendKeepsMatchingVersion(t *testing.T) {
	home, _, _, stopped := fakeLegacyBackend(t, "9.9.9")
	sess, err := nativehost.ReadSession(home)
	if err != nil {
		t.Fatal(err)
	}
	retireRecordedBackend(home, fakeBundle(t, "9.9.9"), sess)
	if stopped.Load() {
		t.Fatal("matching-version backend was asked to shut down")
	}
}

func TestRetireRecordedBackendIgnoresDeadSocket(t *testing.T) {
	home, _, token, _ := fakeLegacyBackend(t, "0.0.1")
	stale := nativehost.Session{Socket: filepath.Join(home, "missing-socket"), Token: token, BackendPID: 424242, Version: "0.0.1"}
	// Must return promptly instead of hanging Open on a dead record.
	done := make(chan struct{})
	go func() {
		retireRecordedBackend(home, fakeBundle(t, "9.9.9"), stale)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("dead session record blocked retirement check")
	}
}
