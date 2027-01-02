package app

import (
	"gopurr/internal/sysproxy"
	"os"
	"path/filepath"
	"testing"
)

func TestProxyStartupMigrationAndLiveStateIndependence(t *testing.T) {
	for _, remembered := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "prefs.json")
		raw := `{"restoreSystemProxy":false}`
		if remembered {
			raw = `{"restoreSystemProxy":true}`
		}
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		a := &App{prefsPath: path}
		a.loadPrefs()
		if a.Prefs().SystemProxyStartup != proxyStartupLast || a.Prefs().systemProxyOnStartup() != remembered {
			t.Fatal("legacy behavior changed")
		}
		for _, policy := range []string{proxyStartupLast, proxyStartupOn, proxyStartupOff} {
			if err := a.changePrefs(func(p *Prefs) { p.SystemProxyStartup = policy }); err != nil {
				t.Fatal(err)
			}
			for _, on := range []bool{true, false} {
				a.persistRestoreSystemProxy(on)
				p := a.Prefs()
				want := policy == proxyStartupOn || (policy == proxyStartupLast && on)
				if p.SystemProxyStartup != policy || p.RestoreSystemProxy != on || p.systemProxyOnStartup() != want {
					t.Fatalf("live switch changed policy: %+v", p)
				}
			}
		}
	}
}

func TestStartupPolicyAppliesWithoutChangingRememberedChoice(t *testing.T) {
	for _, policy := range []string{proxyStartupOn, proxyStartupOff} {
		t.Run(policy, func(t *testing.T) {
			a, _ := newSettingsTestApp(t, nil)
			enabled, restored := 0, 0
			a.proxy = proxyControllerFixture{
				enable:  func(int, *sysproxy.State) error { enabled++; return nil },
				restore: func(int, *sysproxy.State) error { restored++; return nil },
			}
			a.prefs.SystemProxyStartup = policy
			a.sysApplied, a.sysOn = policy == proxyStartupOff, policy == proxyStartupOff
			a.finishKernelBoot()
			waitProxyChange(t, a)
			if a.Prefs().SystemProxyStartup != policy || a.Prefs().RestoreSystemProxy {
				t.Fatal("boot rewrote remembered user choice")
			}
			if policy == proxyStartupOn && (enabled != 1 || !a.sysApplied) {
				t.Fatal("always on did not enable proxy")
			}
			if policy == proxyStartupOff && (restored != 1 || a.sysApplied) {
				t.Fatal("always off left our proxy applied")
			}
		})
	}
}
