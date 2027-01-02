package app

import (
	"os"
	"testing"
)

func TestDockPreferences(t *testing.T) {
	path := prefsPathFor(t.TempDir())
	for _, value := range dockVisibilities {
		a := &App{prefs: defaultPrefs(), prefsPath: path}
		p := a.Prefs()
		p.DockVisibility, p.LightMode = value, true
		if err := a.UpdatePrefs(p); err != nil {
			t.Fatal(err)
		}
		reloaded := &App{prefsPath: path}
		reloaded.loadPrefs()
		if got := reloaded.Prefs(); got != p {
			t.Fatalf("saved %+v, reloaded %+v", p, got)
		}
	}
	for _, body := range []string{
		`{"lightMode":true}`,
		`{"dockVisibility":"unknown","lightMode":true}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		a := &App{prefsPath: path}
		a.loadPrefs()
		if p := a.Prefs(); p.DockVisibility != DockShown || !p.LightMode {
			t.Fatalf("migration lost preferences: %+v", p)
		}
		called := 0
		a.SetPrefsHook(func(Prefs) { called++ })
		p := a.Prefs()
		p.DockVisibility = "invalid"
		if err := a.UpdatePrefs(p); err == nil || a.Prefs().DockVisibility != DockShown || called != 1 {
			t.Fatal("invalid Dock preference was published")
		}
	}
}

func TestDockVisibilityIndependentOfLightMode(t *testing.T) {
	for _, light := range []bool{false, true} {
		for _, visible := range []bool{false, true} {
			for _, mode := range dockVisibilities {
				p := Prefs{DockVisibility: mode, LightMode: light}
				want := mode == DockShown || (mode == DockFollowWindow && visible)
				if got := p.DockVisible(visible); got != want {
					t.Errorf("mode=%s, light=%v, window=%v: Dock=%v, want %v", mode, light, visible, got, want)
				}
			}
		}
	}
}
