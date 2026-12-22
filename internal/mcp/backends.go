package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopurr/internal/buildinfo"
	"gopurr/internal/core"
	"gopurr/internal/kernel"
	"gopurr/internal/nativehost"
	"gopurr/internal/remote"
	"gopurr/internal/securefs"
)

// EndpointFileName is the bridge discovery file inside the data directory.
// The desktop app writes it (0600) while its MCP bridge listens; the stdio
// process reads it per call so an app started after the MCP client is found.
const EndpointFileName = "mcp.json"

// SocketFileName is the bridge Unix socket inside the data directory.
const SocketFileName = "mcp.sock"

const bridgeCallTimeout = 180 * time.Second

// Endpoint is the content of mcp.json.
type Endpoint struct {
	Socket  string `json:"socket"`
	Token   string `json:"token"`
	PID     int    `json:"pid,omitempty"`
	Version string `json:"version,omitempty"`
}

func LoadEndpoint(home string) (Endpoint, error) {
	b, err := os.ReadFile(filepath.Join(home, EndpointFileName))
	if err != nil {
		return Endpoint{}, err
	}
	var ep Endpoint
	if err := json.Unmarshal(b, &ep); err != nil {
		return Endpoint{}, fmt.Errorf("invalid %s: %w", EndpointFileName, err)
	}
	if !filepath.IsAbs(ep.Socket) || len(ep.Token) < 32 {
		return Endpoint{}, fmt.Errorf("invalid %s contents", EndpointFileName)
	}
	return ep, nil
}

// bridgeAppError is a tool-level refusal returned by the desktop app itself
// (as opposed to a transport failure reaching it). The composite backend
// must not mask those by retrying directly against the kernel.
type bridgeAppError struct{ msg string }

func (e *bridgeAppError) Error() string { return e.msg }

// BridgeBackend forwards tool calls to the running desktop app.
type BridgeBackend struct{ Home string }

