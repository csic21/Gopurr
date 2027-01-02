package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gopurr/internal/backup"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
)

type backupState struct {
	backupError  string
	backupStatus string
}

func (a *App) beginProfileWork() bool {
	a.bmu.Lock()
	defer a.bmu.Unlock()
	if a.subBusy || a.proxySelecting || a.proxySelectionActive.Load() > 0 || a.shutdownPending.Load() {
		return false
	}
	a.subBusy = true
	return true
}
func (a *App) endProfileWork() { a.bmu.Lock(); a.subBusy = false; a.bmu.Unlock() }

func (a *App) backupSnapshot() (*backup.Snapshot, error) {
	if a.store == nil {
		return nil, fmt.Errorf("%s", tr("订阅目录不可用"))
	}
	s := &backup.Snapshot{Version: 1, Created: time.Now(), Files: map[string][]byte{}}
	add := func(name string, v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		s.Files[name] = b
		return err
	}
	if err := add("prefs.json", a.Prefs()); err != nil {
		return nil, err
	}
	if err := add("overrides.json", a.ov); err != nil {
		return nil, err
	}
	items := a.store.List()
	if err := add("profiles.json", struct {
		Profiles []profile.Profile `json:"profiles"`
		Active   string            `json:"active"`
	}{items, a.store.ActiveID()}); err != nil {
		return nil, err
	}
	s.Files["local.yaml"] = []byte(a.cfgText)
	for _, p := range items {
		body, err := a.store.Content(p.ID)
		if err != nil {
			return nil, err
		}
		s.Files["profiles/"+p.File] = body
	}
	return s, s.Validate()
}

// prepareRestore validates every file before any configuration is changed.
func (a *App) prepareRestore(s *backup.Snapshot) (Prefs, patch.Overrides, int, error) {
	prefs, ov := defaultPrefs(), patch.Default()
	fail := func(err error) (Prefs, patch.Overrides, int, error) { return prefs, ov, 0, err }
	if err := s.Validate(); err != nil {
		return fail(err)
	}
	if err := json.Unmarshal(s.Files["prefs.json"], &prefs); err != nil {
		return fail(fmt.Errorf(tr("偏好文件无效: %w"), err))
	}
	// System key bindings belong to this machine, just like login registration.
	prefs.Shortcuts = a.Prefs().Shortcuts
	prefs.CloseToTrayAcknowledged = a.Prefs().CloseToTrayAcknowledged
	if err := validatePrefs(prefs); err != nil {
		return fail(err)
	}
	normalized, _, normErr := patch.NormalizeStoredOverrides(s.Files["overrides.json"], runtime.GOOS)
	if normErr != nil {
		return fail(fmt.Errorf(tr("覆写文件无效: %w"), normErr))
	}
	ov = normalized
	// Login registration and active network listeners belong to this machine.
	prefs.AutoLaunch = a.Prefs().AutoLaunch
	ov.MixedPort, ov.TunEnable = a.ov.MixedPort, a.ov.TunEnable
	if a.ov.TunEnable {
		ov.TunStack = a.ov.TunStack
	}
	if _, err := patch.Apply(s.Files["local.yaml"], patch.Default()); err != nil {
		return fail(fmt.Errorf(tr("本地配置无效: %w"), err))
	}
	var index struct {
		Profiles []profile.Profile `json:"profiles"`
		Active   string            `json:"active"`
	}
	if err := json.Unmarshal(s.Files["profiles.json"], &index); err != nil {
		return fail(err)
	}
	seenID, seenFile := map[string]bool{}, map[string]bool{}
	activeFound := index.Active == ""
	for i, p := range index.Profiles {
		if p.ID == "" || seenID[p.ID] || seenFile[p.File] || filepath.Base(p.File) != p.File || !strings.HasSuffix(p.File, ".yaml") {
			return fail(fmt.Errorf("%s", tr("订阅索引包含无效或重复条目")))
		}
		seenID[p.ID], seenFile[p.File] = true, true
		if p.Kind == "" {
			p.Kind = profile.KindURL
		}
		if p.Kind != profile.KindFile && p.Kind != profile.KindURL && p.Kind != profile.KindAggregate {
			return fail(fmt.Errorf("%s", tr("未知配置类型")))
		}
		if err := profile.ValidateSettings(p); err != nil {
			return fail(fmt.Errorf("%s: %w", p.Name, err))
		}
		body, exists := s.Files["profiles/"+p.File]
		if !exists {
			return fail(fmt.Errorf(tr("备份缺少订阅 %s 的内容"), p.Name))
		}
		// Non-active subscriptions may require different rule targets. Validate
		// their source YAML separately; apply global overrides to the active one.
		var local patch.ProfileOverrides
		if p.Overrides != nil {
			local = *p.Overrides
		}
		check := ov
		check.ExtraRules, check.AppRules, check.TunEnable = nil, nil, false
		if _, err := patch.ApplyLayers(body, check, local); err != nil {
			return fail(fmt.Errorf(tr("订阅 %s 无效: %w"), p.Name, err))
		}
		if p.ID == index.Active {
			activeFound = true
			if _, err := patch.ApplyLayers(body, ov, local); err != nil {
				return fail(err)
			}
		}
		if p.IsFile() {
			p.Path = ""
		} // Restored local profiles are self-contained.
		index.Profiles[i] = p
	}
	byID := make(map[string]profile.Profile, len(index.Profiles))
	for _, p := range index.Profiles {
		byID[p.ID] = p
	}
	for _, p := range index.Profiles {
		if !p.IsAggregate() {
			continue
		}
		if p.Aggregate == nil {
			return fail(errors.New(tr("聚合配置缺少来源设置")))
		}
		if err := profile.ValidateAggregateSpec(*p.Aggregate); err != nil {
			return fail(err)
		}
		for _, source := range p.Aggregate.Sources {
			entry, exists := byID[source.ID]
			if !exists || entry.IsAggregate() {
				return fail(errors.New(tr("聚合配置的来源不存在或引用了另一个聚合")))
			}
		}
	}
	if index.Active == "" {
		if _, err := patch.Apply(s.Files["local.yaml"], ov); err != nil {
			return fail(err)
		}
	}
	if !activeFound {
		return fail(fmt.Errorf("%s", tr("备份中的当前订阅不存在")))
	}
	s.Files["prefs.json"], _ = json.MarshalIndent(prefs, "", "  ")
	s.Files["overrides.json"], _ = json.MarshalIndent(ov, "", "  ")
	s.Files["profiles.json"], _ = json.MarshalIndent(index, "", "  ")
	return prefs, ov, len(index.Profiles), nil
}

