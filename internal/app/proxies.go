package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopurr/internal/core"
)

type proxyState struct {
	modeIdx             int
	proxySelectionError string
	proxyGroup          string

	// Measurement state is protected by App.bmu.
	testCancel                            context.CancelFunc
	testRun                               uint64
	testDone                              int
	testTotal                             int
	testOK                                int
	delayErrors                           map[string]string
	testFinished                          time.Time
	testSummary                           string
	proxySelecting                        bool       // protected by bmu
	proxySelectionMu                      sync.Mutex // serializes desktop and remote switches
	proxyPendingGroup, proxyPendingMember string
	proxyPendingAfter                     func(bool)
	proxySelectionActive                  atomic.Int32
}

var routeTokens = []string{"rule", "global", "direct"}

func modeIndex(token string) int {
	for i, v := range routeTokens {
		if token == v {
			return i
		}
	}
	return 0
}

func visibleGroups(groups []core.Group, mode string) []core.Group {
	var out []core.Group
	for _, g := range groups {
		if g.Hidden {
			continue
		}
		if (mode == "global") == (g.Name == "GLOBAL") {
			out = append(out, g)
		}
	}
	return out
}

// Each leaf is counted and tested once even when several groups reference it.
func uniqueNodes(groups []core.Group) []string {
	groupNames := map[string]bool{}
	for _, g := range groups {
		groupNames[g.Name] = true
	}
	seen := map[string]bool{}
	var nodes []string
	for _, g := range groups {
		for _, m := range g.Members {
			if groupNames[m] || isBuiltin(m) || seen[m] {
				continue
			}
			seen[m] = true
			nodes = append(nodes, m)
		}
	}
	return nodes
}

func isBuiltin(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return true
	}
	return false
}

func groupTypeLabel(kind string) string {
	switch strings.ToLower(kind) {
	case "selector":
		return tr("手动选择")
	case "urltest", "url-test":
		return tr("自动选择")
	case "fallback":
		return tr("故障转移")
	case "loadbalance", "load-balance":
		return tr("负载均衡")
	case "relay":
		return tr("链式代理")
	default:
		return kind
	}
}

func manualGroup(g core.Group) bool { return strings.EqualFold(g.Type, "Selector") }

func filterMembers(members []string, query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]string, 0, len(members))
	seen := map[string]bool{}
	for _, m := range members {
		if !seen[m] && (q == "" || strings.Contains(strings.ToLower(m), q)) {
			out = append(out, m)
			seen[m] = true
		}
	}
	return out
}

func (a *App) memberDelay(g core.Group, name string) (uint16, bool) {
	if d, ok := a.delayOf(name); ok {
		return d, true
	}
	d, ok := g.Delays[name]
	return d, ok
}

// The synchronous path is retained for callers that need an action result.
// Window and tray callbacks dispatch the same work without blocking painting.
func (a *App) selectProxy(group, member string) bool {
	if err := a.webSelect(group, member); err != nil {
		a.proxySelectionError = tr("切换节点失败: ") + err.Error()
		a.errorNotice(a.proxySelectionError)
		a.invalidate()
		return false
	}
	return true
}

func (a *App) requestProxySelection(group, member string, after func(bool)) {
	a.proxySelectionError = ""
	a.bmu.Lock()
	if a.shutdownPending.Load() {
		a.bmu.Unlock()
		return
	}
	if a.kernelBusy || a.svcBusy || a.sysBusy || a.tunChanging || a.subBusy {
		a.bmu.Unlock()
		a.proxySelectionError = tr("网络操作进行中，请稍后重试")
		a.errorNotice(a.proxySelectionError)
		if after != nil {
			after(false)
		}
		a.invalidate()
		return
	}
	if a.proxySelecting {
		a.proxyPendingGroup, a.proxyPendingMember, a.proxyPendingAfter = group, member, after
		a.bmu.Unlock()
		return
	}
	a.proxySelecting = true
	a.bmu.Unlock()
	go func() {
		err := a.webSelect(group, member)
		runOnMain(func() {
			if err != nil {
				a.proxySelectionError = tr("切换节点失败: ") + err.Error()
				a.errorNotice(a.proxySelectionError)
			}
			if after != nil && !a.ShuttingDown() {
				after(err == nil)
			}
			a.bmu.Lock()
			a.proxySelecting = false
			group, member, next := a.proxyPendingGroup, a.proxyPendingMember, a.proxyPendingAfter
			a.proxyPendingGroup, a.proxyPendingMember, a.proxyPendingAfter = "", "", nil
			a.bmu.Unlock()
			a.invalidate()
			if group != "" {
				a.requestProxySelection(group, member, next)
			}
		})
	}()
}

