package app

import (
	"fmt"
	"time"

	ui "gopurr/internal/appui"
	"gopurr/internal/sysproxy"
)

// Fields belong to the UI thread. Only shutdownPending is read by workers.
type shutdownState struct {
	ready, relaunch    bool
	err                string
	quit               func() // optional quit dispatcher for isolated UI tests
	serviceOwnsRuntime func() bool
}

type shutdownResult struct {
	restored  bool
	handedOff bool
	err       error
}

func (a *App) serviceOwnsRuntime() bool {
	if a.shutdown.serviceOwnsRuntime != nil {
		return a.shutdown.serviceOwnsRuntime()
	}
	return a.mgr != nil && a.mgr.ServiceOwnsRuntime()
}

func (a *App) ShutdownReady() bool     { return a.shutdown.ready }
func (a *App) ShuttingDown() bool      { return a.shutdownPending.Load() }
func (a *App) RelaunchRequested() bool { return a.shutdown.relaunch }

func (a *App) SetQuitHandler(fn func()) { a.shutdown.quit = fn }

func (a *App) requestQuit(relaunch bool) {
	if a.ShuttingDown() {
		return
	}
	a.shutdown.relaunch = relaunch
	quit := a.shutdown.quit
	if quit == nil {
		return
	}
	quit()
}

// ShutdownAsync starts on the UI thread and returns immediately. Completion
// and all UI state changes return to the UI thread, including failure/retry.
func (a *App) ShutdownAsync(done func(error)) {
	a.beginShutdown(runOnMain, done)
}

func (a *App) beginShutdown(dispatch func(func()), done func(error)) {
	if !a.shutdownPending.CompareAndSwap(false, true) {
		return
	}
	a.cancelMeshProbe()
	a.shutdown.err = ""
	if a.shutdownBusy() {
		// Wait off the UI thread, then snapshot committed network/profile state.
		// An automatic subscription refresh may still be downloading before
		// it reloads the core; a late handover must not resurrect it after quit.
		go func() {
			for a.shutdownBusy() {
				time.Sleep(25 * time.Millisecond)
			}
			dispatch(func() { a.startShutdownWorker(dispatch, done) })
		}()
		a.invalidate()
		return
	}
	a.startShutdownWorker(dispatch, done)
}

func (a *App) startShutdownWorker(dispatch func(func()), done func(error)) {
	work := a.shutdownWork()
	a.invalidate()
	go func() {
		result := work()
		dispatch(func() {
			a.applyShutdownResult(result)
			if result.err != nil {
				a.shutdownPending.Store(false)
			}
			a.invalidate()
			done(result.err)
		})
	}()
}

// Snapshot UI-owned inputs before starting the worker. Blocking proxy locks,
// networksetup/helper requests and daemon termination never touch UI fields.
func (a *App) shutdownWork() func() shutdownResult {
	applied, port, previous := a.sysApplied, a.mixedPort(), a.prev
	relaunch := a.shutdown.relaunch
	keepService := relaunch && a.serviceOwnsRuntime()
	proxy := a.proxy
	if applied {
		proxy = a.proxyController()
	}
	if previous != nil {
		copy := *previous
		previous = &copy
	}
	kernel, updates, stopUpdates := a.k, a.softwareUpdates, a.stopSoftwareUpdates
	meshClient := a.meshClient
	clip := a.clipboard
	return func() (result shutdownResult) {
		// Leave the web listener up until the process exits. If cleanup fails
		// and the app stays open, remote access must keep working.
		if keepService && applied {
			if clip != nil {
				clip.Close()
			}
			if meshClient != nil {
				if err := meshClient.Shutdown(); err != nil {
					result.err = fmt.Errorf(tr("无法关闭组网入站访问，应用保持运行: %w"), err)
					return
				}
			}
			if stopUpdates != nil {
				stopUpdates()
			}
			if updates != nil {
				updates.Close()
			}
			if err := sysproxy.Handoff(proxy, time.Now().Add(30*time.Second)); err == nil {
				result.handedOff = true
			} else {
				if err := proxy.Restore(port, previous); err != nil {
					result.err = fmt.Errorf(tr("无法恢复系统代理，应用保持运行: %w"), err)
					return
				}
				result.restored = true
				if err := proxy.Close(); err != nil {
					result.err = err
					return
				}
			}
			if kernel != nil {
				kernel.ShutdownForRelaunch()
			}
			return
		}
		if applied {
			if err := proxy.Restore(port, previous); err != nil {
				result.err = fmt.Errorf(tr("无法恢复系统代理，应用保持运行: %w"), err)
				return
			}
			result.restored = true
		}
		if proxy != nil {
			if result.err = proxy.Close(); result.err != nil {
				return
			}
		}
		if clip != nil {
			clip.Close()
		}
		if meshClient != nil {
			if err := meshClient.Shutdown(); err != nil {
				result.err = fmt.Errorf(tr("无法关闭组网入站访问，应用保持运行: %w"), err)
				return
			}
		}
		// Failure above must keep the kernel and recovery records available.
		if stopUpdates != nil {
			stopUpdates()
		}
		if updates != nil {
			updates.Close()
		}
		if kernel != nil {
			if relaunch {
				kernel.ShutdownForRelaunch()
			} else {
				kernel.Shutdown()
			}
		}
		return
	}
}

