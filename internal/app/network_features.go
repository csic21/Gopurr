package app

import (
	"slices"
	"time"

	"gopurr/internal/patch"
	"gopurr/internal/profile"
)

const maxScopeFeatureCache = 8

type featureSignature struct {
	overrides [2]uint64
	config    string
	profileID string
	store     *profile.Store
	revision  uint64
	modified  time.Time
	size      int64
	missing   bool
}

type scopeFeatureKey struct {
	scopeID   string
	overrides [2]uint64
	store     *profile.Store
	revision  uint64
	modified  time.Time
	size      int64
	missing   bool
}

type scopeFeatureEntry struct {
	key     scopeFeatureKey
	dns     patch.DNSSettings
	sniffer patch.SnifferSettings
	err     error
	usedAt  uint64
}

type featureState struct {
	featureCacheAt     time.Time
	featureKey         featureSignature
	featureDNS         patch.DNSSettings
	featureSniffer     patch.SnifferSettings
	featureCacheError  error
	featureFileChecked time.Time
	featureFileKey     featureSignature
	featureBusy        bool
	featureGeneration  uint64
	scopeFeatures      map[string]scopeFeatureEntry
	scopeFeatureSeq    uint64
}

type sigHasher struct {
	h1 uint64
	h2 uint64
}

func newSigHasher() sigHasher {
	return sigHasher{
		h1: 14695981039346656037,
		h2: 0xcbf29ce484222325 ^ 0x9e3779b97f4a7c15,
	}
}

func (h *sigHasher) writeByte(b byte) {
	h.h1 ^= uint64(b)
	h.h1 *= 1099511628211
	h.h2 = (h.h2 ^ uint64(b) ^ 0x517cc1b727220a95) * 0x100000001b3
}

func (h *sigHasher) writeBool(v bool) {
	if v {
		h.writeByte(1)
	} else {
		h.writeByte(0)
	}
}

func (h *sigHasher) writeUint64(v uint64) {
	for i := 0; i < 8; i++ {
		h.writeByte(byte(v))
		v >>= 8
	}
}

func (h *sigHasher) writeString(s string) {
	h.writeUint64(uint64(len(s)))
	for i := 0; i < len(s); i++ {
		h.writeByte(s[i])
	}
}

func (h *sigHasher) writeStringSlice(items []string) {
	h.writeUint64(uint64(len(items)))
	for _, s := range items {
		h.writeString(s)
	}
}

func (h *sigHasher) writeBoolPtr(v *bool) {
	if v == nil {
		h.writeByte(0)
		return
	}
	h.writeByte(1)
	h.writeBool(*v)
}

func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (h *sigHasher) sum() [2]uint64 {
	return [2]uint64{mix64(h.h1), mix64(h.h2)}
}

func hashFeatureOverrides(ov patch.Overrides) [2]uint64 {
	h := newSigHasher()
	h.writeUint64(uint64(ov.MixedPort))
	h.writeBool(ov.AllowLAN)
	h.writeBool(ov.IPv6)
	h.writeBool(ov.Unified)
	h.writeString(ov.Mode)
	h.writeBool(ov.TunEnable)
	h.writeString(ov.TunStack)
	h.writeBool(ov.TunAutoRout)
	h.writeBool(ov.TunStackMigrated)
	h.writeStringSlice(ov.ExtraRules)
	h.writeString(ov.MergeYAML)
	h.writeUint64(uint64(len(ov.AppRules)))
	for _, r := range ov.AppRules {
		h.writeString(r.Application.Name)
		h.writeString(r.Application.Path)
		h.writeString(r.Application.Executable)
		h.writeString(r.Target)
		h.writeBool(r.IncludeHelpers)
	}
	h.writeUint64(uint64(len(ov.Library)))
	for _, t := range ov.Library {
		h.writeString(t.ID)
		h.writeString(t.Name)
		h.writeString(t.YAML)
	}
	h.writeStringSlice(ov.TemplateIDs)
	h.writeBoolPtr(ov.DNSEnable)
	h.writeBoolPtr(ov.SnifferEnable)
	if ov.DNS == nil {
		h.writeByte(0)
	} else {
		h.writeByte(1)
		h.writeBool(ov.DNS.Enable)
		h.writeString(ov.DNS.EnhancedMode)
		h.writeBool(ov.DNS.IPv6)
		h.writeStringSlice(ov.DNS.Nameserver)
		h.writeStringSlice(ov.DNS.DefaultNameserver)
		h.writeStringSlice(ov.DNS.Fallback)
		h.writeStringSlice(ov.DNS.FakeIPFilter)
	}
	if ov.Sniffer == nil {
		h.writeByte(0)
	} else {
		h.writeByte(1)
		h.writeBool(ov.Sniffer.Enable)
		h.writeBool(ov.Sniffer.OverrideDestination)
		h.writeBool(ov.Sniffer.ForceDNSMapping)
		h.writeBool(ov.Sniffer.ParsePureIP)
		h.writeStringSlice(ov.Sniffer.HTTPPorts)
		h.writeStringSlice(ov.Sniffer.TLSPorts)
		h.writeStringSlice(ov.Sniffer.QUICPorts)
		h.writeStringSlice(ov.Sniffer.SkipDomain)
		h.writeStringSlice(ov.Sniffer.ForceDomain)
		h.writeStringSlice(ov.Sniffer.SkipSrcAddress)
		h.writeStringSlice(ov.Sniffer.SkipDstAddress)
	}
	return h.sum()
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	b := *v
	return &b
}

