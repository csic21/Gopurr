//go:build desktopfixture

package main

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"

	"gopurr/internal/nativehost"
	"gopurr/internal/securefs"
)

// Only the disposable Windows integration binaries expose a second RPC
// transport so the test harness can observe the live TSX session.
func init() {
	fixtureRPC = func(home string, parent int, handler nativehost.Handler) (func(), error) {
		dir, err := os.MkdirTemp("", "gp")
		if err != nil {
			return nil, err
		}
		if err = securefs.PrivateDir(dir); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		socket, file := filepath.Join(dir, "s"), filepath.Join(dir, "token")
		token := rand.Text() + rand.Text()
		if err = os.WriteFile(file, []byte(token), 0600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		if err = securefs.PrivateFile(file); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		srv, err := nativehost.Listen(socket, token, handler)
		if err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		path := filepath.Join(home, "session.json")
		cleanup := func() { srv.Close(); os.Remove(path); os.Remove(file); os.Remove(dir) }
		data, _ := json.Marshal(map[string]any{"Socket": socket, "TokenFile": file, "FrontendPID": parent, "BackendPID": os.Getpid()})
		if err = os.WriteFile(path, data, 0600); err != nil {
			cleanup()
			return nil, err
		}
		return cleanup, nil
	}
}
