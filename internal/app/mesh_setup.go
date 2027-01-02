package app

import (
	"strings"
	"time"
)

func (a *App) meshAccessReady() bool {
	if a.k == nil || !a.tunOn || !a.ov.TunEnable || !a.ov.TunAutoRout || a.meshRouteError != "" {
		return false
	}
	// Avoid repeating the same controller request within a second.
	if time.Since(a.meshKernelChecked) > time.Second {
		a.meshKernelRunning, a.meshKernelChecked = a.k.RunningCached(), time.Now()
	}
	return a.meshKernelRunning
}

func (a *App) beginMeshConnect() {
	if a.meshClient != nil {
		a.meshClient.Do("connect")
	}
}

func (a *App) reconcileMeshPreparation() {
	if !a.meshPreparePending || a.shutdownPending.Load() {
		return
	}
	installed, busy, svcErr := a.svcState()
	if busy {
		return
	}
	a.meshPreparePending = false
	if svcErr != "" {
		a.meshPrepareError = svcErr
		return
	}
	if !installed || a.k == nil || !a.k.IsRoot() {
		a.meshPrepareError = tr("系统服务尚未就绪，请重试准备访问")
		return
	}
	a.applyMeshPreparation()
}

// Prepare only outbound networking. Service authorization has a separate gate.
func (a *App) applyMeshPreparation() bool {
	a.meshPrepareError = ""
	if a.k == nil || !a.k.IsRoot() {
		a.meshPrepareError = tr("需要先安装 Gopurr 系统服务")
		return false
	}
	previous := a.ov
	next := previous
	next.Mode, next.TunEnable, next.TunAutoRout = "rule", true, true
	a.ov = next
	if !a.startKernel() {
		a.ov = previous
		a.meshPrepareError = tr("网络准备失败：") + a.notice
		return false
	}
	if err := a.saveOverridesAtomic(); err != nil {
		a.ov = previous
		a.meshPrepareError = tr("网络设置保存失败：") + err.Error()
		if !a.startKernel() {
			a.ov = next
			a.meshPrepareError += tr("；恢复原内核配置失败，请重试")
		}
		a.tunOn, a.modeToken = a.ov.TunEnable, a.ov.Mode
		a.modePick, a.modeIdx = labelFor(a.modeToken), modeIndex(a.modeToken)
		return false
	}
	a.tunOn, a.modeToken = true, "rule"
	a.meshKernelRunning, a.meshKernelChecked = true, time.Now()
	a.modePick, a.modeIdx = labelFor("rule"), modeIndex("rule")
	ips, addr, password := a.meshRuntimeRoutes()
	a.meshRouteKey, a.meshRouteError = strings.Join(ips, ",")+addr+password, ""
	a.setTunErr("")
	return true
}
