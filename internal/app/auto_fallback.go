package app

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"gopurr/internal/core"
)

// Node auto-fallback.
//
// A manual (Selector) group normally keeps whatever the user pinned, even
// after that node dies. With AutoFallback on, the app probes the current
// selection's leaf node through the kernel delay endpoint:
//
//   - every AutoFallbackCheckSeconds (watchdog loop), and
//   - immediately after a manual switch (verifySelection),
//
// and when the leaf stays unreachable it reverts the group to the previous
// working member ("上一个节点"). Candidates are tried in order — selection
// history first, then the group's own member order — and a candidate is
// only switched to after its own probe passes, so a dead test URL cannot
// cause thrashing between two dead nodes. Automatic groups (URLTest,
// Fallback, LoadBalance) are left to the kernel's own scheduling.
//
// History is session-scoped and built from observed selections: every
// successful switch (UI, tray, remote web, MCP, or an external dashboard)
// pushes the previous member onto the group's history.

const (
	fallbackFailureThreshold = 2
	fallbackCooldown         = 60 * time.Second
	fallbackMaxCandidates    = 4
	fallbackHistoryMax       = 8
	fallbackEventsMax        = 20
	fallbackProbeConcurrency = 4
)

// fallbackCheckOptions are the Settings choices for the probe interval.
var fallbackCheckOptions = []int{15, 30, 60, 120}

func fallbackCheckIndex(seconds int) int {
	for i, v := range fallbackCheckOptions {
		if v == seconds {
			return i
		}
	}
	return 1 // 30s default position
}

func fallbackInterval(p Prefs) time.Duration {
	sec := p.AutoFallbackCheckSeconds
	if sec <= 0 {
		sec = 30
	}
	return time.Duration(clampInt(sec, 10, 300)) * time.Second
}

