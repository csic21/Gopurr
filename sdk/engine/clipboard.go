package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"gopurr/internal/clipboard"
)

func (e *Engine) clipboardService() (*clipboard.Service, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, failure("closed", "内核已关闭")
	}
	if e.clipboard == nil {
		e.ensureMeshLocked()
	}
	if e.clipboard == nil {
		return nil, failure("unavailable", "剪贴板共享不可用")
	}
	return e.clipboard, nil
}

func (e *Engine) clipboardCall(ctx context.Context, method string, params json.RawMessage) (any, error) {
	svc, err := e.clipboardService()
	if err != nil {
		return nil, err
	}
	switch method {
	case "clipboard.status":
		if err := emptyParams(params); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "clipboard.enable":
		var p struct {
			Enabled  bool  `json:"enabled"`
			AutoSend *bool `json:"autoSend"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if err := svc.SetEnabled(ctx, p.Enabled, p.AutoSend); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "clipboard.peer.update":
		var p struct {
			DeviceID     string `json:"deviceId"`
			AllowSend    *bool  `json:"allowSend"`
			AllowReceive *bool  `json:"allowReceive"`
			ResetPin     bool   `json:"resetPin"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if p.DeviceID == "" {
			return nil, failure("invalid_params", "设备标识无效")
		}
		if p.ResetPin {
			if err := svc.ResetPeerPin(p.DeviceID); err != nil {
				return nil, err
			}
		}
		if err := svc.UpdatePeer(p.DeviceID, p.AllowSend, p.AllowReceive); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "clipboard.send":
		var p struct {
			Kind       string `json:"kind"`
			Text       string `json:"text"`
			HTML       string `json:"html"`
			DataBase64 string `json:"dataBase64"`
			DeviceID   string `json:"deviceId"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		var payload clipboard.Payload
		switch p.Kind {
		case clipboard.KindText:
			payload = clipboard.Payload{Kind: clipboard.KindText, Data: []byte(p.Text), HTML: []byte(p.HTML)}
		case clipboard.KindImage:
			raw, decErr := base64.StdEncoding.DecodeString(p.DataBase64)
			if decErr != nil {
				return nil, failure("invalid_params", "剪贴板图片数据无效")
			}
			payload = clipboard.Payload{Kind: clipboard.KindImage, Data: raw}
		default:
			return nil, failure("invalid_params", "不支持的剪贴板内容类型")
		}
		if err := svc.SendPayloadTo(ctx, payload, p.DeviceID); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "clipboard.peek", "clipboard.consume":
		var p struct {
			Token string `json:"token"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if p.Token == "" {
			return nil, failure("invalid_params", "剪贴板令牌无效")
		}
		var payload clipboard.Payload
		var ok bool
		if method == "clipboard.peek" {
			payload, ok = svc.PeekPending(p.Token)
		} else {
			payload, ok = svc.ConsumePending(p.Token)
		}
		if !ok {
			return nil, failure("expired", "剪贴板内容已过期或已清除")
		}
		defer payload.Zero()
		if payload.Kind == clipboard.KindImage {
			return map[string]any{
				"kind":       clipboard.KindImage,
				"dataBase64": base64.StdEncoding.EncodeToString(payload.Data),
			}, nil
		}
		out := map[string]any{
			"kind": clipboard.KindText,
			"text": string(payload.Data),
		}
		if len(payload.HTML) > 0 {
			out["html"] = string(payload.HTML)
		}
		return out, nil
	case "clipboard.dismiss":
		var p struct {
			Token string `json:"token"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		svc.DismissPending(p.Token)
		return map[string]any{"ok": true}, nil
	case "clipboard.offerFile":
		var p struct {
			Path     string `json:"path"`
			FileName string `json:"fileName"`
			MIME     string `json:"mime"`
			DeviceID string `json:"deviceId"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if p.Path == "" {
			return nil, failure("invalid_params", "文件路径无效")
		}
		if err := svc.OfferFileTo(ctx, p.Path, p.FileName, p.MIME, true, p.DeviceID); err != nil {
			return nil, err
		}
		return svc.Status(), nil
	case "clipboard.fileProgress":
		if err := emptyParams(params); err != nil {
			return nil, err
		}
		return svc.FileTransferProgress(), nil
	case "clipboard.cancelFile":
		if err := emptyParams(params); err != nil {
			return nil, err
		}
		svc.CancelFileTransfer()
		return map[string]any{"ok": true}, nil
	default:
		return nil, failure("unknown_method", "不支持的请求方法")
	}
}

func (e *Engine) clipboardFetchFileCall(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		Token string `json:"token"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if p.Token == "" {
		return nil, failure("invalid_params", "剪贴板令牌无效")
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, failure("closed", "内核已关闭")
	}
	closeCh := e.closeCh
	if e.clipboard == nil {
		e.ensureMeshLocked()
	}
	svc := e.clipboard
	e.mu.Unlock()
	if svc == nil {
		return nil, failure("unavailable", "剪贴板共享不可用")
	}

	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-closeCh:
			cancel()
		case <-fetchCtx.Done():
		}
	}()

	localPath, fileName, mimeType, size, err := svc.FetchPendingFile(fetchCtx, p.Token)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"path":     localPath,
		"fileName": fileName,
		"mime":     mimeType,
		"size":     size,
	}, nil
}

func (e *Engine) clipboardPollCall(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		AfterToken string `json:"afterToken"`
		WaitMs     int    `json:"waitMs"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	if p.WaitMs < 0 {
		p.WaitMs = 0
	}
	if p.WaitMs > 30000 {
		p.WaitMs = 30000
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, failure("closed", "内核已关闭")
	}
	closeCh := e.closeCh
	if e.clipboard == nil {
		e.ensureMeshLocked()
	}
	svc := e.clipboard
	e.mu.Unlock()

	if svc == nil {
		return map[string]any{"active": false}, nil
	}

	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-closeCh:
			cancel()
		case <-pollCtx.Done():
		}
	}()

	pending, active, has, err := svc.PollIncoming(pollCtx, p.AfterToken, time.Duration(p.WaitMs)*time.Millisecond)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"active": active}
	if has {
		out["pending"] = pending
	}
	return out, nil
}
