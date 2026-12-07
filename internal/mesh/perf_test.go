package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metacubex/tailscale/client/local"
	"github.com/metacubex/tailscale/ipn/ipnstate"
	"github.com/metacubex/tailscale/tailcfg"
	"github.com/metacubex/tailscale/types/key"
	"github.com/metacubex/tailscale/types/views"
)

type visitsBackend struct {
	fakeBackend
	muVisits  sync.Mutex
	visits    []Visit
	afterRead func()
}

func (b *visitsBackend) Accesses(context.Context) (Observation, error) {
	b.muVisits.Lock()
	out := append([]Visit(nil), b.visits...)
	b.muVisits.Unlock()
	if b.afterRead != nil {
		b.afterRead()
	}
	return Observation{Scope: "test", Visits: out}, nil
}

func TestControllerSteadyStateRefreshSkipsDiskWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mesh.json")
	b := &visitsBackend{
		fakeBackend: fakeBackend{status: Status{Installed: true, Official: true, Running: true, State: "Running", ShieldsKnown: true, ShieldsUp: true}},
	}

	seed := New(b, path, nil)
	seed.Do("connect")
	waitIdle(t, seed)
	if err := seed.Shutdown(); err != nil {
		t.Fatal(err)
	}

	t.Run("unchanged refresh skips disk writes after load", func(t *testing.T) {
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		c := New(b, path, nil)
		t.Cleanup(func() { _ = c.Shutdown() })
		if c.lastSaved == nil {
			t.Fatal("expected lastSaved to be initialized on load")
		}
		for range 5 {
			c.Refresh()
			waitIdle(t, c)
		}
		after, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if c.saveGen != 0 || c.savedGen != 0 {
			t.Fatalf("steady-state refresh triggered write generation: saveGen=%d savedGen=%d", c.saveGen, c.savedGen)
		}
		if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
			t.Fatal("steady-state refresh rewrote unchanged state file")
		}
		if s := c.Snapshot(); s.MonitorError != "" {
			t.Fatalf("unexpected monitor error: %s", s.MonitorError)
		}
	})

	t.Run("empty visits array on disk normalizes without first-refresh rewrite", func(t *testing.T) {
		raw, err := json.Marshal(diskState{Managed: true, Visits: []Visit{}, AutoConnect: false, AllowIncoming: false})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		c := New(b, path, nil)
		t.Cleanup(func() { _ = c.Shutdown() })
		c.Refresh()
		waitIdle(t, c)
		after, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if c.saveGen != 0 || !os.SameFile(before, after) {
			t.Fatalf("first refresh after loading empty Visits[] rewrote disk: saveGen=%d", c.saveGen)
		}
	})

	t.Run("changed visits persist then steady-state skips again", func(t *testing.T) {
		c := New(b, path, nil)
		t.Cleanup(func() { _ = c.Shutdown() })
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
		b.muVisits.Lock()
		b.visits = []Visit{{
			Key: "tcp/100.70.0.2:1234/100.70.0.1:22/1", DeviceID: "peer-1",
			Device: "peer-1", Protocol: "tcp", FirstSeen: t0, LastSeen: t0, Active: true,
		}}
		b.muVisits.Unlock()

		c.Refresh()
		waitIdle(t, c)
		afterNew := waitForMeshFile(t, c, path, func(raw []byte) bool {
			return strings.Contains(string(raw), "peer-1")
		}, func(info os.FileInfo) bool {
			return !os.SameFile(before, info) || !info.ModTime().Equal(before.ModTime()) || info.Size() != before.Size()
		})
		diskRaw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(diskRaw), "peer-1") {
			t.Fatalf("persisted file missing visit: %s", diskRaw)
		}

		// Same visit unchanged: must skip disk I/O.
		c.Refresh()
		waitIdle(t, c)
		afterSame := waitForMeshFile(t, c, path, func(raw []byte) bool {
			return strings.Contains(string(raw), "peer-1")
		}, func(info os.FileInfo) bool {
			return os.SameFile(afterNew, info) && info.ModTime().Equal(afterNew.ModTime()) && info.Size() == afterNew.Size()
		})
		if c.saveGen != 1 {
			t.Fatalf("unchanged active visit triggered extra write: saveGen=%d", c.saveGen)
		}

		// Visit ends (Active flips to false): persists once, then skips again.
		b.muVisits.Lock()
		b.visits = nil
		b.muVisits.Unlock()
		c.Refresh()
		waitIdle(t, c)
		afterInactive := waitForMeshFile(t, c, path, func(raw []byte) bool {
			var ds diskState
			return json.Unmarshal(raw, &ds) == nil && len(ds.Visits) == 1 && ds.Visits[0].DeviceID == "peer-1" && !ds.Visits[0].Active
		}, func(info os.FileInfo) bool {
			return !os.SameFile(afterSame, info) || !info.ModTime().Equal(afterSame.ModTime()) || info.Size() != afterSame.Size()
		})
		if c.saveGen != 2 || c.savedGen != 2 {
			t.Fatalf("visit completion did not persist: saveGen=%d savedGen=%d", c.saveGen, c.savedGen)
		}

		c.Refresh()
		waitIdle(t, c)
		waitForMeshFile(t, c, path, func(raw []byte) bool {
			var ds diskState
			return json.Unmarshal(raw, &ds) == nil && len(ds.Visits) == 1 && ds.Visits[0].DeviceID == "peer-1" && !ds.Visits[0].Active
		}, func(info os.FileInfo) bool {
			return os.SameFile(afterInactive, info) || info.ModTime().Equal(afterInactive.ModTime())
		})
		if c.saveGen != 2 {
			t.Fatalf("steady-state after visit completion rewrote disk: saveGen=%d", c.saveGen)
		}
	})
}

