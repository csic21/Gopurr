package nativehost

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"gopurr/internal/securefs"
)

// SessionFileName records the running desktop backend inside the private data
// directory. Lightweight mode no longer exits the frontend or reattaches (see
// 0.6.112), so current backends never write this record; it is read only to
// retire a backend left resident by releases up to 0.6.111 on upgrade. The
// token is a session credential: the file must stay private (0600 inside the
// 0700 data directory) and a reader still has to prove it against the backend
// before it is trusted.
const SessionFileName = "native-session.json"

type Session struct {
	Socket      string `json:"socket"`
	Token       string `json:"token"`
	BackendPID  int    `json:"backendPid"`
	FrontendPID int    `json:"frontendPid"`
	Version     string `json:"version,omitempty"`
}

func SessionPath(home string) string { return filepath.Join(home, SessionFileName) }

// WriteSession atomically replaces the session record for home.
func WriteSession(home string, s Session) error {
	if !filepath.IsAbs(s.Socket) || len(s.Token) < 32 || s.BackendPID <= 1 {
		return errors.New("invalid native session record")
	}
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return securefs.WriteFile(SessionPath(home), body, 0o600)
}

// ReadSession loads and validates the session record for home. A missing or
// malformed record is reported as not-exist so callers fall back to spawning a
// fresh backend. Callers must still ping the socket before trusting it.
func ReadSession(home string) (Session, error) {
	path := SessionPath(home)
	info, err := os.Lstat(path)
	if err != nil {
		return Session{}, err
	}
	if !info.Mode().IsRegular() || privateAccess(path) != nil || info.Size() > 8192 {
		return Session{}, os.ErrNotExist
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Session{}, err
	}
	var s Session
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&s); err != nil {
		return Session{}, os.ErrNotExist
	}
	if !filepath.IsAbs(s.Socket) || len(s.Token) < 32 || s.BackendPID <= 1 {
		return Session{}, os.ErrNotExist
	}
	return s, nil
}

// RemoveSession deletes the record only when it still names backendPID, so a
// stale backend exiting late cannot erase a newer backend's record.
func RemoveSession(home string, backendPID int) {
	s, err := ReadSession(home)
	if err != nil || s.BackendPID != backendPID {
		return
	}
	_ = os.Remove(SessionPath(home))
}
