package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gopurr/internal/patch"
)

// commitOverrideLibrary validates all saved subscriptions while profile work
// is locked, not just the active one. An edit cannot silently break an unused
// subscription, nor remove a referenced template from its configuration.
func (a *App) commitOverrideLibrary(next patch.Overrides) (bool, error) {
	if !a.beginProfileWork() {
		return false, errors.New(tr("订阅正在更新，请稍后重试"))
	}
	defer a.endProfileWork()
	if err := patch.ValidateTemplateLibrary(next.Library); err != nil {
		return false, err
	}
	if err := patch.ValidateTemplateIDs(next.Library, next.TemplateIDs); err != nil {
		return false, err
	}
	global := next
	runtime := a.runtimeOverrides()
	global.MeshIPs, global.MeshProxyAddress, global.MeshProxyPassword = runtime.MeshIPs, runtime.MeshProxyAddress, runtime.MeshProxyPassword
	if a.store != nil {
		for _, p := range a.store.List() {
			raw, err := a.store.Content(p.ID)
			if err != nil {
				return false, err
			}
			local := patch.ProfileOverrides{}
			if p.Overrides != nil {
				local = *p.Overrides
			}
			check := global
			if p.ID != a.store.ActiveID() {
				check.ExtraRules, check.AppRules, check.TunEnable = nil, nil, false
			}
			if _, err := patch.ApplyLayers(raw, check, local); err != nil {
				return false, fmt.Errorf(tr("模板修改会使订阅 %q 无法使用：%w"), p.Name, err)
			}
		}
	}
	if (a.store == nil || a.store.ActiveID() == "") && strings.TrimSpace(a.cfgText) != "" {
		if _, err := patch.Apply([]byte(a.cfgText), global); err != nil {
			return false, fmt.Errorf(tr("本地配置验证失败：%w"), err)
		}
	}
	previous := a.ov
	running := a.k != nil && a.k.RunningForChange()
	var previousRaw []byte
	if running {
		var err error
		previousRaw, err = a.lastAcceptedConfig()
		if err != nil {
			return false, err
		}
	}
	a.ov = next
	if running && !a.startKernel() {
		a.ov = previous
		return false, errors.Join(fmt.Errorf(tr("内核未接受配置，未保存：%s"), a.notice), a.k.Start(previousRaw))
	}
	if err := a.saveOverridesAtomic(); err != nil {
		a.ov = previous
		if running {
			if rollbackErr := a.k.Start(previousRaw); rollbackErr != nil {
				return false, fmt.Errorf(tr("保存失败：%w；旧配置重新载入也失败：%s"), err, rollbackErr.Error())
			}
		}
		return false, fmt.Errorf(tr("保存失败，已保留原配置：%w"), err)
	}
	a.featureCacheAt = time.Time{}
	return running, nil
}
