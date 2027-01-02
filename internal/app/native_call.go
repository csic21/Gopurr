package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"go.yaml.in/yaml/v3"

	"gopurr/internal/applications"
	"gopurr/internal/backup"
	"gopurr/internal/patch"
	"gopurr/internal/preview"
	"gopurr/internal/profile"
	"gopurr/internal/securefs"
	"gopurr/internal/workflow"
)

func nativeParams(raw json.RawMessage) (map[string]json.RawMessage, error) {
	p := map[string]json.RawMessage{}
	if len(raw) == 0 {
		return p, nil
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("invalid desktop parameters: %w", err)
	}
	if p == nil {
		return nil, errors.New("desktop parameters must be an object")
	}
	return p, nil
}
func nativeString(p map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(p[key], &s)
	return s
}
func nativeBool(p map[string]json.RawMessage, key string) bool {
	var b bool
	_ = json.Unmarshal(p[key], &b)
	return b
}
func nativePatchBytes(p map[string]json.RawMessage, keys ...string) ([]byte, error) {
	if len(p) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	written := 0
	writeField := func(k string, raw json.RawMessage) error {
		if len(raw) == 0 {
			return nil
		}
		if written > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(raw)
		written++
		return nil
	}
	if len(keys) == 0 {
		for k, raw := range p {
			if err := writeField(k, raw); err != nil {
				return nil, err
			}
		}
	} else {
		for _, k := range keys {
			if raw, ok := p[k]; ok {
				if err := writeField(k, raw); err != nil {
					return nil, err
				}
			}
		}
	}
	if written == 0 {
		return nil, nil
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func nativeMerge(p map[string]json.RawMessage, v any, keys ...string) error {
	patchBytes, err := nativePatchBytes(p, keys...)
	if err != nil || len(patchBytes) == 0 {
		return err
	}
	return json.Unmarshal(patchBytes, v)
}

// NativeCall is the authenticated, local desktop RPC entry point. It never
// opens an old UI dialog: filesystem paths and confirmations come from NSH.
func (a *App) NativeCall(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if a == nil {
		return nil, errors.New("desktop model is unavailable")
	}
	p, err := nativeParams(raw)
	if err != nil {
		return nil, err
	}
	requiredBool := ""
	switch method {
	case "desktop.systemProxy.set", "desktop.tun.set", "desktop.mesh.autoConnect", "desktop.mesh.services":
		requiredBool = "enabled"
	case "desktop.mesh.block":
		requiredBool = "blocked"
	}
	if requiredBool != "" {
		var value bool
		field, ok := p[requiredBool]
		if !ok || string(field) == "null" || json.Unmarshal(field, &value) != nil {
			return nil, fmt.Errorf("%s must be a boolean", requiredBool)
		}
	}
	h := webHost{a}
	switch method {
	case "desktop.snapshot":
		var known map[string]string
		if rawKnown, ok := p["known"]; ok && len(rawKnown) > 0 && string(rawKnown) != "null" {
			if err := json.Unmarshal(rawKnown, &known); err != nil {
				return nil, fmt.Errorf("invalid desktop parameters: %w", err)
			}
		}
		return a.NativeSnapshotIncremental(ctx, nativeString(p, "page"), nativeString(p, "scopeId"), known)
	case "desktop.group.select":
		return nil, h.Select(ctx, nativeString(p, "group"), nativeString(p, "member"))
	case "desktop.group.delay", "desktop.node.delay":
		var names []string
		_ = json.Unmarshal(p["names"], &names)
		if n := nativeString(p, "name"); n != "" {
			names = []string{n}
		}
		return h.Delay(ctx, nativeString(p, "group"), names)
	case "desktop.mode.set":
		return nil, h.SetMode(ctx, nativeString(p, "mode"))
	case "desktop.systemProxy.set":
		return nil, h.SetSystemProxy(ctx, nativeBool(p, "enabled"))
	case "desktop.tun.set":
		return nil, h.SetTun(ctx, nativeBool(p, "enabled"))
	case "desktop.connections.close":
		return nil, h.CloseConnection(ctx, nativeString(p, "id"))
	case "desktop.connections.closeAll":
		return nil, h.CloseAllConnections(ctx)
	case "desktop.logs.clear":
		return nil, h.ClearLogs(ctx)
	case "desktop.applications.scan":
		return applications.Discover(ctx)
	case "desktop.applications.inspect":
		return applications.Inspect(ctx, nativeString(p, "path"))
	case "desktop.profiles.get":
		return nativeMain(ctx, func() (any, error) {
			if a.store == nil {
				return nil, errors.New("profile store unavailable")
			}
			id := nativeString(p, "id")
			item, e := a.store.Get(id)
			if e != nil {
				return nil, e
			}
			body, e := a.store.Content(id)
			if e != nil {
				return nil, e
			}
			return struct {
				profile.Profile
				Content string `json:"content"`
			}{Profile: item, Content: string(body)}, nil
		})
	case "desktop.profiles.export":
		return nativeMain(ctx, func() (any, error) {
			if a.store == nil {
				return nil, errors.New("profile store unavailable")
			}
			id := nativeString(p, "id")
			item, e := a.store.Get(id)
			if e != nil {
				return nil, e
			}
			body, e := a.store.Content(id)
			if e != nil {
				return nil, e
			}
			out, e := patch.ExportProfile(body, a.ov.Library, a.profileOverrides(id))
			if e != nil {
				return nil, e
			}
			return map[string]any{
				"id":       item.ID,
				"name":     item.Name,
				"fileName": profile.ExportFileName(item.Name),
				"content":  string(out),
			}, nil
		})
	case "desktop.profiles.import", "desktop.profiles.createLocal", "desktop.profiles.update", "desktop.profiles.updateAll", "desktop.profiles.edit", "desktop.profiles.activate", "desktop.profiles.delete", "desktop.profiles.aggregate", "desktop.profiles.aggregatePreview":
		return a.nativeProfileCall(ctx, method, p)
	case "desktop.proxies.parse":
		return profile.ParseProxyInputsWithMode(nativeString(p, "text"), nativeString(p, "mode")), nil
	case "desktop.proxies.editor":
		return a.nativeProxyEditor(ctx, nativeString(p, "id"))
	case "desktop.proxies.exportNode":
		return a.nativeExportProxyNode(ctx, p)
	case "desktop.proxies.save":
		return a.nativeSaveProxies(ctx, p)
	case "desktop.rules.save", "desktop.features.save", "desktop.features.policy":
		return a.nativeSaveOverrides(ctx, method, p)
	case "desktop.library.save":
		return a.nativeModelJob(ctx, func(w *App) (any, error) {
			next := w.ov
			if e := nativeMerge(p, &next, "library", "templateIds"); e != nil {
				return nil, e
			}
			applied, e := w.commitOverrideLibrary(next)
			return map[string]any{"applied": applied}, e
		}, func(w *App) { a.ov = w.ov })
	case "desktop.runtime.local.save":
		return a.nativeModelJob(ctx, func(w *App) (any, error) {
			if w.store.ActiveID() != "" {
				return nil, errors.New("select the local configuration before editing it")
			}
			if err := w.saveLocalConfig(nativeString(p, "yaml")); err != nil {
				return nil, err
			}
			return map[string]any{"saved": true}, nil
		}, func(w *App) { a.cfgText = w.cfgText })
	case "desktop.network.save":
		return a.nativeSaveNetwork(ctx, p)
	case "desktop.mesh.action", "desktop.mesh.services", "desktop.mesh.block", "desktop.mesh.autoConnect", "desktop.mesh.probe", "desktop.mesh.shortcut", "desktop.mesh.shortcut.save", "desktop.mesh.shortcut.forget":
		return a.nativeMeshCall(ctx, method, p)
	case "desktop.clipboard.status", "desktop.clipboard.enable", "desktop.clipboard.peer.update", "desktop.clipboard.send", "desktop.clipboard.saveFile", "desktop.clipboard.dismissFile", "desktop.clipboard.fileProgress", "desktop.clipboard.cancelFile":
		return a.nativeClipboardCall(ctx, method, p)
	}
	return nativeMain(ctx, func() (any, error) {
		switch method {
		case "desktop.page.set":
			page := nativeString(p, "page")
			for _, n := range navItems {
				if n.id == page {
					a.NativeSetPage(page)
					return nil, nil
				}
			}
			return nil, errors.New("unknown desktop page")
		case "desktop.logs.export":
			return nil, securefs.WriteFile(nativeString(p, "path"), []byte(nativeString(p, "text")), 0600)
		case "desktop.prefs.save":
			if wrapped, ok := p["prefs"]; ok {
				var err error
				p, err = nativeParams(wrapped)
				if err != nil {
					return nil, err
				}
			}
			patchBytes, err := nativePatchBytes(p)
			if err != nil {
				return nil, err
			}
			next := a.Prefs()
			if len(patchBytes) > 0 {
				if err := json.Unmarshal(patchBytes, &next); err != nil {
					return nil, err
				}
			}
			if err := a.changePrefs(func(cur *Prefs) {
				previousHours := cur.AutoUpdateHours
				if len(patchBytes) > 0 {
					_ = json.Unmarshal(patchBytes, cur)
				}
				if previousHours == 0 && cur.AutoUpdateHours > 0 {
					cur.LastAutoUpdate = time.Now()
				}
			}); err != nil {
				return nil, err
			}
			return a.Prefs(), nil
		case "desktop.kernel.toggle":
			if a.k == nil {
				return nil, errors.New("kernel unavailable")
			}
			if busyNetwork(a) {
				return nil, errors.New(tr("网络操作进行中，请稍后重试"))
			}
			a.Toggle()
			return map[string]any{"accepted": true}, nil
		case "desktop.kernel.reload", "desktop.engine.reload":
			if a.k == nil {
				return nil, errors.New("kernel unavailable")
			}
			if busyNetwork(a) {
				return nil, errors.New(tr("网络操作进行中，请稍后重试"))
			}
			a.Reload()
			return map[string]any{"accepted": true}, nil
		case "desktop.runtime.config":
			readOnly := a.store != nil && a.store.ActiveID() != ""
			body := []byte(a.cfgText)
			var err error
			if readOnly {
				body, err = a.configBytes()
				if err != nil {
					return nil, err
				}
			}
			return map[string]any{"yaml": string(body), "readOnly": readOnly, "source": a.configSource()}, nil

		case "desktop.runtime.reveal":
			return map[string]any{"path": a.dir}, nil
		case "desktop.remote.get":
			return a.remoteConfigSnapshot(), nil
		case "desktop.remote.token":
			return map[string]any{"token": a.remoteConfigSnapshot().Token}, nil
		case "desktop.remote.regenerateToken":
			if a.remoteBusy {
				return nil, errors.New("remote access operation in progress")
			}
			a.regenerateRemoteToken()
			return map[string]any{"accepted": true}, nil
		case "desktop.remote.save":
			if a.remoteBusy {
				return nil, errors.New("remote access operation in progress")
			}
			cfg := a.remoteConfigSnapshot()
			if err := nativeMerge(p, &cfg); err != nil {
				return nil, err
			}
			if cfg.Bind != "127.0.0.1" && cfg.Bind != "0.0.0.0" {
				return nil, errors.New("choose localhost or LAN listen address")
			}
			a.remoteEnabled, a.remoteBindIdx, a.remotePortDraft, a.remoteToken, a.remoteTrustProxy = cfg.Enabled, remoteBindIndex(cfg.Bind), strconv.Itoa(cfg.Port), cfg.Token, cfg.TrustProxy
			a.remoteError = ""
			a.requestRemoteSettings()
			if a.remoteError != "" {
				return nil, errors.New(a.remoteError)
			}
			return map[string]any{"accepted": true}, nil
		case "desktop.service.install", "desktop.service.restart", "desktop.service.uninstall":
			if a.k == nil {
				return nil, errors.New("kernel unavailable")
			}
			if busyNetwork(a) {
				return nil, errors.New(tr("网络操作进行中，请稍后重试"))
			}
			a.changeService(strings.TrimPrefix(method, "desktop.service."))
			_, busy, e := a.svcState()
			if e != "" && !busy {
				return nil, errors.New(e)
			}
			return map[string]any{"accepted": busy}, nil
		case "desktop.diagnostics.start":
			a.diagURL = nativeString(p, "url")
			if a.diagURL == "" {
				a.diagURL = a.Prefs().TestURL
			}
			a.startDiagnostics()
			if a.diagError != "" {
				return nil, errors.New(a.diagError)
			}
			return map[string]any{"accepted": true}, nil
		case "desktop.diagnostics.report":
			steps, sites, _ := a.diagnosticSnapshot()
			return map[string]any{"text": diagnosticReport(steps, sites)}, nil
		case "desktop.diagnostics.cancel":
			a.cancelDiagnostics()
			return nil, nil
		case "desktop.backup.export":
			if !a.beginProfileWork() {
				return nil, errors.New(tr("订阅正在更新，请稍后重试"))
			}
			defer a.endProfileWork()
			s, err := a.backupSnapshot()
			if err != nil {
				return nil, err
			}
			return nil, backup.Write(nativeString(p, "path"), s)
		case "desktop.backup.inspect", "desktop.backup.restore":
			if busyNetwork(a) {
				return nil, errors.New(tr("网络操作进行中，请稍后重试"))
			}
			s, err := backup.Read(nativeString(p, "path"))
			if err != nil {
				return nil, err
			}
			_, _, count, err := a.prepareRestore(s)
			if err != nil {
				return nil, err
			}
			if method == "desktop.backup.inspect" {
				var index struct {
					Profiles []profile.Profile `json:"profiles"`
				}
				_ = json.Unmarshal(s.Files["profiles.json"], &index)
				items := []any{}
				for _, item := range index.Profiles {
					items = append(items, map[string]any{"id": item.ID, "name": item.Name, "kind": item.Kind})
				}
				return map[string]any{"version": s.Version, "created": s.Created, "profiles": items, "count": count}, nil
			}
			return nil, a.restoreBackup(s)
		default:
			return nil, fmt.Errorf("unsupported desktop method: %s", method)
		}
	})
}

func (a *App) nativeSaveOverrides(ctx context.Context, method string, p map[string]json.RawMessage) (any, error) {
	result := make(chan error, 1)
	_, err := nativeMain(ctx, func() (any, error) {
		id := nativeString(p, "id")
		next, local := a.ov, a.profileOverrides(nativeString(p, "id"))
		if id != "" {
			if a.store == nil {
				return nil, errors.New("profile store unavailable")
			}
			if _, err := a.store.Get(id); err != nil {
				return nil, err
			}
		}
		switch method {
		case "desktop.rules.save":
			if id == "" {
				if err := nativeMerge(p, &next, "extraRules", "mergeYaml", "appRules", "templateIds"); err != nil {
					return nil, err
				}
			} else {
				if _, ok := p["appRules"]; ok {
					return nil, errors.New("application rules have global scope")
				}
				if err := nativeMerge(p, &local, "extraRules", "mergeYaml", "templateIds"); err != nil {
					return nil, err
				}
			}
		case "desktop.proxies.save":
			return nil, errors.New("handled by nativeSaveProxies")
		default:
			if method == "desktop.features.policy" {
				key := "dnsPolicy"
				if nativeString(p, "kind") == "sniffer" {
					key = "snifferPolicy"
				} else if nativeString(p, "kind") != "dns" {
					return nil, errors.New("unknown feature")
				}
				p[key] = p["enabled"]
			}
			if id != "" {
				if _, ok := p["sniffer"]; ok {
					return nil, errors.New("sniffer settings have global scope")
				}
				if _, ok := p["snifferPolicy"]; ok {
					return nil, errors.New("sniffer policy has global scope")
				}
			}
			if id == "" {
				if err := nativeMerge(p, &next, "dns", "sniffer"); err != nil {
					return nil, err
				}
			} else {
				if err := nativeMerge(p, &local, "dns"); err != nil {
					return nil, err
				}
			}
			if _, ok := p["dns"]; ok {
				if _, explicit := p["dnsPolicy"]; !explicit {
					if id == "" {
						next.DNSEnable = nil
					} else {
						local.DNSEnable = nil
					}
				}
			}
			if _, ok := p["sniffer"]; ok {
				if _, explicit := p["snifferPolicy"]; !explicit {
					next.SnifferEnable = nil
				}
			}

			if raw, ok := p["dnsPolicy"]; ok {
				var policy *bool
				if err := json.Unmarshal(raw, &policy); err != nil {
					return nil, err
				}
				if id == "" {
					next.DNSEnable = policy
				} else {
					local.DNSEnable = policy
				}
			}
			if raw, ok := p["snifferPolicy"]; ok {
				if err := json.Unmarshal(raw, &next.SnifferEnable); err != nil {
					return nil, err
				}
			}
			if next.DNS != nil {
				if err := next.DNS.Validate(); err != nil {
					return nil, err
				}
			}
			if local.DNS != nil {
				if err := local.DNS.Validate(); err != nil {
					return nil, err
				}
			}
			if next.Sniffer != nil {
				if err := next.Sniffer.Validate(); err != nil {
					return nil, err
				}
			}
		}
		a.requestOverrideChange(id, next, local, func(_ bool, e error) { result <- e })
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	select {
	case err := <-result:
		return map[string]any{"saved": err == nil}, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *App) nativeSaveProxies(ctx context.Context, p map[string]json.RawMessage) (any, error) {
	id := nativeString(p, "id")
	var edits *patch.ProxyEdits
	if rawEdits, ok := p["edits"]; ok && len(rawEdits) > 0 && string(rawEdits) != "null" {
		if err := json.Unmarshal(rawEdits, &edits); err != nil {
			return nil, err
		}
	}
	var isPureLocal bool
	_, err := nativeMain(ctx, func() (any, error) {
		if a.store == nil {
			return nil, errors.New("profile store unavailable")
		}
		if id == "" {
			id = a.store.ActiveID()
		}
		if id == "" {
			return nil, errors.New("choose a profile before editing its proxies")
		}
		item, err := a.store.Get(id)
		if err != nil {
			return nil, err
		}
		isPureLocal = item.IsPureLocal()
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	if isPureLocal {
		return a.nativeModelJob(ctx, func(w *App) (any, error) {
			raw, err := w.store.Content(id)
			if err != nil {
				return nil, err
			}
			local := w.profileOverrides(id)
			pruned, deletedLocal := patch.PruneDeletedLocalNodeRefs(local.ProxyEdits, edits)
			nextRaw := raw
			if pruned != nil {
				nextRaw, err = patch.PreviewProxyEdits(raw, pruned)
				if err != nil {
					return nil, err
				}
			}
			if err := patch.ValidateDeletedNodeRefs(nextRaw, deletedLocal); err != nil {
				return nil, err
			}
			nextLocal := local
			nextLocal.ProxyEdits = nil
			active := w.store.ActiveID() == id
			running := active && w.k != nil && w.k.RunningForChange()
			global := w.runtimeOverrides()
			if !active {
				global.ExtraRules, global.AppRules, global.TunEnable = nil, nil, false
			}
			candidate, err := patch.ApplyLayers(nextRaw, global, nextLocal)
			if err != nil {
				return nil, fmt.Errorf(tr("配置验证失败：%w"), err)
			}
			if err := patch.ValidateDeletedNodeRefs(candidate, deletedLocal); err != nil {
				return nil, err
			}
			var previous []byte
			if running {
				previous, err = w.lastAcceptedConfig()
				if err != nil {
					return nil, err
				}
			}
			attempted := false
			_, err = w.store.UpdateContentContext(ctx, id, nextRaw, &nextLocal, func(_ profile.Profile, _ []byte) error {
				if running {
					attempted = true
					return w.k.Start(candidate)
				}
				return nil
			})
			if err != nil && attempted {
				err = errors.Join(err, w.k.Start(previous))
			}
			return map[string]any{"saved": err == nil, "applied": err == nil && attempted}, err
		}, nil)
	}

	result := make(chan error, 1)
	var applied bool
	_, err = nativeMain(ctx, func() (any, error) {
		if a.store == nil {
			return nil, errors.New("profile store unavailable")
		}
		if _, err := a.store.Get(id); err != nil {
			return nil, err
		}
		local := a.profileOverrides(id)
		raw, err := a.store.Content(id)
		if err != nil {
			return nil, err
		}
		pruned, deletedLocal := patch.PruneDeletedLocalNodeRefs(local.ProxyEdits, edits)
		if err := patch.RejectNewMissingGroupMembers(raw, local.ProxyEdits, pruned); err != nil {
			return nil, err
		}
		if cleaned, changed := patch.PruneDanglingGroupMembers(raw, pruned); changed {
			pruned = cleaned
		}
		local.ProxyEdits = pruned
		if len(deletedLocal) > 0 {
			global := a.runtimeOverrides()
			if id != a.store.ActiveID() {
				global.ExtraRules, global.AppRules, global.TunEnable = nil, nil, false
			}
			candidate, err := patch.ApplyLayers(raw, global, local)
			if err != nil {
				return nil, fmt.Errorf(tr("配置验证失败：%w"), err)
			}
			if err := patch.ValidateDeletedNodeRefs(candidate, deletedLocal); err != nil {
				return nil, err
			}
		}
		a.requestOverrideChange(id, a.ov, local, func(didApply bool, e error) {
			applied = didApply
			result <- e
		})
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	select {
	case err := <-result:
		return map[string]any{"saved": err == nil, "applied": err == nil && applied}, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *App) nativeSaveNetwork(ctx context.Context, p map[string]json.RawMessage) (any, error) {
	var work networkSettingsChange
	_, err := nativeMain(ctx, func() (any, error) {
		if !a.beginOverrideChange() {
			return nil, errors.New(tr("网络操作进行中，请稍后重试"))
		}
		next := a.ov
		if err := nativeMerge(p, &next, "mixedPort", "allowLan", "ipv6", "unified", "tunStack", "tunAutoRoute"); err != nil {
			a.endOverrideChange()
			return nil, err
		}
		a.resetNetworkDraft()
		a.mixedPortDraft, a.lanOn, a.ipv6On, a.unifiedOn, a.tunStackPick = strconv.Itoa(next.MixedPort), next.AllowLAN, next.IPv6, next.Unified, next.TunStack
		var err error
		work, err = a.prepareNetworkSettings()
		if err != nil {
			a.endOverrideChange()
			return nil, err
		}
		work.next.TunAutoRout = next.TunAutoRout
		work.nextRaw, err = a.configBytesFor(work.next)
		if err != nil {
			a.endOverrideChange()
			return nil, err
		}
		a.networkGeneration.Add(1)
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	r := work.run()
	return nativeMain(context.WithoutCancel(ctx), func() (any, error) {
		defer a.endOverrideChange()
		a.commitNetworkSettings(work, r)
		return map[string]any{"saved": r.err == nil}, r.err
	})
}

// newNativeWorker builds an isolated worker App from immutable snapshots on
// the main thread so background transactions and offline previews share one
// consistent initialization path instead of ad-hoc partial struct literals.
func (a *App) newNativeWorker(withRuntime bool) *App {
	ov := a.ov
	if withRuntime {
		ov = a.runtimeOverrides()
	}
	w := &App{
		k:         a.k,
		mgr:       a.mgr,
		store:     a.store,
		ov:        ov,
		ovPath:    a.ovPath,
		cfgText:   a.cfgText,
		cfgPath:   a.cfgPath,
		dir:       a.dir,
		modeToken: a.modeToken,
		prefs:     a.Prefs(),
		prefsPath: a.prefsPath,
		delays:    map[string]uint16{},
	}
	w.meshClient = a.meshClient
	w.meshReservedPort.Store(a.meshReservedPort.Load())
	return w
}

// Build a worker model from immutable snapshots. It shares only the locked
// profile store and kernel client; private editor/cache fields stay isolated.
// The real model's busy gate excludes imports, auto refreshes and switches for
// the whole transaction. The final cache/preference publication runs on main.
func (a *App) nativeModelJob(ctx context.Context, fn func(*App) (any, error), publish func(*App)) (any, error) {
	var worker *App
	_, err := nativeMain(ctx, func() (any, error) {
		if a.store == nil {
			return nil, errors.New("profile store unavailable")
		}
		if !a.beginOverrideChange() {
			return nil, errors.New(tr("网络操作进行中，请稍后重试"))
		}
		a.networkGeneration.Add(1)
		worker = a.newNativeWorker(true)
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	value, workErr := fn(worker)
	_, err = nativeMain(context.WithoutCancel(ctx), func() (any, error) {
		defer a.endOverrideChange()
		a.featureCacheAt = time.Time{}
		a.cancelDelayTest()
		a.proxyGroup = ""
		if workErr == nil {
			if publish != nil {
				publish(worker)
			}
			a.notice = ""
		} else {
			a.setSubErr(workErr.Error())
		}
		return nil, nil
	})
	return value, errors.Join(workErr, err)
}

func (a *App) nativeProfileCall(ctx context.Context, method string, p map[string]json.RawMessage) (any, error) {
	id := nativeString(p, "id")
	if method == "desktop.profiles.aggregatePreview" {
		var spec profile.AggregateSpec
		if err := json.Unmarshal(p["spec"], &spec); err != nil {
			return nil, err
		}
		includeYaml := true
		if rawFlag, ok := p["includeYaml"]; ok && len(rawFlag) > 0 && string(rawFlag) != "null" {
			if err := json.Unmarshal(rawFlag, &includeYaml); err != nil {
				return nil, err
			}
		}
		return nativeMain(ctx, func() (any, error) {
			if a.store == nil {
				return nil, errors.New("profile store unavailable")
			}
			raw, stats, err := a.store.BuildAggregate(spec)
			if err != nil {
				return nil, err
			}
			names := stats.Names
			truncated := false
			if len(names) > 200 {
				names = names[:200]
				truncated = true
			}
			if names == nil {
				names = []string{}
			}
			statsOut := map[string]any{
				"input":      stats.Input,
				"matched":    stats.Output + stats.Duplicates,
				"output":     stats.Output,
				"duplicates": stats.Duplicates,
			}
			if includeYaml {
				return map[string]any{"yaml": string(raw), "stats": statsOut, "names": names, "truncated": truncated}, nil
			}
			return map[string]any{"stats": statsOut, "names": names, "truncated": truncated}, nil
		})
	}
	return a.nativeModelJob(ctx, func(w *App) (any, error) {
		switch method {
		case "desktop.profiles.createLocal":
			var nodes []patch.ProxyNode
			if rawNodes, ok := p["nodes"]; ok && len(rawNodes) > 0 && string(rawNodes) != "null" {
				if err := json.Unmarshal(rawNodes, &nodes); err != nil {
					return nil, err
				}
			}
			item, err := w.importManagedProfileContext(ctx, func(accept func(profile.Profile, []byte) error) (profile.Profile, error) {
				return w.store.CreateLocal(ctx, nativeString(p, "name"), nodes, accept)
			})
			if err != nil {
				return nil, err
			}
			if nativeBool(p, "activate") && w.store.ActiveID() != item.ID {
				if err := w.activateManagedProfile(ctx, item.ID); err != nil {
					return nil, err
				}
			}
			return map[string]any{"profile": item, "active": w.store.ActiveID() == item.ID}, nil
		case "desktop.profiles.import":
			var updateHours *int
			if rawHours, ok := p["updateHours"]; ok && len(rawHours) > 0 && string(rawHours) != "null" {
				var hours int
				if err := json.Unmarshal(rawHours, &hours); err != nil {
					return nil, err
				}
				updateHours = &hours
			}
			userAgent := nativeString(p, "userAgent")
			useProxy := nativeBool(p, "useProxy")
			item, err := w.importManagedProfileContext(ctx, func(accept func(profile.Profile, []byte) error) (profile.Profile, error) {
				switch {
				case nativeString(p, "url") != "":
					return workflow.Import(ctx, w.store, workflow.ImportSource{
						Name:        nativeString(p, "name"),
						URL:         nativeString(p, "url"),
						UserAgent:   userAgent,
						UseProxy:    useProxy,
						UpdateHours: updateHours,
					}, accept)
				case nativeString(p, "path") != "":
					return workflow.Import(ctx, w.store, workflow.ImportSource{Name: nativeString(p, "name"), Path: nativeString(p, "path")}, accept)
				case p["content"] != nil:
					return workflow.Import(ctx, w.store, workflow.ImportSource{Name: nativeString(p, "name"), YAML: nativeString(p, "content")}, accept)
				default:
					return profile.Profile{}, errors.New("provide subscription URL, local path or YAML content")
				}
			})
			if err == nil && nativeBool(p, "activate") && w.store.ActiveID() != item.ID {
				err = w.activateManagedProfile(ctx, item.ID)
			}
			return item, err

		case "desktop.profiles.update":
			return nil, w.refreshManagedProfileContext(ctx, id)
		case "desktop.profiles.updateAll":
			var failures []error
			for _, item := range w.store.List() {
				if item.Kind == profile.KindURL {
					if err := w.refreshManagedProfileContext(ctx, item.ID); err != nil {
						failures = append(failures, fmt.Errorf("%s: %w", item.Name, err))
					}
				}
			}
			return nil, errors.Join(failures...)
		case "desktop.profiles.edit":
			var item profile.Profile
			if err := json.Unmarshal(p["profile"], &item); err != nil {
				return nil, err
			}
			return nil, w.store.Edit(item)
		case "desktop.profiles.delete":
			if w.store.ActiveID() == id {
				return nil, errors.New(tr("正在使用的订阅不能直接删除，请先启用其他配置"))
			}
			return nil, w.store.RemoveContext(ctx, id)
		case "desktop.profiles.activate":
			return nil, w.activateManagedProfile(ctx, id)
		case "desktop.profiles.aggregate":
			var spec profile.AggregateSpec
			if err := json.Unmarshal(p["spec"], &spec); err != nil {
				return nil, err
			}
			active := id != "" && w.store.ActiveID() == id
			old, err := w.lastAcceptedConfig()
			if err != nil && active {
				return nil, err
			}
			running := active && w.k != nil && w.k.RunningForChange()
			attempted := false
			item, stats, err := w.store.SaveAggregate(id, nativeString(p, "name"), spec, func(raw []byte) error {
				candidate, err := patch.ApplyLayers(raw, w.runtimeOverrides(), w.profileOverrides(id))
				if err != nil {
					return err
				}
				if running {
					attempted = true
					return w.k.Start(candidate)
				}
				return nil
			})
			if err != nil && attempted {
				err = errors.Join(err, w.k.Start(old))
			}
			return map[string]any{"profile": item, "stats": nativeJSON(stats)}, err
		default:
			return nil, errors.New("unknown profile operation")
		}
	}, nil)
}

func (a *App) nativeProxyEditor(ctx context.Context, id string) (any, error) {
	type editorSnapshot struct {
		id         string
		activeID   string
		prof       profile.Profile
		store      *profile.Store
		global     patch.Overrides
		local      patch.ProfileOverrides
		kernelHome string
	}
	snapVal, err := nativeMain(ctx, func() (any, error) {
		if a.store == nil {
			return nil, errors.New("profile store unavailable")
		}
		targetID := id
		if targetID == "" {
			targetID = a.store.ActiveID()
		}
		prof, err := a.store.Get(targetID)
		if err != nil {
			return nil, err
		}
		local := patch.ProfileOverrides{}
		if prof.Overrides != nil {
			local = *prof.Overrides
		}
		return editorSnapshot{
			id:         targetID,
			activeID:   a.store.ActiveID(),
			prof:       prof,
			store:      a.store,
			global:     cloneOverrides(a.runtimeOverrides()),
			local:      local,
			kernelHome: filepath.Join(a.dir, "mihomo"),
		}, nil
	})
	if err != nil {
		return nil, err
	}
	snap := snapVal.(editorSnapshot)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := snap.store.Content(snap.id)
	if err != nil {
		return nil, errors.New("cannot load proxy editor: " + err.Error())
	}
	baseGlobal := snap.global
	baseGlobal.AppRules, baseGlobal.ExtraRules = nil, nil
	if snap.id != snap.activeID {
		baseGlobal.TunEnable = false
	}
	baseLocal := snap.local
	baseLocal.ProxyEdits, baseLocal.ExtraRules = nil, nil
	baseRaw, err := patch.ProxyEditorBase(raw, baseGlobal, baseLocal)
	if err != nil {
		return nil, errors.New("cannot load proxy editor: " + err.Error())
	}
	var baseDoc struct {
		Proxies   []map[string]any            `yaml:"proxies"`
		Groups    []preview.Group             `yaml:"proxy-groups"`
		Providers map[string]preview.Provider `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal(baseRaw, &baseDoc); err != nil {
		return nil, errors.New("cannot load proxy editor: " + err.Error())
	}
	edits := snap.local.ProxyEdits
	type editorNode struct {
		source  string
		localID string
		name    string
		typ     string
		server  string
		port    int
		options map[string]any
		missing bool
		hasBase bool
		base    patch.ProxyNode
	}
	type editorGroup struct {
		source         string
		name           string
		typ            string
		members        []string
		membersTouched bool
		deleted        bool
		missing        bool
		hasBase        bool
		base           patch.ProxyGroup
	}
	baseNodes := make(map[string]patch.ProxyNode, len(baseDoc.Proxies))
	nodeEntries := make([]*editorNode, 0, len(baseDoc.Proxies))
	nodeByKey := make(map[string]*editorNode, len(baseDoc.Proxies))
	for _, m := range baseDoc.Proxies {
		name, _ := m["name"].(string)
		typ, _ := m["type"].(string)
		server, _ := m["server"].(string)
		port, _ := strconv.Atoi(fmt.Sprint(m["port"]))
		delete(m, "name")
		delete(m, "server")
		delete(m, "port")
		for _, k := range []string{"type", "username", "password", "uuid", "cipher"} {
			if v, ok := m[k]; ok && v == nil {
				delete(m, k)
			}
		}
		bn := patch.ProxyNode{Name: name, Type: typ, Server: server, Port: port, Options: m}
		baseNodes[name] = bn
		en := &editorNode{
			source:  name,
			name:    name,
			typ:     typ,
			server:  server,
			port:    port,
			options: m,
			hasBase: true,
			base:    bn,
		}
		nodeEntries = append(nodeEntries, en)
		nodeByKey[name] = en
	}
	baseGroups := make(map[string]patch.ProxyGroup, len(baseDoc.Groups))
	baseGroupMeta := make(map[string]preview.Group, len(baseDoc.Groups))
	groupEntries := make([]*editorGroup, 0, len(baseDoc.Groups))
	groupByKey := make(map[string]*editorGroup, len(baseDoc.Groups))
	for _, g := range baseDoc.Groups {
		baseGroupMeta[g.Name] = g
		bg := patch.ProxyGroup{Name: g.Name, Type: g.Type, Members: g.Proxies}
		baseGroups[g.Name] = bg
		eg := &editorGroup{
			source:  g.Name,
			name:    g.Name,
			typ:     g.Type,
			members: g.Proxies,
			hasBase: true,
			base:    bg,
		}
		groupEntries = append(groupEntries, eg)
		groupByKey[g.Name] = eg
	}

	editedNodes := map[string]bool{}
	groupEditsBySource := map[string]patch.GroupEdit{}
	editsIdx := edits.TargetIndex()
	if edits != nil {
		for _, ne := range edits.Nodes {
			key := ne.Source
			if key == "" {
				key = "local:" + ne.LocalID
			}
			editedNodes[key] = true
			en := nodeByKey[key]
			if en == nil {
				en = &editorNode{source: ne.Source, localID: ne.LocalID, name: ne.Source, missing: ne.Source != ""}
				nodeByKey[key] = en
				nodeEntries = append(nodeEntries, en)
			}
			merged := patch.MergeProxyOptions(baseNodes[ne.Source].Options, ne.Options)
			for _, k := range []string{"type", "username", "password", "uuid", "cipher"} {
				if v, ok := merged[k]; ok && v == nil {
					delete(merged, k)
				}
			}
			en.options = merged
			en.typ = ""
			if v := merged["type"]; v != nil {
				en.typ = fmt.Sprint(v)
			}
			if ne.Name != nil {
				en.name = *ne.Name
			}
			if ne.Server != nil {
				en.server = *ne.Server
			}
			if ne.Port != nil {
				en.port = *ne.Port
			}
		}
		nextNewGroup := 0
		for _, ge := range edits.Groups {
			if ge.Source != "" {
				groupEditsBySource[ge.Source] = ge
			}
			key := ge.Source
			if key == "" {
				nextNewGroup++
				key = fmt.Sprintf("new:%d", nextNewGroup)
			}
			eg := groupByKey[key]
			if eg == nil {
				eg = &editorGroup{source: ge.Source, name: ge.Source, typ: "select", missing: ge.Source != ""}
				groupByKey[key] = eg
				groupEntries = append(groupEntries, eg)
			}
			if ge.Name != nil {
				eg.name = *ge.Name
			}
			if ge.Type != nil {
				eg.typ = *ge.Type
			}
			if ge.Members != nil {
				eg.members = slices.Clone(*ge.Members)
				eg.membersTouched = true
			}
			if len(ge.AppendMembers) > 0 {
				if !eg.membersTouched {
					rewritten := make([]string, len(eg.members), len(eg.members)+len(ge.AppendMembers))
					for i, name := range eg.members {
						rewritten[i] = editsIdx.Target(name)
					}
					eg.members = rewritten
				}
				eg.members = append(eg.members, ge.AppendMembers...)
				eg.membersTouched = true
			}
			eg.deleted = ge.Delete
		}
	}

	providerNodes := []map[string]any{}
	providerNames := make([]string, 0, len(baseDoc.Providers))
	for name := range baseDoc.Providers {
		providerNames = append(providerNames, name)
	}
	sort.Strings(providerNames)
	for _, provName := range providerNames {
		prov := baseDoc.Providers[provName]
		pNodes := prov.Payload
		if prov.Type != "inline" {
			path := prov.Path
			if path == "" && prov.Type == "http" {
				path = C.Path.GetPathByHash("proxies", prov.URL)
			}
			if cached, _, ok := preview.ReadProvider(snap.kernelHome, path, profile.MaxDocumentBytes); ok {
				pNodes = cached
			}
		}
		for _, pn := range pNodes {
			providerNodes = append(providerNodes, map[string]any{
				"provider": provName,
				"name":     prov.Override.Prefix + pn.Name + prov.Override.Suffix,
				"type":     pn.Type,
			})
		}
	}

	nodes := make([]any, 0, len(nodeEntries))
	groups := make([]any, 0, len(groupEntries))
	options := make([]string, 2, 2+len(nodeEntries)+len(groupEntries))
	options[0], options[1] = "DIRECT", "REJECT"
	for _, en := range nodeEntries {
		if !en.missing {
			var password, uuid, cipher string
			if v := en.options["password"]; v != nil {
				password = fmt.Sprint(v)
			}
			if v := en.options["uuid"]; v != nil {
				uuid = fmt.Sprint(v)
			}
			if v := en.options["cipher"]; v != nil {
				cipher = fmt.Sprint(v)
			}
			if (en.typ == "ss" || en.typ == "trojan" || en.typ == "hysteria2") && password == "" {
				return nil, fmt.Errorf("%s", tr("请填写节点密码"))
			}
			if (en.typ == "vmess" || en.typ == "vless") && strings.TrimSpace(uuid) == "" {
				return nil, fmt.Errorf("%s", tr("请填写节点 UUID"))
			}
			if en.typ == "ss" && strings.TrimSpace(cipher) == "" {
				return nil, fmt.Errorf("%s", tr("请填写加密方式"))
			}
		}
		key := en.source
		if key == "" {
			key = "local:" + en.localID
		}
		var baseVal any
		if en.source != "" && en.hasBase {
			baseVal = map[string]any{
				"name":    en.base.Name,
				"type":    en.base.Type,
				"server":  en.base.Server,
				"port":    en.base.Port,
				"options": en.base.Options,
			}
		}
		nodes = append(nodes, map[string]any{
			"source":  en.source,
			"localId": en.localID,
			"name":    en.name,
			"type":    en.typ,
			"server":  en.server,
			"port":    en.port,
			"options": en.options,
			"edited":  editedNodes[key],
			"missing": en.missing,
			"base":    baseVal,
		})
		options = append(options, en.name)
	}
	for _, eg := range groupEntries {
		var baseVal any
		inheritedMembers := []string{}
		if eg.source != "" && eg.hasBase {
			baseVal = map[string]any{
				"name":    eg.base.Name,
				"type":    eg.base.Type,
				"members": eg.base.Members,
			}
			inheritedMembers = make([]string, len(eg.base.Members))
			for i, m := range eg.base.Members {
				inheritedMembers[i] = editsIdx.Target(m)
			}
		}
		appendMembers := []string{}
		explicit := eg.source == ""
		edited := eg.source == ""
		if ge, ok := groupEditsBySource[eg.source]; ok && eg.source != "" {
			edited = true
			if ge.Members != nil {
				explicit = true
			}
			if len(ge.AppendMembers) > 0 {
				appendMembers = append(appendMembers, ge.AppendMembers...)
			}
		}
		members := eg.members
		if members == nil {
			members = []string{}
		}
		meta := baseGroupMeta[eg.source]
		use := meta.Use
		if use == nil {
			use = []string{}
		}
		groups = append(groups, map[string]any{
			"source":           eg.source,
			"name":             eg.name,
			"type":             eg.typ,
			"members":          members,
			"inheritedMembers": inheritedMembers,
			"appendMembers":    appendMembers,
			"explicit":         explicit,
			"explicitMembers":  explicit,
			"edited":           edited,
			"missing":          eg.missing,
			"deleted":          eg.deleted,
			"use":              use,
			"includeAll":       meta.IncludeAll || meta.IncludeAllProxies || meta.IncludeAllProviders,
			"base":             baseVal,
		})
		if !eg.deleted {
			options = append(options, eg.name)
		}
	}
	return map[string]any{
		"id":             snap.id,
		"profileId":      snap.prof.ID,
		"profileName":    snap.prof.Name,
		"profileKind":    snap.prof.Kind,
		"isPureLocal":    snap.prof.IsPureLocal(),
		"nodes":          nodes,
		"groups":         groups,
		"edits":          edits,
		"options":        options,
		"availableNames": options,
		"providerNodes":  providerNodes,
	}, nil
}

func (a *App) nativeExportProxyNode(ctx context.Context, p map[string]json.RawMessage) (any, error) {
	reqID := nativeString(p, "id")
	targetName := strings.TrimSpace(nativeString(p, "name"))
	targetSource := strings.TrimSpace(nativeString(p, "source"))
	targetLocalID := strings.TrimSpace(nativeString(p, "localId"))
	if targetName == "" && targetSource == "" && targetLocalID == "" {
		return nil, errors.New(tr("未找到要导出的节点"))
	}
	type exportSnapshot struct {
		id         string
		activeID   string
		store      *profile.Store
		global     patch.Overrides
		local      patch.ProfileOverrides
		kernelHome string
	}
	snapVal, err := nativeMain(ctx, func() (any, error) {
		if a.store == nil {
			return nil, errors.New("profile store unavailable")
		}
		targetID := reqID
		if targetID == "" {
			targetID = a.store.ActiveID()
		}
		prof, err := a.store.Get(targetID)
		if err != nil {
			return nil, err
		}
		local := patch.ProfileOverrides{}
		if prof.Overrides != nil {
			local = *prof.Overrides
		}
		return exportSnapshot{
			id:         targetID,
			activeID:   a.store.ActiveID(),
			store:      a.store,
			global:     cloneOverrides(a.runtimeOverrides()),
			local:      local,
			kernelHome: filepath.Join(a.dir, "mihomo"),
		}, nil
	})
	if err != nil {
		return nil, err
	}
	snap := snapVal.(exportSnapshot)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := snap.store.Content(snap.id)
	if err != nil {
		return nil, errors.New("cannot load proxy editor: " + err.Error())
	}
	baseGlobal := snap.global
	baseGlobal.AppRules, baseGlobal.ExtraRules = nil, nil
	if snap.id != snap.activeID {
		baseGlobal.TunEnable = false
	}
	baseLocal := snap.local
	baseLocal.ProxyEdits, baseLocal.ExtraRules = nil, nil
	baseRaw, err := patch.ProxyEditorBase(raw, baseGlobal, baseLocal)
	if err != nil {
		return nil, errors.New("cannot load proxy editor: " + err.Error())
	}
	var baseDoc struct {
		Proxies   []map[string]any `yaml:"proxies"`
		Providers map[string]struct {
			Type     string           `yaml:"type"`
			Path     string           `yaml:"path"`
			URL      string           `yaml:"url"`
			Payload  []map[string]any `yaml:"payload"`
			Override struct {
				Prefix string `yaml:"additional-prefix"`
				Suffix string `yaml:"additional-suffix"`
			} `yaml:"override"`
		} `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal(baseRaw, &baseDoc); err != nil {
		return nil, errors.New("cannot load proxy editor: " + err.Error())
	}
	type resolvedNode struct {
		source  string
		localID string
		node    patch.ProxyNode
		missing bool
	}
	baseBySource := make(map[string]patch.ProxyNode, len(baseDoc.Proxies))
	entries := make([]*resolvedNode, 0, len(baseDoc.Proxies))
	byKey := make(map[string]*resolvedNode, len(baseDoc.Proxies))
	for _, m := range baseDoc.Proxies {
		name, _ := m["name"].(string)
		typ, _ := m["type"].(string)
		server, _ := m["server"].(string)
		port, _ := strconv.Atoi(fmt.Sprint(m["port"]))
		delete(m, "name")
		delete(m, "server")
		delete(m, "port")
		for _, k := range []string{"type", "username", "password", "uuid", "cipher"} {
			if v, ok := m[k]; ok && v == nil {
				delete(m, k)
			}
		}
		pn := patch.ProxyNode{Name: name, Type: typ, Server: server, Port: port, Options: m}
		baseBySource[name] = pn
		rn := &resolvedNode{source: name, node: pn}
		entries = append(entries, rn)
		byKey[name] = rn
	}
	if edits := snap.local.ProxyEdits; edits != nil {
		for _, ne := range edits.Nodes {
			key := ne.Source
			if key == "" {
				key = "local:" + ne.LocalID
			}
			rn := byKey[key]
			if rn == nil {
				rn = &resolvedNode{source: ne.Source, localID: ne.LocalID, missing: ne.Source != ""}
				rn.node.Name = ne.Source
				byKey[key] = rn
				entries = append(entries, rn)
			}
			merged := patch.MergeProxyOptions(baseBySource[ne.Source].Options, ne.Options)
			for _, k := range []string{"type", "username", "password", "uuid", "cipher"} {
				if v, ok := merged[k]; ok && v == nil {
					delete(merged, k)
				}
			}
			rn.node.Options = merged
			rn.node.Type = ""
			if v := merged["type"]; v != nil {
				rn.node.Type = fmt.Sprint(v)
			}
			if ne.Name != nil {
				rn.node.Name = *ne.Name
			}
			if ne.Server != nil {
				rn.node.Server = *ne.Server
			}
			if ne.Port != nil {
				rn.node.Port = *ne.Port
			}
		}
	}
	var found *patch.ProxyNode
	for _, rn := range entries {
		if rn.missing {
			continue
		}
		if targetLocalID != "" && rn.localID == targetLocalID {
			n := rn.node
			found = &n
			break
		}
		if targetLocalID == "" && targetSource != "" && rn.source == targetSource {
			n := rn.node
			found = &n
			break
		}
	}
	if found == nil && targetLocalID == "" && targetSource == "" && targetName != "" {
		for _, rn := range entries {
			if !rn.missing && rn.node.Name == targetName {
				n := rn.node
				found = &n
				break
			}
		}
	}
	if found == nil && targetName != "" && len(baseDoc.Providers) > 0 {
		names := make([]string, 0, len(baseDoc.Providers))
		for name := range baseDoc.Providers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, provName := range names {
			prov := baseDoc.Providers[provName]
			var provBytes []byte
			if prov.Type == "inline" && len(prov.Payload) > 0 {
				provBytes, _ = yaml.Marshal(map[string]any{"proxies": prov.Payload})
			} else if prov.Type != "inline" {
				provPath := prov.Path
				if provPath == "" && prov.Type == "http" {
					provPath = C.Path.GetPathByHash("proxies", prov.URL)
				}
				if rawProv, _, ok := preview.ReadProviderBytes(snap.kernelHome, provPath, profile.MaxDocumentBytes); ok {
					provBytes = rawProv
				}
			}
			if n, ok := profile.ResolveProviderProxyNode(provBytes, prov.Override.Prefix, prov.Override.Suffix, targetName); ok {
				found = &n
				break
			}
		}
	}
	if found == nil {
		return nil, errors.New(tr("未找到要导出的节点"))
	}
	return profile.ExportProxyNode(*found)
}
