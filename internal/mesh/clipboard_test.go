package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/tailscale/client/local"
	"github.com/metacubex/tailscale/ipn"
	"github.com/metacubex/tailscale/ipn/ipnstate"
	"github.com/metacubex/tailscale/tailcfg"
	"github.com/metacubex/tailscale/types/key"
)

type clipMockNode struct {
	node         *nodeSession
	mu           sync.Mutex
	state        string
	shieldsUp    bool
	failPrefs    bool
	prefsCalls   int
	onPrefs      func(p ipn.MaskedPrefs)
	afterPrefs   func(p ipn.MaskedPrefs)
	dialedConns  []net.Conn
	peerAConnEnd chan net.Conn
}

func attachClipMockNode(t *testing.T, b *Embedded, initialState string) *clipMockNode {
	t.Helper()
	m := &clipMockNode{
		state:        initialState,
		shieldsUp:    true,
		peerAConnEnd: make(chan net.Conn, 8),
	}
	peerAKey := key.NewNode().Public()
	peerBKey := key.NewNode().Public()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/localapi/v0/status":
			m.mu.Lock()
			st := m.state
			m.mu.Unlock()
			resp := &ipnstate.Status{
				BackendState: st,
				Self: &ipnstate.PeerStatus{
					ID:           tailcfg.StableNodeID("self-1"),
					HostName:     "local-mac",
					TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.0.1")},
					Online:       st == "Running",
				},
				Peer: map[key.NodePublic]*ipnstate.PeerStatus{
					peerAKey: {
						ID:           tailcfg.StableNodeID("peer-A"),
						HostName:     "peer-a",
						TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.0.2")},
						Online:       true,
					},
					peerBKey: {
						ID:           tailcfg.StableNodeID("peer-B"),
						HostName:     "peer-b",
						TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.0.3")},
						Online:       true,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/localapi/v0/whois":
			addr := r.URL.Query().Get("addr")
			switch {
			case strings.HasPrefix(addr, "100.70.0.2:"):
				_, _ = io.WriteString(w, `{"Node":{"StableID":"peer-A","Name":"peer-a.example.ts.net.","Addresses":["100.70.0.2/32"]},"UserProfile":{"DisplayName":"Alice","LoginName":"alice@example.com"}}`)
			case strings.HasPrefix(addr, "100.70.0.3:"):
				_, _ = io.WriteString(w, `{"Node":{"StableID":"peer-B","Name":"peer-b.example.ts.net.","Addresses":["100.70.0.3/32"]},"UserProfile":{"DisplayName":"Bob","LoginName":"bob@example.com"}}`)
			default:
				http.Error(w, "unknown", http.StatusNotFound)
			}
		case "/localapi/v0/prefs":
			var p ipn.MaskedPrefs
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Error(err)
				return
			}
			m.mu.Lock()
			hook := m.onPrefs
			fail := m.failPrefs
			m.mu.Unlock()
			if hook != nil {
				hook(p)
			}
			if fail {
				http.Error(w, "prefs temporarily unavailable", http.StatusInternalServerError)
				return
			}
			m.mu.Lock()
			if p.ShieldsUpSet {
				m.shieldsUp = p.ShieldsUp
			}
			m.prefsCalls++
			curShields := m.shieldsUp
			afterHook := m.afterPrefs
			m.mu.Unlock()
			if afterHook != nil {
				afterHook(p)
			}
			out := p.Prefs
			out.ShieldsUp = curShields
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.Error(w, "unexpected API", http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)

	addr := strings.TrimPrefix(api.URL, "http://")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	n := &nodeSession{
		ctx:    ctx,
		cancel: cancel,
		self:   map[netip.Addr]bool{netip.MustParseAddr("100.70.0.1"): true},
		peers: map[netip.Addr]bool{
			netip.MustParseAddr("100.70.0.2"): true,
			netip.MustParseAddr("100.70.0.3"): true,
		},
		devices: map[string]Device{
			"peer-A": {ID: "peer-A", Name: "peer-a", IPs: []netip.Addr{netip.MustParseAddr("100.70.0.2")}, Online: true},
			"peer-B": {ID: "peer-B", Name: "peer-b", IPs: []netip.Addr{netip.MustParseAddr("100.70.0.3")}, Online: true},
		},
		lc: &local.Client{Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			c1, c2 := net.Pipe()
			m.mu.Lock()
			m.dialedConns = append(m.dialedConns, c2)
			m.mu.Unlock()
			select {
			case m.peerAConnEnd <- c2:
			default:
			}
			return c1, nil
		},
	}
	t.Cleanup(func() {
		m.mu.Lock()
		conns := append([]net.Conn(nil), m.dialedConns...)
		m.mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})

	b.mu.Lock()
	b.node = n
	b.allow = false
	b.mu.Unlock()
	m.node = n
	return m
}

func (m *clipMockNode) getShieldsUp() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.shieldsUp
}

func (m *clipMockNode) setState(state string) {
	m.mu.Lock()
	m.state = state
	m.mu.Unlock()
}

func (m *clipMockNode) setFailPrefs(fail bool) {
	m.mu.Lock()
	m.failPrefs = fail
	m.mu.Unlock()
}

func (m *clipMockNode) getPrefsCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.prefsCalls
}

