// Package mcp implements a Model Context Protocol (MCP) server over stdio so
// AI agents can operate Gopurr's common controls: status, proxy groups,
// node selection, routing mode, latency tests, system proxy/TUN switches,
// connections, logs and the node auto-fallback setting.
//
// The server speaks newline-delimited JSON-RPC 2.0 (the MCP stdio transport)
// and delegates every tool call to a Backend. Two backends exist:
//
//   - BridgeBackend talks to the running desktop app over its private
//     per-session Unix socket (<data>/mcp.sock + <data>/mcp.json). That path
//     reaches the full application model, including system proxy and TUN.
//   - DirectBackend talks straight to the mihomo controller socket
//     (<data>/core.sock, secret in <data>/core.secret). It works while only
//     the kernel (or the installed system service) is running, but cannot
//     toggle system proxy/TUN, which belong to the desktop app.
//
// CompositeBackend tries the bridge first and falls back to the direct
// controller, so an MCP client launched before the app still works once the
// app starts. No network listener is ever opened: stdio and a 0600 socket
// inside the private data directory are the only transports.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"gopurr/internal/buildinfo"
)

// ProtocolVersion is the MCP revision this server implements. Clients may
// negotiate 2025-03-26 or 2025-06-18; unknown versions get this one back.
const ProtocolVersion = "2024-11-05"

var supportedVersions = []string{ProtocolVersion, "2025-03-26", "2025-06-18"}

// ErrUnknownTool marks a tools/call for a tool this server does not offer.
// The stdio server maps it to JSON-RPC -32602; other backend errors are
// reported as a tool result with isError=true, per the MCP spec.
var ErrUnknownTool = errors.New("unknown tool")

// ErrRequiresDesktop marks tools that only the running desktop app can
// perform (system proxy / TUN switches need the app model, not just the
// kernel controller).
var ErrRequiresDesktop = errors.New("requires the running Gopurr desktop app; launch Gopurr and retry")

// Backend executes one tool. Implementations must be safe for concurrent
// use: the stdio server dispatches requests on separate goroutines so a
// long TUN/system-proxy call does not block ping.
type Backend interface {
	Invoke(ctx context.Context, tool string, args json.RawMessage) (any, error)
}

// Tool describes one MCP tool for tools/list.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations map[string]any  `json:"annotations,omitempty"`
}

func schema(body string) json.RawMessage { return json.RawMessage(body) }

func readOnly() map[string]any { return map[string]any{"readOnlyHint": true} }
func mutating() map[string]any { return map[string]any{"readOnlyHint": false} }
func destructive() map[string]any {
	return map[string]any{"readOnlyHint": false, "destructiveHint": true}
}

// Tools returns the tool catalogue shared by the bridge and direct backends.
// The desktop app implements the same names in App.MCPInvoke.
func Tools() []Tool {
	return []Tool{
		{
			Name:        "get_status",
			Description: "Overall Gopurr status: kernel running, routing mode, system proxy and TUN state, live traffic, connection/rule/proxy counts, and auto-fallback state.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "list_proxy_groups",
			Description: "List proxy groups with their type, current selection (now), and members (name, type, last known delay in ms; delay 0 means unreachable).",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "select_proxy_node",
			Description: "Switch a manual (Selector) proxy group to the named member node or subgroup. With auto-fallback enabled, an unreachable selection is automatically reverted to the previous working node.",
			InputSchema: schema(`{"type":"object","required":["group","member"],"additionalProperties":false,"properties":{"group":{"type":"string","description":"Proxy group name, e.g. 节点选择"},"member":{"type":"string","description":"Member node or subgroup name"}}}`),
			Annotations: mutating(),
		},
		{
			Name:        "set_routing_mode",
			Description: "Set the routing mode: rule, global, or direct.",
			InputSchema: schema(`{"type":"object","required":["mode"],"additionalProperties":false,"properties":{"mode":{"type":"string","enum":["rule","global","direct"]}}}`),
			Annotations: mutating(),
		},
		{
			Name:        "test_node_delay",
			Description: "Measure latency (ms) through nodes via the kernel delay probe. Provide names, or a group to test all its leaf nodes. delay 0 / error means unreachable. Uses the app's configured test URL and timeout.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{"group":{"type":"string"},"names":{"type":"array","items":{"type":"string"}}}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "set_system_proxy",
			Description: "Turn the OS system proxy on or off. Requires the running desktop app and may prompt for administrator authorization on the desktop.",
			InputSchema: schema(`{"type":"object","required":["enabled"],"additionalProperties":false,"properties":{"enabled":{"type":"boolean"}}}`),
			Annotations: mutating(),
		},
		{
			Name:        "set_tun",
			Description: "Turn TUN mode on or off. Requires the running desktop app and the installed system service; enabling TUN without the service fails with guidance.",
			InputSchema: schema(`{"type":"object","required":["enabled"],"additionalProperties":false,"properties":{"enabled":{"type":"boolean"}}}`),
			Annotations: mutating(),
		},
		{
			Name:        "list_connections",
			Description: "List live connections routed through the kernel (host, process, rule, chains, traffic).",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{"limit":{"type":"integer","minimum":1,"maximum":500}}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "close_connection",
			Description: "Close one live connection by its id (from list_connections).",
			InputSchema: schema(`{"type":"object","required":["id"],"additionalProperties":false,"properties":{"id":{"type":"string"}}}`),
			Annotations: destructive(),
		},
		{
			Name:        "close_all_connections",
			Description: "Close every live connection through the kernel. Existing sessions will reconnect; use with care.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Annotations: destructive(),
		},
		{
			Name:        "get_logs",
			Description: "Recent kernel log entries, optionally filtered by level (info, warning, error). Logs can contain hostnames and process paths; treat them as sensitive.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{"level":{"type":"string","enum":["info","warning","error","all"]},"limit":{"type":"integer","minimum":1,"maximum":400}}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "reload_kernel",
			Description: "Reload the kernel with the current configuration without touching the system proxy. Requires the running desktop app.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Annotations: mutating(),
		},
		{
			Name:        "list_profiles",
			Description: "List subscription/local profiles by id, name and kind, marking the active one. URLs and local paths are never returned.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "get_auto_fallback",
			Description: "Auto-fallback state: whether unreachable-node fallback is enabled, its check interval, per-group failure counters, the previous-node history for manual groups, and recent fallback events.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Annotations: readOnly(),
		},
		{
			Name:        "set_auto_fallback",
			Description: "Enable or disable automatic fallback. When enabled, the current node of each manual group is probed periodically (and right after a manual switch); if it is unreachable, the group reverts to the previous working node. checkSeconds may be 10-300.",
			InputSchema: schema(`{"type":"object","additionalProperties":false,"properties":{"enabled":{"type":"boolean"},"checkSeconds":{"type":"integer","minimum":10,"maximum":300}}}`),
			Annotations: mutating(),
		},
	}
}

