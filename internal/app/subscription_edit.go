package app

import (
	"context"
	"errors"
	"fmt"

	"gopurr/internal/patch"
	"gopurr/internal/profile"
	"gopurr/internal/workflow"
)

// refreshManagedProfile keeps both the cache and running config intact when
// a changed source downloads valid YAML that the kernel cannot accept.
func (a *App) refreshManagedProfile(id string) error {
	return a.refreshManagedProfileContext(context.Background(), id)
}
func (a *App) refreshManagedProfileContext(ctx context.Context, id string) error {
	if err := a.refreshManagedProfileOnlyContext(ctx, id); err != nil {
		return err
	}
	return a.refreshDependentAggregatesContext(context.WithoutCancel(ctx), id)
}
func (a *App) refreshDependentAggregates(id string) error {
	return a.refreshDependentAggregatesContext(context.Background(), id)
}
func (a *App) refreshDependentAggregatesContext(ctx context.Context, id string) error {
	var failures []error
	for _, dependent := range a.store.DependentAggregates(id) {
		if err := a.refreshManagedProfileOnlyContext(ctx, dependent.ID); err != nil {
			failures = append(failures, fmt.Errorf(tr("来源已更新；聚合配置 %s 保留原版本：%w"), dependent.Name, err))
		}
	}
	return errors.Join(failures...)
}
func (a *App) refreshManagedProfileOnly(id string) error {
	return a.refreshManagedProfileOnlyContext(context.Background(), id)
}
func (a *App) refreshManagedProfileOnlyContext(ctx context.Context, id string) error {
	active := a.store.ActiveID() == id
	running := active && a.k != nil && a.k.RunningForChange()
	var previous []byte
	if running {
		var err error
		previous, err = a.configBytes()
		if err != nil {
			previous, err = a.lastAcceptedConfig()
		}
		if err != nil {
			return err
		}
	}
	_, err := workflow.RunProfileChange(ctx, workflow.ProfileChange{
		Persist: func(accept func(profile.Profile, []byte) error) (profile.Profile, error) {
			err := workflow.Refresh(ctx, a.store, id, func(raw []byte) error {
				item, err := a.store.Get(id)
				if err != nil {
					return err
				}
				return accept(item, raw)
			})
			if err != nil {
				return profile.Profile{}, err
			}
			return a.store.Get(id)
		},
		Prepare: func(_ context.Context, item profile.Profile, raw []byte) (workflow.ProfilePlan, error) {
			local := patch.ProfileOverrides{}
			if item.Overrides != nil {
				local = *item.Overrides
			}
			var err error
			local, err = a.persistPrunedGroupMembers(item.ID, raw, local)
			if err != nil {
				return workflow.ProfilePlan{}, err
			}
			global := a.runtimeOverrides()
			if !active {
				global.ExtraRules, global.AppRules, global.TunEnable = nil, nil, false
			}
			candidate, err := patch.ApplyLayers(raw, global, local)
			return workflow.ProfilePlan{Config: candidate, Apply: running}, err
		},
		Apply:   func(_ context.Context, raw []byte) error { return a.k.Start(raw) },
		Restore: func(context.Context) error { return a.k.Start(previous) },
	})
	if err == nil && active {
		a.cancelDelayTest()
		a.bmu.Lock()
		a.delays = map[string]uint16{}
		a.delayErrors = map[string]string{}
		a.bmu.Unlock()
	}
	return err
}
