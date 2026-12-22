package mesh

import (
	"gopurr/internal/clock"
	"gopurr/internal/localize"
)

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopurr/internal/securefs"
)

type diskState struct {
	Managed       bool
	Visits        []Visit
	AutoConnect   bool
	AllowIncoming bool
}

type Controller struct {
	mu      sync.Mutex
	op      sync.Mutex
	backend Backend
	path    string
	wake    func()
	s       Snapshot
	closed   bool
	stop     chan struct{}
	uiWake   chan struct{}
	cancel   context.CancelFunc
	serial  uint64
	// The saved choice is separate from the live gate, which stays closed
	// until a new connection is running and the backend confirms the grant.
	allowIncoming    bool
	restoreIncoming  bool
	wantConnected    bool
	sawNetworkLoss   bool
	lastNetworkHeal  time.Time
	pendingHeal      *NetworkChange
	healTimer        *time.Timer
	healGen          uint64
	healDebounce     time.Duration
	inactive         atomic.Bool
	lastRefresh      time.Time // guarded by mu
	pollTickInterval time.Duration
	refreshInterval  time.Duration
	lastSaved        []byte
	savedGen         uint64
	saveGen          uint64
	saveMu           sync.Mutex
}

type networkChangeHandler interface {
	HandleNetworkChange(context.Context, NetworkChange) (bool, error)
}