func (a *App) restoreBackup(s *backup.Snapshot) error {
	if !a.beginProfileWork() {
		return fmt.Errorf("%s", tr("订阅正在更新，请完成后重试"))
	}
	defer a.endProfileWork()
	prefs, ov, _, err := a.prepareRestore(s)
	if err != nil {
		return err
	}
	oldStore, oldConfig, oldOverrides := a.store, a.cfgText, a.ov
	previous, err := a.lastAcceptedConfig()
	if err != nil {
		return fmt.Errorf(tr("无法保存恢复前的配置: %w"), err)
	}
	tx, err := backup.Install(a.dir, s)
	if err != nil {
		return err
	}
	running := a.k != nil && a.k.RunningForChange()
	rollback := func(cause error) error {
		a.store, a.cfgText, a.ov = oldStore, oldConfig, oldOverrides
		diskErr := tx.Rollback()
		var runtimeErr error
		if running {
			runtimeErr = a.k.Start(previous)
		}
		return errors.Join(cause, diskErr, runtimeErr)
	}
	nextStore, err := profile.Open(a.dir)
	if err != nil {
		return rollback(err)
	}
	nextStore.SetProxyURL(a.SubscriptionProxyURL)
	a.store, a.cfgText, a.ov = nextStore, string(s.Files["local.yaml"]), ov
	if running && !a.startKernel() {
		return rollback(fmt.Errorf(tr("内核未接受备份配置: %s"), a.notice))
	}
	// AutoLaunch is preserved, so publishing imported preferences cannot alter
	// OS login registration or request system proxy authorization.
	a.pmu.Lock()
	a.prefs = prefs
	hook := a.prefsHook
	a.pmu.Unlock()
	if hook != nil {
		hook(prefs)
	}
	a.bmu.Lock()
	a.subAttempts = map[string]time.Time{}
	a.bmu.Unlock()
	a.proxyGroup = ""
	a.modeToken = ov.Mode
	a.modePick = labelFor(ov.Mode)
	a.modeIdx = modeIndex(ov.Mode)
	if err := tx.Commit(); err != nil {
		a.backupStatus = tr("配置已恢复；旧文件清理失败: ") + err.Error()
	} else {
		a.backupStatus = tr("已恢复订阅、规则与偏好")
	}
	a.notice = ""
	return nil
}
