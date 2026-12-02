package kernel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"
	"gopurr/internal/core"
)

// Kernel is what the UI talks to: a daemon plus its controller, with small
// caches so the每秒重绘 doesn't turn into每秒请求.
type Kernel struct {
	mgr *Manager
	r   *Remote

	watchOnce  sync.Once
	setupOnce  sync.Once
	startMu    sync.Mutex
	starting   atomic.Int32 // >0 while Start writes/ensures/reloads
	mu         sync.Mutex
	lastErr    string
	groups     []core.Group
	groupsAt   time.Time
	groupOrder []string
	rules      []core.Rule
	rulesAt    time.Time
	mode       string
	modeAt     time.Time
	counts     [3]int
	countsAt   time.Time
}

func New(mgr *Manager) *Kernel {
	k := &Kernel{mgr: mgr, r: mgr.Remote()}
	if raw, err := os.ReadFile(mgr.ConfigPath()); err == nil {
		k.groupOrder = configuredGroupOrder(raw)
	}
	return k
}

// WatchLogs subscribes to the daemon's traffic and log streams.
func (k *Kernel) WatchLogs() {
	k.watchOnce.Do(func() { k.r.Watch() })
}

// RunningCached is a nonblocking UI hint and schedules a background probe
// when evidence has expired. It must not decide configuration transactions.
func (k *Kernel) RunningCached() bool { return k.mgr.Running() }

// Running confirms uncertain status for actions where skipping a live core
// would lose a change. Never call it while painting a frame.
func (k *Kernel) Running() bool { return k.RunningForChange() }

func (k *Kernel) RunningForChange() bool {
	return k.mgr.Running() || k.mgr.answersWithin(slowProbeTimeout)
}

// Health is the crash-recovery probe: it reports HealthBusy while a Start
// (config write, Ensure, Reload) is in flight, because the controller may
// legitimately stop answering during a large reload.
func (k *Kernel) Health(timeout time.Duration) Health {
	if k.starting.Load() > 0 {
		return HealthBusy
	}
	h := k.mgr.Health(timeout)
	if h != HealthOK && k.starting.Load() > 0 {
		return HealthBusy
	}
	return h
}

// IsRoot reports whether the daemon can create a TUN device.
func (k *Kernel) IsRoot() bool { return k.mgr.IsRoot() }

func (k *Kernel) LastError() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.lastErr
}

func (k *Kernel) setErr(err error) {
	k.mu.Lock()
	k.lastErr = err.Error()
	k.mu.Unlock()
}

// Start writes the config and asks the daemon to run it, spawning the daemon
// when the app owns it.
func (k *Kernel) Start(cfg []byte) error {
	return k.start(cfg, false)
}

// Reload explicitly reapplies even an unchanged configuration (user action).
func (k *Kernel) Reload(cfg []byte) error { return k.start(cfg, true) }

func (k *Kernel) start(cfg []byte, force bool) error {
	k.starting.Add(1)
	defer k.starting.Add(-1)
	k.startMu.Lock()
	defer k.startMu.Unlock()
	path := k.mgr.ConfigPath()
	previous, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		k.setErr(readErr)
		return readErr
	}
	if err := writeRuntimeConfig(path, cfg); err != nil {
		k.setErr(err)
		return err
	}
	rollback := func(err error) error {
		var restoreErr error
		if errors.Is(readErr, os.ErrNotExist) {
			restoreErr = os.Remove(path)
		} else {
			restoreErr = writeRuntimeConfig(path, previous)
		}
		err = errors.Join(err, restoreErr)
		k.setErr(err)
		return err
	}
	if err := k.mgr.Ensure(); err != nil {
		return rollback(err)
	}
	k.WatchLogs()
	if !force {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		status, err := k.r.Runtime(ctx)
		cancel()
		if err == nil && status.ConfigDigest == core.ConfigDigest(cfg) {
			var expected runtimeExpectation
			if err := yaml.Unmarshal(cfg, &expected); err == nil && expected.check(status) == nil {
				k.acceptConfig(cfg)
				return nil
			}
		}
	}
	if err := k.r.Reload(k.mgr.ConfigPath()); err != nil {
		result := rollback(err)
		var responseError *httpStatusError
		if !errors.As(err, &responseError) && readErr == nil {
			// A lost response does not prove that the reload was rejected.
			// Reapply the old payload after restoring its file as well.
			result = errors.Join(result, k.r.Reload(path))
			k.setErr(result)
		}
		return result
	}
	if err := k.verifyRuntime(cfg); err != nil {
		// A successful reload may still have failed to bind a listener. Restore
		// both the file and the running config; restoring just the file leaves
		// the system proxy aimed at a broken traffic path.
		result := rollback(err)
		if readErr == nil {
			if restoreErr := k.r.Reload(path); restoreErr != nil {
				result = errors.Join(result, restoreErr)
			} else if restoreErr := k.verifyRuntime(previous); restoreErr != nil {
				result = errors.Join(result, restoreErr)
			}
		}
		k.setErr(result)
		return result
	}
	k.acceptConfig(cfg)
	return nil
}