// Windows allocates and replaces directory entries asynchronously. A test that
// has already observed the completed operation gets a short final-consistency
// window without weakening the assertion about the persisted bytes.
func waitForMeshFile(t *testing.T, c *Controller, path string, content func([]byte) bool, same func(os.FileInfo) bool) os.FileInfo {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var lastInfo os.FileInfo
	var lastErr error
	var lastRaw []byte
	for {
		info, err := os.Stat(path)
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			lastErr = readErr
		} else {
			lastInfo, lastRaw = info, raw
			if err == nil && same(info) && content(raw) {
				return info
			}
		}
		if time.Now().After(deadline) {
			c.mu.Lock()
			saveGen, savedGen := c.saveGen, c.savedGen
			c.mu.Unlock()
			t.Fatalf("journal did not reach its completed state: info=%v err=%v saveGen=%d savedGen=%d bytes=%s",
				lastInfo, lastErr, saveGen, savedGen, lastRaw)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestControllerRefreshKeepsBusyUntilNewJournalIsVisible(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mesh.json")
	b := &visitsBackend{
		fakeBackend: fakeBackend{status: Status{Installed: true, Official: true, Running: true, State: "Running", ShieldsKnown: true, ShieldsUp: true}},
	}
	seed := New(b, path, nil)
	seed.Do("connect")
	waitIdle(t, seed)
	if err := seed.Shutdown(); err != nil {
		t.Fatal(err)
	}

	c := New(b, path, nil)
	t.Cleanup(func() { _ = c.Shutdown() })
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	b.muVisits.Lock()
	b.visits = []Visit{{
		Key: "tcp/100.70.0.2:1234/100.70.0.1:22/1", DeviceID: "peer-refresh",
		Device: "peer-refresh", Protocol: "tcp", FirstSeen: t0, LastSeen: t0, Active: true,
	}}
	b.muVisits.Unlock()

	readDone := make(chan struct{})
	var once sync.Once
	b.afterRead = func() {
		once.Do(func() { close(readDone) })
	}
	c.Refresh()
	<-readDone

	c.mu.Lock()
	busy := c.s.Busy
	c.mu.Unlock()
	if !busy {
		t.Fatal("refresh cleared Busy before its journal write completed")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "peer-refresh") {
		t.Fatal("refresh exposed new visits before the refresh operation finished")
	}

	if s := waitIdle(t, c); s.MonitorError != "" {
		t.Fatalf("refresh persistence failed: %s", s.MonitorError)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "peer-refresh") {
		t.Fatal("completed refresh did not persist the new visit")
	}
}

func TestControllerStaleGenerationCannotOverwriteNewerStateAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mesh.json")
	b := &fakeBackend{status: Status{Installed: true, Official: true, Running: true, ShieldsKnown: true, ShieldsUp: true}}
	c := New(b, path, nil)
	t.Cleanup(func() { _ = c.Shutdown() })

	// Hold saveMu so two concurrent mutations queue behind it.
	c.saveMu.Lock()
	done1 := make(chan struct{})
	go func() {
		c.SetAutoConnect(true)
		close(done1)
	}()

	deadline := time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		g := c.saveGen
		c.mu.Unlock()
		if g >= 1 {
			break
		}
		if time.Now().After(deadline) {
			c.saveMu.Unlock()
			t.Fatal("first mutation did not reach marshalStateLocked")
		}
		time.Sleep(time.Millisecond)
	}

	done2 := make(chan struct{})
	go func() {
		c.SetAutoConnect(false)
		close(done2)
	}()

	deadline = time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		g := c.saveGen
		c.mu.Unlock()
		if g >= 2 {
			break
		}
		if time.Now().After(deadline) {
			c.saveMu.Unlock()
			t.Fatal("second mutation did not reach marshalStateLocked")
		}
		time.Sleep(time.Millisecond)
	}

	// Snapshot must stay non-blocking while disk I/O is blocked under saveMu.
	snapDone := make(chan Snapshot, 1)
	go func() { snapDone <- c.Snapshot() }()
	select {
	case <-snapDone:
	case <-time.After(200 * time.Millisecond):
		c.saveMu.Unlock()
		t.Fatal("Snapshot blocked while saveMu was held")
	}

	c.saveMu.Unlock()
	<-done1
	<-done2

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ds diskState
	if err := json.Unmarshal(raw, &ds); err != nil {
		t.Fatal(err)
	}
	if ds.AutoConnect || c.Snapshot().AutoConnect || c.savedGen != 2 {
		t.Fatalf("stale snapshot overwrote newer state: disk=%+v snap=%+v savedGen=%d", ds, c.Snapshot(), c.savedGen)
	}

	// Missing directory still fails closed for explicit mutations and sets MonitorError on refresh.
	bad := New(&visitsBackend{
		fakeBackend: fakeBackend{status: Status{Installed: true, Official: true, Running: true, ShieldsKnown: true, ShieldsUp: true}},
	}, filepath.Join(t.TempDir(), "missing", "mesh.json"), nil)
	t.Cleanup(func() { _ = bad.Shutdown() })
	bad.SetAutoConnect(true)
	if s := bad.Snapshot(); s.AutoConnect || s.Error == "" {
		t.Fatalf("SetAutoConnect did not fail closed: %+v", s)
	}
	bad.Do("allow")
	if s := waitIdle(t, bad); s.Error == "" || len(b.calls) != 0 {
		t.Fatalf("allow did not fail closed on unwritable dir: %+v", s)
	}
	bad.s.Managed = true // exercise post-refresh save failure path
	bad.Refresh()
	if s := waitIdle(t, bad); s.MonitorError == "" {
		t.Fatalf("expected MonitorError when refresh cannot save dirty state: %+v", s)
	}
}

