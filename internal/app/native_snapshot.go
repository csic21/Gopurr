package app

// The desktop bridge deliberately lives beside the original model. Native
// clients share its accepted configuration, transactional writes and recovery
// policy rather than maintaining a second desktop engine or preference store.
import (
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode"
	"unsafe"

	"gopurr/internal/buildinfo"
	"gopurr/internal/core"
	"gopurr/internal/diagnostic"
	"gopurr/internal/kernel"
	"gopurr/internal/mesh"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
	"gopurr/internal/remote"
)

// nativeMain completes a model operation on the main thread. The completion
// channel also supports asynchronous dispatchers used by isolated bridge tests.
func nativeMain(ctx context.Context, fn func() (any, error)) (any, error) {
	type response struct {
		value any
		err   error
	}
	done := make(chan response, 1)
	runOnMain(func() {
		if err := ctx.Err(); err != nil {
			done <- response{err: err}
			return
		}
		v, e := fn()
		done <- response{v, e}
	})
	// Once dispatch committed its result, a simultaneous deadline must not
	// discard it: callers may have reserved a transaction's busy gate.
	select {
	case r := <-done:
		return r.value, r.err
	default:
	}
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type nativeStructField struct {
	index int
	key   string
}

var nativeStructMetaCache sync.Map // map[reflect.Type][]nativeStructField

func nativeStructFields(t reflect.Type) []nativeStructField {
	if cached, ok := nativeStructMetaCache.Load(t); ok {
		return cached.([]nativeStructField)
	}
	fields := make([]nativeStructField, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if comma := strings.IndexByte(tag, ','); comma >= 0 {
			tag = tag[:comma]
		}
		if tag == "-" {
			continue
		}
		if tag == "" {
			tag = nativeKey(f.Name)
		}
		fields = append(fields, nativeStructField{index: i, key: tag})
	}
	actual, _ := nativeStructMetaCache.LoadOrStore(t, fields)
	return actual.([]nativeStructField)
}

// nativeJSON normalizes structs lacking JSON tags (mesh, update, diagnostic,
// core), while preserving already tagged keys and arbitrary map keys.
func nativeJSON(v any) any { return nativeValue(reflect.ValueOf(v)) }
func nativeValue(v reflect.Value) any {
	if !v.IsValid() {
		return nil
	}
	if v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		return nativeValue(v.Elem())
	}
	if v.CanInterface() {
		if _, ok := v.Interface().(json.Marshaler); ok {
			return v.Interface()
		}
		// encoding/json also uses MarshalText for values such as netip.Addr.
		// Reflecting their private fields would turn device IPs into {}.
		if _, ok := v.Interface().(encoding.TextMarshaler); ok {
			return v.Interface()
		}
	}
	switch v.Kind() {
	case reflect.Struct:
		fields := nativeStructFields(v.Type())
		out := make(map[string]any, len(fields))
		for _, f := range fields {
			out[f.key] = nativeValue(v.Field(f.index))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return nil
		}
		out := make(map[string]any, v.Len())
		it := v.MapRange()
		for it.Next() {
			if it.Key().Kind() == reflect.String {
				out[it.Key().String()] = nativeValue(it.Value())
			}
		}
		return out
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return nil
		}
		out := make([]any, v.Len())
		for i := 0; i < v.Len(); i++ {
			out[i] = nativeValue(v.Index(i))
		}
		return out
	case reflect.String:
		return v.String()
	default:
		if v.CanInterface() {
			return v.Interface()
		}
		return nil
	}
}

var nativeKeyPrefixes = [...]string{"DNS", "URL", "SSH", "RDP", "VNC", "TCP", "UDP", "IPv6", "IPs", "IP", "OS", "ID"}