func New(backend Backend, path string, wake func()) *Controller {
	c := &Controller{backend: backend, path: path, wake: wake, stop: make(chan struct{}), uiWake: make(chan struct{}, 1)}
	var loaded bool
	if path != "" {
		if err := securefs.PrivateFile(path); err == nil {
			// An existing unreadable/corrupt safety journal is not evidence of
			// an unmanaged client. Conservatively protect it on startup.
			c.s.Managed = true
			if st, err := os.Stat(path); err == nil && st.Size() <= 1<<20 {
				var d diskState
				b, _ := os.ReadFile(path)
				if json.Unmarshal(b, &d) == nil {
					c.s.Managed, c.s.Visits, c.s.AutoConnect = d.Managed, d.Visits, d.AutoConnect
					c.allowIncoming = d.AllowIncoming
					loaded = true
				} else {
					c.s.Error = localize.Text("本地组网记录损坏，启动后将重新关闭入站访问")
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			c.s.Managed = true
			c.s.Error = localize.Text("无法读取本地组网安全状态，启动后将尝试关闭入站访问")
		}
	}
	if len(c.s.Visits) > 100 {
		c.s.Visits = c.s.Visits[:100]
	}
	for i := range c.s.Visits {
		c.s.Visits[i].Active = false
	}
	if loaded {
		if b, err := json.Marshal(c.diskStateLocked()); err == nil {
			c.lastSaved = b
		}
	}
	return c
}

func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.s
	s.Visits = append([]Visit(nil), s.Visits...)
	s.Status.Peers = append([]Device(nil), s.Status.Peers...)
	s.Status.Health = append([]string(nil), s.Status.Health...)
	s.Status.RouteIPs = slices.Clone(s.Status.RouteIPs)
	return s
}

func (c *Controller) notify() {
	if c.wake != nil {
		c.wake()
	}
}

// Start is lazy for an untouched installation; managed clients resume polling
// even while the window is hidden. Only a connected node can restore saved access.
func (c *Controller) Start() {
	c.mu.Lock()
	if c.s.Started || c.closed {
		c.mu.Unlock()
		return
	}
	c.s.Started = true
	managed, auto := c.s.Managed, c.s.AutoConnect
	tickEvery := c.pollTickInterval
	if tickEvery <= 0 {
		tickEvery = time.Second
	}
	refreshEvery := c.refreshInterval
	if refreshEvery <= 0 {
		refreshEvery = 5 * time.Second
	}
	c.lastRefresh = time.Now()
	c.mu.Unlock()
	if managed && auto {
		c.Do("connect")
	} else if managed {
		// Protect an existing backend without forgetting the user's choice.
		c.work("protect", false)
	} else {
		c.Refresh()
	}
	go func() {
		// Sleep to each tickEvery wall-clock boundary instead of a ticker
		// started at Start time, so this loop wakes together with the
		// app's other per-second maintenance instead of on its own phase.
		// When the UI is inactive and not waiting for login, park cleanly
		// on uiWake instead of waking every second.
		for {
			c.mu.Lock()
			waitingForLogin := c.s.Status.State == "Starting" || c.s.Status.State == "NeedsLogin"
			c.mu.Unlock()
			if c.inactive.Load() && !waitingForLogin {
				select {
				case <-c.stop:
					return
				case <-c.uiWake:
					continue
				}
			}
			timer := time.NewTimer(clock.Delay(tickEvery))
			select {
			case <-c.stop:
				timer.Stop()
				return
			case <-c.uiWake:
				timer.Stop()
				continue
			case <-timer.C:
			}
			c.mu.Lock()
			s := c.s.Status
			sinceRefresh := time.Since(c.lastRefresh)
			c.mu.Unlock()
			waitingForLogin = s.State == "Starting" || s.State == "NeedsLogin"
			if waitingForLogin || (!c.inactive.Load() && sinceRefresh >= refreshEvery) {
				c.Refresh()
				c.mu.Lock()
				c.lastRefresh = time.Now()
				c.mu.Unlock()
			}
		}
	}()
}

func (c *Controller) wakePoll() {
	select {
	case c.uiWake <- struct{}{}:
	default:
	}
}

// SetUIActive pauses periodic status polling when the UI is hidden or in the
// background, except while waiting for initial node login, and triggers an
// immediate refresh when returning to the foreground.
func (c *Controller) SetUIActive(active bool) {
	c.inactive.Store(!active)
	if !active {
		return
	}
	c.wakePoll()
	c.mu.Lock()
	refresh := c.s.Started && !c.closed
	if refresh {
		c.lastRefresh = time.Now()
	}
	c.mu.Unlock()
	if refresh {
		c.Refresh()
	}
}

func (c *Controller) SetAutoConnect(enabled bool) {
	c.mu.Lock()
	previous := c.s.AutoConnect
	c.s.AutoConnect = enabled
	data, gen, skip, err := c.marshalStateLocked(false)
	c.mu.Unlock()
	if err == nil && !skip {
		err = c.writeState(data, gen)
	}
	if err != nil {
		c.mu.Lock()
		if c.savedGen < gen && c.s.AutoConnect == enabled {
			c.s.AutoConnect = previous
		}
		c.s.Error = localize.Text("自动连接设置保存失败，请重试")
		c.mu.Unlock()
	}
	c.notify()
}

func (c *Controller) Probe(ctx context.Context, id, protocol string, port uint16) ProbeResult {
	if b, ok := c.backend.(interface {
		Probe(context.Context, string, string, uint16) ProbeResult
	}); ok {
		return b.Probe(ctx, id, protocol, port)
	}
	return ProbeResult{DeviceID: id, Port: port, State: "unknown", Message: localize.Text("当前组网内核不支持连接检测"), Checked: time.Now()}
}

func (c *Controller) Refresh() { c.work("refresh", false) }
func (c *Controller) Do(action string) {
	if action != "connect" && action != "allow" && action != "block" && action != "disconnect" {
		return
	}
	if action == "block" || action == "disconnect" {
		if b, ok := c.backend.(interface{ BlockNow() }); ok {
			b.BlockNow()
		}
	}
	c.work(action, action == "disconnect" || action == "block")
}

func (c *Controller) work(action string, interrupt bool) {
	c.mu.Lock()
	started := c.workLocked(action, interrupt)
	c.mu.Unlock()
	if started {
		c.notify()
	}
}

func (c *Controller) workLocked(action string, interrupt bool) bool {
	if c.closed || (c.s.Busy && !interrupt) {
		return false
	}
	if action == "connect" {
		c.wantConnected = true
	} else if action == "disconnect" {
		c.wantConnected = false
		c.sawNetworkLoss = false
		c.pendingHeal = nil
		c.stopHealTimerLocked()
	}
	if c.cancel != nil {
		c.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	c.cancel = cancel
	c.serial++
	id := c.serial
	c.s.Busy, c.s.Action = true, action
	go func() {
		defer cancel()
		var err error
		if action == "refresh" {
			err = c.refresh(ctx)
		} else {
			c.op.Lock()
			if ctx.Err() == nil {
				err = c.perform(ctx, action)
			}
			c.op.Unlock()
		}
		c.mu.Lock()
		if c.serial == id {
			c.s.Busy, c.s.Action = false, ""
			if err != nil {
				c.s.Error = err.Error()
			}
		}
		if c.pendingHeal != nil && c.wantConnected && !c.closed && c.s.Status.State != "NeedsLogin" && c.healTimer == nil {
			c.scheduleHealLocked(0)
		}
		c.mu.Unlock()
		c.notify()
	}()
	return true
}

// refresh saves steady-state changes before clearing Busy, so a completed
// refresh always leaves the journal and the visible snapshot in agreement.
func (c *Controller) refresh(ctx context.Context) error {
	c.op.Lock()
	defer c.op.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	if err := c.perform(ctx, "refresh"); err != nil {
		return err
	}

	c.mu.Lock()
	if c.closed || !c.s.Managed {
		c.mu.Unlock()
		return nil
	}
	data, gen, skip, err := c.marshalStateLocked(true)
	c.mu.Unlock()
	if err != nil || skip {
		return err
	}
	if err := c.writeState(data, gen); err != nil {
		c.mu.Lock()
		c.s.MonitorError = localize.Text("访问记录无法保存，当前仅显示内存中的记录")
		c.mu.Unlock()
		return err
	}
	return nil
}

// NotifyNetworkChange records host network transitions and debounces a
// self-healing reconnect when the user wants mesh connected.
func (c *Controller) NotifyNetworkChange(change NetworkChange) {
	if change.Reason != "vpn_changed" {
		updatePlatformNetwork(change.InterfaceName, change.Gateway)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.wantConnected || c.s.Status.State == "NeedsLogin" {
		return
	}
	if change.Reason == "network_lost" {
		c.sawNetworkLoss = true
		return
	}
	if c.sawNetworkLoss && (change.Reason == "network_available" || change.Reason == "link_changed") {
		change.ForceRebind = true
		c.sawNetworkLoss = false
	}
	if c.pendingHeal == nil {
		copied := change
		c.pendingHeal = &copied
	} else {
		merged := *c.pendingHeal
		merged.ForceRebind = merged.ForceRebind || change.ForceRebind
		if change.Reason != "" {
			merged.Reason = change.Reason
		}
		if change.InterfaceName != "" || change.Reason == "network_available" || change.Reason == "link_changed" {
			merged.InterfaceName = change.InterfaceName
			merged.Gateway = change.Gateway
		}
		*c.pendingHeal = merged
	}
	c.scheduleHealLocked(0)
}

func (c *Controller) stopHealTimerLocked() {
	c.healGen++
	if c.healTimer != nil {
		c.healTimer.Stop()
		c.healTimer = nil
	}
}

func (c *Controller) scheduleHealLocked(overrideDelay time.Duration) {
	delay := c.healDebounce
	if delay <= 0 {
		delay = 1500 * time.Millisecond
	}
	if overrideDelay > 0 {
		delay = overrideDelay
	}
	c.stopHealTimerLocked()
	gen := c.healGen
	c.healTimer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		if c.closed || !c.wantConnected || c.pendingHeal == nil || c.healGen != gen || c.s.Status.State == "NeedsLogin" {
			if c.healGen == gen {
				c.healTimer = nil
			}
			c.mu.Unlock()
			return
		}
		c.healTimer = nil
		if c.s.Busy {
			c.scheduleHealLocked(50 * time.Millisecond)
			c.mu.Unlock()
			return
		}
		started := c.workLocked("network_change", false)
		c.mu.Unlock()
		if started {
			c.notify()
		}
	})
}

func (c *Controller) SetServices(raw string, allow bool) {
	if b, ok := c.backend.(interface{ BlockNow() }); ok {
		b.BlockNow()
	}
	action := "services:"
	if allow {
		action = "open:"
	}
	c.work(action+raw, true)
}

func (c *Controller) SetDeviceBlocked(id string, blocked bool) {
	action := "trust:"
	if blocked {
		action = "deny:"
	}
	if blocked {
		if b, ok := c.backend.(interface{ BlockDeviceNow(string) }); ok {
			b.BlockDeviceNow(id)
		}
	}
	c.work(action+id, blocked)
}

type policyBackend interface {
	SetServices(context.Context, string) error
	SetDeviceBlocked(context.Context, string, bool) error
}

func (c *Controller) diskStateLocked() diskState {
	visits := c.s.Visits
	if len(visits) == 0 {
		visits = nil
	}
	return diskState{
		Managed:       c.s.Managed,
		Visits:        visits,
		AutoConnect:   c.s.AutoConnect,
		AllowIncoming: c.allowIncoming,
	}
}

// marshalStateLocked marshals diskState under c.mu. When skipIfClean is true
// and the bytes match lastSaved with no pending generation ahead of savedGen,
// skip is returned as true without incrementing saveGen.
func (c *Controller) marshalStateLocked(skipIfClean bool) (data []byte, gen uint64, skip bool, err error) {
	if c.path == "" {
		return nil, 0, true, nil
	}
	data, err = json.Marshal(c.diskStateLocked())
	if err != nil {
		return nil, 0, false, err
	}
	if skipIfClean && c.lastSaved != nil && c.saveGen == c.savedGen && bytes.Equal(data, c.lastSaved) {
		return nil, 0, true, nil
	}
	c.saveGen++
	return data, c.saveGen, false, nil
}

func (c *Controller) writeState(data []byte, gen uint64) error {
	if c.path == "" {
		return nil
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()

	c.mu.Lock()
	if c.savedGen >= gen {
		c.mu.Unlock()
		return nil
	}
	if gen < c.saveGen {
		var err error
		data, err = json.Marshal(c.diskStateLocked())
		if err != nil {
			c.mu.Unlock()
			return err
		}
		gen = c.saveGen
	}
	path := c.path
	c.mu.Unlock()

	// Atomic replacements inherit their directory's Windows DACL. Tighten it
	// before creating the first journal, including when used without App.New.
	// Preserve the fail-closed behavior when the data directory is unavailable.
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); err != nil {
		return err
	}
	if err := securefs.PrivateDir(dir); err != nil {
		return err
	}
	if err := securefs.WriteFile(path, data, 0600); err != nil {
		return err
	}

	c.mu.Lock()
	if gen > c.savedGen {
		c.savedGen = gen
		c.lastSaved = data
	}
	c.mu.Unlock()
	return nil
}

// saveLocked persists the current state; kept for tests calling it without c.mu held.
func (c *Controller) saveLocked() error {
	c.mu.Lock()
	data, gen, skip, err := c.marshalStateLocked(false)
	c.mu.Unlock()
	if err != nil || skip {
		return err
	}
	return c.writeState(data, gen)
}

func (c *Controller) perform(ctx context.Context, action string) error {
	var healChange *NetworkChange
	if action == "network_change" {
		c.mu.Lock()
		if c.pendingHeal == nil || c.closed || !c.wantConnected || c.s.Status.State == "NeedsLogin" {
			c.pendingHeal = nil
			c.mu.Unlock()
			return nil
		}
		copied := *c.pendingHeal
		c.pendingHeal = nil
		healChange = &copied
		c.restoreIncoming = c.allowIncoming
		c.lastNetworkHeal = time.Now()
		c.mu.Unlock()
	}
	var persistErr error
	if action != "refresh" && action != "network_change" {
		c.mu.Lock()
		c.s.Managed = true
		switch {
		case action == "connect":
			c.wantConnected = true
			c.restoreIncoming = c.allowIncoming
		case action == "block", strings.HasPrefix(action, "services:"), strings.HasPrefix(action, "open:"):
			c.allowIncoming, c.restoreIncoming = false, false
		default:
			c.restoreIncoming = false
		}
		data, gen, skip, err := c.marshalStateLocked(false)
		c.mu.Unlock()
		if err == nil && !skip {
			err = c.writeState(data, gen)
		}
		if err != nil {
			if action != "block" && action != "disconnect" && action != "protect" {
				return errors.New(localize.Text("无法保存组网安全状态，未执行操作"))
			}
			persistErr = errors.New(localize.Text("组网访问设置保存失败"))
		}
	}
	var actionErr error
	var auth string
	switch action {
	case "connect":
		auth, actionErr = c.backend.Connect(ctx)
	case "network_change":
		if handler, ok := c.backend.(networkChangeHandler); ok && healChange != nil {
			_, actionErr = handler.HandleNetworkChange(ctx, *healChange)
		}
	case "allow":
		actionErr = c.enableIncoming(ctx)
	case "block", "protect":
		actionErr = c.backend.SetIncoming(ctx, false)
	case "disconnect":
		actionErr = c.backend.Disconnect(ctx)
	default:
		if p, ok := c.backend.(policyBackend); ok {
			kind, value, _ := strings.Cut(action, ":")
			switch kind {
			case "services", "open":
				actionErr = p.SetServices(ctx, value)
				if actionErr == nil && kind == "open" {
					actionErr = c.enableIncoming(ctx)
				}
			case "deny", "trust":
				actionErr = p.SetDeviceBlocked(ctx, value, kind == "deny")
			}
		}
	}
	actionErr = errors.Join(persistErr, actionErr)
	if actionErr != nil {
		c.mu.Lock()
		c.restoreIncoming = false
		c.mu.Unlock()
	}
	s, err := c.backend.Read(ctx)
	if actionErr == nil && err == nil && s.Running && s.ShieldsKnown {
		c.mu.Lock()
		restore := c.restoreIncoming && c.allowIncoming
		c.restoreIncoming = false
		c.mu.Unlock()
		if restore && s.ShieldsUp {
			actionErr = c.backend.SetIncoming(ctx, true)
			s, err = c.backend.Read(ctx)
		}
	}
	if ctx.Err() != nil {
		if actionErr != nil {
			return actionErr
		}
		return ctx.Err()
	}
	c.mu.Lock()
	if err != nil {
		// Retain last-known device rows but never claim stale protection is live.
		if !s.Installed || s.State != "" {
			c.s.Status = s
		}
		c.s.Status.Installed = s.Installed
		c.s.Status.ShieldsKnown = false
		wake := c.s.Status.State == "Starting" || c.s.Status.State == "NeedsLogin"
		c.mu.Unlock()
		if wake {
			c.wakePoll()
		}
		return errors.Join(actionErr, err)
	}
	if auth != "" && ValidAuthURL(auth) && !s.Running {
		s.AuthURL = auth
	}
	c.s.Status, c.s.Updated = s, time.Now()
	c.s.Error = ""
	wake := s.State == "Starting" || s.State == "NeedsLogin"
	c.mu.Unlock()
	if wake {
		c.wakePoll()
	}
	var observation Observation
	if s.Running {
		observation, err = c.backend.Accesses(ctx)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.mu.Lock()
	if err != nil {
		c.s.MonitorError = err.Error()
		c.mu.Unlock()
		return actionErr
	}
	c.s.MonitorError = ""
	c.s.MonitorScope = observation.Scope
	visits := observation.Visits
	previous := c.s.Visits
	for _, old := range previous {
		found := false
		for _, v := range visits {
			if old.Key == v.Key && old.FirstSeen == v.FirstSeen {
				found = true
				break
			}
		}
		if !found {
			old.Active = false
			visits = append(visits, old)
		}
	}
	if len(visits) > 100 {
		visits = visits[:100]
	}
	c.s.Visits = visits
	var (
		data []byte
		gen  uint64
		skip = true
	)
	if c.s.Managed {
		data, gen, skip, err = c.marshalStateLocked(true)
	}
	c.mu.Unlock()
	if err == nil && !skip {
		err = c.writeState(data, gen)
	}
	if err != nil {
		c.mu.Lock()
		c.s.MonitorError = localize.Text("访问记录无法保存，当前仅显示内存中的记录")
		c.mu.Unlock()
	}
	return actionErr
}

// Save only a confirmed, current grant. If persistence fails, close the gate
// again so the switch never claims a remembered choice that was not saved.
func (c *Controller) enableIncoming(ctx context.Context) error {
	if err := c.backend.SetIncoming(ctx, true); err != nil {
		return err
	}
	c.mu.Lock()
	err := ctx.Err()
	var (
		data []byte
		gen  uint64
		skip = true
	)
	if err == nil {
		c.allowIncoming = true
		data, gen, skip, err = c.marshalStateLocked(false)
	}
	if err != nil {
		c.allowIncoming = false
		c.mu.Unlock()
	} else {
		c.mu.Unlock()
		if !skip {
			err = c.writeState(data, gen)
			if err != nil {
				c.mu.Lock()
				if c.savedGen < gen {
					c.allowIncoming = false
				}
				c.mu.Unlock()
			}
		}
	}
	if err != nil {
		_ = c.backend.SetIncoming(ctx, false)
		return errors.New(localize.Text("组网访问设置保存失败"))
	}
	return nil
}

// Shutdown closes the owned node as well as protecting active local services.
func (c *Controller) Shutdown() error {
	c.mu.Lock()
	c.wantConnected = false
	c.sawNetworkLoss = false
	c.pendingHeal = nil
	c.stopHealTimerLocked()
	if c.cancel != nil {
		c.cancel()
	}
	managed := c.s.Managed
	c.mu.Unlock()
	c.op.Lock()
	defer c.op.Unlock()
	if managed {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := c.backend.SetIncoming(ctx, false)
		if err != nil {
			err = c.backend.Disconnect(ctx)
		}
		if owned, ok := c.backend.(*Embedded); ok && err == nil {
			err = owned.Disconnect(ctx)
		}
		cancel()
		if err != nil {
			return err
		}
	}
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.stop)
	}
	c.mu.Unlock()
	return nil
}

func (c *Controller) ClearHistory() {
	if b, ok := c.backend.(interface{ ClearHistory() }); ok {
		b.ClearHistory()
	}
	c.mu.Lock()
	var kept []Visit
	for _, v := range c.s.Visits {
		if v.Active {
			kept = append(kept, v)
		}
	}
	c.s.Visits = kept
	data, gen, skip, err := c.marshalStateLocked(false)
	c.mu.Unlock()
	if err == nil && !skip {
		err = c.writeState(data, gen)
	}
	if err != nil {
		c.mu.Lock()
		c.s.Error = localize.Text("历史记录清理未能保存")
		c.mu.Unlock()
	}
}