func (k *Kernel) acceptConfig(cfg []byte) {
	order := configuredGroupOrder(cfg)
	k.mu.Lock()
	k.lastErr = ""
	k.groupOrder = order
	k.mu.Unlock()
	k.invalidate()
}

func writeRuntimeConfig(path string, cfg []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".runtime-*.yaml")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(cfg); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Stop shuts the daemon down when this app started it.
func (k *Kernel) Stop() error {
	err := k.mgr.Stop()
	if err != nil {
		k.setErr(err)
		return err
	}
	k.invalidate()
	return nil
}

func (k *Kernel) Sample() core.Sample { return k.r.Sample() }

func (k *Kernel) SetUIActive(active bool) { k.r.SetUIActive(active) }

func (k *Kernel) Connections(limit int) []core.Conn { return k.r.Connections(limit) }

func (k *Kernel) Groups() []core.Group {
	k.mu.Lock()
	if time.Since(k.groupsAt) < 2*time.Second && k.groups != nil {
		out := k.groups
		k.mu.Unlock()
		return out
	}
	k.mu.Unlock()

	groups := k.r.Groups()
	k.mu.Lock()
	if len(k.groupOrder) > 0 {
		sortGroups(groups, k.groupOrder)
	}
	k.groups, k.groupsAt = groups, time.Now()
	k.mu.Unlock()
	return groups
}

func (k *Kernel) Rules() []core.Rule {
	k.mu.Lock()
	if time.Since(k.rulesAt) < 5*time.Second && k.rules != nil {
		out := k.rules
		k.mu.Unlock()
		return out
	}
	k.mu.Unlock()

	rules := k.r.Rules()
	k.mu.Lock()
	k.rules, k.rulesAt = rules, time.Now()
	k.mu.Unlock()
	return rules
}

func (k *Kernel) Select(group, member string) error {
	err := k.r.Select(group, member)
	if err == nil {
		k.invalidate()
	}
	return err
}

func (k *Kernel) Mode() string {
	k.mu.Lock()
	if time.Since(k.modeAt) < 2*time.Second && k.mode != "" {
		out := k.mode
		k.mu.Unlock()
		return out
	}
	k.mu.Unlock()

	mode := k.r.Mode()
	k.mu.Lock()
	k.mode, k.modeAt = mode, time.Now()
	k.mu.Unlock()
	return mode
}

func (k *Kernel) SetMode(mode string) error {
	if err := k.r.SetMode(mode); err != nil {
		return err
	}
	k.mu.Lock()
	k.mode, k.modeAt = mode, time.Now()
	k.mu.Unlock()
	return nil
}

func (k *Kernel) Delay(name, testURL string) (uint16, error) { return k.r.Delay(name, testURL) }

func (k *Kernel) DelayContext(ctx context.Context, name, testURL string, timeoutMS int) (uint16, error) {
	return k.r.DelayContext(ctx, name, testURL, timeoutMS)
}

func (k *Kernel) Logs() []core.LogLine { return k.r.Logs() }

func (k *Kernel) ClearLogs() { k.r.ClearLogs() }

func (k *Kernel) Counts() (int, int, int) {
	k.mu.Lock()
	if time.Since(k.countsAt) < 5*time.Second && k.countsAt != (time.Time{}) {
		out := k.counts
		k.mu.Unlock()
		return out[0], out[1], out[2]
	}
	k.mu.Unlock()

	p, r, l := k.r.Counts()
	k.mu.Lock()
	k.counts, k.countsAt = [3]int{p, r, l}, time.Now()
	k.mu.Unlock()
	return p, r, l
}

// Shutdown is the app's exit path: stop what we own, leave system daemons be.
// ReclaimStale covers the case where this UI session never owned m.cmd (for
// example an adopted daemon) but core.json still names a process holding
// mixed-port — important after in-app update relaunch.
func (k *Kernel) Shutdown() {
	_ = k.mgr.Stop()
	k.mgr.ReclaimStale()
}

// ShutdownForRelaunch detaches from an OS-managed service so active tunnels
// stay up across an explicit update relaunch, while stopping user-owned cores.
func (k *Kernel) ShutdownForRelaunch() {
	_ = k.mgr.DetachForRelaunch()
	k.invalidate()
}

func (k *Kernel) invalidate() {
	k.mu.Lock()
	k.groupsAt = time.Time{}
	k.rulesAt = time.Time{}
	k.modeAt = time.Time{}
	k.countsAt = time.Time{}
	k.mu.Unlock()
}

func (k *Kernel) ConnectionsWithError() ([]core.Conn, error) { return k.r.ConnectionsWithError() }
func (k *Kernel) CloseConnection(id string) error            { return k.r.CloseConnection(id) }
func (k *Kernel) CloseAllConnections() error                 { return k.r.CloseAllConnections() }