func jsonRoundtripReferenceStatus(base Status, rawStatus *ipnstate.Status) (Status, map[netip.Addr]bool, map[netip.Addr]bool, map[string]Device) {
	s := base
	encoded, _ := json.Marshal(rawStatus)
	var raw wireStatus
	_ = json.Unmarshal(encoded, &raw)
	s.State, s.Version, s.Running = raw.BackendState, clean(raw.Version), raw.BackendState == "Running"
	s.Self, s.Health = device(raw.Self, raw.User), raw.Health
	if raw.CurrentTailnet != nil {
		s.Tailnet = clean(raw.CurrentTailnet.Name)
	}
	if ValidAuthURL(raw.AuthURL) {
		s.AuthURL = raw.AuthURL
	}
	peers, self := map[netip.Addr]bool{}, map[netip.Addr]bool{}
	devices := map[string]Device{}
	for _, ip := range s.Self.IPs {
		self[ip] = true
	}
	for _, p := range raw.Peer {
		if p == nil {
			continue
		}
		d := device(p, raw.User)
		devices[d.ID] = d
		s.Peers = append(s.Peers, d)
		for _, ip := range d.IPs {
			peers[ip] = true
		}
	}
	sort.Slice(s.Peers, func(i, j int) bool {
		if s.Peers[i].Online != s.Peers[j].Online {
			return s.Peers[i].Online
		}
		return s.Peers[i].Name < s.Peers[j].Name
	})
	return s, peers, self, devices
}