func nativeKey(s string) string {
	if s == "" {
		return s
	}
	if s[0] < 128 {
		if s[0] < 'A' || s[0] > 'Z' {
			return s
		}
	} else if !unicode.IsUpper(rune(s[0])) {
		return s
	}
	for _, a := range nativeKeyPrefixes {
		if strings.HasPrefix(s, a) {
			return strings.ToLower(a) + s[len(a):]
		}
	}
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			ascii = false
			break
		}
	}
	if ascii {
		n := 1
		for n < len(s) && s[n] >= 'A' && s[n] <= 'Z' {
			if n+1 < len(s) && s[n+1] >= 'a' && s[n+1] <= 'z' {
				break
			}
			n++
		}
		return strings.ToLower(s[:n]) + s[n:]
	}
	rs := []rune(s)
	n := 1
	for n < len(rs) && unicode.IsUpper(rs[n]) {
		if n+1 < len(rs) && unicode.IsLower(rs[n+1]) {
			break
		}
		n++
	}
	return strings.ToLower(string(rs[:n])) + string(rs[n:])
}

type nativeTrafficPoint struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

type nativeMeshShortcut struct {
	Kind     string    `json:"kind"`
	Port     uint16    `json:"port"`
	User     string    `json:"user"`
	LastUsed time.Time `json:"lastUsed"`
}

type nativeDiagnosticStep struct {
	Name     string           `json:"name"`
	State    diagnostic.State `json:"state"`
	Detail   string           `json:"detail"`
	Duration time.Duration    `json:"duration"`
}

func nativeShortcuts(in map[string]mesh.Shortcut) map[string]nativeMeshShortcut {
	if in == nil {
		return nil
	}
	out := make(map[string]nativeMeshShortcut, len(in))
	for id, s := range in {
		out[id] = nativeMeshShortcut{Kind: s.Kind, Port: s.Port, User: s.User, LastUsed: s.LastUsed}
	}
	return out
}

