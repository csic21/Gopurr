package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopurr/internal/nativehost"
)

func TestStdioConcurrent(t *testing.T) {
	input, w := io.Pipe()
	r, output := io.Pipe()
	defer r.Close()
	defer w.Close()
	done := make(chan error, 1)
	go func() {
		done <- serveStdio(input, output, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			if method == "host.events" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return params, nil
		})
	}()
	go func() {
		io.WriteString(w, "bad\n"+`{"id":1,"method":"host.events"}`+"\n")
		json.NewEncoder(w).Encode(stdioRequest{2, "desktop.prefs.save", json.RawMessage(`"` + strings.Repeat("x", 2<<20) + `"`)})
	}()
	lines := bufio.NewReader(r)
	for _, id := range []uint64{0, 2} {
		b, err := lines.ReadBytes('\n')
		var result struct {
			ID     uint64
			Result string
			Error  string
		}
		if err != nil || json.Unmarshal(b, &result) != nil || result.ID != id || (id == 2 && len(result.Result) != 2<<20) || (id == 0 && result.Error == "") {
			t.Fatal(id, err)
		}
	}
	w.Close()
	go io.Copy(io.Discard, r)
	defer output.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("EOF did not cancel event poll")
	}
}

func TestProfileSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "节点.yaml")
	const body = "rules: [MATCH]\n"
	for _, tc := range []struct {
		path, body string
		valid      bool
	}{{"relative", body, false}, {path, body, true}, {path, "", false}} {
		b, _ := json.Marshal(map[string]string{"path": tc.path, "content": tc.body})
		if _, err := saveProfileExport(b); (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != body {
		t.Fatal(string(b), err)
	}
	// Windows privacy is a DACL, not a POSIX mode. Go reports a regular file as 0666.
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatal(info, err)
	}
}

func TestResolveStdioHome(t *testing.T) {
	origProfile := standaloneProfile
	t.Cleanup(func() { standaloneProfile = origProfile })

	absOverride := filepath.Join(t.TempDir(), "custom")
	envHome := filepath.Join(t.TempDir(), "env-home")
	envNative := filepath.Join(t.TempDir(), "env-native")
	cfgDir := filepath.Join(t.TempDir(), "config")
	cfgErr := errors.New("config dir should not be called")

	standaloneProfile = "lab"
	got, prod, err := resolveStdioHome(absOverride, false, func() (string, error) { return "", cfgErr }, func(string) string { return envHome })
	if err != nil || got != absOverride || prod {
		t.Fatalf("explicit --home = (%q, %v, %v), want (%q, false, nil)", got, prod, err, absOverride)
	}
	if _, _, err := resolveStdioHome("relative/home", false, func() (string, error) { return cfgDir, nil }, func(string) string { return "" }); err == nil {
		t.Fatal("expected error for relative --home")
	}

	got, prod, err = resolveStdioHome("", true, func() (string, error) { return "", cfgErr }, func(k string) string {
		if k == "GOPURR_HOME" {
			return envHome
		}
		if k == "GOPURR_NATIVE_HOME" {
			return envNative
		}
		return ""
	})
	if err != nil || got != envHome || !prod {
		t.Fatalf("GOPURR_HOME = (%q, %v, %v), want (%q, true, nil)", got, prod, err, envHome)
	}

	got, prod, err = resolveStdioHome("", false, func() (string, error) { return "", cfgErr }, func(k string) string {
		if k == "GOPURR_NATIVE_HOME" {
			return envNative
		}
		return ""
	})
	if err != nil || got != envNative || prod {
		t.Fatalf("GOPURR_NATIVE_HOME = (%q, %v, %v), want (%q, false, nil)", got, prod, err, envNative)
	}
	if _, _, err := resolveStdioHome("", false, func() (string, error) { return cfgDir, nil }, func(k string) string {
		if k == "GOPURR_NATIVE_HOME" {
			return "rel"
		}
		return ""
	}); err == nil {
		t.Fatal("expected error for relative GOPURR_NATIVE_HOME")
	}

	got, prod, err = resolveStdioHome("", false, func() (string, error) { return cfgDir, nil }, func(string) string { return "" })
	if err != nil || got != filepath.Join(cfgDir, "GopurrLab") || prod {
		t.Fatalf("lab default = (%q, %v, %v)", got, prod, err)
	}

	standaloneProfile = "production"
	got, prod, err = resolveStdioHome("", false, func() (string, error) { return cfgDir, nil }, func(string) string { return "" })
	if err != nil || got != filepath.Join(cfgDir, "Gopurr") || !prod {
		t.Fatalf("production default = (%q, %v, %v)", got, prod, err)
	}
}

