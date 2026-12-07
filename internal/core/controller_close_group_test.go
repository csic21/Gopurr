package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

type mockGroupTracker struct {
	statistic.Tracker
	id     string
	info   *statistic.TrackerInfo
	mgr    *statistic.Manager
	closed atomic.Bool
}

func (m *mockGroupTracker) ID() string { return m.id }

func (m *mockGroupTracker) Info() *statistic.TrackerInfo { return m.info }

func (m *mockGroupTracker) Close() error {
	m.closed.Store(true)
	if m.mgr != nil {
		m.mgr.Leave(m)
	}
	return nil
}

func clearManagerTrackers(mgr *statistic.Manager, trackers []*mockGroupTracker) {
	for _, tr := range trackers {
		mgr.Leave(tr)
	}
}

func TestControllerCloseGroupEndpoint(t *testing.T) {
	if ControllerVersion != 3 {
		t.Fatalf("ControllerVersion = %d, want 3 (bumping forces privileged service reinstall)", ControllerVersion)
	}

	dir, err := os.MkdirTemp("", "gp-close-group-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	socket := filepath.Join(dir, "core.sock")
	server, err := serveController(socket, filepath.Join(dir, "backend.sock"), "cg-secret", newGeoUpdater(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}

	for _, tc := range []struct {
		method string
		token  string
		body   string
		status int
	}{
		{http.MethodPost, "", `{"group":"Select"}`, http.StatusUnauthorized},
		{http.MethodPost, "wrong", `{"group":"Select"}`, http.StatusUnauthorized},
		{http.MethodGet, "cg-secret", "", http.StatusForbidden},
		{http.MethodDelete, "cg-secret", "", http.StatusForbidden},
		{http.MethodPost, "cg-secret", "", http.StatusBadRequest},
		{http.MethodPost, "cg-secret", `{invalid`, http.StatusBadRequest},
		{http.MethodPost, "cg-secret", `{"group":""}`, http.StatusBadRequest},
		{http.MethodPost, "cg-secret", fmt.Sprintf(`{"group":%q}`, strings.Repeat("a", 64<<10)), http.StatusBadRequest},
	} {
		req, err := http.NewRequest(tc.method, "http://localhost/gopurr/connections/close-group", strings.NewReader(tc.body))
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
			t.Fatalf("%s token=%q bodyLen=%d: got status %d, want %d", tc.method, tc.token, len(tc.body), resp.StatusCode, tc.status)
		}
	}

	mgr := statistic.DefaultManager
	inTarget1 := &mockGroupTracker{id: "cg-1", mgr: mgr, info: &statistic.TrackerInfo{Chain: C.Chain{"HK-01", "Select"}}}
	inTarget2 := &mockGroupTracker{id: "cg-2", mgr: mgr, info: &statistic.TrackerInfo{Chain: C.Chain{"Auto", "Select", "GLOBAL"}}}
	other := &mockGroupTracker{id: "cg-3", mgr: mgr, info: &statistic.TrackerInfo{Chain: C.Chain{"DIRECT", "OtherGroup"}}}
	nilInfo := &mockGroupTracker{id: "cg-4", mgr: mgr, info: nil}
	all := []*mockGroupTracker{inTarget1, inTarget2, other, nilInfo}
	t.Cleanup(func() { clearManagerTrackers(mgr, all) })
	for _, tr := range all {
		mgr.Join(tr)
	}

	req, err := http.NewRequest(http.MethodPost, "http://localhost/gopurr/connections/close-group", strings.NewReader(`{"group":"Select"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer cg-secret")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var out struct {
		Closed int `json:"closed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Closed != 2 {
		t.Fatalf("closed = %d, want 2", out.Closed)
	}
	if !inTarget1.closed.Load() || !inTarget2.closed.Load() {
		t.Fatal("target group tracker was not closed")
	}
	if other.closed.Load() || nilInfo.closed.Load() {
		t.Fatal("unrelated tracker was closed")
	}
}

func BenchmarkCloseGroupConnections(b *testing.B) {
	dir, err := os.MkdirTemp("", "gp-bench-cg-")
	if err != nil {
		b.Fatal(err)
	}
	defer os.RemoveAll(dir)

	socket := filepath.Join(dir, "core.sock")
	server, err := serveController(socket, filepath.Join(dir, "backend.sock"), "cg-bench", newGeoUpdater(dir))
	if err != nil {
		b.Fatal(err)
	}
	defer server.Close()

	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}

	const targetCount = 5000
	const unrelatedCount = 500
	mgr := statistic.DefaultManager
	targets := make([]*mockGroupTracker, targetCount)
	unrelated := make([]*mockGroupTracker, unrelatedCount)
	for i := range targets {
		targets[i] = &mockGroupTracker{
			id:   fmt.Sprintf("target-%d", i),
			mgr:  mgr,
			info: &statistic.TrackerInfo{Chain: C.Chain{"Node-01", "TargetGroup"}},
		}
	}
	for i := range unrelated {
		unrelated[i] = &mockGroupTracker{
			id:   fmt.Sprintf("other-%d", i),
			mgr:  mgr,
			info: &statistic.TrackerInfo{Chain: C.Chain{"DIRECT", "OtherGroup"}},
		}
	}
	b.Cleanup(func() {
		clearManagerTrackers(mgr, targets)
		clearManagerTrackers(mgr, unrelated)
	})

	const body = `{"group":"TargetGroup"}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		for _, tr := range targets {
			tr.closed.Store(false)
			mgr.Join(tr)
		}
		for _, tr := range unrelated {
			tr.closed.Store(false)
			mgr.Join(tr)
		}
		req, err := http.NewRequest(http.MethodPost, "http://localhost/gopurr/connections/close-group", strings.NewReader(body))
		if err != nil {
			b.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer cg-bench")
		req.Header.Set("Content-Type", "application/json")
		b.StartTimer()

		resp, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		var out struct {
			Closed int `json:"closed"`
		}
		err = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()

		b.StopTimer()
		if err != nil || resp.StatusCode != http.StatusOK || out.Closed != targetCount {
			b.Fatalf("close-group failed: status=%d closed=%d err=%v", resp.StatusCode, out.Closed, err)
		}
		clearManagerTrackers(mgr, unrelated)
		b.StartTimer()
	}
}
