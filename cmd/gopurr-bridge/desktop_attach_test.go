//go:build cgo && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"gopurr/internal/nativehost"
	"gopurr/internal/securefs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type attachOptions = struct {
	Home           string `json:"home"`
	Executable     string `json:"executable"`
	Frontend       string `json:"frontend"`
	ProductionHome bool   `json:"productionHome"`
	FrontendTray   bool   `json:"frontendTray"`
}

func fakeBackend(t *testing.T, rejectAttach bool, version string) (home, socket, token string, seen *[]string, attachedPID *int, stopped *atomic.Bool) {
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
	sockDir, err := os.MkdirTemp(temporaryRoot, "gp-attach-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	if err := securefs.PrivateDir(sockDir); err != nil {
		t.Fatal(err)
	}
	socket = filepath.Join(sockDir, "rpc")
	token = strings.Repeat("a", 64)
	seen = &[]string{}
	pid := new(int)
	stopped = &atomic.Bool{}
	server, err := nativehost.Listen(socket, token, func(_ context.Context, method string, params json.RawMessage) (any, error) {
		*seen = append(*seen, method)
		switch method {
		case "host.ping":
			return map[string]any{"ready": !stopped.Load(), "version": "test"}, nil
		case "host.shutdown":
			stopped.Store(true)
			return map[string]bool{"ok": true}, nil
		case "host.attached":
			var p struct {
				PID int `json:"pid"`
			}
			if err := json.Unmarshal(params, &p); err == nil {
				*pid = p.PID
			}
			if rejectAttach {
				return nil, errors.New("owned elsewhere")
			}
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
	return home, socket, token, seen, pid, stopped
}

func TestTryAttachAdoptsRecordedBackend(t *testing.T) {
	home, socket, token, seen, attachedPID, _ := fakeBackend(t, false, "")
	sess, err := nativehost.ReadSession(home)
	if err != nil {
		t.Fatal(err)
	}
	p := tryAttach(attachOptions{Home: home, Executable: "/bin/true", Frontend: "/bin/true"}, sess)
	if p == nil {
		t.Fatal("recorded live backend was not adopted")
	}
	if !p.attached || p.cmd != nil {
		t.Fatalf("adopted process = attached:%v cmd:%v", p.attached, p.cmd != nil)
	}
	if *attachedPID != os.Getpid() {
		t.Fatalf("backend recorded frontend pid %d, want %d", *attachedPID, os.Getpid())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	body, err := nativehost.Call(ctx, p.socket, p.token, "host.ping", nil)
	if err != nil || !strings.Contains(string(body), `"ready":true`) {
		t.Fatalf("ping through adopted handle: err=%v body=%s", err, body)
	}
	// Closing an adopted handle must only drop this frontend's client; the
	// backend (and its lightweight tray/services) stays alive.
	p.stop()
	if !p.exited() {
		t.Fatal("stopped adopted handle still reports alive")
	}
	time.Sleep(100 * time.Millisecond)
	for _, method := range *seen {
		if method == "host.shutdown" {
			t.Fatalf("closing an adopted handle shut the backend down; methods=%v", *seen)
		}
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if _, err := nativehost.Call(ctx2, socket, token, "host.ping", nil); err != nil {
		t.Fatalf("backend not responsive after adopted close: %v", err)
	}
}

func TestTryAttachRejectedAndStaleSession(t *testing.T) {
	home, socket, token, _, _, _ := fakeBackend(t, true, "")
	o := attachOptions{Home: home, Executable: "/bin/true", Frontend: "/bin/true"}
	if p := tryAttach(o, nativehost.Session{Socket: socket, Token: token, BackendPID: 424242}); p != nil {
		t.Fatal("attach accepted while another frontend owns the backend")
	}
	stale := nativehost.Session{Socket: filepath.Join(home, "missing-socket"), Token: token, BackendPID: 424242}
	if p := tryAttach(o, stale); p != nil {
		t.Fatal("attach accepted a stale session")
	}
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

func TestTryAttachRetiresStaleVersionBackend(t *testing.T) {
	home, _, _, seen, _, stopped := fakeBackend(t, false, "0.0.1")
	sess, err := nativehost.ReadSession(home)
	if err != nil {
		t.Fatal(err)
	}
	o := attachOptions{Home: home, Executable: "/bin/true", Frontend: fakeBundle(t, "9.9.9")}
	if p := tryAttach(o, sess); p != nil {
		t.Fatal("attach accepted across app versions")
	}
	if !stopped.Load() {
		t.Fatalf("stale backend was not asked to shut down; methods=%v", *seen)
	}
	for _, method := range *seen {
		if method == "host.attached" {
			t.Fatalf("stale backend received host.attached; methods=%v", *seen)
		}
	}
}

func TestTryAttachAcceptsMatchingVersion(t *testing.T) {
	home, _, _, _, _, _ := fakeBackend(t, false, "9.9.9")
	sess, err := nativehost.ReadSession(home)
	if err != nil {
		t.Fatal(err)
	}
	o := attachOptions{Home: home, Executable: "/bin/true", Frontend: fakeBundle(t, "9.9.9")}
	if p := tryAttach(o, sess); p == nil {
		t.Fatal("matching-version backend was not adopted")
	}
}