func makeSampleIPNStatus(peerCount int) *ipnstate.Status {
	lastSeen := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	users := map[tailcfg.UserID]tailcfg.UserProfile{
		1: {ID: 1, DisplayName: "Alice Smith", LoginName: "alice@example.com"},
		2: {ID: 2, DisplayName: "Bob Jones", LoginName: "bob@example.com"},
	}
	peers := make(map[key.NodePublic]*ipnstate.PeerStatus, peerCount)
	for i := range peerCount {
		nk := key.NewNode().Public()
		tags := views.Slice[string]{}
		if i%5 == 0 {
			tags = views.SliceOf([]string{"tag:server", "tag:prod"})
		}
		hostName := fmt.Sprintf("peer-%03d", i)
		dnsName := fmt.Sprintf("peer-%03d.tailnet.ts.net.", i)
		if i%7 == 1 {
			hostName = ""
		}
		if i%11 == 2 {
			hostName, dnsName = "", ""
		}
		var curAddr, peerRelay, relay string
		active := i%2 == 0
		if active {
			switch i % 3 {
			case 0:
				curAddr = "198.51.100.10:41641"
			case 1:
				peerRelay = "198.51.100.11:41641:1"
			case 2:
				relay = "tok"
			}
		}
		var tagPtr *views.Slice[string]
		if tags.Len() > 0 {
			tagPtr = &tags
		}
		peers[nk] = &ipnstate.PeerStatus{
			ID:           tailcfg.StableNodeID(fmt.Sprintf("node-%03d", i)),
			HostName:     hostName,
			DNSName:      dnsName,
			OS:           "linux",
			UserID:       tailcfg.UserID(1 + (i % 2)),
			TailscaleIPs: []netip.Addr{netip.MustParseAddr(fmt.Sprintf("100.70.%d.%d", i/250, 1+i%250)), netip.MustParseAddr(fmt.Sprintf("fd7a:115c:a1e0::%x", 10+i))},
			Tags:         tagPtr,
			Online:       i%3 != 0,
			Active:       active,
			LastSeen:     lastSeen,
			CurAddr:      curAddr,
			PeerRelay:    peerRelay,
			Relay:        relay,
		}
	}
	return &ipnstate.Status{
		BackendState:   "Running",
		Version:        "1.84.0",
		AuthURL:        "https://login.tailscale.com/a/valid-login",
		CurrentTailnet: &ipnstate.TailnetStatus{Name: "acme.ts.net"},
		Health:         []string{"direct path unavailable"},
		Self: &ipnstate.PeerStatus{
			ID:           "self-node",
			HostName:     "local-box",
			DNSName:      "local-box.tailnet.ts.net.",
			OS:           "darwin",
			UserID:       1,
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.0.1")},
			Online:       true,
			Active:       true,
			CurAddr:      "127.0.0.1:41641",
		},
		Peer: peers,
		User: users,
	}
}

