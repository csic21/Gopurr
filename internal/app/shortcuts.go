package app

import (
	"fmt"
	"log"

	"gopurr/internal/shortcuts"
)

type shortcutState struct {
	shortcutManager *shortcuts.Manager
	shortcutError   string
}

// ConfigureShortcuts is called once the native application is ready. Native
// registrations outlive windows, including light-mode window destruction.
func (a *App) ConfigureShortcuts(backend shortcuts.Backend, openWindow func()) {
	a.shortcutManager = shortcuts.New(backend, func(action shortcuts.Action) {
		runOnMain(func() { a.RunShortcut(action, openWindow) })
	})
	x, err := a.shortcutManager.Prepare(a.Prefs().Shortcuts)
	if err != nil {
		a.shortcutError = fmt.Errorf(tr("快捷键无法启用，请检查组合是否被占用：%w"), err).Error()
		a.notice = a.shortcutError
		log.Printf("global shortcuts unavailable: %v", err)
		return
	}
	a.shortcutError = ""
	x.Commit()
}

func (a *App) CloseShortcuts() {
	if a.shortcutManager != nil {
		a.shortcutManager.Close()
	}
}

// RunShortcut uses the same network operations as the tray. A missing TUN
// service opens Overview; pressing a key never installs a service implicitly.
func (a *App) RunShortcut(action shortcuts.Action, openWindow func()) {
	if a.ShuttingDown() {
		return
	}
	if action == shortcuts.ShowWindow {
		openWindow()
		return
	}
	a.notice = ""
	_, busy, _ := a.svcState()
	if busy || busyNetwork(a) || a.k == nil {
		a.notice = tr("网络服务暂不可用，请稍后重试")
	} else {
		switch action {
		case shortcuts.ToggleProxy:
			a.toggleSystemProxy(func(err error) {
				if err != nil {
					a.page = "overview"
					openWindow()
				}
			})
			return
		case shortcuts.ToggleTUN:
			if !a.tunOn && !a.k.IsRoot() {
				a.notice = tr("请先在概览中安装或修复 TUN 服务")
			} else {
				a.requestTun(!a.tunOn)
			}
		case shortcuts.RuleMode:
			a.UseMode("rule")
		case shortcuts.GlobalMode:
			a.UseMode("global")
		case shortcuts.DirectMode:
			a.UseMode("direct")
		}
	}
	a.invalidate()
	if a.notice != "" || a.sysErrText() != "" || a.tunErrText() != "" {
		a.page = "overview"
		openWindow()
	}
}
