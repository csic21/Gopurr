package mesh

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakeBackend struct {
	mu                        sync.Mutex
	status                    Status
	err, socketErr, switchErr error
	calls                     []string
}

func (b *fakeBackend) Read(context.Context) (Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status, b.err
}
func (b *fakeBackend) Connect(context.Context) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "connect")
	b.status.Running = true
	b.status.ShieldsUp = true
	return "", nil
}
func (b *fakeBackend) SetIncoming(_ context.Context, allow bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, map[bool]string{true: "allow", false: "block"}[allow])
	if b.switchErr == nil {
		b.status.ShieldsUp = !allow
	}
	return b.switchErr
}
func (b *fakeBackend) Disconnect(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, "disconnect")
	if b.switchErr != nil {
		return b.switchErr
	}
	b.status.Running = false
	return nil
}
func (b *fakeBackend) Accesses(context.Context) (Observation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Observation{}, b.socketErr
}
func waitIdle(t *testing.T, c *Controller) Snapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s := c.Snapshot()
		if !s.Busy {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("controller did not finish")
	return Snapshot{}
}

func TestManagedStartupClosesAccessAndPersistsPrivately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.json")
	b := &fakeBackend{status: Status{Installed: true, Official: true, Running: true, ShieldsKnown: true, ShieldsUp: true}}
	c := New(b, path, nil)
	c.Do("allow")
	if s := waitIdle(t, c); s.Status.ShieldsUp || !s.Managed {
		t.Fatalf("allow failed: %+v", s)
	}
	assertPrivateMeshFile(t, path)
	// Simulate an unclean exit: the next instance always starts protected.
	next := New(b, path, nil)
	next.Start()
	s := waitIdle(t, next)
	if !s.Status.ShieldsUp {
		t.Fatal("previous session's open access survived restart")
	}
	if err := next.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if err := c.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestReadFailureNeverClaimsProtectionAndMonitorFailureIsVisible(t *testing.T) {
	b := &fakeBackend{status: Status{Installed: true, Official: true, Running: true, ShieldsKnown: true, ShieldsUp: true}}
	c := New(b, "", nil)
	c.Refresh()
	waitIdle(t, c)
	b.mu.Lock()
	b.err = errors.New("service unavailable")
	b.mu.Unlock()
	c.Refresh()
	s := waitIdle(t, c)
	if s.Status.ShieldsKnown || s.Error == "" {
		t.Fatal("stale protection presented as current")
	}
	b.mu.Lock()
	b.err = nil
	b.socketErr = errors.New("cannot monitor")
	b.mu.Unlock()
	c.Refresh()
	s = waitIdle(t, c)
	if s.MonitorError == "" {
		t.Fatal("monitor failure presented as zero visits")
	}
	if err := c.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestFailedShutdownProtectionCanBeRetried(t *testing.T) {
	b := &fakeBackend{status: Status{Installed: true, Official: true, Running: true, ShieldsKnown: true}, switchErr: errors.New("permission denied")}
	c := New(b, "", nil)
	c.Do("block")
	waitIdle(t, c)
	if err := c.Shutdown(); err == nil {
		t.Fatal("quit despite inability to protect")
	}
	b.mu.Lock()
	b.switchErr = nil
	b.mu.Unlock()
	if err := c.Shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestEmergencyDisconnectCancelsPendingConnect(t *testing.T) {
	b := &cancelBackend{entered: make(chan struct{})}
	c := New(b, "", nil)
	c.Do("connect")
	select {
	case <-b.entered:
	case <-time.After(time.Second):
		t.Fatal("connect did not start")
	}
	c.Do("disconnect")
	s := waitIdle(t, c)
	if s.Status.Running || !b.disconnected {
		t.Fatal("pending connect defeated emergency disconnect")
	}
	_ = c.Shutdown()
}

type cancelBackend struct {
	fakeBackend
	entered      chan struct{}
	disconnected bool
}

func (b *cancelBackend) Connect(ctx context.Context) (string, error) {
	close(b.entered)
	<-ctx.Done()
	return "", ctx.Err()
}
func (b *cancelBackend) Disconnect(context.Context) error { b.disconnected = true; return nil }

func TestUnwritableStateDoesNotOpenAccess(t *testing.T) {
	b := &fakeBackend{}
	c := New(b, filepath.Join(t.TempDir(), "missing", "mesh.json"), nil)
	c.Do("allow")
	s := waitIdle(t, c)
	if s.Error == "" || len(b.calls) != 0 {
		t.Fatal("opened access without persistence")
	}
	// Closing access must remain possible even when local storage is broken.
	c.Do("block")
	waitIdle(t, c)
	if len(b.calls) != 1 || b.calls[0] != "block" {
		t.Fatal("storage failure disabled emergency protection")
	}
	_ = c.Shutdown()
}

func TestCorruptJournalStillProtectsOnStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.json")
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	b := &fakeBackend{status: Status{Installed: true, Official: true, Running: true, ShieldsKnown: true}}
	c := New(b, path, nil)
	if !c.Snapshot().Managed {
		t.Fatal("corrupt safety state treated as unmanaged")
	}
	c.Start()
	s := waitIdle(t, c)
	if !s.Status.ShieldsUp {
		t.Fatal("corrupt journal left access open")
	}
	_ = c.Shutdown()
}

func TestInitialPartialStatusStillShowsInstalledClient(t *testing.T) {
	b := &fakeBackend{status: Status{Installed: true, Running: true, State: "Running"}, err: errors.New("cannot read protection")}
	c := New(b, "", nil)
	c.Refresh()
	s := waitIdle(t, c)
	if !s.Status.Installed || s.Status.ShieldsKnown || s.Error == "" {
		t.Fatalf("partial status lost: %+v", s)
	}
	_ = c.Shutdown()
}

func TestOptInStartupReconnectDoesNotInferUnrememberedAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.json")
	b := &fakeBackend{status: Status{Installed: true, Official: true, ShieldsKnown: true, ShieldsUp: true}}
	c := New(b, path, nil)
	c.Do("connect")
	waitIdle(t, c)
	c.SetAutoConnect(true)
	b.mu.Lock()
	b.status.ShieldsUp = false
	b.calls = nil
	b.mu.Unlock()
	next := New(b, path, nil)
	if !next.Snapshot().AutoConnect {
		t.Fatal("auto-connect preference lost")
	}
	next.Start()
	s := waitIdle(t, next)
	b.mu.Lock()
	calls := append([]string(nil), b.calls...)
	b.mu.Unlock()
	if !s.Status.ShieldsUp || len(calls) != 1 || calls[0] != "connect" {
		t.Fatalf("unsafe reconnect: %+v %v", s, calls)
	}
	next.SetAutoConnect(false)
	b.mu.Lock()
	b.calls = nil
	b.mu.Unlock()
	manual := New(b, path, nil)
	manual.Start()
	waitIdle(t, manual)
	b.mu.Lock()
	calls = append([]string(nil), b.calls...)
	b.mu.Unlock()
	if len(calls) != 1 || calls[0] != "block" {
		t.Fatal("reconnected with preference disabled")
	}
	manual.Shutdown()
	next.Shutdown()
	c.Shutdown()
}

