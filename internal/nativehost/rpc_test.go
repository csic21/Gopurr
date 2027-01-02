//go:build !windows

package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrivateSocketAuthenticationAndEnvelope(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-rpc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "rpc")
	token := strings.Repeat("a", 64)
	calls := 0
	s, err := Listen(path, token, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		calls++
		if method == "fail" {
			return nil, errors.New("expected failure")
		}
		return map[string]any{"method": method, "params": json.RawMessage(params)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("socket permission: %v %v", info, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b, err := Call(ctx, path, "wrong", "echo", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(string(b), "unauthorized") || calls != 0 {
		t.Fatalf("unauthenticated call reached handler: %s %v", b, err)
	}
	b, err = Call(ctx, path, token, "echo", json.RawMessage(`{"hello":"world"}`))
	if err != nil || !strings.Contains(string(b), `"hello":"world"`) || calls != 1 {
		t.Fatalf("call: %s %v", b, err)
	}
	b, err = Call(ctx, path, token, "fail", nil)
	if err != nil || !strings.Contains(string(b), "expected failure") {
		t.Fatalf("error envelope: %s %v", b, err)
	}
}

func TestCloseInterruptsIncompleteUnauthenticatedRequest(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-close-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "rpc")
	s, err := Listen(path, strings.Repeat("x", 64), func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte(`{"token":`))
	done := make(chan struct{})
	go func() { _ = s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked on an incomplete request")
	}
}

func TestEventsRetryAndBoundedRetention(t *testing.T) {
	e := &Events{}
	for i := 0; i < 140; i++ {
		e.Add("show", i)
	}
	all := e.Since(0)
	if len(all) != 128 || all[0].ID != 13 || all[127].ID != 140 {
		t.Fatalf("bad retention: %v", all)
	}
	if got := e.Since(139); len(got) != 1 || got[0].ID != 140 {
		t.Fatalf("retry cursor: %v", got)
	}
	if len(e.Since(140)) != 0 {
		t.Fatal("acknowledged event replayed")
	}
}

func TestEventsWaitSinceWakesOnAddAndCancels(t *testing.T) {
	e := &Events{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gotCh := make(chan []Event, 1)
	go func() {
		gotCh <- e.WaitSince(ctx, 0, 5*time.Second)
	}()
	time.Sleep(15 * time.Millisecond)
	e.Add("show", "overview")
	select {
	case got := <-gotCh:
		if len(got) != 1 || got[0].ID != 1 || got[0].Kind != "show" {
			t.Fatalf("WaitSince wake = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitSince did not wake on Add")
	}

	cancelCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if got := e.WaitSince(cancelCtx, 1, 5*time.Second); len(got) != 0 {
		t.Fatalf("canceled WaitSince = %+v", got)
	}
}

func TestEventsWaitNextWakesOnAddAndCancels(t *testing.T) {
	e := &Events{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Already-buffered event returns immediately.
	e.Add("tray", nil)
	if got := e.WaitNext(ctx, 0); len(got) != 1 || got[0].ID != 1 || got[0].Kind != "tray" {
		t.Fatalf("immediate WaitNext = %+v", got)
	}

	gotCh := make(chan []Event, 1)
	go func() {
		gotCh <- e.WaitNext(ctx, 1)
	}()
	time.Sleep(15 * time.Millisecond)
	e.Add("show", "settings")
	select {
	case got := <-gotCh:
		if len(got) != 1 || got[0].ID != 2 || got[0].Kind != "show" {
			t.Fatalf("WaitNext wake = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitNext did not wake on Add")
	}

	cancelCtx, cancelNow := context.WithCancel(context.Background())
	done := make(chan []Event, 1)
	go func() {
		done <- e.WaitNext(cancelCtx, 2)
	}()
	time.Sleep(15 * time.Millisecond)
	cancelNow()
	select {
	case got := <-done:
		if len(got) != 0 {
			t.Fatalf("canceled WaitNext = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitNext did not exit on cancel")
	}
}

func TestClientDisconnectCancelsHandler(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-cancel-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	entered, canceled := make(chan struct{}), make(chan struct{})
	server, err := Listen(filepath.Join(dir, "rpc"), strings.Repeat("x", 64), func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Call(ctx, filepath.Join(dir, "rpc"), strings.Repeat("x", 64), "wait", nil)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("client did not cancel")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("server kept disconnected work running")
	}
}
func TestSocketRefusesSharedParentWithoutChangingPermissions(t *testing.T) {
	dir := t.TempDir()
	public := filepath.Join(dir, "shared")
	if err := os.Mkdir(public, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(public, 0755); err != nil {
		t.Fatal(err)
	}
	server, err := Listen(filepath.Join(public, "rpc"), strings.Repeat("x", 64), func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if err == nil {
		server.Close()
		t.Fatal("created bearer socket in shared directory")
	}
	info, _ := os.Stat(public)
	if info.Mode().Perm() != 0755 {
		t.Fatal("modified shared directory permissions")
	}
}
func TestTokenRequiresPrivateRegularBoundedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "auth")
	value := strings.Repeat("a", 64)
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadToken(path)
	if err != nil || got != value {
		t.Fatal("valid private token rejected", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadToken(path); err == nil {
		t.Fatal("public token accepted")
	}
	os.Chmod(path, 0600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadToken(link); err == nil {
		t.Fatal("token symlink accepted")
	}
	for _, invalid := range []string{"short", strings.Repeat("a", 4097), strings.Repeat("a", 63) + "\n"} {
		os.WriteFile(path, []byte(invalid), 0600)
		if _, err := ReadToken(path); err == nil {
			t.Fatal("malformed token accepted")
		}
	}
}
func TestBackendSessionCleanupPreservesUnrelatedFilesAndRejectsChangedToken(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-clean-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	tokenPath := filepath.Join(dir, "auth")
	socketPath := filepath.Join(dir, "rpc")
	token := strings.Repeat("a", 64)
	if err := os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "keep.log")
	os.WriteFile(keep, []byte("fixture"), 0600)
	server, err := Listen(socketPath, token, func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	server.Close()
	os.WriteFile(tokenPath, []byte(strings.Repeat("b", 64)), 0600)
	if err := CleanupSession(socketPath, tokenPath, token); err == nil {
		t.Fatal("removed a replaced credential")
	}
	if _, err := os.Stat(tokenPath); err != nil {
		t.Fatal("foreign token removed")
	}
	os.WriteFile(tokenPath, []byte(token), 0600)
	if err := CleanupSession(socketPath, tokenPath, token); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tokenPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owned credential left behind", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("unrelated session files removed", err)
	}
	os.Remove(keep)
	os.WriteFile(tokenPath, []byte(token), 0600)
	if err := CleanupSession(socketPath, tokenPath, token); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty private session directory retained", err)
	}
}

func TestServerClosePreservesReplacedSocketPath(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-socket-owner-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "rpc")
	server, err := Listen(path, strings.Repeat("x", 64), func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		server.Close()
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement fixture"), 0600); err != nil {
		server.Close()
		t.Fatal(err)
	}
	server.Close()
	body, err := os.ReadFile(path)
	if err != nil || string(body) != "replacement fixture" {
		t.Fatal("server removed an object it did not own", err)
	}
}

func TestHomeLockRefusesSharedRootsWithoutChangingPermissions(t *testing.T) {
	for _, path := range []string{os.TempDir(), "/tmp", "/"} {
		before, err := os.Stat(path)
		if err != nil {
			continue
		}
		lock, err := LockHome(path)
		if err == nil {
			lock.Close()
			t.Fatal("accepted a shared directory as application home")
		}
		after, statErr := os.Stat(path)
		if statErr != nil || after.Mode() != before.Mode() {
			t.Fatal("shared directory permissions changed", statErr)
		}
	}
}

func TestCallRejectsInvalidJSONResponse(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-invalid-json-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "rpc")
	for _, payload := range []string{"", "not-json", `{"result":`, `{"result":[1,2,]}`, `{"result":123`} {
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		go func(raw string) {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			var req Request
			_ = json.NewDecoder(c).Decode(&req)
			_, _ = c.Write([]byte(raw))
		}(payload)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, callErr := Call(ctx, path, strings.Repeat("x", 64), "ping", nil)
		cancel()
		ln.Close()
		_ = os.Remove(path)
		if callErr == nil {
			t.Fatalf("expected error for malformed JSON payload %q", payload)
		}
	}
}

func TestRequestAtDecoderBufferBoundaryDoesNotCancel(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "gp-boundary-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "rpc")
	token := strings.Repeat("x", 64)

	server, err := Listen(path, token, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	for _, targetLen := range []int{511, 512, 513, 1024} {
		baseParams, _ := json.Marshal(map[string]string{"pad": ""})
		baseReq, _ := json.Marshal(Request{Token: token, Method: "ping", Params: baseParams})
		padLen := targetLen - len(baseReq)
		if padLen < 0 {
			t.Fatalf("targetLen %d smaller than base request %d", targetLen, len(baseReq))
		}
		params, _ := json.Marshal(map[string]string{"pad": strings.Repeat("a", padLen)})
		wireReq, _ := json.Marshal(Request{Token: token, Method: "ping", Params: params})
		if len(wireReq) != targetLen {
			t.Fatalf("wireReq len = %d, want %d", len(wireReq), targetLen)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		raw, callErr := Call(ctx, path, token, "ping", params)
		cancel()
		if callErr != nil {
			t.Fatalf("targetLen=%d Call error: %v", targetLen, callErr)
		}
		var resp Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("targetLen=%d unmarshal response: %v", targetLen, err)
		}
		if resp.Error != nil {
			t.Fatalf("targetLen=%d unexpected response error: %+v", targetLen, resp.Error)
		}
	}
}
