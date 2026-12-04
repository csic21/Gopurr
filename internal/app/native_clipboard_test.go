package app

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"gopurr/internal/clipboard"
	"gopurr/internal/mesh"
)

type testClipTransport struct {
	mu      sync.Mutex
	self    mesh.Device
	peers   []mesh.Device
	running bool
	allow   bool
	onConn  func(mesh.Device, net.Conn)
	dialFn  func(string) (net.Conn, mesh.Device, error)
}

func (t *testClipTransport) SetClipboardCallbacks(onConn func(mesh.Device, net.Conn), _ func(string)) {
	t.mu.Lock()
	t.onConn = onConn
	t.mu.Unlock()
}
func (t *testClipTransport) SetClipboardAccess(_ context.Context, allow bool) error {
	t.mu.Lock()
	t.allow = allow
	t.mu.Unlock()
	return nil
}
func (t *testClipTransport) DialClipboard(_ context.Context, deviceID string) (net.Conn, mesh.Device, error) {
	t.mu.Lock()
	fn := t.dialFn
	t.mu.Unlock()
	if fn != nil {
		return fn(deviceID)
	}
	return nil, mesh.Device{}, context.Canceled
}
func (t *testClipTransport) ClipboardPeers() (mesh.Device, []mesh.Device, bool, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.self, t.peers, t.running, nil
}

type testSysClipboard struct {
	mu    sync.Mutex
	read  clipboard.Payload
	wrote []clipboard.Payload
}

func (s *testSysClipboard) SupportsAutoWatch() bool             { return true }
func (s *testSysClipboard) Watch(context.Context, func())       {}
func (s *testSysClipboard) Read() (clipboard.Payload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.read
	cp.Data = append([]byte(nil), s.read.Data...)
	return cp, nil
}
func (s *testSysClipboard) Write(p clipboard.Payload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := p
	cp.Data = append([]byte(nil), p.Data...)
	s.wrote = append(s.wrote, cp)
	return nil
}

func TestNativeClipboardDispatchAndSnapshot(t *testing.T) {
	nativeDispatchFixture(t)
	trA := &testClipTransport{
		self:    mesh.Device{ID: "dev-A", Name: "Desktop", Online: true},
		peers:   []mesh.Device{{ID: "dev-B", Name: "Phone", Online: true}},
		running: true,
	}
	trB := &testClipTransport{
		self:    mesh.Device{ID: "dev-B", Name: "Phone", Online: true},
		peers:   []mesh.Device{{ID: "dev-A", Name: "Desktop", Online: true}},
		running: true,
	}
	trA.dialFn = func(id string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trB.onConn(trA.self, c2)
		return c1, trB.self, nil
	}
	trB.dialFn = func(id string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trA.onConn(trB.self, c2)
		return c1, trA.self, nil
	}

	sysA := &testSysClipboard{read: clipboard.Payload{Kind: clipboard.KindText, MIME: clipboard.MIMEText, Data: []byte("desktop-secret")}}
	sysB := &testSysClipboard{}
	svcA := clipboard.New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := clipboard.New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()

	a := &App{dir: t.TempDir()}
	a.clipboard = svcA

	st := nativeInvoke(t, a, "desktop.clipboard.status", map[string]any{}).(clipboard.Status)
	if st.Enabled {
		t.Fatal("expected clipboard disabled by default")
	}

	st = nativeInvoke(t, a, "desktop.clipboard.enable", map[string]any{"enabled": true, "autoSend": false}).(clipboard.Status)
	if !st.Enabled || st.AutoSend {
		t.Fatalf("unexpected status after enable: %+v", st)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	pairRes := nativeInvoke(t, a, "desktop.clipboard.pair.start", map[string]any{}).(map[string]any)
	pv := pairRes["pairing"].(clipboard.PairingView)
	if _, err := svcB.JoinPairing(context.Background(), "dev-A", pv.Code); err != nil {
		t.Fatal(err)
	}
	st = nativeInvoke(t, a, "desktop.clipboard.pair.confirm", map[string]any{}).(clipboard.Status)
	_ = st
	if err := svcB.ConfirmPairing(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := nativeInvoke(t, a, "desktop.clipboard.status", map[string]any{}).(clipboard.Status)
		if len(cur.Peers) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	_ = nativeInvoke(t, a, "desktop.clipboard.send", map[string]any{})
	if len(sysB.wrote) != 1 || string(sysB.wrote[0].Data) != "desktop-secret" {
		t.Fatalf("peer B did not receive desktop text: %+v", sysB.wrote)
	}

	snap := nativeInvoke(t, a, "desktop.snapshot", map[string]any{"page": "mesh"}).(map[string]any)
	if snap["clipboard"] == nil {
		t.Fatal("mesh snapshot missing clipboard status")
	}

	_ = nativeInvoke(t, a, "desktop.clipboard.peer.update", map[string]any{"deviceId": "dev-B", "allowSend": false})
	_ = nativeInvoke(t, a, "desktop.clipboard.peer.remove", map[string]any{"deviceId": "dev-B"})
	if cur := nativeInvoke(t, a, "desktop.clipboard.status", map[string]any{}).(clipboard.Status); len(cur.Peers) != 0 {
		t.Fatalf("peer not removed: %+v", cur.Peers)
	}
}
