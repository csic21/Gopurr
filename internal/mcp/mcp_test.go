package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type fakeBackend struct{}

func (fakeBackend) Invoke(_ context.Context, tool string, _ json.RawMessage) (any, error) {
	switch tool {
	case "get_status":
		return map[string]any{"kernel": true, "mode": "rule"}, nil
	case "boom":
		return nil, errors.New("kaput")
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
	}
}

func runServe(t *testing.T, input string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(context.Background(), fakeBackend{}, strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var responses []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("invalid response line %q: %v", line, err)
		}
		responses = append(responses, m)
	}
	return responses
}

func byID(t *testing.T, responses []map[string]any, id float64) map[string]any {
	t.Helper()
	for _, r := range responses {
		if r["id"] == id {
			return r
		}
	}
	t.Fatalf("no response for id %v in %v", id, responses)
	return nil
}

func TestMCPSstdioFlow(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"boom","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"no/such/method"}`,
		`{"jsonrpc":"2.0","id":8,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
		`not json at all`,
		``,
	}, "\n")
	responses := runServe(t, input)

	initResp := byID(t, responses, 1)
	initResult, _ := initResp["result"].(map[string]any)
	if initResult["protocolVersion"] != "2025-03-26" {
		t.Fatalf("negotiated version = %v, want client's 2025-03-26", initResult["protocolVersion"])
	}
	serverInfo, _ := initResult["serverInfo"].(map[string]any)
	if serverInfo["name"] != "gopurr" {
		t.Fatalf("serverInfo = %v", serverInfo)
	}

	if byID(t, responses, 2)["result"] == nil {
		t.Fatal("ping must return an empty result")
	}

	toolsResult, _ := byID(t, responses, 3)["result"].(map[string]any)
	tools, _ := toolsResult["tools"].([]any)
	if len(tools) != len(Tools()) {
		t.Fatalf("tools/list returned %d tools, want %d", len(tools), len(Tools()))
	}
	for _, want := range []string{"get_status", "select_proxy_node", "set_tun", "set_auto_fallback"} {
		found := false
		for _, raw := range tools {
			if m, ok := raw.(map[string]any); ok && m["name"] == want {
				found = true
				schema, _ := m["inputSchema"].(map[string]any)
				if schema["type"] != "object" {
					t.Fatalf("tool %s schema = %v", want, schema)
				}
			}
		}
		if !found {
			t.Fatalf("tools/list missing %s", want)
		}
	}

	callResult, _ := byID(t, responses, 4)["result"].(map[string]any)
	if callResult["isError"] != false {
		t.Fatalf("get_status isError = %v", callResult["isError"])
	}
	structured, _ := callResult["structuredContent"].(map[string]any)
	if structured["mode"] != "rule" {
		t.Fatalf("structuredContent = %v", structured)
	}

	boomResult, _ := byID(t, responses, 5)["result"].(map[string]any)
	if boomResult["isError"] != true {
		t.Fatalf("boom must be a tool error result, got %v", boomResult)
	}

	unknown := byID(t, responses, 6)
	if unknown["error"] == nil {
		t.Fatalf("unknown tool must be a protocol error, got %v", unknown)
	}
	if code := unknown["error"].(map[string]any)["code"]; code != float64(-32602) {
		t.Fatalf("unknown tool code = %v, want -32602", code)
	}

	missing := byID(t, responses, 7)
	if code := missing["error"].(map[string]any)["code"]; code != float64(-32601) {
		t.Fatalf("unknown method code = %v, want -32601", code)
	}

	legacy, _ := byID(t, responses, 8)["result"].(map[string]any)
	if legacy["protocolVersion"] != ProtocolVersion {
		t.Fatalf("unknown client version must get ours, got %v", legacy["protocolVersion"])
	}

	parseErrFound := false
	for _, r := range responses {
		if r["id"] == nil {
			if code := r["error"].(map[string]any)["code"]; code == float64(-32700) {
				parseErrFound = true
			}
		}
	}
	if !parseErrFound {
		t.Fatal("invalid JSON line must produce a -32700 parse error with null id")
	}
}