func TestAutoConnectPreferenceRollsBackOnStorageFailure(t *testing.T) {
	c := New(&fakeBackend{}, filepath.Join(t.TempDir(), "missing", "mesh.json"), nil)
	c.SetAutoConnect(true)
	if s := c.Snapshot(); s.AutoConnect || s.Error == "" {
		t.Fatal("enabled unsaved startup connection")
	}
	c.Shutdown()
}

type pollBackend struct {
	fakeBackend
	reads  int
	readCh chan struct{}
}

func (b *pollBackend) Read(ctx context.Context) (Status, error) {
	b.mu.Lock()
	b.reads++
	b.mu.Unlock()
	if b.readCh != nil {
		select {
		case b.readCh <- struct{}{}:
		default:
		}
	}
	return b.fakeBackend.Read(ctx)
}

func (b *pollBackend) readCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads
}

func TestSetUIActiveControlsBackgroundPolling(t *testing.T) {
	t.Run("skips periodic polling when inactive unless waiting for login", func(t *testing.T) {
		b := &pollBackend{
			fakeBackend: fakeBackend{status: Status{Installed: true, Official: true, Running: true, State: "Running", ShieldsKnown: true, ShieldsUp: true}},
			readCh:      make(chan struct{}, 64),
		}
		c := New(b, "", nil)
		c.pollTickInterval = 10 * time.Millisecond
		c.refreshInterval = 30 * time.Millisecond
		t.Cleanup(func() { _ = c.Shutdown() })
		c.Start()
		waitIdle(t, c)

		drain := func() {
			for {
				select {
				case <-b.readCh:
				default:
					return
				}
			}
		}
		waitRead := func(msg string) {
			t.Helper()
			select {
			case <-b.readCh:
			case <-time.After(time.Second):
				t.Fatal(msg)
			}
		}

		drain()
		waitRead("active controller did not poll periodically")

		c.SetUIActive(false)
		time.Sleep(20 * time.Millisecond)
		waitIdle(t, c)
		drain()
		before := b.readCount()
		time.Sleep(120 * time.Millisecond)
		waitIdle(t, c)
		if got := b.readCount(); got != before {
			t.Fatalf("inactive controller kept polling in Running state: before=%d after=%d", before, got)
		}

		b.mu.Lock()
		b.status.State = "NeedsLogin"
		b.mu.Unlock()
		for c.Snapshot().Status.State != "NeedsLogin" {
			waitIdle(t, c)
			c.Refresh()
			waitIdle(t, c)
		}
		drain()
		waitRead("inactive controller stopped polling while waiting for login")

		b.mu.Lock()
		b.status.State = "Running"
		b.mu.Unlock()
		for c.Snapshot().Status.State != "Running" {
			waitIdle(t, c)
			c.Refresh()
			waitIdle(t, c)
		}
		time.Sleep(20 * time.Millisecond)
		waitIdle(t, c)
		drain()
		before = b.readCount()
		time.Sleep(120 * time.Millisecond)
		waitIdle(t, c)
		if got := b.readCount(); got != before {
			t.Fatalf("inactive controller polled after login completed: before=%d after=%d", before, got)
		}

		c.SetUIActive(true)
		waitRead("SetUIActive(true) did not trigger immediate refresh")
		drain()
		waitRead("SetUIActive(true) did not resume periodic polling")
	})

	t.Run("immediate refresh only when started and open", func(t *testing.T) {
		b := &pollBackend{
			fakeBackend: fakeBackend{status: Status{Installed: true, Official: true, Running: true, State: "Running", ShieldsKnown: true, ShieldsUp: true}},
			readCh:      make(chan struct{}, 16),
		}
		c := New(b, "", nil)
		c.SetUIActive(true)
		if got := b.readCount(); got != 0 {
			t.Fatalf("SetUIActive(true) before Start triggered %d reads", got)
		}

		c.Start()
		waitIdle(t, c)
		if got := b.readCount(); got != 1 {
			t.Fatalf("Start read count = %d, want 1", got)
		}
		for len(b.readCh) > 0 {
			<-b.readCh
		}

		c.SetUIActive(false)
		waitIdle(t, c)
		if got := b.readCount(); got != 1 {
			t.Fatalf("SetUIActive(false) triggered unexpected read: %d", got)
		}

		c.SetUIActive(true)
		select {
		case <-b.readCh:
		case <-time.After(time.Second):
			t.Fatal("SetUIActive(true) did not trigger immediate refresh")
		}
		waitIdle(t, c)
		if got := b.readCount(); got != 2 {
			t.Fatalf("read count after SetUIActive(true) = %d, want 2", got)
		}

		if err := c.Shutdown(); err != nil {
			t.Fatal(err)
		}
		c.SetUIActive(true)
		time.Sleep(20 * time.Millisecond)
		if got := b.readCount(); got != 2 {
			t.Fatalf("SetUIActive(true) after Shutdown triggered read: %d", got)
		}
	})
}

