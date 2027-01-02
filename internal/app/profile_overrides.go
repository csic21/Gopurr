package app

import (
	"errors"

	"gopurr/internal/patch"
)

// persistPrunedGroupMembers removes saved group members the current
// subscription no longer defines, and writes that cleanup when it changes.
func (a *App) persistPrunedGroupMembers(id string, raw []byte, local patch.ProfileOverrides) (patch.ProfileOverrides, error) {
	next, changed := patch.PruneDanglingGroupMembers(raw, local.ProxyEdits)
	if !changed {
		return local, nil
	}
	local.ProxyEdits = next
	if a.store != nil && id != "" {
		if err := a.store.SetOverrides(id, local); err != nil {
			return local, err
		}
	}
	return local, nil
}

func (a *App) profileOverrides(id string) patch.ProfileOverrides {
	if a.store != nil {
		if p, err := a.store.Get(id); err == nil && p.Overrides != nil {
			return *p.Overrides
		}
	}
	return patch.ProfileOverrides{}
}

func (a *App) commitProfileOverrides(id string, next patch.ProfileOverrides) (bool, error) {
	if id == "" {
		return false, errors.New(tr("请先选择订阅"))
	}
	return a.commitOverrideChange(id, a.ov, next)
}
