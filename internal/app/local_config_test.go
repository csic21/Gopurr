package app

import (
	"os"
	"testing"
)

func TestLocalConfigSaveSurvivesRestart(t *testing.T) {
	t.Setenv("GOPURR_HOME", t.TempDir())
	a := New()
	a.k = nil
	draft := "rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n  - MATCH,DIRECT\n"
	if err := a.saveLocalConfig(draft); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	if b := New(); b.cfgText != draft {
		t.Fatalf("saved config lost on restart: %q", b.cfgText)
	}
	previous, err := os.ReadFile(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.saveLocalConfig("[not, a, config]"); err == nil {
		t.Fatal("invalid config was accepted")
	}
	got, err := os.ReadFile(a.cfgPath)
	if err != nil || string(got) != string(previous) || a.cfgText != string(previous) {
		t.Fatal("invalid save replaced working config")
	}
}
