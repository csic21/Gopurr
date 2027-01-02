package app

import (
	"context"
	"fmt"
	"sync"

	"gopurr/internal/core"
	"gopurr/internal/diagnostic"
	"gopurr/internal/sysproxy"
)

type diagnosticState struct {
	diagMu         sync.Mutex
	diagSteps      []diagnostic.Step
	diagSites      []diagnostic.Step
	diagRunning    bool
	diagCancel     context.CancelFunc
	diagGeneration uint64
	diagURL        string
	diagError      string
}

func (a *App) diagnosticSnapshot() ([]diagnostic.Step, []diagnostic.Step, bool) {
	a.diagMu.Lock()
	defer a.diagMu.Unlock()
	return append([]diagnostic.Step(nil), a.diagSteps...), append([]diagnostic.Step(nil), a.diagSites...), a.diagRunning
}

func (a *App) cancelDiagnostics() {
	a.diagMu.Lock()
	cancel := a.diagCancel
	a.diagMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) startDiagnostics() {
	a.diagError = ""
	if err := validateTestURL(a.diagURL); err != nil {
		a.diagError = err.Error()
		return
	}
	a.diagMu.Lock()
	if a.diagRunning {
		a.diagMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.diagCancel, a.diagRunning = cancel, true
	a.diagGeneration++
	generation := a.diagGeneration
	a.diagSteps = diagnostic.Steps()
	a.diagSites = diagnostic.SiteSteps()
	a.diagMu.Unlock()
	port := a.mixedPort()
	opt := diagnostic.Options{URL: a.diagURL, Port: port}
	if a.mgr != nil {
		opt.Probe = a.mgr.Remote().Probe
		opt.Direct = func(ctx context.Context, address string) error {
			_, err := a.mgr.Remote().DelayContext(ctx, "DIRECT", address, 5000)
			return err
		}
	}
	if sysproxy.Available() {
		opt.ProxyStatus = func(context.Context) (bool, bool, error) {
			state, err := a.currentSystemProxy()
			return state.Enabled, state.Server == "127.0.0.1" && state.Port == port, err
		}
	}
	dns, _, err := a.effectiveFeatures()
	if (err != nil || dns.Enable) && a.mgr != nil {
		opt.KernelDNS = a.mgr.Remote().QueryDNS
		if status, err := a.mgr.Status(); err == nil && status.ControllerVersion < core.ControllerVersion {
			opt.KernelDNS = func(context.Context, string) error { return diagnostic.ErrOldController }
		}
	}
	sites := diagnostic.CommonSites()
	siteOpt := diagnostic.Options{Port: port}
	publishSteps := func(steps []diagnostic.Step) {
		a.diagMu.Lock()
		if a.diagGeneration == generation {
			a.diagSteps = steps
		}
		a.diagMu.Unlock()
		a.invalidate()
	}
	publishSites := func(steps []diagnostic.Step) {
		a.diagMu.Lock()
		if a.diagGeneration == generation {
			a.diagSites = steps
		}
		a.diagMu.Unlock()
		a.invalidate()
	}
	go func() {
		defer cancel()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			diagnostic.Run(ctx, opt, publishSteps)
		}()
		go func() {
			defer wg.Done()
			diagnostic.RunSites(ctx, siteOpt, sites, publishSites)
		}()
		wg.Wait()
		a.diagMu.Lock()
		if a.diagGeneration == generation {
			a.diagRunning, a.diagCancel = false, nil
		}
		a.diagMu.Unlock()
		a.invalidate()
	}()
}

func diagnosticSummary(steps, sites []diagnostic.Step, running bool) string {
	passed, failed, restricted := 0, 0, 0
	canceled := false
	all := append(append([]diagnostic.Step(nil), steps...), sites...)
	for _, step := range all {
		if running && step.State == diagnostic.Running {
			return tr("正在检测：") + tr(step.Name)
		}
		switch step.State {
		case diagnostic.Passed:
			passed++
		case diagnostic.Failed:
			failed++
		case diagnostic.Restricted:
			restricted++
		}
		canceled = canceled || step.Detail == "已取消"
	}
	if running {
		return tr("正在检测常用站点…")
	}
	if canceled {
		return tr("诊断已取消；已完成的检测结果仍然保留。")
	}
	if len(steps) == 7 && steps[6].State == diagnostic.Passed && steps[5].State == diagnostic.Failed {
		return tr("代理请求通过，直连请求失败；可滚动查看详细结果。")
	}
	return fmt.Sprintf(tr("本轮检测：%d 项通过，%d 项失败，%d 项受限；其余为提示或跳过。"), passed, failed, restricted)
}
