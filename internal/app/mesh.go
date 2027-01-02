package app

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopurr/internal/clipboard"
	"gopurr/internal/mesh"
)

type meshClient interface {
	Snapshot() mesh.Snapshot
	Start()
	Refresh()
	Do(string)
	Shutdown() error
	ClearHistory()
	SetServices(string, bool)
	SetDeviceBlocked(string, bool)
	SetAutoConnect(bool)
	Probe(context.Context, string, string, uint16) mesh.ProbeResult
}

type meshState struct {
	meshClient         meshClient
	clipboard          *clipboard.Service
	meshRouteKey       string
	meshRouteError     string
	meshReservedPort   atomic.Uint32
	meshPreparePending bool
	meshPrepareError   string
	meshShortcutsReady bool
	meshShortcuts      map[string]mesh.Shortcut
	meshProbeMu        sync.Mutex
	meshProbeBusy      bool
	meshProbeSerial    uint64
	meshProbeCancel    context.CancelFunc
	meshProbeResult    mesh.ProbeResult
	meshKernelChecked  time.Time
	meshKernelRunning  bool
}

func (a *App) meshRuntimeRoutes() ([]string, string, string) {
	if a.meshClient == nil {
		return nil, "", ""
	}
	s := a.meshClient.Snapshot()
	if !s.Managed || !s.Status.Official {
		return nil, "", ""
	}
	var ips []string
	for _, ip := range s.Status.RouteIPs {
		ips = append(ips, ip.String())
	}
	if s.Status.Running {
		for _, d := range s.Status.Peers {
			for _, ip := range d.IPs {
				ips = append(ips, ip.String())
			}
		}
	}
	if len(ips) == 0 {
		return nil, "", ""
	}
	sort.Strings(ips)
	ips = slices.Compact(ips)
	return ips, s.Status.ProxyAddress, s.Status.ProxyPassword
}

func (a *App) hasMeshRoutes() bool {
	ips, addr, _ := a.meshRuntimeRoutes()
	return len(ips) > 0 && addr != ""
}

func (a *App) reconcileMeshRoutes() {
	if a.shutdownPending.Load() || a.meshClient == nil || a.k == nil || !a.k.Running() {
		return
	}
	if s := a.meshClient.Snapshot(); !s.Started || s.Busy {
		return
	}
	ips, addr, password := a.meshRuntimeRoutes()
	key := strings.Join(ips, ",") + addr + password
	if key == a.meshRouteKey {
		return
	}
	if a.startKernel() {
		a.meshRouteKey, a.meshRouteError = key, ""
	} else {
		a.meshRouteError = tr("内置组网路由更新失败：") + a.notice
	}
}

func (a *App) meshTrayItems(openPage func(string)) []*MenuItem {
	items := []*MenuItem{{ID: "mesh-open", Label: tr("打开组网"), Click: func(*MenuItem, *Window) { openPage("mesh") }}}
	if a.meshClient == nil {
		return items
	}
	s := a.meshClient.Snapshot()
	if !s.Status.Installed {
		return items
	}
	status := tr("入站防护待确认")
	if s.Status.ShieldsKnown {
		if s.Status.ShieldsUp {
			status = tr("本机入站访问已关闭")
		} else {
			status = tr("本机入站访问已开放")
		}
	}
	items = append(items,
		&MenuItem{Label: status, Disabled: true},
		&MenuItem{ID: "mesh-block", Label: tr("关闭本机组网访问"), Click: func(*MenuItem, *Window) { a.meshClient.Do("block") }},
		&MenuItem{ID: "mesh-disconnect", Label: tr("断开组网"), Click: func(*MenuItem, *Window) { a.meshClient.Do("disconnect") }})
	if !s.Status.Running {
		label := tr("连接组网")
		if s.Status.AuthURL != "" {
			label = tr("继续登录组网…")
		}
		items = append(items, &MenuItem{ID: "mesh-connect", Label: label, Disabled: s.Busy, Click: func(*MenuItem, *Window) {
			openPage("mesh")
			if s.Status.AuthURL == "" {
				a.beginMeshConnect()
			}
		}})
	}
	return items
}
