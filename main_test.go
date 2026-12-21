package main

import (
	"path/filepath"
	"testing"
)

func TestActivationHomeHonorsExplicitArgumentsAndEnvironment(t *testing.T) {
	nativeHome := filepath.Join(t.TempDir(), "native")
	t.Setenv("GOPURR_NATIVE_HOME", nativeHome)
	t.Setenv("GOPURR_HOME", filepath.Join(t.TempDir(), "home"))

	explicit := filepath.Join(t.TempDir(), "explicit")
	got, err := activationHome([]string{"--autostart", "--gopurr-home", explicit})
	if err != nil || got != explicit {
		t.Fatalf("explicit --gopurr-home: got %q, %v", got, err)
	}

	got, err = activationHome([]string{"--gopurr-home", "relative/path"})
	if err != nil || got != nativeHome {
		t.Fatalf("relative --gopurr-home: got %q, want %q, %v", got, nativeHome, err)
	}
}

func TestActivationHomeUsesNativeHomeEnvironment(t *testing.T) {
	home := filepath.Join(t.TempDir(), "custom")
	t.Setenv("GOPURR_NATIVE_HOME", home)
	t.Setenv("GOPURR_HOME", filepath.Join(t.TempDir(), "ignored"))
	got, err := activationHome(nil)
	if err != nil || got != home {
		t.Fatalf("GOPURR_NATIVE_HOME: got %q, %v", got, err)
	}
}
