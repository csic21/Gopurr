package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/metacubex/mihomo/component/profile/cachefile"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"
)

func TestControllerCountsEndpoint(t *testing.T) {
	if ControllerVersion != 3 {
		t.Fatalf("ControllerVersion = %d, want 3 (bumping forces privileged service reinstall)", ControllerVersion)
	}

	dir, err := os.MkdirTemp("", "gp-counts-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	socket := filepath.Join(dir, "core.sock")
	server, err := serveController(socket, filepath.Join(dir, "backend.sock"), "counts-secret", newGeoUpdater(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second}

	for _, tc := range []struct {
		method string
		token  string
		status int
	}{
		{http.MethodGet, "", http.StatusUnauthorized},
		{http.MethodGet, "wrong", http.StatusUnauthorized},
		{http.MethodPost, "counts-secret", http.StatusForbidden},
	} {
		req, err := http.NewRequest(tc.method, "http://localhost/gopurr/counts", nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("%s token=%q: got status %d, want %d", tc.method, tc.token, resp.StatusCode, tc.status)
		}
	}

	c := New(filepath.Join(dir, "home"))
	port := freePort(t)
	cfg := fmt.Sprintf(`mixed-port: %d
allow-lan: false
mode: rule
log-level: warning
ipv6: false
proxies: []
proxy-groups:
  - name: 节点选择
    type: select
    proxies: [DIRECT]
rules:
  - DOMAIN-SUFFIX,local,DIRECT
  - MATCH,节点选择
`, port)
	if err := c.Start([]byte(cfg)); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		c.Stop()
		if db := cachefile.Cache().DB; db != nil {
			_ = db.Close()
		}
	}()

	fetchCounts := func() (proxies, rules, listeners int) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://localhost/gopurr/counts", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer counts-secret")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /gopurr/counts status = %d", resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}
		var got struct {
			Proxies   int `json:"proxies"`
			Rules     int `json:"rules"`
			Listeners int `json:"listeners"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decode counts: %v", err)
		}
		return got.Proxies, got.Rules, got.Listeners
	}

	gotProxies, gotRules, gotListeners := fetchCounts()
	wantProxies, wantRules, wantListeners := len(tunnel.Proxies()), len(tunnel.Rules()), len(tunnel.Listeners())
	if gotProxies != wantProxies || gotRules != wantRules || gotListeners != wantListeners {
		t.Fatalf("counts = (%d,%d,%d), want (%d,%d,%d)", gotProxies, gotRules, gotListeners, wantProxies, wantRules, wantListeners)
	}
	if gotProxies == 0 || gotRules != 2 {
		t.Fatalf("unexpected kernel counts: proxies=%d rules=%d", gotProxies, gotRules)
	}

	prevListeners := tunnel.Listeners()
	t.Cleanup(func() { tunnel.UpdateListeners(prevListeners) })
	tunnel.UpdateListeners(map[string]C.InboundListener{"test-http": nil})
	_, _, gotListeners = fetchCounts()
	if gotListeners != 1 {
		t.Fatalf("listeners = %d, want 1", gotListeners)
	}
}