func (b BridgeBackend) Invoke(ctx context.Context, tool string, args json.RawMessage) (any, error) {
	ep, err := LoadEndpoint(b.Home)
	if err != nil {
		return nil, fmt.Errorf("desktop bridge unavailable: %w", err)
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	params, err := json.Marshal(map[string]json.RawMessage{
		"tool":      json.RawMessage(strconv.Quote(tool)),
		"arguments": args,
	})
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, bridgeCallTimeout)
	defer cancel()
	raw, err := nativehost.Call(callCtx, ep.Socket, ep.Token, "mcp.invoke", params)
	if err != nil {
		return nil, fmt.Errorf("desktop bridge call failed: %w", err)
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("desktop bridge call failed: %w", err)
	}
	if resp.Error != nil {
		if strings.Contains(resp.Error.Message, ErrUnknownTool.Error()) {
			return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
		}
		return nil, &bridgeAppError{msg: resp.Error.Message}
	}
	if len(resp.Result) == 0 || string(resp.Result) == "null" {
		return map[string]any{"ok": true}, nil
	}
	var out any
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CompositeBackend prefers the desktop bridge and falls back to the direct
// kernel controller when the app is not reachable.
type CompositeBackend struct {
	Home   string
	direct *DirectBackend
}

func NewCompositeBackend(home string) *CompositeBackend {
	return &CompositeBackend{Home: home, direct: &DirectBackend{Home: home}}
}

func (c *CompositeBackend) Invoke(ctx context.Context, tool string, args json.RawMessage) (any, error) {
	bridge := BridgeBackend{Home: c.Home}
	result, err := bridge.Invoke(ctx, tool, args)
	if err == nil {
		return result, nil
	}
	var appErr *bridgeAppError
	if errors.As(err, &appErr) || errors.Is(err, ErrUnknownTool) {
		return nil, err
	}
	directResult, directErr := c.direct.Invoke(ctx, tool, args)
	if directErr != nil {
		if errors.Is(directErr, ErrRequiresDesktop) {
			return nil, fmt.Errorf("%w (desktop bridge unavailable: %v)", ErrRequiresDesktop, err)
		}
		return nil, fmt.Errorf("desktop app not reachable (%v); kernel-direct failed: %w", err, directErr)
	}
	return directResult, nil
}

// --- Direct kernel backend ----------------------------------------------

// DirectBackend speaks to the mihomo controller on <home>/core.sock using
// the secret in <home>/core.secret. It never creates the data directory or
// a secret: a missing kernel is reported, not conjured.
type DirectBackend struct {
	Home string

	mu          sync.Mutex
	remote      *kernel.Remote
	logsClient  *http.Client
	logsSocket  string
}

func (b *DirectBackend) socketPath() string { return filepath.Join(b.Home, "core.sock") }

func (b *DirectBackend) client() (*kernel.Remote, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remote != nil {
		return b.remote, nil
	}
	secret, err := os.ReadFile(filepath.Join(b.Home, "core.secret"))
	if err != nil {
		return nil, fmt.Errorf("kernel secret unreadable (%s): launch Gopurr once to create it", filepath.Join(b.Home, "core.secret"))
	}
	b.remote = kernel.NewRemote(b.socketPath(), strings.TrimSpace(string(secret)))
	return b.remote, nil
}

func (b *DirectBackend) probe(ctx context.Context, r *kernel.Remote) error {
	if err := r.Probe(ctx); err != nil {
		return fmt.Errorf("kernel controller unreachable at %s: %w; launch Gopurr or start the kernel", b.socketPath(), err)
	}
	return nil
}

func (b *DirectBackend) prefs() map[string]any {
	out := map[string]any{}
	raw, err := os.ReadFile(filepath.Join(b.Home, "prefs.json"))
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (b *DirectBackend) testSettings() (string, int, int) {
	p := b.prefs()
	testURL, _ := p["testURL"].(string)
	if testURL == "" {
		testURL = "https://www.gstatic.com/generate_204"
	}
	timeout := 6000
	if v, ok := p["testTimeoutMS"].(float64); ok && v >= 1000 && v <= 30000 {
		timeout = int(v)
	}
	concurrency := 8
	if v, ok := p["testConcurrency"].(float64); ok && v >= 1 && v <= 32 {
		concurrency = int(v)
	}
	return testURL, timeout, concurrency
}

func isBuiltinMember(name string) bool {
	switch name {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE":
		return true
	}
	return false
}

func convertGroups(groups []core.Group) []remote.Group {
	out := make([]remote.Group, 0, len(groups))
	for _, g := range groups {
		item := remote.Group{
			Name: g.Name, Type: g.Type, Now: g.Now, Hidden: g.Hidden,
			Global:  g.Name == "GLOBAL",
			Members: make([]remote.Member, 0, len(g.Members)),
		}
		for _, name := range g.Members {
			m := remote.Member{Name: name, Type: g.MemberTypes[name]}
			if d, ok := g.Delays[name]; ok {
				v := int(d)
				m.Delay = &v
				m.DelayKnown = true
			}
			item.Members = append(item.Members, m)
		}
		out = append(out, item)
	}
	return out
}

func convertConnections(conns []core.Conn) []remote.Connection {
	out := make([]remote.Connection, 0, len(conns))
	for _, c := range conns {
		src, dst := c.SourceIP, c.DestinationIP
		if c.SourcePort != "" {
			src = net.JoinHostPort(c.SourceIP, c.SourcePort)
		}
		if c.DestinationPort != "" {
			dst = net.JoinHostPort(c.DestinationIP, c.DestinationPort)
		}
		out = append(out, remote.Connection{
			ID: c.ID, Host: c.Host, Network: c.Network,
			Process: c.Process, ProcessPath: c.ProcessPath,
			Source: src, Destination: dst,
			Rule: c.Rule, RulePayload: c.RulePayload, Chain: c.Chain,
			Chains: append([]string(nil), c.Chains...),
			Up:     c.Up, Down: c.Down, Start: c.Start,
			SourceIP: c.SourceIP, SourcePort: c.SourcePort,
			DestinationIP: c.DestinationIP, DestinationPort: c.DestinationPort,
		})
	}
	return out
}

type toolArgs struct {
	Group        string   `json:"group"`
	Member       string   `json:"member"`
	Mode         string   `json:"mode"`
	Enabled      *bool    `json:"enabled"`
	ID           string   `json:"id"`
	Names        []string `json:"names"`
	Level        string   `json:"level"`
	Limit        int      `json:"limit"`
	CheckSeconds *int     `json:"checkSeconds"`
}

func parseArgs(args json.RawMessage) (toolArgs, error) {
	var out toolArgs
	if len(args) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(args, &out); err != nil {
		return out, fmt.Errorf("invalid arguments: %w", err)
	}
	out.Group = strings.TrimSpace(out.Group)
	out.Member = strings.TrimSpace(out.Member)
	out.Mode = strings.ToLower(strings.TrimSpace(out.Mode))
	out.ID = strings.TrimSpace(out.ID)
	out.Level = strings.ToLower(strings.TrimSpace(out.Level))
	for i := range out.Names {
		out.Names[i] = strings.TrimSpace(out.Names[i])
	}
	return out, nil
}

func validMode(mode string) bool {
	switch mode {
	case "rule", "global", "direct":
		return true
	}
	return false
}

func (b *DirectBackend) Invoke(ctx context.Context, tool string, args json.RawMessage) (any, error) {
	// Tools that never need the kernel first (they fail honestly offline).
	switch tool {
	case "get_auto_fallback", "set_auto_fallback", "list_profiles",
		"set_system_proxy", "set_tun":
		in, err := parseArgs(args)
		if err != nil {
			return nil, err
		}
		switch tool {
		case "set_system_proxy", "set_tun":
			return nil, ErrRequiresDesktop
		case "get_auto_fallback":
			return b.autoFallback(), nil
		case "set_auto_fallback":
			return b.setAutoFallback(in)
		case "list_profiles":
			return b.listProfiles()
		}
	}

	in, err := parseArgs(args)
	if err != nil {
		return nil, err
	}
	r, err := b.client()
	if err != nil {
		return nil, err
	}

	switch tool {
	case "get_status":
		running := r.Probe(ctx) == nil
		status := remote.Status{Version: buildinfo.Version, Kernel: running}
		sample := r.Sample()
		status.Traffic = remote.Traffic{
			Up: sample.UpNow, Down: sample.DownNow,
			UpTotal: sample.UpTotal, DownTotal: sample.DownTotal, Stale: sample.TrafficStale,
		}
		if !sample.TrafficAt.IsZero() {
			status.Traffic.At = sample.TrafficAt.UnixMilli()
		}
		status.Connections = sample.Conns
		status.ConnectionsStale = sample.ConnectionsStale
		if running {
			status.Mode = r.Mode()
			status.Proxies, status.Rules, _ = r.Counts()
		}
		raw, _ := json.Marshal(status)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		m["backend"] = "kernel-direct"
		if fb := b.autoFallback(); fb != nil {
			m["autoFallback"] = fb["enabled"]
		}
		return m, nil

	case "list_proxy_groups":
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		return map[string]any{"groups": convertGroups(r.Groups()), "backend": "kernel-direct"}, nil

	case "select_proxy_node":
		if in.Group == "" || in.Member == "" || len(in.Group) > 256 || len(in.Member) > 256 {
			return nil, errors.New("group and member are required")
		}
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		found := false
		for _, g := range r.Groups() {
			if g.Name != in.Group {
				continue
			}
			found = true
			if !contains(g.Members, in.Member) {
				return nil, fmt.Errorf("member %q is not in group %q", in.Member, in.Group)
			}
		}
		if !found {
			return nil, fmt.Errorf("proxy group not found: %s", in.Group)
		}
		if err := r.Select(in.Group, in.Member); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "group": in.Group, "member": in.Member, "backend": "kernel-direct"}, nil

	case "set_routing_mode":
		if !validMode(in.Mode) {
			return nil, errors.New("invalid mode: want rule, global or direct")
		}
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		if err := r.SetMode(in.Mode); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "mode": in.Mode, "backend": "kernel-direct"}, nil

	case "test_node_delay":
		return b.delay(ctx, r, in)

	case "list_connections":
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		conns, err := r.CachedConnections(ctx)
		if err != nil {
			return nil, err
		}
		limit := in.Limit
		if limit <= 0 || limit > 500 {
			limit = 500
		}
		total := len(conns)
		if len(conns) > limit {
			conns = conns[:limit]
		}
		return map[string]any{"connections": convertConnections(conns), "total": total, "backend": "kernel-direct"}, nil

	case "close_connection":
		if in.ID == "" || len(in.ID) > 512 {
			return nil, errors.New("connection id is required")
		}
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		if err := r.CloseConnection(in.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "backend": "kernel-direct"}, nil

	case "close_all_connections":
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		if err := r.CloseAllConnections(); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "backend": "kernel-direct"}, nil

	case "get_logs":
		return b.logs(ctx, in)

	case "reload_kernel":
		if err := b.probe(ctx, r); err != nil {
			return nil, err
		}
		path := filepath.Join(b.Home, "runtime.yaml")
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("requires the running desktop app (no runtime config at %s)", path)
		}
		if err := r.Reload(path); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "reloaded": true, "backend": "kernel-direct"}, nil

	default:
		return nil, fmt.Errorf("%w: %s", ErrUnknownTool, tool)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func (b *DirectBackend) delay(ctx context.Context, r *kernel.Remote, in toolArgs) (any, error) {
	for _, n := range in.Names {
		if n == "" || len(n) > 256 {
			return nil, errors.New("invalid node name")
		}
	}
	if in.Group == "" && len(in.Names) == 0 {
		return nil, errors.New("group or names is required")
	}
	if err := b.probe(ctx, r); err != nil {
		return nil, err
	}
	groups := r.Groups()
	groupNames := map[string]bool{}
	byName := map[string]core.Group{}
	for _, g := range groups {
		groupNames[g.Name] = true
		byName[g.Name] = g
	}
	names := in.Names
	if len(names) == 0 {
		g, ok := byName[in.Group]
		if !ok {
			return nil, fmt.Errorf("proxy group not found: %s", in.Group)
		}
		seen := map[string]bool{}
		for _, m := range g.Members {
			if groupNames[m] || isBuiltinMember(m) || seen[m] {
				continue
			}
			seen[m] = true
			names = append(names, m)
		}
	} else {
		seen := map[string]bool{}
		filtered := names[:0]
		for _, m := range names {
			if groupNames[m] || isBuiltinMember(m) || seen[m] {
				continue
			}
			seen[m] = true
			filtered = append(filtered, m)
		}
		names = filtered
	}
	testURL, timeout, concurrency := b.testSettings()
	jobs := make(chan string)
	results := map[string]remote.DelayResult{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for name := range jobs {
				d, err := r.DelayContext(ctx, name, testURL, timeout)
				mu.Lock()
				if err != nil {
					results[name] = remote.DelayResult{Error: err.Error()}
				} else {
					results[name] = remote.DelayResult{Delay: int(d)}
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, name := range names {
		select {
		case jobs <- name:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return map[string]any{"results": results, "backend": "kernel-direct"}, err
	}
	return map[string]any{"results": results, "backend": "kernel-direct"}, nil
}

// logs streams /logs from the controller for a short window and keeps the
// tail. The mihomo log endpoint is a live stream, so a bounded read is the
// honest equivalent of the desktop app's rolling buffer.
func (b *DirectBackend) logs(ctx context.Context, in toolArgs) (any, error) {
	r, err := b.client()
	if err != nil {
		return nil, err
	}
	if err := b.probe(ctx, r); err != nil {
		return nil, err
	}
	level := in.Level
	switch level {
	case "info", "warning", "error":
	default:
		level = "info"
	}
	secretBytes, _ := os.ReadFile(filepath.Join(b.Home, "core.secret"))
	secret := strings.TrimSpace(string(secretBytes))

	streamCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet,
		"http://localhost/logs?level="+url.QueryEscape(level), nil)
	if err != nil {
		return nil, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	socket := b.socketPath()
	b.mu.Lock()
	if b.logsClient == nil || b.logsSocket != socket {
		b.logsSocket = socket
		b.logsClient = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
		}}
	}
	client := b.logsClient
	b.mu.Unlock()
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kernel logs unavailable: %w", err)
	}
	defer resp.Body.Close()
	minRank := map[string]int{"": 0, "all": 0, "info": 1, "warning": 2, "error": 3}[in.Level]
	var entries []map[string]any
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		var ev struct {
			Type    string `json:"type"`
			Payload string `json:"payload"`
		}
		if json.Unmarshal(scanner.Bytes(), &ev) != nil || ev.Payload == "" {
			continue
		}
		if logRank(ev.Type) < minRank {
			continue
		}
		entries = append(entries, map[string]any{"level": ev.Type, "text": ev.Payload})
	}
	limit := in.Limit
	if limit <= 0 || limit > 400 {
		limit = 100
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	if entries == nil {
		entries = []map[string]any{}
	}
	return map[string]any{"logs": entries, "backend": "kernel-direct"}, nil
}

func logRank(level string) int {
	switch strings.ToLower(level) {
	case "error":
		return 3
	case "warning", "warn":
		return 2
	case "info":
		return 1
	}
	return 0
}

func (b *DirectBackend) autoFallback() map[string]any {
	p := b.prefs()
	enabled, _ := p["autoFallback"].(bool)
	seconds := 30
	if v, ok := p["autoFallbackCheckSeconds"].(float64); ok && v >= 10 && v <= 300 {
		seconds = int(v)
	}
	return map[string]any{
		"enabled":      enabled,
		"checkSeconds": seconds,
		"backend":      "kernel-direct",
		"note":         "History and fallback events are kept by the running desktop app; launch Gopurr for the full picture.",
		"history":      map[string]any{},
		"failures":     map[string]any{},
		"events":       []any{},
	}
}

func (b *DirectBackend) setAutoFallback(in toolArgs) (any, error) {
	if in.Enabled == nil && in.CheckSeconds == nil {
		return nil, errors.New("enabled or checkSeconds is required")
	}
	if in.CheckSeconds != nil && (*in.CheckSeconds < 10 || *in.CheckSeconds > 300) {
		return nil, errors.New("checkSeconds must be between 10 and 300")
	}
	path := filepath.Join(b.Home, "prefs.json")
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	prefs := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &prefs); err != nil {
			return nil, fmt.Errorf("invalid prefs.json: %w", err)
		}
	}
	if in.Enabled != nil {
		prefs["autoFallback"] = *in.Enabled
	}
	if in.CheckSeconds != nil {
		prefs["autoFallbackCheckSeconds"] = *in.CheckSeconds
	}
	body, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return nil, err
	}
	body = append(body, '\n')
	tmp, err := os.CreateTemp(b.Home, ".prefs-*.json")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		return nil, err
	}
	_ = securefs.PrivateFile(path)
	return b.autoFallback(), nil
}

func (b *DirectBackend) listProfiles() (any, error) {
	raw, err := os.ReadFile(filepath.Join(b.Home, "profiles.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{"profiles": []any{}, "activeId": "", "backend": "kernel-direct"}, nil
		}
		return nil, err
	}
	var index struct {
		Profiles []struct {
			ID      string    `json:"id"`
			Name    string    `json:"name"`
			Kind    string    `json:"kind"`
			Updated time.Time `json:"updated"`
		} `json:"profiles"`
		Active string `json:"active"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, fmt.Errorf("invalid profiles.json: %w", err)
	}
	profiles := make([]map[string]any, 0, len(index.Profiles))
	for _, p := range index.Profiles {
		// Never surface URLs or local paths: they carry subscription secrets.
		profiles = append(profiles, map[string]any{
			"id":      p.ID,
			"name":    p.Name,
			"kind":    p.Kind,
			"updated": p.Updated,
			"active":  p.ID == index.Active,
		})
	}
	return map[string]any{"profiles": profiles, "activeId": index.Active, "backend": "kernel-direct"}, nil
}
