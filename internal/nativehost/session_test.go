package nativehost

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gopurr/internal/securefs"
)

func TestSessionRoundTrip(t *testing.T) {
	home := t.TempDir()
	if err := securefs.PrivateDir(home); err != nil {
		t.Fatal(err)
	}
	want := Session{Socket: filepath.Join(home, "rpc"), Token: "01234567890123456789012345678901", BackendPID: 4242, FrontendPID: 4241, Version: "test"}
	if err := WriteSession(home, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(SessionPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("session mode = %o, want 0600", info.Mode().Perm())
	}
	got, err := ReadSession(home)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("session = %+v, want %+v", got, want)
	}
}

func TestSessionMissingAndInvalid(t *testing.T) {
	home := t.TempDir()
	if _, err := ReadSession(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing session err = %v", err)
	}
	if err := os.WriteFile(SessionPath(home), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSession(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("broken session err = %v", err)
	}
	if err := WriteSession(home, Session{Socket: "relative", Token: "short", BackendPID: 0}); err == nil {
		t.Fatal("invalid session accepted")
	}
}

func TestRemoveSessionOnlyForOwner(t *testing.T) {
	home := t.TempDir()
	if err := securefs.PrivateDir(home); err != nil {
		t.Fatal(err)
	}
	s := Session{Socket: filepath.Join(home, "rpc"), Token: "01234567890123456789012345678901", BackendPID: 4242}
	if err := WriteSession(home, s); err != nil {
		t.Fatal(err)
	}
	RemoveSession(home, 9999)
	if _, err := ReadSession(home); err != nil {
		t.Fatalf("foreign removal erased session: %v", err)
	}
	RemoveSession(home, 4242)
	if _, err := ReadSession(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owner removal err = %v", err)
	}
}
