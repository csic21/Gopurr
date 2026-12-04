package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gopurr/internal/clipboard"
)

func (a *App) nativeClipboardCall(ctx context.Context, method string, p map[string]json.RawMessage) (any, error) {
	v, err := nativeMain(ctx, func() (any, error) {
		if a.clipboard == nil {
			return nil, errors.New("clipboard service unavailable")
		}
		return a.clipboard, nil
	})
	if err != nil {
		return nil, err
	}
	svc := v.(*clipboard.Service)

	switch method {
	case "desktop.clipboard.status":
		return svc.Status(), nil
	case "desktop.clipboard.enable":
		var req struct {
			Enabled  *bool `json:"enabled"`
			AutoSend *bool `json:"autoSend"`
		}
		if raw, ok := p["enabled"]; ok {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return nil, errors.New("enabled must be a boolean")
			}
			req.Enabled = &b
		} else {
			return nil, errors.New("enabled must be a boolean")
		}
		if raw, ok := p["autoSend"]; ok && string(raw) != "null" {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return nil, errors.New("autoSend must be a boolean")
			}
			req.AutoSend = &b
		}
		if err := svc.SetEnabled(ctx, *req.Enabled, req.AutoSend); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "desktop.clipboard.pair.start":
		pv, err := svc.StartPairing()
		if err != nil {
			return nil, err
		}
		return map[string]any{"pairing": pv, "status": svc.Status()}, nil
	case "desktop.clipboard.pair.join":
		deviceID := nativeString(p, "deviceId")
		code := nativeString(p, "code")
		if deviceID == "" {
			return nil, errors.New("deviceId is required")
		}
		pv, err := svc.JoinPairing(ctx, deviceID, code)
		if err != nil {
			return nil, err
		}
		return map[string]any{"pairing": pv, "status": svc.Status()}, nil
	case "desktop.clipboard.pair.confirm":
		if err := svc.ConfirmPairing(); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "desktop.clipboard.pair.cancel":
		svc.CancelPairing()
		return svc.Status(), nil
	case "desktop.clipboard.peer.update":
		deviceID := nativeString(p, "deviceId")
		if deviceID == "" {
			return nil, errors.New("deviceId is required")
		}
		var allowSend, allowReceive *bool
		if raw, ok := p["allowSend"]; ok && string(raw) != "null" {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return nil, errors.New("allowSend must be a boolean")
			}
			allowSend = &b
		}
		if raw, ok := p["allowReceive"]; ok && string(raw) != "null" {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return nil, errors.New("allowReceive must be a boolean")
			}
			allowReceive = &b
		}
		if err := svc.UpdatePeer(deviceID, allowSend, allowReceive); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "desktop.clipboard.peer.remove":
		deviceID := nativeString(p, "deviceId")
		if deviceID == "" {
			return nil, errors.New("deviceId is required")
		}
		if err := svc.RemovePeer(deviceID); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "desktop.clipboard.send":
		if err := svc.SendFromSystem(ctx, false); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	default:
		return nil, fmt.Errorf("unknown clipboard method: %s", method)
	}
}