func TestLockHomeWithRetry(t *testing.T) {
	calls := 0
	l, err := lockHomeWithRetry("home", func(string) (io.Closer, error) {
		calls++
		if calls < 3 {
			return nil, nativehost.ErrHomeInUse
		}
		return io.NopCloser(strings.NewReader("")), nil
	}, 200*time.Millisecond, time.Millisecond)
	if err != nil || l == nil || calls != 3 {
		t.Fatalf("retry success = (%v, %v, calls=%d)", l, err, calls)
	}
	_ = l.Close()

	// Non-ErrHomeInUse fails immediately without retrying.
	calls = 0
	boom := errors.New("permission denied")
	if _, err := lockHomeWithRetry("home", func(string) (io.Closer, error) {
		calls++
		return nil, boom
	}, 200*time.Millisecond, time.Millisecond); !errors.Is(err, boom) || calls != 1 {
		t.Fatalf("non-ErrHomeInUse = (%v, calls=%d), want boom with 1 call", err, calls)
	}

	// Zero wait fails immediately on ErrHomeInUse.
	calls = 0
	if _, err := lockHomeWithRetry("home", func(string) (io.Closer, error) {
		calls++
		return nil, nativehost.ErrHomeInUse
	}, 0, time.Millisecond); !errors.Is(err, nativehost.ErrHomeInUse) || calls != 1 {
		t.Fatalf("no-wait ErrHomeInUse = (%v, calls=%d), want ErrHomeInUse with 1 call", err, calls)
	}
}

func TestRunTraySignatureWatcher(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	notify := make(chan struct{}, 1)
	var seq atomic.Int32
	var last atomic.Int32
	changes := make(chan struct{}, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTraySignatureWatcher(ctx, 20*time.Millisecond, notify, func(context.Context) (bool, error) {
			cur := seq.Load()
			prev := last.Swap(cur)
			return prev != cur, nil
		}, func() {
			changes <- struct{}{}
		})
	}()

	// Wait briefly to confirm baseline does not fire a spurious change.
	time.Sleep(15 * time.Millisecond)
	select {
	case <-changes:
		t.Fatal("baseline emitted spurious tray change")
	default:
	}

	// Trigger immediate notify wake.
	seq.Store(1)
	notify <- struct{}{}
	select {
	case <-changes:
	case <-time.After(time.Second):
		t.Fatal("notify did not emit tray change")
	}

	// Unchanged signature emits nothing.
	notify <- struct{}{}
	time.Sleep(40 * time.Millisecond)
	select {
	case <-changes:
		t.Fatal("unchanged signature emitted tray change")
	default:
	}

	// Periodic tick catches background state change without notify.
	seq.Store(2)
	select {
	case <-changes:
	case <-time.After(time.Second):
		t.Fatal("periodic poll did not emit tray change")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watcher did not stop on context cancel")
	}
}

func TestIsTrayMutatingMethod(t *testing.T) {
	for _, m := range []string{"desktop.mode.set", "desktop.systemProxy.set", "desktop.tun.set", "desktop.group.select", "desktop.prefs.save", "desktop.mesh.action", "desktop.profiles.activate"} {
		if !isTrayMutatingMethod(m) {
			t.Errorf("expected %q to be tray-mutating", m)
		}
	}
	for _, m := range []string{"desktop.snapshot", "desktop.applications.scan", "desktop.logs.export", "desktop.connections.close", "desktop.page.set"} {
		if isTrayMutatingMethod(m) {
			t.Errorf("expected %q not to be tray-mutating", m)
		}
	}
}