func cloneDNSSettings(d patch.DNSSettings) patch.DNSSettings {
	d.Nameserver = slices.Clone(d.Nameserver)
	d.DefaultNameserver = slices.Clone(d.DefaultNameserver)
	d.Fallback = slices.Clone(d.Fallback)
	d.FakeIPFilter = slices.Clone(d.FakeIPFilter)
	return d
}

func cloneDNSSettingsPtr(d *patch.DNSSettings) *patch.DNSSettings {
	if d == nil {
		return nil
	}
	c := cloneDNSSettings(*d)
	return &c
}

func cloneSnifferSettings(s patch.SnifferSettings) patch.SnifferSettings {
	s.HTTPPorts = slices.Clone(s.HTTPPorts)
	s.TLSPorts = slices.Clone(s.TLSPorts)
	s.QUICPorts = slices.Clone(s.QUICPorts)
	s.SkipDomain = slices.Clone(s.SkipDomain)
	s.ForceDomain = slices.Clone(s.ForceDomain)
	s.SkipSrcAddress = slices.Clone(s.SkipSrcAddress)
	s.SkipDstAddress = slices.Clone(s.SkipDstAddress)
	return s
}

func cloneSnifferSettingsPtr(s *patch.SnifferSettings) *patch.SnifferSettings {
	if s == nil {
		return nil
	}
	c := cloneSnifferSettings(*s)
	return &c
}

func cloneOverrides(ov patch.Overrides) patch.Overrides {
	ov.MeshIPs = slices.Clone(ov.MeshIPs)
	ov.ExtraRules = slices.Clone(ov.ExtraRules)
	ov.AppRules = slices.Clone(ov.AppRules)
	ov.Library = slices.Clone(ov.Library)
	ov.TemplateIDs = slices.Clone(ov.TemplateIDs)
	ov.DNSEnable = cloneBoolPtr(ov.DNSEnable)
	ov.SnifferEnable = cloneBoolPtr(ov.SnifferEnable)
	ov.DNS = cloneDNSSettingsPtr(ov.DNS)
	ov.Sniffer = cloneSnifferSettingsPtr(ov.Sniffer)
	return ov
}

func cloneProfileOverrides(local patch.ProfileOverrides) patch.ProfileOverrides {
	local.ExtraRules = slices.Clone(local.ExtraRules)
	local.DNSEnable = cloneBoolPtr(local.DNSEnable)
	local.DNS = cloneDNSSettingsPtr(local.DNS)
	local.TemplateIDs = slices.Clone(local.TemplateIDs)
	local.ProxyEdits = patch.CloneProxyEdits(local.ProxyEdits)
	return local
}

func (a *App) featureSignature() featureSignature {
	sig := featureSignature{overrides: hashFeatureOverrides(a.ov), config: a.cfgText, store: a.store}
	if a.store != nil {
		sig.profileID = a.store.ActiveID()
		sig.revision = a.store.Revision()
	}
	// Poll metadata for external edits, never recompile YAML on a timer.
	if sig.profileID != "" {
		file := a.featureFileKey
		if file.store != sig.store || file.profileID != sig.profileID || file.revision != sig.revision || time.Since(a.featureFileChecked) >= time.Second || a.featureCacheAt.IsZero() {
			a.featureFileChecked = time.Now()
			file = sig
			if info, err := a.store.ContentInfo(sig.profileID); err == nil {
				file.modified, file.size = info.ModTime(), info.Size()
			} else {
				file.missing = true
			}
			a.featureFileKey = file
		}
		sig.modified, sig.size, sig.missing = file.modified, file.size, file.missing
	}
	return sig
}