func (a *App) applyShutdownResult(result shutdownResult) {
	if result.restored {
		a.prev = nil
		a.savePrevProxy()
		a.sysApplied, a.sysOn = false, false
	}
	if result.err != nil {
		a.shutdown.err = result.err.Error()
		a.setSysErr(a.shutdown.err)
		a.page = "overview"
		return
	}
	a.shutdown.err = ""
	a.setSysErr("")
	a.cancelDelayTest()
	a.cancelDiagnostics()
	a.stopBackgroundLoops()
	a.shutdown.ready = true
}

func (a *App) dismissShutdownError() {
	a.shutdown.err, a.shutdown.relaunch = "", false
	if a.softwareUpdates != nil {
		a.softwareUpdates.Hide()
	}
}

func (a *App) shutdownModal(c *ui.Context) {
	pal := paletteFor(c)
	width, _ := c.Size()
	title, busyLabel, retryLabel := tr("正在退出"), tr("正在退出…"), tr("重试退出")
	if a.shutdown.relaunch {
		title, busyLabel, retryLabel = tr("正在重启"), tr("正在重启…"), tr("重试重启")
	}
	message := tr("正在恢复系统代理并结束当前会话，请稍候。")
	failed := a.shutdown.err != ""
	if failed {
		title = tr("退出未完成")
		if a.shutdown.relaunch {
			title = tr("重启未完成")
		}
		message = tr("应用仍在运行，订阅与设置已保留。请稍后重试。")
	}
	ui.Overlay(c, func() {
		back := ui.Box(c.Key("shutdown")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().Modal()
		modalBackdrop(back)
		if failed && back.OverlayShortcut(0, ui.KeyEscape) {
			a.dismissShutdownError()
		}
		back.Children(func() {
			panel := ui.Column(c).Width(min(float32(560), width-64)).
				Role(ui.RoleAlertDialog).Label(title).Description(message)
			modalPanel(c, panel)
			panel.Padding(24).Radius(14).Background(pal.Surface).Border(1, pal.Border).Gap(14)
			panel.Children(func() {
				ui.Text(c, title).FontSize(18).Bold().TextColor(pal.Text)
				ui.Text(c, message).FillWidth().FontSize(12).TextColor(pal.Muted)
				if failed {
					ui.Text(c, a.shutdown.err).FillWidth().MaxLines(4).FontSize(11).TextColor(pal.Danger).Tooltip(a.shutdown.err)
				} else {
					ui.Progress(c, -1).FillWidth()
				}
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
					if failed {
						softButton(c, tr("返回应用")).OnClick(a.dismissShutdownError)
						softPrimaryButton(c, retryLabel).OnClick(func() { a.requestQuit(a.shutdown.relaunch) })
					} else {
						softPrimaryButton(c, busyLabel).Disabled(true)
					}
				})
			})
		})
	})
}

// Profile imports/automatic refreshes reserve subBusy before downloading. They
// can reload the kernel long after network controls look idle. Shutdown waits
// for that reservation too, while normal network actions keep their existing
// busyNetwork semantics (some already hold a profile reservation themselves).
func (a *App) shutdownBusy() bool {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	return a.subBusy || a.kernelBusy || a.svcBusy || a.sysBusy || a.tunChanging || a.proxySelecting || a.proxySelectionActive.Load() > 0
}