type networkHealBackend struct {
	fakeBackend
	heals  []NetworkChange
	healCh chan NetworkChange
}

func (b *networkHealBackend) HandleNetworkChange(_ context.Context, change NetworkChange) (bool, error) {
	b.mu.Lock()
	b.heals = append(b.heals, change)
	if change.ForceRebind || !b.status.Running {
		b.calls = append(b.calls, "rebind")
		b.status.Running = true
		b.status.ShieldsUp = true
	}
	b.mu.Unlock()
	if b.healCh != nil {
		select {
		case b.healCh <- change:
		default:
		}
	}
	return true, nil
}

func TestNotifyNetworkChangeCoalescesPromotesLossAndPreservesIncoming(t *testing.T) {
	b := &networkHealBackend{
		fakeBackend: fakeBackend{status: Status{Installed: true, Official: true, ShieldsKnown: true, ShieldsUp: true}},
		healCh:      make(chan NetworkChange, 16),
	}
	c := New(b, "", nil)
	c.healDebounce = 25 * time.Millisecond
	t.Cleanup(func() { _ = c.Shutdown() })

	// Ignored before connecting.
	c.NotifyNetworkChange(NetworkChange{Reason: "network_available", InterfaceName: "wlan0", ForceRebind: true})
	time.Sleep(50 * time.Millisecond)
	b.mu.Lock()
	if len(b.heals) != 0 {
		b.mu.Unlock()
		t.Fatalf("healed while disconnected: %+v", b.heals)
	}
	b.mu.Unlock()

	c.Do("connect")
	waitIdle(t, c)
	c.Do("allow")
	if s := waitIdle(t, c); s.Status.ShieldsUp {
		t.Fatal("allow failed before network change")
	}

	// Burst of network_available + link_changed coalesces into one heal.
	c.NotifyNetworkChange(NetworkChange{Reason: "network_available", InterfaceName: "rmnet0", Gateway: "10.0.0.1", ForceRebind: true})
	c.NotifyNetworkChange(NetworkChange{Reason: "link_changed", InterfaceName: "rmnet0", Gateway: "10.0.0.2", ForceRebind: false})

	select {
	case got := <-b.healCh:
		if !got.ForceRebind || got.InterfaceName != "rmnet0" || got.Gateway != "10.0.0.2" {
			t.Fatalf("unexpected coalesced heal: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("coalesced network heal did not fire")
	}
	s := waitIdle(t, c)
	if s.Status.ShieldsUp {
		t.Fatal("incoming access was not restored after self-heal reconnect")
	}
	time.Sleep(40 * time.Millisecond)
	b.mu.Lock()
	if len(b.heals) != 1 {
		b.mu.Unlock()
		t.Fatalf("expected 1 coalesced heal, got %d (%+v)", len(b.heals), b.heals)
	}
	b.mu.Unlock()

	// network_lost followed by network_available promotes ForceRebind = true.
	c.NotifyNetworkChange(NetworkChange{Reason: "network_lost"})
	time.Sleep(40 * time.Millisecond)
	b.mu.Lock()
	if len(b.heals) != 1 {
		b.mu.Unlock()
		t.Fatalf("network_lost alone should not trigger heal: %+v", b.heals)
	}
	b.mu.Unlock()

	c.NotifyNetworkChange(NetworkChange{Reason: "network_available", InterfaceName: "wlan0", Gateway: "192.168.1.1", ForceRebind: false})
	select {
	case got := <-b.healCh:
		if !got.ForceRebind || got.InterfaceName != "wlan0" || got.Gateway != "192.168.1.1" {
			t.Fatalf("network_lost -> network_available did not promote ForceRebind: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery after network_lost did not fire")
	}
	waitIdle(t, c)

	// Ignored during NeedsLogin.
	b.mu.Lock()
	b.status.State = "NeedsLogin"
	b.mu.Unlock()
	c.Refresh()
	waitIdle(t, c)
	c.NotifyNetworkChange(NetworkChange{Reason: "network_available", InterfaceName: "wlan0", ForceRebind: true})
	time.Sleep(50 * time.Millisecond)
	b.mu.Lock()
	if len(b.heals) != 2 {
		b.mu.Unlock()
		t.Fatalf("healed during NeedsLogin: %+v", b.heals)
	}
	b.status.State = "Running"
	b.mu.Unlock()
	c.Refresh()
	waitIdle(t, c)

	// Ignored after disconnect and after Shutdown.
	c.Do("disconnect")
	waitIdle(t, c)
	c.NotifyNetworkChange(NetworkChange{Reason: "network_available", InterfaceName: "wlan0", ForceRebind: true})
	time.Sleep(50 * time.Millisecond)
	if err := c.Shutdown(); err != nil {
		t.Fatal(err)
	}
	c.NotifyNetworkChange(NetworkChange{Reason: "network_available", InterfaceName: "wlan0", ForceRebind: true})
	time.Sleep(50 * time.Millisecond)
	b.mu.Lock()
	if len(b.heals) != 2 {
		b.mu.Unlock()
		t.Fatalf("healed after disconnect/shutdown: %+v", b.heals)
	}
	b.mu.Unlock()
}