func TestCleanTextMatchesClean(t *testing.T) {
	cases := []string{
		"",
		" ",
		"  hello  ",
		"Alice Smith",
		"alice@example.com",
		"A\u202e\nB",
		"linux\u200b",
		"ctrl\x00\x1f\x7fend",
		"  \u202e leading",
		strings.Repeat("a", 256),
		strings.Repeat("a", 257),
		strings.Repeat("界", 260),
	}
	for _, tc := range cases {
		if got, want := cleanText(tc), clean(tc); got != want {
			t.Fatalf("cleanText(%q) = %q, want %q", tc, got, want)
		}
	}
}

func TestEmbeddedStatusDirectMatchesJSONRoundtrip(t *testing.T) {
	base := Status{Installed: true, Official: true, ShieldsKnown: true, ShieldsUp: true}

	t.Run("rich status equivalence with untrusted control chars", func(t *testing.T) {
		raw := makeSampleIPNStatus(15)
		raw.Version = "1.84.0\u202e"
		raw.CurrentTailnet.Name = "acme.ts.net\u202e"
		raw.User[1] = tailcfg.UserProfile{ID: 1, DisplayName: "Alice\u202e", LoginName: "alice@example.com\n"}
		for _, p := range raw.Peer {
			p.OS = "linux\u200b"
			if p.Relay != "" {
				p.Relay = "tok\u202e"
			}
		}
		raw.Peer[key.NewNode().Public()] = nil
		gotStatus, gotPeers, gotSelf, gotDevices := statusFromIPN(base, raw)
		wantStatus, wantPeers, wantSelf, wantDevices := jsonRoundtripReferenceStatus(base, raw)
		if !reflect.DeepEqual(gotStatus, wantStatus) {
			t.Fatalf("status mismatch:\ngot:  %+v\nwant: %+v", gotStatus, wantStatus)
		}
		if !reflect.DeepEqual(gotPeers, wantPeers) || !reflect.DeepEqual(gotSelf, wantSelf) || !reflect.DeepEqual(gotDevices, wantDevices) {
			t.Fatalf("peer/self/device maps mismatch")
		}
	})

	t.Run("nil fields and invalid auth URL", func(t *testing.T) {
		raw := &ipnstate.Status{
			BackendState: "NeedsLogin",
			AuthURL:      "https://evil.example.com/a/bad",
			Peer:         map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): nil},
		}
		gotStatus, _, _, _ := statusFromIPN(base, raw)
		wantStatus, _, _, _ := jsonRoundtripReferenceStatus(base, raw)
		if !reflect.DeepEqual(gotStatus, wantStatus) {
			t.Fatalf("nil/invalid auth status mismatch:\ngot:  %+v\nwant: %+v", gotStatus, wantStatus)
		}
		if gotStatus.AuthURL != "" || gotStatus.Running {
			t.Fatalf("unexpected AuthURL or Running: %+v", gotStatus)
		}
	})

	t.Run("Embedded.Read over localapi", func(t *testing.T) {
		raw := makeSampleIPNStatus(4)
		payload, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(payload)
		}))
		defer api.Close()
		b := NewEmbedded(t.TempDir(), nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		b.node = &nodeSession{
			ctx:    ctx,
			cancel: cancel,
			lc: &local.Client{Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(api.URL, "http://"))
			}},
		}
		s, err := b.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s.Tailnet != "acme.ts.net" || len(s.Peers) != 4 || !s.Running || s.Self.ID != "self-node" {
			t.Fatalf("unexpected Read status: %+v", s)
		}
	})
}

func BenchmarkEmbeddedStatusConvert(b *testing.B) {
	raw := makeSampleIPNStatus(50)
	base := Status{Installed: true, Official: true, ShieldsKnown: true, ShieldsUp: true}

	b.Run("Direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s, _, _, _ := statusFromIPN(base, raw)
			if len(s.Peers) != 50 {
				b.Fatalf("unexpected peers: %d", len(s.Peers))
			}
		}
	})

	b.Run("JSONRoundtrip", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s, _, _, _ := jsonRoundtripReferenceStatus(base, raw)
			if len(s.Peers) != 50 {
				b.Fatalf("unexpected peers: %d", len(s.Peers))
			}
		}
	})
}
