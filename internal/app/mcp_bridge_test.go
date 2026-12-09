package app

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"gopurr/internal/mcp"
	"gopurr/internal/nativehost"
)

func TestMCPBridgeRoundTrip(t *testing.T) {
	a := &App{dir: t.TempDir()}
	if err := a.startMCPBridge(); err != nil {
		t.Fatalf("startMCPBridge: %v", err)
	}
	defer a.stopMCPBridge()

	ep, err := mcp.LoadEndpoint(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Socket != a.mcpSocketPath() {
		t.Fatalf("endpoint socket = %q, want %q", ep.Socket, a.mcpSocketPath())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	params, _ := json.Marshal(map[string]any{"tool": "get_auto_fallback", "arguments": map[string]any{}})
	raw, err := nativehost.Call(ctx, ep.Socket, ep.Token, "mcp.invoke", params)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error != nil {
		t.Fatalf("bridge error: %s", resp.Error.Message)
	}
	var snap AutoFallbackSnapshot
	if err := json.Unmarshal(resp.Result, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Enabled || snap.CheckSeconds != 30 {
		t.Fatalf("snapshot = %+v, want disabled/30 on a bare app", snap)
	}

	a.stopMCPBridge()
	if _, err := os.Stat(a.mcpEndpointPath()); !os.IsNotExist(err) {
		t.Fatalf("endpoint file must be removed on stop, stat err = %v", err)
	}
}