// FallbackEvent records one automatic revert for display/MCP.
type FallbackEvent struct {
	At     time.Time `json:"at"`
	Group  string    `json:"group"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
}

// AutoFallbackSnapshot is the JSON view shared by settings, remote status
// and the MCP tools.
type AutoFallbackSnapshot struct {
	Enabled          bool                `json:"enabled"`
	CheckSeconds     int                 `json:"checkSeconds"`
	FailureThreshold int                 `json:"failureThreshold"`
	History          map[string][]string `json:"history"`
	Failures         map[string]int      `json:"failures"`
	Events           []FallbackEvent     `json:"events"`
}

type autoFallbackState struct {
	mu          sync.Mutex
	history     map[string][]string // group -> previous selections, newest first
	observed    map[string]string   // group -> last observed Now
	failures    map[string]int      // group -> consecutive probe failures
	lastAttempt map[string]time.Time
	verifying   map[string]bool
	events      []FallbackEvent
}

func (s *autoFallbackState) initLocked() {
	if s.history == nil {
		s.history = map[string][]string{}
		s.observed = map[string]string{}
		s.failures = map[string]int{}
		s.lastAttempt = map[string]time.Time{}
		s.verifying = map[string]bool{}
	}
}

// fbRecordSelection notes a successful switch: the previous member becomes
// the newest history entry and the new member becomes the observed value.
func (a *App) fbRecordSelection(group, previous, next string) {
	if group == "" || previous == "" || previous == next {
		if group != "" && next != "" {
			a.fb.mu.Lock()
			a.fb.initLocked()
			a.fb.observed[group] = next
			a.fb.mu.Unlock()
		}
		return
	}
	a.fb.mu.Lock()
	defer a.fb.mu.Unlock()
	a.fb.initLocked()
	a.fb.pushLocked(group, previous)
	a.fb.observed[group] = next
}

func (s *autoFallbackState) pushLocked(group, previous string) {
	h := s.history[group]
	if len(h) > 0 && h[0] == previous {
		return
	}
	next := []string{previous}
	for _, m := range h {
		if m != previous && len(next) < fallbackHistoryMax {
			next = append(next, m)
		}
	}
	s.history[group] = next
}

// fbObserve folds a fresh group list into the history. Switches made
// outside webSelect (an external dashboard, a kernel reload resetting the
// selection) are detected here. Absent groups are pruned.
func (a *App) fbObserve(groups []core.Group) {
	present := make(map[string]bool, len(groups))
	a.fb.mu.Lock()
	defer a.fb.mu.Unlock()
	a.fb.initLocked()
	for _, g := range groups {
		present[g.Name] = true
		prev, seen := a.fb.observed[g.Name]
		if seen && prev != "" && g.Now != "" && prev != g.Now {
			a.fb.pushLocked(g.Name, prev)
		}
		if g.Now != "" {
			a.fb.observed[g.Name] = g.Now
		}
	}
	for name := range a.fb.observed {
		if !present[name] {
			delete(a.fb.observed, name)
			delete(a.fb.failures, name)
			delete(a.fb.lastAttempt, name)
			delete(a.fb.verifying, name)
			delete(a.fb.history, name)
		}
	}
}

// resolveLeaf follows nested group selections to the concrete node whose
// delay endpoint should be probed. Cycles and unknown names stop the walk.
func resolveLeaf(groups []core.Group, name string) string {
	byName := make(map[string]core.Group, len(groups))
	for _, g := range groups {
		byName[g.Name] = g
	}
	current := name
	for steps := 0; steps < 16; steps++ {
		g, ok := byName[current]
		if !ok {
			return current
		}
		if g.Now == "" || g.Now == current {
			return current
		}
		current = g.Now
	}
	return current
}

// fallbackCandidates orders revert targets: history first (most recent
// previous node first), then remaining members in group order. The current
// selection and REJECT-style members are excluded; DIRECT is kept only as
// the last resort. Membership is validated against the live group so stale
// history after a profile switch is harmless.
func fallbackCandidates(g core.Group, history []string) []string {
	member := make(map[string]bool, len(g.Members))
	for _, m := range g.Members {
		member[m] = true
	}
	seen := map[string]bool{g.Now: true}
	var out []string
	direct := ""
	add := func(name string) {
		if name == "" || seen[name] || !member[name] {
			return
		}
		seen[name] = true
		if name == "DIRECT" {
			direct = name
			return
		}
		if name == "REJECT" || name == "REJECT-DROP" {
			return
		}
		out = append(out, name)
	}
	for _, h := range history {
		add(h)
	}
	for _, m := range g.Members {
		add(m)
	}
	if direct != "" {
		out = append(out, direct)
	}
	return out
}

func (a *App) fbSnapshot() AutoFallbackSnapshot {
	p := a.Prefs()
	snap := AutoFallbackSnapshot{
		Enabled:          p.AutoFallback,
		CheckSeconds:     int(fallbackInterval(p) / time.Second),
		FailureThreshold: fallbackFailureThreshold,
		History:          map[string][]string{},
		Failures:         map[string]int{},
		Events:           []FallbackEvent{},
	}
	a.fb.mu.Lock()
	defer a.fb.mu.Unlock()
	for k, v := range a.fb.history {
		snap.History[k] = append([]string(nil), v...)
	}
	for k, v := range a.fb.failures {
		if v > 0 {
			snap.Failures[k] = v
		}
	}
	snap.Events = append(snap.Events, a.fb.events...)
	return snap
}

func (a *App) fbLastEventSummary() string {
	a.fb.mu.Lock()
	defer a.fb.mu.Unlock()
	if len(a.fb.events) == 0 {
		return ""
	}
	e := a.fb.events[len(a.fb.events)-1]
	return fmt.Sprintf("%s: %s -> %s", e.Group, e.From, e.To)
}

func (a *App) fbHistory(group string) []string {
	a.fb.mu.Lock()
	defer a.fb.mu.Unlock()
	return append([]string(nil), a.fb.history[group]...)
}

// fbDelay probes one leaf through the kernel and mirrors the result into
// the UI delay cache, so the proxies page shows the same truth.
func (a *App) fbDelay(ctx context.Context, leaf string) (uint16, error) {
	p := a.Prefs()
	d, err := a.k.DelayContext(ctx, leaf, p.TestURL, p.TestTimeoutMS)
	a.bmu.Lock()
	if a.delays == nil {
		a.delays = map[string]uint16{}
	}
	if a.delayErrors == nil {
		a.delayErrors = map[string]string{}
	}
	if err != nil {
		a.delays[leaf] = 0
		a.delayErrors[leaf] = err.Error()
	} else {
		a.delays[leaf] = d
		delete(a.delayErrors, leaf)
	}
	a.bmu.Unlock()
	return d, err
}

func (a *App) fbProbeOK(ctx context.Context, leaf string) bool {
	if leaf == "DIRECT" {
		return true
	}
	d, err := a.fbDelay(ctx, leaf)
	return err == nil && d > 0
}

// autoFallbackLoop is the watchdog: one tick per configured interval while
// the app lives (independent of window visibility, like kernel health). The
// wait is aligned to the interval's wall-clock boundaries so it coalesces
// with the other maintenance loops; fbTick itself stays a no-op while the
// feature is disabled.
func (a *App) autoFallbackLoop(ctx context.Context) {
	for waitAlignedTick(ctx, fallbackInterval(a.Prefs())) {
		a.fbTick(ctx)
	}
}

type fbTarget struct {
	group core.Group
	leaf  string
}

func (a *App) fbTick(ctx context.Context) {
	if a.k == nil || a.ShuttingDown() {
		return
	}
	if !a.Prefs().AutoFallback {
		return
	}
	if hard, _ := a.kernelHealthBusyState(); hard {
		return
	}
	if !a.k.Running() {
		return
	}
	groups := a.k.Groups()
	if len(groups) == 0 {
		return
	}
	directMode := false
	runOnMain(func() {
		a.fbObserve(groups)
		directMode = a.modeToken == "direct"
	})
	if directMode {
		return
	}
	var targets []fbTarget
	for _, g := range groups {
		if !manualGroup(g) || (g.Hidden && g.Name != "GLOBAL") {
			continue
		}
		leaf := resolveLeaf(groups, g.Now)
		if leaf == "" || isBuiltin(leaf) {
			continue
		}
		targets = append(targets, fbTarget{group: g, leaf: leaf})
	}
	if len(targets) == 0 {
		return
	}
	// Bounded-concurrency probes; a large subscription may carry hundreds
	// of groups, most of them not manual selectors.
	results := make(map[string]bool, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	jobs := make(chan fbTarget)
	workers := min(fallbackProbeConcurrency, len(targets))
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				ok := a.fbProbeOK(ctx, t.leaf)
				mu.Lock()
				results[t.group.Name] = ok
				mu.Unlock()
			}
		}()
	}
feed:
	for _, t := range targets {
		select {
		case jobs <- t:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	for _, t := range targets {
		if results[t.group.Name] {
			a.fb.mu.Lock()
			a.fb.initLocked()
			a.fb.failures[t.group.Name] = 0
			a.fb.mu.Unlock()
			continue
		}
		a.fb.mu.Lock()
		a.fb.initLocked()
		a.fb.failures[t.group.Name]++
		n := a.fb.failures[t.group.Name]
		a.fb.mu.Unlock()
		if n >= fallbackFailureThreshold {
			a.attemptFallback(ctx, t.group.Name, "watchdog")
		}
	}
}

// verifySelection runs right after a manual switch: probe the new leaf
// twice; if it never answers, revert via attemptFallback. This is the
// "选了个连不上的节点" path — the probe that fails the switch costs one
// extra delay test, and a candidate is only used after it passes its own.
func (a *App) verifySelection(group, member string) {
	if a.k == nil || a.ShuttingDown() || !a.Prefs().AutoFallback {
		return
	}
	a.fb.mu.Lock()
	a.fb.initLocked()
	if a.fb.verifying[group] {
		a.fb.mu.Unlock()
		return
	}
	if at, ok := a.fb.lastAttempt[group]; ok && time.Since(at) < fallbackCooldown {
		a.fb.mu.Unlock()
		return
	}
	a.fb.verifying[group] = true
	a.fb.mu.Unlock()
	defer func() {
		a.fb.mu.Lock()
		delete(a.fb.verifying, group)
		a.fb.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	groups := a.k.Groups()
	leaf := resolveLeaf(groups, member)
	if leaf == "" || isBuiltin(leaf) {
		return
	}
	for attempt := 0; attempt < 2; attempt++ {
		if a.fbProbeOK(ctx, leaf) {
			a.fb.mu.Lock()
			a.fb.failures[group] = 0
			a.fb.mu.Unlock()
			return
		}
		if attempt == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	a.attemptFallbackLocked(ctx, group, "selection-check")
}

// attemptFallback is the watchdog entry point: it claims the group's
// verification slot, then delegates to attemptFallbackLocked.
func (a *App) attemptFallback(ctx context.Context, group, reason string) bool {
	if a.k == nil || a.ShuttingDown() || !a.Prefs().AutoFallback {
		return false
	}
	a.fb.mu.Lock()
	a.fb.initLocked()
	if a.fb.verifying[group] {
		a.fb.mu.Unlock()
		return false
	}
	if at, ok := a.fb.lastAttempt[group]; ok && time.Since(at) < fallbackCooldown {
		a.fb.mu.Unlock()
		return false
	}
	a.fb.verifying[group] = true
	a.fb.mu.Unlock()
	defer func() {
		a.fb.mu.Lock()
		delete(a.fb.verifying, group)
		a.fb.mu.Unlock()
	}()
	return a.attemptFallbackLocked(ctx, group, reason)
}

// attemptFallbackLocked assumes the caller holds the group's verification
// slot. It probes candidates (history first) and switches to the first
// that answers; when none answers it stays put and cools down.
func (a *App) attemptFallbackLocked(ctx context.Context, group, reason string) bool {
	groups := a.k.Groups()
	var target *core.Group
	for i := range groups {
		if groups[i].Name == group {
			target = &groups[i]
			break
		}
	}
	if target == nil || !manualGroup(*target) {
		return false
	}
	from := target.Now
	candidates := fallbackCandidates(*target, a.fbHistory(group))
	if len(candidates) > fallbackMaxCandidates {
		candidates = candidates[:fallbackMaxCandidates]
	}
	a.fb.mu.Lock()
	a.fb.initLocked()
	a.fb.lastAttempt[group] = time.Now()
	a.fb.mu.Unlock()

	for _, cand := range candidates {
		leaf := resolveLeaf(groups, cand)
		if leaf == "REJECT" || leaf == "REJECT-DROP" {
			continue
		}
		if !a.fbProbeOK(ctx, leaf) {
			continue
		}
		if err := a.webSelectInternal(group, cand, true); err != nil {
			log.Printf("auto fallback: select %s -> %s failed: %v", group, cand, err)
			continue
		}
		a.fb.mu.Lock()
		a.fb.initLocked()
		a.fb.failures[group] = 0
		a.fb.events = append(a.fb.events, FallbackEvent{
			At: time.Now(), Group: group, From: from, To: cand, Reason: reason,
		})
		if len(a.fb.events) > fallbackEventsMax {
			a.fb.events = a.fb.events[len(a.fb.events)-fallbackEventsMax:]
		}
		a.fb.mu.Unlock()
		log.Printf("auto fallback: group %s %q unreachable, reverted to %q (%s)", group, from, cand, reason)
		runOnMain(func() {
			a.successNotice(fmt.Sprintf(tr("节点不可达，已自动回退到 %s"), cand))
			a.invalidate()
		})
		return true
	}
	log.Printf("auto fallback: group %s: no reachable fallback candidate (from %q)", group, from)
	return false
}
