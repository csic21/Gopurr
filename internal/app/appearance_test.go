package app

import (
	"os"
	"testing"
)

func TestAppearancePreferences(t *testing.T) {
	path := prefsPathFor(t.TempDir())
	for _, value := range appearances {
		a := &App{prefs: defaultPrefs(), prefsPath: path}
		p := a.Prefs()
		p.Appearance = value
		if err := a.UpdatePrefs(p); err != nil {
			t.Fatal(err)
		}
		reloaded := &App{prefsPath: path}
		reloaded.loadPrefs()
		if got := reloaded.Prefs().Appearance; got != value {
			t.Fatalf("saved %q, reloaded %q", value, got)
		}
	}
	for _, body := range []string{`{"lightMode":true}`, `{"appearance":"unknown","lightMode":true}`} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		a := &App{prefsPath: path}
		a.loadPrefs()
		if p := a.Prefs(); p.Appearance != AppearanceSystem || !p.LightMode {
			t.Fatalf("migration lost preferences: %+v", p)
		}
		p := a.Prefs()
		p.Appearance = "invalid"
		if err := a.UpdatePrefs(p); err == nil || a.Prefs().Appearance != AppearanceSystem {
			t.Fatal("invalid appearance was published")
		}
	}
}

