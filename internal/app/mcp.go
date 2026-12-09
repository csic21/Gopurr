package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopurr/internal/mcp"
	"gopurr/internal/remote"
)

// MCPInvoke executes one MCP tool against the desktop model. It is the
// in-app half of the MCP bridge: the stdio server (internal/mcp) forwards
// here via the private mcp.sock listener, so every mutation goes through
// the same webHost paths — busy gates, connection cleanup, system-proxy
// authorization prompts — as the remote web console.
//
// Tool names and arguments mirror internal/mcp.Tools. Unknown tools wrap
// mcp.ErrUnknownTool so the stdio layer can answer JSON-RPC -32602 instead
// of a generic tool error.
func (a *App) MCPInvoke(ctx context.Context, tool string, rawArgs json.RawMessage) (any, error) {
	if a == nil {
		return nil, errors.New("desktop model is unavailable")
	}
	var in struct {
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
	if len(rawArgs) > 0 && string(rawArgs) != "null" {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	in.Group = strings.TrimSpace(in.Group)
	in.Member = strings.TrimSpace(in.Member)
	in.Mode = strings.ToLower(strings.TrimSpace(in.Mode))
	in.ID = strings.TrimSpace(in.ID)
	in.Level = strings.ToLower(strings.TrimSpace(in.Level))
	for i := range in.Names {
		in.Names[i] = strings.TrimSpace(in.Names[i])
		if in.Names[i] == "" || len(in.Names[i]) > 256 {
			return nil, errors.New("invalid node name")
		}
	}

	h := webHost{a}
	switch tool {
	case "get_status":
		return h.Status(ctx)
	case "list_proxy_groups":
		groups, err := h.Groups(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"groups": groups}, nil
	case "select_proxy_node":
		if in.Group == "" || in.Member == "" || len(in.Group) > 256 || len(in.Member) > 256 {
			return nil, errors.New("group and member are required")
		}
		if err := h.Select(ctx, in.Group, in.Member); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "group": in.Group, "member": in.Member}, nil
	case "set_routing_mode":
		switch in.Mode {
		case "rule", "global", "direct":
		default:
			return nil, errors.New("invalid mode: want rule, global or direct")
		}
		if err := h.SetMode(ctx, in.Mode); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "mode": in.Mode}, nil
	case "test_node_delay":
		if in.Group == "" && len(in.Names) == 0 {
			return nil, errors.New("group or names is required")
		}
		results, err := h.Delay(ctx, in.Group, in.Names)
		if err != nil && results == nil {
			return nil, err
		}
		return map[string]any{"results": results}, err
	case "set_system_proxy":
		if in.Enabled == nil {
			return nil, errors.New("enabled is required")
		}
		if err := h.SetSystemProxy(ctx, *in.Enabled); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "enabled": *in.Enabled}, nil
	case "set_tun":
		if in.Enabled == nil {
			return nil, errors.New("enabled is required")
		}
		if err := h.SetTun(ctx, *in.Enabled); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "enabled": *in.Enabled}, nil
	case "list_connections":
		conns, err := h.Connections(ctx)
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
		return map[string]any{"connections": conns, "total": total}, nil
	case "close_connection":
		if in.ID == "" || len(in.ID) > 512 {
			return nil, errors.New("connection id is required")
		}
		if err := h.CloseConnection(ctx, in.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": in.ID}, nil
	case "close_all_connections":
		if err := h.CloseAllConnections(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "get_logs":
		entries, err := h.Logs(ctx)
		if err != nil {
			return nil, err
		}
		minRank := 0
		switch in.Level {
		case "info":
			minRank = 1
		case "warning":
			minRank = 2
		case "error":
			minRank = 3
		case "", "all":
		default:
			return nil, errors.New("invalid level")
		}
		filtered := make([]remote.LogEntry, 0, len(entries))
		for _, e := range entries {
			if logRankGopurr(e.Level) >= minRank {
				filtered = append(filtered, e)
			}
		}
		limit := in.Limit
		if limit <= 0 || limit > 400 {
			limit = 100
		}
		if len(filtered) > limit {
			filtered = filtered[len(filtered)-limit:]
		}
		return map[string]any{"logs": filtered}, nil
	case "reload_kernel":
		return a.mcpReloadKernel(ctx)
	case "list_profiles":
		return a.mcpListProfiles(ctx)
	case "get_auto_fallback":
		return a.fbSnapshot(), nil
	case "set_auto_fallback":
		if in.Enabled == nil && in.CheckSeconds == nil {
			return nil, errors.New("enabled or checkSeconds is required")
		}
		if in.CheckSeconds != nil && (*in.CheckSeconds < 10 || *in.CheckSeconds > 300) {
			return nil, errors.New("checkSeconds must be between 10 and 300")
		}
		err := a.changePrefs(func(p *Prefs) {
			if in.Enabled != nil {
				p.AutoFallback = *in.Enabled
			}
			if in.CheckSeconds != nil {
				p.AutoFallbackCheckSeconds = *in.CheckSeconds
			}
		})
		if err != nil {
			return nil, err
		}
		return a.fbSnapshot(), nil
	default:
		return nil, fmt.Errorf("%w: %s", mcp.ErrUnknownTool, tool)
	}
}

func logRankGopurr(level string) int {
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

func (a *App) mcpReloadKernel(ctx context.Context) (any, error) {
	if a.k == nil {
		return nil, errors.New(tr("内核客户端没有初始化"))
	}
	if _, err := nativeMain(ctx, func() (any, error) {
		if busyNetwork(a) {
			return nil, errors.New(tr("网络操作进行中，请稍后重试"))
		}
		a.Reload()
		return nil, nil
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "accepted": true}, nil
}

// mcpListProfiles never returns subscription URLs or local paths.
func (a *App) mcpListProfiles(ctx context.Context) (any, error) {
	v, err := nativeMain(ctx, func() (any, error) {
		if a.store == nil {
			return map[string]any{"profiles": []any{}, "activeId": ""}, nil
		}
		active := a.store.ActiveID()
		items := a.store.List()
		profiles := make([]any, 0, len(items))
		for _, p := range items {
			profiles = append(profiles, map[string]any{
				"id":      p.ID,
				"name":    p.Name,
				"kind":    p.Kind,
				"updated": p.Updated,
				"active":  p.ID == active,
			})
		}
		return map[string]any{"profiles": profiles, "activeId": active}, nil
	})
	if err != nil {
		return nil, err
	}
	return v, nil
}