func TestSetClipboardAccessSkipsPrefsWhenAlreadyOpen(t *testing.T) {
	ctx := context.Background()
	b := NewEmbedded(t.TempDir(), nil)
	n := attachClipMockNode(t, b, "Running")
	if err := b.SetClipboardAccess(ctx, true); err != nil {
		t.Fatal(err)
	}
	before := n.getPrefsCalls()
	if before == 0 {
		t.Fatal("expected initial EditPrefs")
	}
	if err := b.SetClipboardAccess(ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := n.getPrefsCalls(); got != before {
		t.Fatalf("repeat SetClipboardAccess EditPrefs = %d, want %d", got, before)
	}
	if err := b.SetClipboardAccess(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := b.SetClipboardAccess(ctx, true); err != nil {
		t.Fatal(err)
	}
	if n.getPrefsCalls() <= before {
		t.Fatal("re-enable did not confirm mesh prefs after clipboard access was closed")
	}
}

func TestDialClipboardUnblocksWhenContextEnds(t *testing.T) {
	ctx := context.Background()
	b := NewEmbedded(t.TempDir(), nil)
	m := attachClipMockNode(t, b, "Running")
	if err := b.SetClipboardAccess(ctx, true); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	m.node.dial = func(context.Context, string, string) (net.Conn, error) {
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}
	dialCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	_, _, err := b.DialClipboard(dialCtx, "peer-A")
	elapsed := time.Since(t0)
	close(release)
	if elapsed > time.Second {
		t.Fatalf("DialClipboard blocked for %s after the context ended", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DialClipboard err = %v, want deadline exceeded", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("dial was not started")
	}
}

func TestClipboardDesiredSurvivesDisconnectAndReconnect(t *testing.T) {
	ctx := context.Background()
	b := NewEmbedded(t.TempDir(), nil)
	n1 := attachClipMockNode(t, b, "Running")

	inboundPeer := make(chan Device, 4)
	b.SetClipboardCallbacks(func(peer Device, conn net.Conn) {
		inboundPeer <- peer
		_, _ = io.ReadAll(conn)
	}, nil)

	if err := b.SetClipboardAccess(ctx, true); err != nil {
		t.Fatalf("SetClipboardAccess(true): %v", err)
	}
	if n1.getShieldsUp() {
		t.Fatal("expected tsnet ShieldsUp=false after SetClipboardAccess(true)")
	}
	b.mu.Lock()
	allow1, desired1 := b.clipAllow, b.clipDesired
	b.mu.Unlock()
	if !allow1 || !desired1 {
		t.Fatalf("expected clipAllow=true clipDesired=true, got allow=%v desired=%v", allow1, desired1)
	}

	// Open both outbound and inbound clipboard connections on node 1.
	out1, _, err := b.DialClipboard(ctx, "peer-A")
	if err != nil {
		t.Fatalf("DialClipboard on node 1: %v", err)
	}
	defer out1.Close()
	r1, c1 := net.Pipe()
	defer c1.Close()
	in1Done := make(chan struct{})
	go func() {
		b.handleClipboardInbound(n1.node, netip.MustParseAddrPort("100.70.0.2:51001"), netip.AddrPortFrom(netip.MustParseAddr("100.70.0.1"), ClipboardPort), r1)
		close(in1Done)
	}()
	select {
	case <-inboundPeer:
	case <-time.After(2 * time.Second):
		t.Fatal("inbound clipboard conn on node 1 not accepted")
	}

	// Disconnect tears down node 1, closes old clipboard conns, resets clipAllow,
	// and preserves clipDesired.
	if err := b.Disconnect(ctx); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	select {
	case <-in1Done:
	case <-time.After(time.Second):
		t.Fatal("inbound clipboard conn survived Disconnect")
	}
	if _, err := out1.Write([]byte("x")); err == nil {
		t.Fatal("outbound clipboard conn survived Disconnect")
	}
	b.mu.Lock()
	allowAfterDisc, desiredAfterDisc, nodeAfterDisc := b.clipAllow, b.clipDesired, b.node
	b.mu.Unlock()
	if allowAfterDisc || !desiredAfterDisc || nodeAfterDisc != nil {
		t.Fatalf("after Disconnect: clipAllow=%v clipDesired=%v node=%v", allowAfterDisc, desiredAfterDisc, nodeAfterDisc)
	}

	// Reconnect brings up node 2 initially in NeedsLogin with ShieldsUp=true.
	n2 := attachClipMockNode(t, b, "NeedsLogin")
	st, err := b.Read(ctx)
	if err != nil {
		t.Fatalf("Read(NeedsLogin): %v", err)
	}
	if st.Running || !n2.getShieldsUp() {
		t.Fatalf("expected NeedsLogin to keep ShieldsUp=true: status=%+v shields=%v", st, n2.getShieldsUp())
	}
	b.mu.Lock()
	allowPreRun := b.clipAllow
	b.mu.Unlock()
	if allowPreRun {
		t.Fatal("clipAllow opened before node reached Running")
	}

	// Transition node 2 to Running, with a transient EditPrefs failure first:
	// Read must succeed, stay fail-closed, and keep clipDesired for retry.
	n2.setFailPrefs(true)
	n2.setState("Running")
	st, err = b.Read(ctx)
	if err != nil {
		t.Fatalf("Read(Running with transient prefs error): %v", err)
	}
	if !st.Running || !n2.getShieldsUp() {
		t.Fatalf("expected Running with ShieldsUp=true on prefs error: status=%+v shields=%v", st, n2.getShieldsUp())
	}
	b.mu.Lock()
	allowRetry, desiredRetry := b.clipAllow, b.clipDesired
	b.mu.Unlock()
	if allowRetry || !desiredRetry {
		t.Fatalf("expected clipAllow=false clipDesired=true after transient error, got allow=%v desired=%v", allowRetry, desiredRetry)
	}

	// Next Read succeeds and automatically restores ShieldsUp=false + clipAllow=true,
	// while Status.ShieldsUp remains true because local service forwarding is off.
	n2.setFailPrefs(false)
	st, err = b.Read(ctx)
	if err != nil {
		t.Fatalf("Read(Running restore): %v", err)
	}
	if !st.Running || !st.ShieldsUp {
		t.Fatalf("expected Running with local service Status.ShieldsUp=true: %+v", st)
	}
	if n2.getShieldsUp() {
		t.Fatal("expected tsnet ShieldsUp=false to be restored on reconnected node")
	}
	b.mu.Lock()
	allow2, desired2 := b.clipAllow, b.clipDesired
	b.mu.Unlock()
	if !allow2 || !desired2 {
		t.Fatalf("expected clipAllow=true clipDesired=true after reconnect, got allow=%v desired=%v", allow2, desired2)
	}

	// Subsequent Read when already restored must not issue redundant EditPrefs calls.
	callsBefore := n2.getPrefsCalls()
	if _, err := b.Read(ctx); err != nil {
		t.Fatalf("steady Read: %v", err)
	}
	if n2.getPrefsCalls() != callsBefore {
		t.Fatalf("redundant EditPrefs on steady Read: before=%d after=%d", callsBefore, n2.getPrefsCalls())
	}

	// Both outbound and inbound clipboard traffic work again on node 2.
	out2, _, err := b.DialClipboard(ctx, "peer-A")
	if err != nil {
		t.Fatalf("DialClipboard on reconnected node 2: %v", err)
	}
	_ = out2.Close()

	r2, c2 := net.Pipe()
	in2Done := make(chan struct{})
	go func() {
		b.handleClipboardInbound(n2.node, netip.MustParseAddrPort("100.70.0.2:51002"), netip.AddrPortFrom(netip.MustParseAddr("100.70.0.1"), ClipboardPort), r2)
		close(in2Done)
	}()
	select {
	case p := <-inboundPeer:
		if p.ID != "peer-A" {
			t.Fatalf("unexpected inbound peer on node 2: %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("inbound clipboard conn on reconnected node 2 not accepted")
	}
	_ = c2.Close()
	<-in2Done
}

func TestClipboardDisableClearsDesiredAcrossReconnect(t *testing.T) {
	t.Run("while_connected", func(t *testing.T) {
		ctx := context.Background()
		b := NewEmbedded(t.TempDir(), nil)
		n1 := attachClipMockNode(t, b, "Running")

		if err := b.SetClipboardAccess(ctx, true); err != nil {
			t.Fatalf("SetClipboardAccess(true): %v", err)
		}
		out1, _, err := b.DialClipboard(ctx, "peer-A")
		if err != nil {
			t.Fatalf("DialClipboard: %v", err)
		}
		defer out1.Close()

		if err := b.SetClipboardAccess(ctx, false); err != nil {
			t.Fatalf("SetClipboardAccess(false): %v", err)
		}
		if _, err := out1.Write([]byte("x")); err == nil {
			t.Fatal("active clipboard conn survived SetClipboardAccess(false)")
		}
		if !n1.getShieldsUp() {
			t.Fatal("expected tsnet ShieldsUp=true after SetClipboardAccess(false) when b.allow==false")
		}
		b.mu.Lock()
		allow, desired := b.clipAllow, b.clipDesired
		b.mu.Unlock()
		if allow || desired {
			t.Fatalf("expected clipAllow=false clipDesired=false, got allow=%v desired=%v", allow, desired)
		}

		// Disconnect + reconnect must keep ShieldsUp=true and clipAllow=false.
		if err := b.Disconnect(ctx); err != nil {
			t.Fatal(err)
		}
		n2 := attachClipMockNode(t, b, "Running")
		if _, err := b.Read(ctx); err != nil {
			t.Fatal(err)
		}
		if !n2.getShieldsUp() || n2.getPrefsCalls() != 0 {
			t.Fatalf("expected reconnected node to keep ShieldsUp=true without EditPrefs, shields=%v calls=%d", n2.getShieldsUp(), n2.getPrefsCalls())
		}
		b.mu.Lock()
		allow2, desired2 := b.clipAllow, b.clipDesired
		b.mu.Unlock()
		if allow2 || desired2 {
			t.Fatalf("expected clipAllow=false clipDesired=false after reconnect, got allow=%v desired=%v", allow2, desired2)
		}
		if _, _, err := b.DialClipboard(ctx, "peer-A"); err == nil {
			t.Fatal("DialClipboard succeeded after clipboard disabled")
		}
	})

	t.Run("while_disconnected", func(t *testing.T) {
		ctx := context.Background()
		b := NewEmbedded(t.TempDir(), nil)
		attachClipMockNode(t, b, "Running")
		if err := b.SetClipboardAccess(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := b.Disconnect(ctx); err != nil {
			t.Fatal(err)
		}
		if err := b.SetClipboardAccess(ctx, false); err != nil {
			t.Fatalf("SetClipboardAccess(false) while disconnected: %v", err)
		}
		n2 := attachClipMockNode(t, b, "Running")
		if _, err := b.Read(ctx); err != nil {
			t.Fatal(err)
		}
		if !n2.getShieldsUp() {
			t.Fatal("reconnect dropped ShieldsUp after SetClipboardAccess(false) while disconnected")
		}
		b.mu.Lock()
		allow, desired := b.clipAllow, b.clipDesired
		b.mu.Unlock()
		if allow || desired {
			t.Fatalf("expected clipAllow=false clipDesired=false, got allow=%v desired=%v", allow, desired)
		}
	})

	t.Run("preserves_shields_down_when_local_services_allowed", func(t *testing.T) {
		ctx := context.Background()
		b := NewEmbedded(t.TempDir(), nil)
		n1 := attachClipMockNode(t, b, "Running")
		b.policy.Services = []Service{{Protocol: "tcp", Port: 22}}
		if err := b.SetIncoming(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := b.SetClipboardAccess(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := b.SetClipboardAccess(ctx, false); err != nil {
			t.Fatal(err)
		}
		if n1.getShieldsUp() {
			t.Fatal("SetClipboardAccess(false) raised ShieldsUp while local service forwarding was still enabled")
		}
		b.mu.Lock()
		allow, clipAllow, clipDesired := b.allow, b.clipAllow, b.clipDesired
		b.mu.Unlock()
		if !allow || clipAllow || clipDesired {
			t.Fatalf("unexpected state: allow=%v clipAllow=%v clipDesired=%v", allow, clipAllow, clipDesired)
		}
	})
}

func TestClipboardAccessWhileDisconnectedFailsClosed(t *testing.T) {
	ctx := context.Background()
	b := NewEmbedded(t.TempDir(), nil)
	if err := b.SetClipboardAccess(ctx, true); err == nil {
		t.Fatal("expected error calling SetClipboardAccess(true) without node")
	}
	b.mu.Lock()
	desired := b.clipDesired
	b.mu.Unlock()
	if desired {
		t.Fatal("failed SetClipboardAccess(true) while disconnected set clipDesired=true")
	}

	n := attachClipMockNode(t, b, "NeedsLogin")
	if err := b.SetClipboardAccess(ctx, true); err == nil {
		t.Fatal("expected error calling SetClipboardAccess(true) while NeedsLogin")
	}
	b.mu.Lock()
	desired = b.clipDesired
	b.mu.Unlock()
	if desired {
		t.Fatal("failed SetClipboardAccess(true) while NeedsLogin set clipDesired=true")
	}

	n.setState("Running")
	if _, err := b.Read(ctx); err != nil {
		t.Fatal(err)
	}
	if !n.getShieldsUp() {
		t.Fatal("ShieldsUp dropped despite never confirming clipboard access")
	}
	b.mu.Lock()
	allow := b.clipAllow
	b.mu.Unlock()
	if allow {
		t.Fatal("clipAllow opened despite failed SetClipboardAccess(true)")
	}
}

type clipHealEmbedded struct {
	*Embedded
	t       *testing.T
	mu      sync.Mutex
	current *clipMockNode
}

func (b *clipHealEmbedded) Connect(ctx context.Context) (string, error) {
	if err := b.Disconnect(ctx); err != nil {
		return "", err
	}
	m := attachClipMockNode(b.t, b.Embedded, "Running")
	b.mu.Lock()
	b.current = m
	b.mu.Unlock()
	_, err := b.Read(ctx)
	return "", err
}

func (b *clipHealEmbedded) HandleNetworkChange(ctx context.Context, change NetworkChange) (bool, error) {
	if change.Reason == "network_lost" {
		return false, nil
	}
	_, err := b.Connect(ctx)
	return err == nil, err
}

func (b *clipHealEmbedded) latestNode() *clipMockNode {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.current
}

func TestClipboardReconnectThroughControllerAndHandleNetworkChange(t *testing.T) {
	t.Run("controller_network_rebind", func(t *testing.T) {
		dir := t.TempDir()
		be := &clipHealEmbedded{Embedded: NewEmbedded(filepath.Join(dir, "tailnet"), nil), t: t}
		c := New(be, filepath.Join(dir, "mesh.json"), nil)
		c.healDebounce = 15 * time.Millisecond
		t.Cleanup(func() {
			_ = c.Shutdown()
			_ = be.Disconnect(context.Background())
		})

		c.Do("connect")
		if s := waitIdle(t, c); !s.Status.Running {
			t.Fatalf("connect failed: %+v", s)
		}
		firstNode := be.latestNode()
		if err := be.SetClipboardAccess(context.Background(), true); err != nil {
			t.Fatalf("SetClipboardAccess(true): %v", err)
		}
		if firstNode.getShieldsUp() {
			t.Fatal("first node ShieldsUp not lowered")
		}

		c.NotifyNetworkChange(NetworkChange{Reason: "link_changed", ForceRebind: true})
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cur := be.latestNode(); cur != nil && cur != firstNode && !c.Snapshot().Busy {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		secondNode := be.latestNode()
		if secondNode == nil || secondNode == firstNode {
			t.Fatal("network heal did not reconnect to a new node")
		}
		snap := waitIdle(t, c)
		if !snap.Status.Running || !snap.Status.ShieldsUp {
			t.Fatalf("expected Running with local-service Status.ShieldsUp=true after heal: %+v", snap)
		}
		if secondNode.getShieldsUp() {
			t.Fatal("reconnected node kept tsnet ShieldsUp=true instead of restoring clipboard access")
		}
		be.mu.Lock()
		clipAllow, clipDesired := be.clipAllow, be.clipDesired
		be.mu.Unlock()
		if !clipAllow || !clipDesired {
			t.Fatalf("expected clipAllow=true clipDesired=true after heal, got allow=%v desired=%v", clipAllow, clipDesired)
		}
	})

	t.Run("healthy_network_change_heals_clipboard", func(t *testing.T) {
		ctx := context.Background()
		b := NewEmbedded(t.TempDir(), nil)
		n := attachClipMockNode(t, b, "Running")
		b.mu.Lock()
		b.clipDesired = true
		b.clipAllow = false
		b.mu.Unlock()

		rebound, err := b.HandleNetworkChange(ctx, NetworkChange{Reason: "link_changed"})
		if err != nil || rebound {
			t.Fatalf("expected non-rebind healthy heal, got rebound=%v err=%v", rebound, err)
		}
		if n.getShieldsUp() {
			t.Fatal("expected HandleNetworkChange healthy path to restore ShieldsUp=false")
		}
		b.mu.Lock()
		clipAllow := b.clipAllow
		b.mu.Unlock()
		if !clipAllow {
			t.Fatal("expected HandleNetworkChange healthy path to restore clipAllow=true")
		}
	})
}

func TestClipboardBlockDeviceNowAndSetDeviceBlockedRevokePeer(t *testing.T) {
	ctx := context.Background()
	b := NewEmbedded(t.TempDir(), nil)
	n := attachClipMockNode(t, b, "Running")
	if err := b.SetClipboardAccess(ctx, true); err != nil {
		t.Fatal(err)
	}

	gotPeer := make(chan Device, 4)
	revoked := make(chan string, 4)
	b.SetClipboardCallbacks(func(peer Device, conn net.Conn) {
		gotPeer <- peer
		_, _ = io.ReadAll(conn)
	}, func(deviceID string) {
		revoked <- deviceID
	})

	// Open inbound + outbound for peer-A and outbound for peer-B.
	outA, _, err := b.DialClipboard(ctx, "peer-A")
	if err != nil {
		t.Fatalf("DialClipboard peer-A: %v", err)
	}
	defer outA.Close()
	outB, _, err := b.DialClipboard(ctx, "peer-B")
	if err != nil {
		t.Fatalf("DialClipboard peer-B: %v", err)
	}
	defer outB.Close()

	inARemote, inAClient := net.Pipe()
	defer inAClient.Close()
	inADone := make(chan struct{})
	go func() {
		b.handleClipboardInbound(n.node, netip.MustParseAddrPort("100.70.0.2:52001"), netip.AddrPortFrom(netip.MustParseAddr("100.70.0.1"), ClipboardPort), inARemote)
		close(inADone)
	}()
	select {
	case p := <-gotPeer:
		if p.ID != "peer-A" {
			t.Fatalf("unexpected inbound peer: %+v", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("peer-A inbound handler not invoked")
	}

	b.BlockDeviceNow("peer-A")
	select {
	case id := <-revoked:
		if id != "peer-A" {
			t.Fatalf("unexpected revoked id: %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("onRevoke not called for BlockDeviceNow(peer-A)")
	}
	select {
	case <-inADone:
	case <-time.After(time.Second):
		t.Fatal("peer-A inbound conn survived BlockDeviceNow")
	}
	if _, err := outA.Write([]byte("ping")); err == nil {
		t.Fatal("peer-A outbound conn survived BlockDeviceNow")
	}
	if _, _, err := b.DialClipboard(ctx, "peer-A"); err == nil {
		t.Fatal("DialClipboard allowed blocked peer-A")
	}
	inA2Remote, inA2Client := net.Pipe()
	defer inA2Client.Close()
	go b.handleClipboardInbound(n.node, netip.MustParseAddrPort("100.70.0.2:52002"), netip.AddrPortFrom(netip.MustParseAddr("100.70.0.1"), ClipboardPort), inA2Remote)
	_ = inA2Client.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := inA2Client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("blocked peer-A inbound conn was not rejected: %v", err)
	}

	// peer-B stays open and clipboard remains enabled.
	b.mu.Lock()
	stillAllow, stillDesired, remainingConns := b.clipAllow, b.clipDesired, len(b.clipConns)
	b.mu.Unlock()
	if !stillAllow || !stillDesired || remainingConns != 1 {
		t.Fatalf("unexpected state after blocking peer-A: allow=%v desired=%v conns=%d", stillAllow, stillDesired, remainingConns)
	}

	// SetDeviceBlocked(ctx, "peer-B", true) also closes peer-B conn and invokes onRevoke.
	if err := b.SetDeviceBlocked(ctx, "peer-B", true); err != nil {
		t.Fatalf("SetDeviceBlocked(peer-B, true): %v", err)
	}
	select {
	case id := <-revoked:
		if id != "peer-B" {
			t.Fatalf("unexpected revoked id: %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("onRevoke not called for SetDeviceBlocked(peer-B, true)")
	}
	if _, err := outB.Write([]byte("ping")); err == nil {
		t.Fatal("peer-B outbound conn survived SetDeviceBlocked")
	}
}

func TestPendingClipboardGrantAndRestoreCannotOverrideDisable(t *testing.T) {
	for _, mode := range []string{"grant", "restore"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			b := NewEmbedded(t.TempDir(), nil)
			n := attachClipMockNode(t, b, "Running")

			entered, release := make(chan struct{}), make(chan struct{})
			var blockedOnce atomic.Bool
			n.mu.Lock()
			n.onPrefs = func(p ipn.MaskedPrefs) {
				if !p.ShieldsUp && blockedOnce.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
			}
			n.mu.Unlock()

			done := make(chan error, 1)
			if mode == "grant" {
				go func() {
					done <- b.SetClipboardAccess(ctx, true)
				}()
			} else {
				b.mu.Lock()
				b.clipDesired = true
				b.clipAllow = false
				b.mu.Unlock()
				go func() {
					_, err := b.Read(ctx)
					done <- err
				}()
			}

			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("EditPrefs(ShieldsUp=false) did not start")
			}

			if err := b.SetClipboardAccess(ctx, false); err != nil {
				t.Fatalf("SetClipboardAccess(false): %v", err)
			}
			close(release)

			err := <-done
			if mode == "grant" && err == nil {
				t.Fatal("stale SetClipboardAccess(true) reported success after disable")
			}
			b.mu.Lock()
			allow, desired := b.clipAllow, b.clipDesired
			b.mu.Unlock()
			if allow || desired {
				t.Fatalf("stale %s reopened clipboard after disable: allow=%v desired=%v", mode, allow, desired)
			}
			if !n.getShieldsUp() {
				t.Fatalf("stale %s left tsnet ShieldsUp=false after disable", mode)
			}
		})
	}
}

func TestClipboardGrantAndRestoreRacingWithSetIncomingFalseKeepsShieldsDown(t *testing.T) {
	for _, mode := range []string{"grant", "restore"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			b := NewEmbedded(t.TempDir(), nil)
			n := attachClipMockNode(t, b, "Running")
			b.policy.Services = []Service{{Protocol: "tcp", Port: 22}}
			if err := b.SetIncoming(ctx, true); err != nil {
				t.Fatalf("SetIncoming(true): %v", err)
			}

			applied, release := make(chan struct{}), make(chan struct{})
			var pausedOnce atomic.Bool
			n.mu.Lock()
			n.afterPrefs = func(p ipn.MaskedPrefs) {
				if !p.ShieldsUp && pausedOnce.CompareAndSwap(false, true) {
					close(applied)
					<-release
				}
			}
			n.mu.Unlock()

			done := make(chan error, 1)
			if mode == "grant" {
				go func() {
					done <- b.SetClipboardAccess(ctx, true)
				}()
			} else {
				b.mu.Lock()
				b.clipDesired = true
				b.clipAllow = false
				b.mu.Unlock()
				go func() {
					_, err := b.Read(ctx)
					done <- err
				}()
			}

			select {
			case <-applied:
			case <-time.After(2 * time.Second):
				t.Fatal("initial EditPrefs(ShieldsUp=false) did not apply")
			}

			// SetIncoming(false) runs while clipAllow is still false and sets tsnet ShieldsUp=true.
			if err := b.SetIncoming(ctx, false); err != nil {
				t.Fatalf("SetIncoming(false): %v", err)
			}
			if !n.getShieldsUp() {
				t.Fatal("expected SetIncoming(false) to raise tsnet ShieldsUp=true while clipAllow was still false")
			}

			close(release)
			if err := <-done; err != nil {
				t.Fatalf("%s failed unexpectedly: %v", mode, err)
			}

			b.mu.Lock()
			allow, clipAllow, clipDesired := b.allow, b.clipAllow, b.clipDesired
			b.mu.Unlock()
			if allow || !clipAllow || !clipDesired {
				t.Fatalf("unexpected state after %s race: allow=%v clipAllow=%v clipDesired=%v", mode, allow, clipAllow, clipDesired)
			}
			if n.getShieldsUp() {
				t.Fatalf("%s race left tsnet ShieldsUp=true while clipAllow=true", mode)
			}
		})
	}

	for _, mode := range []string{"grant", "restore"} {
		t.Run(mode+"_reconfirm_failure_fails_closed", func(t *testing.T) {
			ctx := context.Background()
			b := NewEmbedded(t.TempDir(), nil)
			n := attachClipMockNode(t, b, "Running")
			b.policy.Services = []Service{{Protocol: "tcp", Port: 22}}
			if err := b.SetIncoming(ctx, true); err != nil {
				t.Fatalf("SetIncoming(true): %v", err)
			}

			applied, release := make(chan struct{}), make(chan struct{})
			var pausedOnce atomic.Bool
			n.mu.Lock()
			n.afterPrefs = func(p ipn.MaskedPrefs) {
				if !p.ShieldsUp && pausedOnce.CompareAndSwap(false, true) {
					close(applied)
					<-release
				}
			}
			n.mu.Unlock()

			done := make(chan error, 1)
			if mode == "grant" {
				go func() {
					done <- b.SetClipboardAccess(ctx, true)
				}()
			} else {
				b.mu.Lock()
				b.clipDesired = true
				b.clipAllow = false
				b.mu.Unlock()
				go func() {
					_, err := b.Read(ctx)
					done <- err
				}()
			}

			select {
			case <-applied:
			case <-time.After(2 * time.Second):
				t.Fatal("initial EditPrefs(ShieldsUp=false) did not apply")
			}

			if err := b.SetIncoming(ctx, false); err != nil {
				t.Fatalf("SetIncoming(false): %v", err)
			}
			// Make re-confirm EditPrefs fail transiently.
			n.setFailPrefs(true)
			close(release)

			err := <-done
			if mode == "grant" && err == nil {
				t.Fatal("expected SetClipboardAccess(true) error when reconfirm EditPrefs fails")
			}

			b.mu.Lock()
			clipAllow, clipDesired := b.clipAllow, b.clipDesired
			b.mu.Unlock()
			if clipAllow {
				t.Fatalf("%s left clipAllow=true despite failed reconfirm EditPrefs", mode)
			}
			if !n.getShieldsUp() {
				t.Fatalf("%s failed reconfirm left tsnet ShieldsUp=false", mode)
			}
			if mode == "grant" && clipDesired {
				t.Fatal("failed SetClipboardAccess(true) reconfirm did not roll back clipDesired")
			}
			if mode == "restore" {
				if !clipDesired {
					t.Fatal("failed restoreClipboardAccess reconfirm cleared clipDesired")
				}
				// Once prefs recover, next Read heals cleanly.
				n.setFailPrefs(false)
				if _, err := b.Read(ctx); err != nil {
					t.Fatalf("healing Read: %v", err)
				}
				b.mu.Lock()
				healedAllow := b.clipAllow
				b.mu.Unlock()
				if !healedAllow || n.getShieldsUp() {
					t.Fatalf("subsequent Read did not heal clipboard: clipAllow=%v shieldsUp=%v", healedAllow, n.getShieldsUp())
				}
			}
		})
	}

	t.Run("symmetric_incoming_grant_racing_clipboard_disable", func(t *testing.T) {
		ctx := context.Background()
		b := NewEmbedded(t.TempDir(), nil)
		n := attachClipMockNode(t, b, "Running")
		b.policy.Services = []Service{{Protocol: "tcp", Port: 22}}
		if err := b.SetClipboardAccess(ctx, true); err != nil {
			t.Fatalf("SetClipboardAccess(true): %v", err)
		}

		applied, release := make(chan struct{}), make(chan struct{})
		var pausedOnce atomic.Bool
		n.mu.Lock()
		n.afterPrefs = func(p ipn.MaskedPrefs) {
			if !p.ShieldsUp && pausedOnce.CompareAndSwap(false, true) {
				close(applied)
				<-release
			}
		}
		n.mu.Unlock()

		done := make(chan error, 1)
		go func() {
			done <- b.SetIncoming(ctx, true)
		}()

		select {
		case <-applied:
		case <-time.After(2 * time.Second):
			t.Fatal("SetIncoming(true) EditPrefs(ShieldsUp=false) did not apply")
		}

		if err := b.SetClipboardAccess(ctx, false); err != nil {
			t.Fatalf("SetClipboardAccess(false): %v", err)
		}
		if !n.getShieldsUp() {
			t.Fatal("expected SetClipboardAccess(false) to raise tsnet ShieldsUp=true while b.allow was still false")
		}

		close(release)
		if err := <-done; err != nil {
			t.Fatalf("SetIncoming(true) failed: %v", err)
		}

		b.mu.Lock()
		allow, clipAllow, clipDesired := b.allow, b.clipAllow, b.clipDesired
		b.mu.Unlock()
		if !allow || clipAllow || clipDesired {
			t.Fatalf("unexpected state: allow=%v clipAllow=%v clipDesired=%v", allow, clipAllow, clipDesired)
		}
		if n.getShieldsUp() {
			t.Fatal("SetIncoming(true) racing SetClipboardAccess(false) left tsnet ShieldsUp=true while b.allow=true")
		}
	})
}