func (a *App) scopeFeatureKey(scopeID string, sig featureSignature) scopeFeatureKey {
	key := scopeFeatureKey{
		scopeID:   scopeID,
		overrides: sig.overrides,
		store:     a.store,
	}
	if a.store == nil {
		key.missing = true
		return key
	}
	key.revision = sig.revision
	if info, err := a.store.ContentInfo(scopeID); err == nil {
		key.modified, key.size = info.ModTime(), info.Size()
	} else {
		key.missing = true
	}
	return key
}

func (a *App) lookupScopeFeatures(key scopeFeatureKey) (scopeFeatureEntry, bool) {
	if a.scopeFeatures == nil {
		return scopeFeatureEntry{}, false
	}
	entry, ok := a.scopeFeatures[key.scopeID]
	if !ok || entry.key != key {
		return scopeFeatureEntry{}, false
	}
	a.scopeFeatureSeq++
	entry.usedAt = a.scopeFeatureSeq
	a.scopeFeatures[key.scopeID] = entry
	return entry, true
}

func (a *App) cacheScopeFeatures(key scopeFeatureKey, dns patch.DNSSettings, sniffer patch.SnifferSettings, err error) {
	if a.scopeFeatures == nil {
		a.scopeFeatures = make(map[string]scopeFeatureEntry, maxScopeFeatureCache)
	}
	if _, exists := a.scopeFeatures[key.scopeID]; !exists && len(a.scopeFeatures) >= maxScopeFeatureCache {
		var oldestID string
		var oldestUsed uint64
		first := true
		for id, entry := range a.scopeFeatures {
			if first || entry.usedAt < oldestUsed {
				oldestID, oldestUsed, first = id, entry.usedAt, false
			}
		}
		if oldestID != "" {
			delete(a.scopeFeatures, oldestID)
		}
	}
	a.scopeFeatureSeq++
	a.scopeFeatures[key.scopeID] = scopeFeatureEntry{
		key:     key,
		dns:     dns,
		sniffer: sniffer,
		err:     err,
		usedAt:  a.scopeFeatureSeq,
	}
}

func (a *App) cacheFeatures(sig featureSignature, dns patch.DNSSettings, sniffer patch.SnifferSettings, err error) {
	a.featureGeneration++
	a.featureKey, a.featureCacheAt = sig, time.Now()
	a.featureDNS, a.featureSniffer, a.featureCacheError = dns, sniffer, err
}

// Actions and editors need a synchronous, current answer. Only actual source
// changes invalidate the cache; ordinary display sampling does not.
func (a *App) effectiveFeatures() (patch.DNSSettings, patch.SnifferSettings, error) {
	sig := a.featureSignature()
	if !a.featureCacheAt.IsZero() && sig == a.featureKey {
		return a.featureDNS, a.featureSniffer, a.featureCacheError
	}
	dns, sniffer := patch.DefaultDNSSettings(), patch.DefaultSnifferSettings()
	raw, err := a.configBytes()
	if err == nil {
		dns, sniffer, err = patch.FeatureSettings(raw)
	}
	a.cacheFeatures(sig, dns, sniffer, err)
	return dns, sniffer, err
}

// Snapshot mutable settings before dispatch, and reject a result if its source
// changed while compiling.
func (a *App) overviewFeatureSettings() (patch.DNSSettings, patch.SnifferSettings, error, bool) {
	sig := a.featureSignature()
	if !a.featureCacheAt.IsZero() && sig == a.featureKey {
		return a.featureDNS, a.featureSniffer, a.featureCacheError, true
	}
	if !a.featureBusy {
		global := cloneOverrides(a.ov)
		local := a.profileOverrides(sig.profileID)
		a.featureBusy = true
		generation := a.featureGeneration
		go func() {
			raw := []byte(sig.config)
			var err error
			if sig.profileID != "" {
				raw, err = sig.store.Content(sig.profileID)
			}
			dns, sniffer := patch.DefaultDNSSettings(), patch.DefaultSnifferSettings()
			if err == nil {
				raw, err = patch.ApplyLayers(raw, global, local)
			}
			if err == nil {
				dns, sniffer, err = patch.FeatureSettings(raw)
			}
			runOnMain(func() {
				a.featureBusy = false
				if a.ShuttingDown() {
					return
				}
				if generation == a.featureGeneration && sig == a.featureSignature() {
					a.cacheFeatures(sig, dns, sniffer, err)
				}
				a.invalidate()
			})
		}()
	}
	return a.featureDNS, a.featureSniffer, nil, false
}