func nativeDiagnosticSteps(in []diagnostic.Step) []nativeDiagnosticStep {
	if in == nil {
		return nil
	}
	out := make([]nativeDiagnosticStep, len(in))
	for i, s := range in {
		out[i] = nativeDiagnosticStep{Name: s.Name, State: s.State, Detail: s.Detail, Duration: s.Duration}
	}
	return out
}
func nativeError(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

type nativeRule struct {
	Type    string `json:"type"`
	Payload string `json:"payload"`
	Adapter string `json:"adapter"`
}

type rulesRevisionCache struct {
	k     *kernel.Kernel
	slice []core.Rule // retained so GC cannot reuse the backing array address while cached
	ptr   *core.Rule
	len   int
	cap   int
	rev   string
}

type groupsRevisionCache struct {
	k       *kernel.Kernel
	slice   []core.Group // retained so GC cannot reuse the backing array address while cached
	ptr     *core.Group
	len     int
	cap     int
	fullRev string
	slimRev string
}

func hashProfilesRevision(active string, items []profile.Profile, inspected map[string]profile.ProfileInspect) string {
	h := newSigHasher()
	h.writeString(active)
	h.writeUint64(uint64(len(items)))
	for _, p := range items {
		h.writeString(p.ID)
		h.writeString(p.Name)
		h.writeString(p.Kind)
		h.writeString(p.Path)
		h.writeString(p.URL)
		h.writeUint64(uint64(p.Updated.UnixNano()))
		_, zoneOff := p.Updated.Zone()
		h.writeUint64(uint64(zoneOff))
		h.writeUint64(uint64(p.Info.Upload))
		h.writeUint64(uint64(p.Info.Download))
		h.writeUint64(uint64(p.Info.Total))
		h.writeUint64(uint64(p.Info.Expire))
		h.writeString(p.UserAgent)
		if p.UpdateHours == nil {
			h.writeByte(0)
		} else {
			h.writeByte(1)
			h.writeUint64(uint64(*p.UpdateHours))
		}
		h.writeBool(p.UseProxy)
		h.writeBool(p.ID == active)
		h.writeBool(p.IsAggregate())
		h.writeBool(p.IsPureLocal())
		inspect := inspected[p.ID]
		h.writeUint64(uint64(inspect.NodeCount))
		h.writeUint64(uint64(inspect.LocalNodeCount))
		h.writeUint64(uint64(inspect.EditedNodeCount))
		h.writeUint64(uint64(inspect.EditedGroupCount))
		h.writeUint64(uint64(inspect.ExtraRuleCount))
		h.writeUint64(uint64(inspect.TemplateCount))
		h.writeString(inspect.LastError)
		h.writeUint64(uint64(len(inspect.DependentAggregates)))
		for _, dep := range inspect.DependentAggregates {
			h.writeString(dep.ID)
			h.writeString(dep.Name)
		}
		if inspect.Aggregate == nil {
			h.writeByte(0)
		} else {
			h.writeByte(1)
			h.writeUint64(uint64(len(inspect.Aggregate.Sources)))
			for _, src := range inspect.Aggregate.Sources {
				h.writeString(src.ID)
				h.writeString(src.Prefix)
			}
			h.writeString(inspect.Aggregate.Include)
			h.writeString(inspect.Aggregate.Exclude)
			h.writeBool(inspect.Aggregate.Dedupe)
		}
	}
	sum := h.sum()
	return fmt.Sprintf("profiles:%016x%016x", sum[0], sum[1])
}

func hashCoreGroups(kGroups []core.Group) (fullRev, slimRev string) {
	if len(kGroups) == 0 {
		return "full:empty", "slim:empty"
	}
	hf := newSigHasher()
	hs := newSigHasher()
	hf.writeBool(false)
	hs.writeBool(true)
	hf.writeUint64(uint64(len(kGroups)))
	hs.writeUint64(uint64(len(kGroups)))
	for _, g := range kGroups {
		global := g.Name == "GLOBAL"
		hf.writeString(g.Name)
		hf.writeString(g.Type)
		hf.writeString(g.Now)
		hf.writeBool(g.Hidden)
		hf.writeBool(global)
		hs.writeString(g.Name)
		hs.writeString(g.Type)
		hs.writeString(g.Now)
		hs.writeBool(g.Hidden)
		hs.writeBool(global)

		hf.writeUint64(uint64(len(g.Members)))
		for _, name := range g.Members {
			hf.writeString(name)
			hf.writeString(g.MemberTypes[name])
			if delay, ok := g.Delays[name]; ok {
				hf.writeBool(true)
				hf.writeByte(1)
				hf.writeUint64(uint64(delay))
			} else {
				hf.writeBool(false)
				hf.writeByte(0)
			}
		}
	}
	sf := hf.sum()
	ss := hs.sum()
	return fmt.Sprintf("full:%016x%016x", sf[0], sf[1]), fmt.Sprintf("slim:%016x%016x", ss[0], ss[1])
}

func (a *App) coreGroupsRevisions(kGroups []core.Group) (string, string) {
	if len(kGroups) == 0 {
		return "full:empty", "slim:empty"
	}
	ptr := unsafe.SliceData(kGroups)
	n, c := len(kGroups), cap(kGroups)
	a.snapshotRevMu.Lock()
	if a.groupsRevCache.k == a.k && a.groupsRevCache.ptr == ptr && a.groupsRevCache.len == n && a.groupsRevCache.cap == c {
		fullRev, slimRev := a.groupsRevCache.fullRev, a.groupsRevCache.slimRev
		a.snapshotRevMu.Unlock()
		return fullRev, slimRev
	}
	a.snapshotRevMu.Unlock()

	fullRev, slimRev := hashCoreGroups(kGroups)
	a.snapshotRevMu.Lock()
	a.groupsRevCache = groupsRevisionCache{k: a.k, slice: kGroups, ptr: ptr, len: n, cap: c, fullRev: fullRev, slimRev: slimRev}
	a.snapshotRevMu.Unlock()
	return fullRev, slimRev
}

func (a *App) effectiveRulesRevision(kRules []core.Rule) string {
	if kRules == nil {
		return "rules:nil"
	}
	if len(kRules) == 0 {
		return "rules:empty"
	}
	ptr := unsafe.SliceData(kRules)
	n, c := len(kRules), cap(kRules)
	a.snapshotRevMu.Lock()
	if a.rulesRevCache.k == a.k && a.rulesRevCache.ptr == ptr && a.rulesRevCache.len == n && a.rulesRevCache.cap == c {
		rev := a.rulesRevCache.rev
		a.snapshotRevMu.Unlock()
		return rev
	}
	a.snapshotRevMu.Unlock()

	h := newSigHasher()
	h.writeUint64(uint64(n))
	for _, r := range kRules {
		h.writeString(r.Type)
		h.writeString(r.Payload)
		h.writeString(r.Adapter)
	}
	sum := h.sum()
	rev := fmt.Sprintf("rules:%d:%016x%016x", n, sum[0], sum[1])

	a.snapshotRevMu.Lock()
	a.rulesRevCache = rulesRevisionCache{k: a.k, slice: kRules, ptr: ptr, len: n, cap: c, rev: rev}
	a.snapshotRevMu.Unlock()
	return rev
}

func (a *App) snapshotGroups(slim bool, knownRev string) ([]remote.Group, int, string, bool, error) {
	if a == nil || a.k == nil {
		return nil, 0, "", false, errors.New(tr("内核客户端没有初始化"))
	}
	if !a.k.RunningCached() {
		groups, count, rev, skipped := a.previewGroupsOfflineSnapshot(slim, knownRev)
		return groups, count, rev, skipped, nil
	}
	kGroups := a.k.Groups()
	count := len(kGroups)
	fullRev, slimRev := a.coreGroupsRevisions(kGroups)
	rev := fullRev
	if slim {
		rev = slimRev
	}
	if knownRev != "" && knownRev == rev {
		return nil, count, rev, true, nil
	}
	out := make([]remote.Group, 0, len(kGroups))
	for _, group := range kGroups {
		item := remote.Group{
			Name:    group.Name,
			Type:    group.Type,
			Now:     group.Now,
			Hidden:  group.Hidden,
			Global:  group.Name == "GLOBAL",
			Members: []remote.Member{},
		}
		if !slim {
			item.Members = make([]remote.Member, 0, len(group.Members))
			for _, name := range group.Members {
				member := remote.Member{Name: name, Type: group.MemberTypes[name]}
				if delay, ok := group.Delays[name]; ok {
					value := int(delay)
					member.Delay = &value
					member.DelayKnown = true
				}
				item.Members = append(item.Members, member)
			}
		}
		out = append(out, item)
	}
	return out, count, rev, false, nil
}

// NativeSnapshot returns only the heavyweight collection for the visible page.
// Common navigation, network controls and preferences are present on every page.
func (a *App) NativeSnapshot(ctx context.Context, page, scopeID string) (map[string]any, error) {
	return a.NativeSnapshotIncremental(ctx, page, scopeID, nil)
}

// NativeSnapshotIncremental returns the page snapshot and omits unchanged
// heavyweight collections when known revision tokens match.
func (a *App) NativeSnapshotIncremental(ctx context.Context, page, scopeID string, known map[string]string) (map[string]any, error) {
	if a == nil {
		return nil, errors.New("desktop model is unavailable")
	}
	var featureWork bool
	var signature featureSignature
	var scopeKey scopeFeatureKey
	var featureGlobal patch.Overrides
	var featureLocal patch.ProfileOverrides
	var featureSource []byte
	var featureStore *profile.Store
	var featureID string
	var active string
	var cacheFeatures bool
	revisions := map[string]string{}
	var unchanged []string
	v, err := nativeMain(ctx, func() (any, error) {
		status := remote.Status{Version: buildinfo.Version, Mode: a.modeToken, SystemProxy: a.sysApplied, Tun: a.tunOn, AutoFallback: a.Prefs().AutoFallback, AutoFallbackEvent: a.fbLastEventSummary(), Notice: a.notice, Busy: busyNetwork(a), SystemProxyAvailable: systemProxyAvailable()}
		status.Error = a.sysErrText()
		if status.Error == "" {
			status.Error = a.tunErrText()
		}
		if status.Error == "" {
			status.Error = a.initErr
		}
		installed, busy, serviceErr := a.svcState()
		status.TunInstalled = installed
		ov := cloneOverrides(a.ov)
		out := map[string]any{"apiVersion": float64(2), "desktop": true, "page": a.page, "status": status, "prefs": a.Prefs(), "network": ov, "service": map[string]any{"installed": installed, "busy": busy, "error": serviceErr, "needsUpdate": false}, "capabilities": map[string]any{"desktop": true, "systemProxy": systemProxyAvailable(), "tun": a.k != nil && a.k.IsRoot()}}
		out["startup"] = map[string]any{"showWindow": a.nativeShow}
		if a.mgr != nil {
			out["service"].(map[string]any)["needsUpdate"] = a.mgr.ServiceNeedsUpdate() || a.mgr.ServiceVersionSkew()
		}
		active = ""
		profilesRev := "profiles:nil"
		if a.store == nil {
			revisions["profiles"] = profilesRev
			if known["profiles"] != "" && known["profiles"] == profilesRev {
				unchanged = append(unchanged, "profiles")
			} else {
				out["profiles"] = []any{}
			}
		} else {
			active = a.store.ActiveID()
			items := a.store.List()
			inspected := a.store.InspectProfiles(items)
			profilesRev = hashProfilesRevision(active, items, inspected)
			revisions["profiles"] = profilesRev
			if known["profiles"] != "" && known["profiles"] == profilesRev {
				unchanged = append(unchanged, "profiles")
			} else {
				profiles := make([]any, 0, len(items))
				for _, p := range items {
					source := p.Kind
					if p.IsFile() && p.Path != "" {
						source = filepath.Base(p.Path)
					}
					if u, e := url.Parse(p.URL); e == nil && u.Hostname() != "" {
						source = u.Hostname()
					}
					inspect := inspected[p.ID]
					entry := map[string]any{
						"id":                  p.ID,
						"name":                p.Name,
						"kind":                p.Kind,
						"source":              source,
						"updated":             p.Updated,
						"info":                p.Info,
						"userAgent":           p.UserAgent,
						"updateHours":         p.UpdateHours,
						"useProxy":            p.UseProxy,
						"active":              p.ID == active,
						"isAggregate":         p.IsAggregate(),
						"hasPath":             p.Path != "",
						"isPureLocal":         p.IsPureLocal(),
						"nodeCount":           float64(inspect.NodeCount),
						"localNodeCount":      float64(inspect.LocalNodeCount),
						"editedNodeCount":     float64(inspect.EditedNodeCount),
						"editedGroupCount":    float64(inspect.EditedGroupCount),
						"extraRuleCount":      float64(inspect.ExtraRuleCount),
						"templateCount":       float64(inspect.TemplateCount),
						"lastError":           inspect.LastError,
						"dependentAggregates": inspect.DependentAggregates,
					}
					if inspect.Aggregate != nil {
						entry["aggregate"] = inspect.Aggregate
					}
					profiles = append(profiles, entry)
				}
				out["profiles"] = profiles
			}
		}
		out["activeProfile"] = active

		var scopeLocal patch.ProfileOverrides
		var hasScopeLocal bool
		if scopeID != "" && (page == "rules" || page == "settings" || page == "proxies" || page == "") {
			if a.store == nil {
				return nil, errors.New("profile store is unavailable")
			}
			scopeProf, e := a.store.Get(scopeID)
			if e != nil {
				return nil, e
			}
			if scopeProf.Overrides != nil {
				scopeLocal = cloneProfileOverrides(*scopeProf.Overrides)
			}
			hasScopeLocal = true
		}

		signature = a.featureSignature()
		featureID = active
		if scopeID != "" {
			featureID = scopeID
		}
		if featureID != "" {
			if featureID == scopeID && hasScopeLocal {
				featureLocal = scopeLocal
			} else {
				featureLocal = a.profileOverrides(featureID)
			}
		}

		var dns patch.DNSSettings
		var sniff patch.SnifferSettings
		var featureErr error
		cacheFeatures = scopeID == "" || scopeID == active
		if cacheFeatures {
			dns, sniff, featureErr = a.featureDNS, a.featureSniffer, a.featureCacheError
			featureWork = a.featureCacheAt.IsZero() || signature != a.featureKey
		} else {
			scopeKey = a.scopeFeatureKey(featureID, signature)
			if entry, ok := a.lookupScopeFeatures(scopeKey); ok {
				dns, sniff, featureErr = entry.dns, entry.sniffer, entry.err
				featureWork = false
			} else {
				featureWork = true
			}
		}
		if featureWork {
			featureGlobal = cloneOverrides(a.runtimeOverrides())
			featureSource = []byte(a.cfgText)
			featureStore = a.store
			if featureID != "" && featureID != active {
				featureGlobal.ExtraRules, featureGlobal.AppRules, featureGlobal.TunEnable = nil, nil, false
			}
		}

		dnsPolicy := ov.DNSEnable
		if featureID != "" && featureLocal.DNSEnable != nil {
			dnsPolicy = cloneBoolPtr(featureLocal.DNSEnable)
		}
		out["features"] = map[string]any{"dns": cloneDNSSettings(dns), "sniffer": cloneSnifferSettings(sniff), "dnsPolicy": dnsPolicy, "snifferPolicy": ov.SnifferEnable, "error": nativeError(featureErr)}
		_, hist := a.snapshot()
		history := make([]nativeTrafficPoint, len(hist))
		for i, s := range hist {
			history[i] = nativeTrafficPoint{Up: s.up, Down: s.down}
		}
		out["history"] = history
		out["health"] = map[string]any{"runtime": a.networkRuntime, "checked": a.networkChecked, "error": a.networkErr, "proxyError": a.proxyReadErr, "proxyChanged": a.proxyChanged}
		if page == "rules" || page == "settings" || page == "proxies" || page == "" {
			scope := map[string]any{"id": scopeID, "extraRules": ov.ExtraRules, "mergeYaml": ov.MergeYAML, "dns": ov.DNS, "dnsEnable": ov.DNSEnable, "templateIds": ov.TemplateIDs, "proxyEdits": nil}
			if scopeID != "" {
				scope = map[string]any{"id": scopeID, "extraRules": scopeLocal.ExtraRules, "mergeYaml": scopeLocal.MergeYAML, "dns": scopeLocal.DNS, "dnsEnable": scopeLocal.DNSEnable, "templateIds": scopeLocal.TemplateIDs, "proxyEdits": scopeLocal.ProxyEdits}
			}
			out["scope"], out["library"], out["appRules"] = scope, ov.Library, ov.AppRules
		}
		if page == "mesh" || page == "" {
			if a.meshClient != nil {
				s := a.meshClient.Snapshot()
				s.Status.ProxyPassword = ""
				s.Status.ProxyAddress = ""
				out["mesh"] = nativeJSON(s)
			}
			a.loadMeshShortcuts()
			out["meshShortcuts"] = nativeShortcuts(a.meshShortcuts)
			out["meshAccess"] = map[string]any{"ready": a.meshAccessReady(), "error": a.meshRouteError, "preparing": a.meshPreparePending, "prepareError": a.meshPrepareError}
			if a.clipboard != nil {
				out["clipboard"] = a.clipboard.Status()
			}
		}
		out["autoFallback"] = a.fbSnapshot()
		if page == "settings" || page == "" {
			steps, sites, running := a.diagnosticSnapshot()
			out["diagnostics"] = map[string]any{"steps": nativeDiagnosticSteps(localizedDiagnosticSteps(steps)), "sites": nativeDiagnosticSteps(localizedDiagnosticSteps(sites)), "running": running, "url": a.diagURL, "error": a.diagError}
			out["mcp"] = map[string]any{"enabled": a.Prefs().MCPEnabled, "error": a.mcpBridgeError()}
			cfg := a.remoteConfigSnapshot()
			hasToken := cfg.Token != ""
			cfg.Token = ""
			out["remote"] = map[string]any{"enabled": cfg.Enabled, "bind": cfg.Bind, "port": cfg.Port, "busy": a.remoteBusy, "error": a.remoteError, "urls": a.remoteAccessURLs(), "hasToken": hasToken}
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	out := v.(map[string]any)
	if featureWork {
		var compileErr error
		if featureID != "" {
			if featureStore == nil {
				compileErr = errors.New("profile store unavailable")
			} else {
				featureSource, compileErr = featureStore.Content(featureID)
			}
		}
		if compileErr == nil {
			featureSource, compileErr = patch.ApplyLayers(featureSource, featureGlobal, featureLocal)
		}
		dns, sniff := patch.DefaultDNSSettings(), patch.DefaultSnifferSettings()
		if compileErr == nil {
			dns, sniff, compileErr = patch.FeatureSettings(featureSource)
		}
		features := out["features"].(map[string]any)
		features["dns"], features["sniffer"], features["error"] = cloneDNSSettings(dns), cloneSnifferSettings(sniff), nativeError(compileErr)
		if cacheFeatures {
			_, err = nativeMain(ctx, func() (any, error) {
				if signature == a.featureSignature() {
					a.cacheFeatures(signature, dns, sniff, compileErr)
				}
				return nil, nil
			})
			if err != nil {
				return nil, err
			}
		} else if featureID != "" {
			_, err = nativeMain(ctx, func() (any, error) {
				if a.store == featureStore && a.store != nil && a.store.ActiveID() == active && scopeKey == a.scopeFeatureKey(featureID, a.featureSignature()) {
					a.cacheScopeFeatures(scopeKey, dns, sniff, compileErr)
				}
				return nil, nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	status := out["status"].(remote.Status)
	if a.k != nil {
		status.Kernel = a.k.RunningCached()
		status.TunAvailable = status.Kernel && a.k.IsRoot()
		s := a.k.Sample()
		status.Traffic = remote.Traffic{Up: s.UpNow, Down: s.DownNow, UpTotal: s.UpTotal, DownTotal: s.DownTotal, Stale: s.TrafficStale}
		if !s.TrafficAt.IsZero() {
			status.Traffic.At = s.TrafficAt.UnixMilli()
		}
		status.Connections = s.Conns
		status.ConnectionsStale = s.ConnectionsStale
		if status.Kernel {
			status.Proxies, status.Rules, _ = a.k.Counts()
		}
	}
	out["status"] = status
	h := webHost{a}
	if page == "overview" || page == "proxies" || page == "rules" || page == "" {
		slim := page == "overview" || page == "rules"
		groups, groupCount, groupsRev, skipped, e := a.snapshotGroups(slim, known["groups"])
		if e != nil {
			return nil, e
		}
		revisions["groups"] = groupsRev
		if skipped {
			unchanged = append(unchanged, "groups")
		} else {
			groupsAny := make([]any, len(groups))
			for i, g := range groups {
				groupsAny[i] = g
			}
			out["groups"] = groupsAny
		}
		out["groupsPreview"] = !status.Kernel && groupCount > 0
	}
	if page == "conns" || page == "" {
		conns, e := h.Connections(ctx)
		out["connections"] = conns
		out["connectionsError"] = nativeError(e)
	}
	if page == "logs" || page == "" {
		logs, e := h.Logs(ctx)
		out["logs"] = logs
		out["logsError"] = nativeError(e)
	}
	if (page == "rules" || page == "") && a.k != nil {
		kRules := a.k.Rules()
		rulesRev := a.effectiveRulesRevision(kRules)
		revisions["effectiveRules"] = rulesRev
		if known["effectiveRules"] != "" && known["effectiveRules"] == rulesRev {
			unchanged = append(unchanged, "effectiveRules")
		} else if kRules == nil {
			out["effectiveRules"] = nil
		} else {
			rules := make([]nativeRule, len(kRules))
			for i, r := range kRules {
				rules[i] = nativeRule{Type: r.Type, Payload: r.Payload, Adapter: r.Adapter}
			}
			out["effectiveRules"] = rules
		}
	}
	out["revisions"] = revisions
	if len(unchanged) > 0 {
		out["unchanged"] = unchanged
	}
	return out, nil
}

// SetNativeShowWindowOnLaunch tells the desktop host to keep the first window
// visible after an explicit update restart. It is intentionally per-process:
// normal launches still follow the persisted silent-start preference.
func (a *App) SetNativeShowWindowOnLaunch(show bool) {
	a.nativeShow = show
}
