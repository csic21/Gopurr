package clipboard

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"gopurr/internal/mesh"
)

type fakeMeshHub struct {
	mu    sync.Mutex
	nodes map[string]*fakeMeshTransport
}

func newFakeMeshHub() *fakeMeshHub {
	return &fakeMeshHub{nodes: map[string]*fakeMeshTransport{}}
}

type fakeMeshTransport struct {
	hub     *fakeMeshHub
	self    mesh.Device
	running bool
	allow   bool
	blocked map[string]bool
	onConn  func(mesh.Device, net.Conn)
	onRev   func(string)
}

func (h *fakeMeshHub) add(id, name string) *fakeMeshTransport {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := &fakeMeshTransport{
		hub:     h,
		self:    mesh.Device{ID: id, Name: name, Online: true},
		running: true,
		blocked: map[string]bool{},
	}
	h.nodes[id] = t
	return t
}

func (t *fakeMeshTransport) SetClipboardCallbacks(onConn func(mesh.Device, net.Conn), onRevoke func(string)) {
	t.hub.mu.Lock()
	t.onConn = onConn
	t.onRev = onRevoke
	t.hub.mu.Unlock()
}

func (t *fakeMeshTransport) SetClipboardAccess(_ context.Context, allow bool) error {
	t.hub.mu.Lock()
	defer t.hub.mu.Unlock()
	if allow && !t.running {
		return errors.New("mesh stopped")
	}
	t.allow = allow
	return nil
}

func (t *fakeMeshTransport) DialClipboard(_ context.Context, deviceID string) (net.Conn, mesh.Device, error) {
	t.hub.mu.Lock()
	if !t.running || !t.allow || t.blocked[deviceID] {
		t.hub.mu.Unlock()
		return nil, mesh.Device{}, errors.New("clipboard dial blocked")
	}
	peer := t.hub.nodes[deviceID]
	if peer == nil || !peer.running || !peer.allow || peer.blocked[t.self.ID] || peer.onConn == nil {
		t.hub.mu.Unlock()
		return nil, mesh.Device{}, errors.New("peer unavailable")
	}
	handler := peer.onConn
	self := t.self
	peerDev := peer.self
	t.hub.mu.Unlock()

	c1, c2 := net.Pipe()
	go handler(self, c2)
	return c1, peerDev, nil
}

func (t *fakeMeshTransport) ClipboardPeers() (mesh.Device, []mesh.Device, bool, []string) {
	t.hub.mu.Lock()
	defer t.hub.mu.Unlock()
	var peers []mesh.Device
	for id, n := range t.hub.nodes {
		if id != t.self.ID {
			d := n.self
			d.Online = n.running
			peers = append(peers, d)
		}
	}
	var blocked []string
	for id, b := range t.blocked {
		if b {
			blocked = append(blocked, id)
		}
	}
	return t.self, peers, t.running, blocked
}

func (t *fakeMeshTransport) block(id string) {
	t.hub.mu.Lock()
	t.blocked[id] = true
	rev := t.onRev
	t.hub.mu.Unlock()
	if rev != nil {
		rev(id)
	}
}

func TestPairingFlowSASAndWrongCodeLockout(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "MacBook")
	trB := hub.add("dev-B", "Phone")

	svcA := New(t.TempDir(), trA, noopSystem{}, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, noopSystem{}, nil)
	defer svcB.Close()

	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	// Wrong code 3 times triggers lockout on host
	pv, err := svcA.StartPairing()
	if err != nil || pv.Code == "" {
		t.Fatalf("StartPairing: %+v %v", pv, err)
	}
	badCode := "000000"
	if pv.Code == badCode {
		badCode = "999999"
	}
	for i := 0; i < PairingMaxFailures; i++ {
		if _, err := svcB.JoinPairing(context.Background(), "dev-A", badCode); err == nil {
			t.Fatalf("accepted wrong pairing code on attempt %d", i+1)
		}
	}
	lockDeadline := time.Now().Add(time.Second)
	for time.Now().Before(lockDeadline) {
		if st := svcA.Status(); st.Pairing != nil && !st.Pairing.LockedTill.IsZero() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := svcA.StartPairing(); err == nil {
		t.Fatal("expected lockout after 3 wrong pairing attempts")
	}

	// Clear lockout clock for happy-path SAS test
	svcA.mu.Lock()
	svcA.pairLockTill = time.Time{}
	svcA.mu.Unlock()

	pv, err = svcA.StartPairing()
	if err != nil {
		t.Fatal(err)
	}
	jv, err := svcB.JoinPairing(context.Background(), "dev-A", pv.Code)
	if err != nil {
		t.Fatalf("JoinPairing: %v", err)
	}
	stA := svcA.Status()
	if stA.Pairing == nil || stA.Pairing.State != "confirming" || stA.Pairing.SAS == "" || stA.Pairing.SAS != jv.SAS {
		t.Fatalf("SAS mismatch: A=%+v B=%+v", stA.Pairing, jv)
	}

	if err := svcA.ConfirmPairing(); err != nil {
		t.Fatal(err)
	}
	if err := svcB.ConfirmPairing(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		aPeers := svcA.Status().Peers
		bPeers := svcB.Status().Peers
		if len(aPeers) == 1 && len(bPeers) == 1 {
			if aPeers[0].DeviceID != "dev-B" || bPeers[0].DeviceID != "dev-A" {
				t.Fatalf("unexpected paired IDs: %+v %+v", aPeers, bPeers)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("pairing did not persist trusted peers on both sides")
}

func waitPairedPeers(t *testing.T, svcA, svcB *Service) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		aPeers := svcA.Status().Peers
		bPeers := svcB.Status().Peers
		if len(aPeers) == 1 && len(bPeers) == 1 && aPeers[0].DeviceID == "dev-B" && bPeers[0].DeviceID == "dev-A" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pairing did not persist on both sides: A=%+v B=%+v", svcA.Status().Peers, svcB.Status().Peers)
}

func TestPairingConfirmOrderingAndConcurrency(t *testing.T) {
	// 1. Joiner confirms first, pauses 20ms so host's watchPairingConfirm returns, then Host confirms.
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "MacBook")
	trB := hub.add("dev-B", "Phone")
	svcA := New(t.TempDir(), trA, noopSystem{}, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, noopSystem{}, nil)
	defer svcB.Close()
	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	pv, err := svcA.StartPairing()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcB.JoinPairing(context.Background(), "dev-A", pv.Code); err != nil {
		t.Fatal(err)
	}
	if err := svcB.ConfirmPairing(); err != nil {
		t.Fatalf("joiner confirm failed: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := svcA.ConfirmPairing(); err != nil {
		t.Fatalf("host confirm after delay failed: %v", err)
	}
	waitPairedPeers(t, svcA, svcB)

	// 2. Host and Joiner confirm concurrently in parallel goroutines across 10 runs.
	for i := 0; i < 10; i++ {
		if err := svcA.RemovePeer("dev-B"); err != nil {
			t.Fatal(err)
		}
		if err := svcB.RemovePeer("dev-A"); err != nil {
			t.Fatal(err)
		}
		pv, err := svcA.StartPairing()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svcB.JoinPairing(context.Background(), "dev-A", pv.Code); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			errs <- svcA.ConfirmPairing()
		}()
		go func() {
			defer wg.Done()
			errs <- svcB.ConfirmPairing()
		}()
		wg.Wait()
		close(errs)
		for cerr := range errs {
			if cerr != nil {
				t.Fatalf("iter %d concurrent confirm failed: %v", i, cerr)
			}
		}
		waitPairedPeers(t, svcA, svcB)
	}
}