// --- JSON-RPC plumbing -------------------------------------------------

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const maxLineBytes = 8 << 20

// Serve runs the MCP stdio loop until EOF or ctx cancellation. stdout is
// reserved for protocol messages; diagnostics must go to stderr.
func Serve(ctx context.Context, backend Backend, in io.Reader, out io.Writer) error {
	if backend == nil {
		return errors.New("mcp backend is required")
	}
	s := &server{backend: backend, out: out}
	reader := bufio.NewReaderSize(in, 64<<10)
	var wg sync.WaitGroup
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if len(line) > maxLineBytes {
				s.write(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
					Error: &rpcError{Code: -32600, Message: "message too large"}})
			} else if req, perr := parseRequest(line); perr != nil {
				s.write(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
					Error: &rpcError{Code: -32700, Message: "parse error"}})
			} else {
				wg.Add(1)
				go func(req rpcRequest) {
					defer wg.Done()
					s.handle(ctx, req)
				}(req)
			}
		}
		if err != nil {
			// EOF (or ctx-driven reader close): let in-flight calls finish
			// their responses before returning.
			wg.Wait()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		default:
		}
	}
}

func parseRequest(line []byte) (rpcRequest, error) {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return req, err
	}
	if req.Method == "" {
		return req, fmt.Errorf("missing method")
	}
	return req, nil
}

type server struct {
	backend Backend
	mu      sync.Mutex
	out     io.Writer
}

func (s *server) write(resp rpcResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	b = append(b, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.out.Write(b)
}

func (s *server) handle(ctx context.Context, req rpcRequest) {
	isNotification := len(req.ID) == 0
	reply := func(result any) {
		if !isNotification {
			s.write(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
		}
	}
	fail := func(code int, msg string) {
		if !isNotification {
			s.write(rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: code, Message: msg}})
		}
	}

	switch req.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": negotiateVersion(req.Params),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{
				"name":    "gopurr",
				"title":   "Gopurr",
				"version": buildinfo.Version,
			},
		})
	case "notifications/initialized", "notifications/cancelled":
		// No response by definition.
	case "ping":
		reply(map[string]any{})
	case "tools/list":
		reply(map[string]any{"tools": Tools()})
	case "tools/call":
		s.handleCall(ctx, req, reply, fail)
	case "prompts/list":
		reply(map[string]any{"prompts": []any{}})
	case "resources/list":
		reply(map[string]any{"resources": []any{}})
	default:
		fail(-32601, "method not found: "+req.Method)
	}
}

func negotiateVersion(params json.RawMessage) string {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil {
		for _, v := range supportedVersions {
			if p.ProtocolVersion == v {
				return v
			}
		}
	}
	return ProtocolVersion
}

func (s *server) handleCall(ctx context.Context, req rpcRequest, reply func(any), fail func(int, string)) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			fail(-32602, "invalid params: "+err.Error())
			return
		}
	}
	if params.Name == "" {
		fail(-32602, "tool name is required")
		return
	}
	args := params.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	result, err := s.backend.Invoke(ctx, params.Name, args)
	if err != nil {
		if errors.Is(err, ErrUnknownTool) {
			fail(-32602, err.Error())
			return
		}
		// Tool-level failures travel in the result, not the protocol error.
		reply(toolResult(nil, err.Error(), true))
		return
	}
	reply(toolResult(result, "", false))
}

func toolResult(result any, errText string, isErr bool) map[string]any {
	out := map[string]any{"isError": isErr}
	if isErr {
		out["content"] = []any{map[string]any{"type": "text", "text": errText}}
		return out
	}
	text := ""
	if result != nil {
		if b, err := json.MarshalIndent(result, "", "  "); err == nil {
			text = string(b)
		}
	}
	if text == "" {
		text = "{}"
	}
	out["content"] = []any{map[string]any{"type": "text", "text": text}}
	// structuredContent mirrors the JSON payload for clients that prefer it.
	var structured any
	if err := json.Unmarshal([]byte(text), &structured); err == nil {
		out["structuredContent"] = structured
	}
	return out
}