// Cleanup has a fixed concurrency budget even when a group owns thousands of
// sessions. Other groups' connections are never included in the job queue.
func closeProxyConnections(ctx context.Context, rows []core.Conn, group string, closeConnection func(string) error) int {
	var ids []string
	for _, row := range rows {
		if containsString(row.Chains, group) {
			ids = append(ids, row.ID)
		}
	}
	workers := min(8, len(ids))
	jobs := make(chan string)
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for i := 0; i < workers; i++ {
		wg.Go(func() {
			for id := range jobs {
				if ctx.Err() != nil || closeConnection(id) != nil {
					mu.Lock()
					failed++
					mu.Unlock()
				}
			}
		})
	}
	skipped := 0
dispatch:
	for i, id := range ids {
		if ctx.Err() != nil {
			skipped = len(ids) - i
			break
		}
		select {
		case jobs <- id:
		case <-ctx.Done():
			skipped = len(ids) - i
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	return failed + skipped
}

// testGroup measures unique members with a bounded worker pool. Cancellation
// stops both queued work and requests already running in the controller.
func (a *App) testGroup(name string, members []string) {
	var targets []string
	for _, member := range filterMembers(members, "") {
		if !isBuiltin(member) || member == "DIRECT" {
			targets = append(targets, member)
		}
	}
	if len(targets) == 0 || a.k == nil || !a.k.Running() {
		return
	}
	p := a.Prefs()
	ctx, cancel := context.WithCancel(context.Background())
	a.bmu.Lock()
	if a.testing != "" {
		a.bmu.Unlock()
		cancel()
		return
	}
	a.testRun++
	run := a.testRun
	a.testing, a.testCancel = name, cancel
	a.testDone, a.testOK, a.testTotal = 0, 0, len(targets)
	a.testSummary = ""
	a.bmu.Unlock()
	go func() {
		defer cancel()
		jobs := make(chan string)
		var wg sync.WaitGroup
		workers := p.TestConcurrency
		if workers < 1 {
			workers = 8
		}
		if workers > 32 {
			workers = 32
		}
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for member := range jobs {
					if ctx.Err() != nil {
						return
					}
					d, err := a.k.DelayContext(ctx, member, p.TestURL, p.TestTimeoutMS)
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						d = 0
					}
					a.bmu.Lock()
					if a.testRun == run {
						if a.delays == nil {
							a.delays = map[string]uint16{}
						}
						if a.delayErrors == nil {
							a.delayErrors = map[string]string{}
						}
						a.delays[member] = d
						if err != nil {
							a.delayErrors[member] = err.Error()
						} else {
							delete(a.delayErrors, member)
						}
						a.testDone++
						if d > 0 {
							a.testOK++
						}
					}
					a.bmu.Unlock()
					a.invalidate()
				}
			}()
		}
	feed:
		for _, member := range targets {
			select {
			case jobs <- member:
			case <-ctx.Done():
				break feed
			}
		}
		close(jobs)
		wg.Wait()
		a.bmu.Lock()
		if a.testRun == run {
			a.testSummary = fmt.Sprintf(tr("测试完成 · %d 个可用 / %d 个节点 · %s"), a.testOK, a.testTotal, time.Now().Format("15:04"))
			a.testing, a.testCancel = "", nil
			a.testFinished = time.Now()
		}
		a.bmu.Unlock()
		a.invalidate()
	}()
}

func (a *App) cancelDelayTest() {
	a.bmu.Lock()
	if a.testCancel != nil {
		a.testCancel()
		a.testSummary = fmt.Sprintf(tr("测试已取消 · 已完成 %d / %d"), a.testDone, a.testTotal)
		a.testRun++
		a.testing, a.testCancel = "", nil
	}
	a.bmu.Unlock()
	a.invalidate()
}

func (a *App) delayOf(name string) (uint16, bool) {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	d, ok := a.delays[name]
	return d, ok
}

func (a *App) testingGroup() string {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.testing
}
