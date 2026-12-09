package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"gopurr/internal/mcp"
	"gopurr/internal/nativehost"
	"gopurr/internal/securefs"
)

// The MCP bridge is a private, token-authenticated Unix socket listener
// inside the data directory (<dir>/mcp.sock, discovery in <dir>/mcp.json
// 0600). It exists only while the MCPEnabled preference is on. The `--mcp`
// stdio process is a thin client over it (see internal/mcp); AI agents
// never get a network port, the kernel secret, or a raw controller route.
//
// The socket stays up for the app's life once enabled and is torn down on
// shutdown (stopBackgroundLoops) or when the preference turns off.

type mcpBridgeState struct {
	mu      sync.Mutex
	startMu sync.Mutex // serializes whole start/stop sequences
	server  *nativehost.Server
	token   string
	err     string
}

func (a *App) mcpSocketPath() string { return filepath.Join(a.dir, mcp.SocketFileName) }
func (a *App) mcpEndpointPath() string {
	return filepath.Join(a.dir, mcp.EndpointFileName)
}

func (a *App) mcpBridgeError() string {
	a.mcpBridge.mu.Lock()
	defer a.mcpBridge.mu.Unlock()
	return a.mcpBridge.err
}

func (a *App) setMCPBridgeError(msg string) {
	a.mcpBridge.mu.Lock()
	a.mcpBridge.err = msg
	a.mcpBridge.mu.Unlock()
}

// reconcileMCPBridge starts or stops the bridge to match the saved
// preference. It is called after every committed preference change and at
// boot; both directions are idempotent.
func (a *App) reconcileMCPBridge(p Prefs) {
	if p.MCPEnabled {
		if err := a.startMCPBridge(); err != nil {
			a.setMCPBridgeError(err.Error())
			log.Printf("mcp bridge: start failed: %v", err)
		}
		return
	}
	a.stopMCPBridge()
}

func (a *App) startMCPBridge() error {
	a.mcpBridge.startMu.Lock()
	defer a.mcpBridge.startMu.Unlock()
	a.mcpBridge.mu.Lock()
	if a.mcpBridge.server != nil {
		a.mcpBridge.mu.Unlock()
		return nil
	}
	a.mcpBridge.mu.Unlock()

	if a.dir == "" {
		return errors.New("data directory unavailable")
	}
	if err := securefs.PrivateDir(a.dir); err != nil {
		return err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	token := hex.EncodeToString(buf)
	sock := a.mcpSocketPath()
	// A stale socket from a crashed session must not block Listen; the
	// endpoint file is only trusted together with this session's token.
	_ = os.Remove(sock)

	srv, err := nativehost.Listen(sock, token, func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if method != "mcp.invoke" {
			return nil, fmt.Errorf("unsupported bridge method: %s", method)
		}
		var req struct {
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, fmt.Errorf("invalid bridge parameters: %w", err)
			}
		}
		if req.Tool == "" {
			return nil, errors.New("tool is required")
		}
		return a.MCPInvoke(ctx, req.Tool, req.Arguments)
	})
	if err != nil {
		return err
	}
	ep := mcp.Endpoint{Socket: sock, Token: token, PID: os.Getpid()}
	body, err := json.MarshalIndent(ep, "", "  ")
	if err != nil {
		_ = srv.Close()
		return err
	}
	body = append(body, '\n')
	if err := securefs.WriteFile(a.mcpEndpointPath(), body, 0o600); err != nil {
		_ = srv.Close()
		return err
	}

	a.mcpBridge.mu.Lock()
	a.mcpBridge.server = srv
	a.mcpBridge.token = token
	a.mcpBridge.err = ""
	a.mcpBridge.mu.Unlock()
	log.Printf("mcp bridge: listening on %s (pid %d)", sock, os.Getpid())
	return nil
}

func (a *App) stopMCPBridge() {
	a.mcpBridge.startMu.Lock()
	defer a.mcpBridge.startMu.Unlock()
	a.mcpBridge.mu.Lock()
	srv := a.mcpBridge.server
	token := a.mcpBridge.token
	a.mcpBridge.server = nil
	a.mcpBridge.token = ""
	a.mcpBridge.mu.Unlock()
	if srv == nil {
		return
	}
	_ = srv.Close()
	// Remove the discovery file only if it still names this session.
	if ep, err := mcp.LoadEndpoint(a.dir); err == nil && ep.Token == token {
		_ = os.Remove(a.mcpEndpointPath())
	}
	log.Printf("mcp bridge: stopped")
}
