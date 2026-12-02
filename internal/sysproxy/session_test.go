package sysproxy

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func newSessionFixture(t *testing.T) (*sessionController, *State) {
	t.Helper()
	state := &State{Supported: true, WindowsOptions: true, Flags: 13, PAC: "https://pac.example/config", Bypass: "intranet;*.corp", RawServer: "http=old:80;https=secure:443"}
	c := &sessionController{path: filepath.Join(t.TempDir(), "recovery.json"), owner: 100, started: 1000,
		current: func() (State, error) { return *state, nil }, write: func(s State) error { *state = s; return nil },
		lock: func() (func(), error) { return func() {}, nil }, alive: func(int, uint64) bool { return false }, watch: func() error { return nil }}
	return c, state
}

func TestProxySessionRestoresPACAutoDetectBypassAndDisabledManualSettings(t *testing.T) {
	c, state := newSessionFixture(t)
	original := *state
	if err := c.Enable(7890, nil); err != nil {
		t.Fatal(err)
	}
	if state.PAC != "" || state.Flags != 3 || state.Port != 7890 {
		t.Fatalf("manual settings not exclusive: %+v", state)
	}
	if err := c.Enable(7891, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !sameWindowsOptions(*state, original) {
		t.Fatalf("snapshot not fully restored: %+v", state)
	}
	if _, err := os.Stat(c.path); !os.IsNotExist(err) {
		t.Fatalf("journal retained: %v", err)
	}
}

func TestProxyCrashRecoveryDoesNotOverwriteNewerOwner(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		c, state := newSessionFixture(t)
		original := *state
		if err := c.Enable(7890, nil); err != nil {
			t.Fatal(err)
		}
		if foreign {
			*state = windowsManualProxy("another-client", 9000)
		}
		beforeRecovery := *state
		if err := c.Recover(); err != nil {
			t.Fatal(err)
		}
		want := original
		if foreign {
			want = beforeRecovery
		}
		if !sameWindowsOptions(*state, want) {
			t.Fatalf("foreign=%v restored wrong owner: %+v", foreign, state)
		}
	}
}

func TestProxySessionTakeoverKeepsOriginalSnapshot(t *testing.T) {
	c, state := newSessionFixture(t)
	original := *state
	if err := c.Enable(7890, nil); err != nil {
		t.Fatal(err)
	}
	c.owner, c.started, c.watched = 101, 1001, false
	if err := c.Enable(7891, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Restore(7891, nil); err != nil {
		t.Fatal(err)
	}
	if !sameWindowsOptions(*state, original) {
		t.Fatal("takeover saved the stale loopback proxy as original")
	}
}

func TestProxySessionRetainsRecoveryAfterPartialWriteAndRollbackFailure(t *testing.T) {
	c, state := newSessionFixture(t)
	c.write = func(s State) error { *state = s; return errors.New("write/notify failed") }
	if c.Enable(7890, nil) == nil {
		t.Fatal("partial write succeeded")
	}
	if _, err := os.Stat(c.path); err != nil {
		t.Fatal("lost recovery journal")
	}
	c.write = func(s State) error { *state = s; return nil }
	if err := c.Recover(); err != nil {
		t.Fatal(err)
	}
}

func TestProxySessionWatcherFailureDoesNotChangeOSSettings(t *testing.T) {
	c, state := newSessionFixture(t)
	original := *state
	c.watch = func() error { return errors.New("spawn failed") }
	if c.Enable(7890, nil) == nil || !sameWindowsOptions(*state, original) {
		t.Fatal("changed settings without a recovery watcher")
	}
}

func TestProxySessionHandoffAdoptRecoverAndWatcher(t *testing.T) {
	c, state := newSessionFixture(t)
	original := *state
	var nowSec atomic.Int64
	nowSec.Store(5_000)
	c.now = func() time.Time { return time.Unix(nowSec.Load(), 0) }

	if err := c.Enable(7890, nil); err != nil {
		t.Fatal(err)
	}
	if err := Handoff(c, c.nowTime().Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if state.Port != 7890 || state.Flags != 3 {
		t.Fatal("Handoff modified WinINet settings")
	}
	// Recover inside grace window must leave the handed-off lease and OS proxy intact.
	if err := c.Recover(); err != nil {
		t.Fatal(err)
	}
	if state.Port != 7890 {
		t.Fatal("Recover tore down live handoff inside grace window")
	}

	// Old watcher waits while within grace window, then yields once new session adopts.
	oldOwner, oldStarted := c.owner, c.started
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- runWindowsWatch(c, oldOwner, oldStarted, time.Millisecond, 5*time.Millisecond, 5*time.Millisecond, 5, time.Minute)
	}()
	time.Sleep(20 * time.Millisecond)
	if state.Port != 7890 {
		t.Fatal("Windows watcher restored during grace window")
	}

	var writeCount int
	newCtrl := &sessionController{
		path: c.path, owner: 200, started: 2000,
		current: c.current,
		write:   func(s State) error { writeCount++; *state = s; return nil },
		lock:    c.lock, alive: c.alive,
		watch: func() error { return nil },
		now:   c.now,
	}
	adopted, err := Adopt(newCtrl, 7890)
	if err != nil || !adopted || writeCount != 0 {
		t.Fatalf("Adopt failed: adopted=%v writeCount=%d err=%v", adopted, writeCount, err)
	}
	select {
	case err := <-watchDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("old Windows watcher did not yield after Adopt")
	}
	if err := newCtrl.Close(); err != nil {
		t.Fatal(err)
	}
	if !sameWindowsOptions(*state, original) {
		t.Fatalf("new owner Close did not restore original state: %+v", state)
	}

	// Expired handoff: watcher restores once deadline passes without adoption.
	if err := newCtrl.Enable(7890, nil); err != nil {
		t.Fatal(err)
	}
	if err := Handoff(newCtrl, newCtrl.nowTime().Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	expiredDone := make(chan error, 1)
	go func() {
		expiredDone <- runWindowsWatch(newCtrl, 200, 2000, time.Millisecond, 5*time.Millisecond, 5*time.Millisecond, 5, time.Minute)
	}()
	time.Sleep(15 * time.Millisecond)
	if state.Port != 7890 {
		t.Fatal("watcher restored before deadline")
	}
	nowSec.Store(5_020)
	select {
	case err := <-expiredDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Windows watcher did not restore after deadline")
	}
	if !sameWindowsOptions(*state, original) {
		t.Fatalf("expired handoff did not restore original state: %+v", state)
	}
}
