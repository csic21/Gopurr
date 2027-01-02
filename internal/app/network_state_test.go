package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"gopurr/internal/core"
	"gopurr/internal/sysproxy"
)

func TestTunReadinessSurvivesPrivilegedProcessProbeDenial(t *testing.T) {
	a := subscriptionTestApp(t)
	a.svcInstalled, a.tunOn, a.ov.TunEnable = true, true, true
	a.networkRuntime = core.RuntimeStatus{TunEnabled: true, TunReady: true, AutoRoute: true, DNSReady: true}
	a.networkChecked = time.Now()
	status, _ := json.Marshal(core.DaemonStatus{UID: 0, PID: 1, ControllerVersion: core.ControllerVersion, SecurityVersion: core.SecurityVersion})
	if err := os.WriteFile(filepath.Join(a.dir, "core.json"), status, 0600); err != nil {
		t.Fatal(err)
	}
	if hint := a.tunHint(); hint != tr("已接管 · 网卡与路由就绪") {
		t.Fatalf("working TUN misreported: %s", hint)
	}
}

func TestObservedProxyDriftDoesNotFightOtherClient(t *testing.T) {
	a := subscriptionTestApp(t)
	a.sysApplied, a.sysOn = true, true
	a.acceptNetworkObservation(core.RuntimeStatus{MixedPort: 7890, ProxyReady: true}, nil,
		sysproxy.State{Supported: true, Enabled: true, Server: "other-client", Port: 8080}, nil)
	if a.sysApplied || a.sysOn || !a.proxyChanged || !strings.Contains(a.sysProxyHint(), "其他程序") {
		t.Fatal("foreign system proxy change not reflected")
	}
}

func TestUserStopPreventsAutomaticRestart(t *testing.T) {
	a, reloads := newSettingsTestApp(t, nil)
	a.kernelStopped = true
	a.recoverFailedKernel(true, false)
	if a.kernelBusyState() || len(reloads()) != 0 {
		t.Fatal("watchdog undid an explicit stop")
	}
}
