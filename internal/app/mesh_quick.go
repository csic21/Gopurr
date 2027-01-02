package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gopurr/internal/mesh"
	"gopurr/internal/securefs"
)

func (a *App) loadMeshShortcuts() {
	if a.meshShortcutsReady {
		return
	}
	a.meshShortcutsReady = true
	a.meshShortcuts = map[string]mesh.Shortcut{}
	path := filepath.Join(a.dir, "mesh-shortcuts.json")
	if err := securefs.PrivateFile(path); err != nil {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > 1<<20 {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var saved map[string]mesh.Shortcut
	if json.Unmarshal(raw, &saved) == nil && len(saved) <= 200 {
		a.meshShortcuts = saved
	}
}

func (a *App) rememberMeshShortcut(d mesh.Device, shortcut mesh.Shortcut) error {
	if err := shortcut.Validate(d); err != nil {
		return err
	}
	a.loadMeshShortcuts()
	next := make(map[string]mesh.Shortcut, len(a.meshShortcuts)+1)
	for id, s := range a.meshShortcuts {
		next[id] = s
	}
	shortcut.LastUsed = time.Now()
	next[d.ID] = shortcut
	if len(next) > 200 {
		var ids []string
		for id := range next {
			if id != d.ID {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return next[ids[i]].LastUsed.Before(next[ids[j]].LastUsed) })
		delete(next, ids[0])
	}
	return a.saveMeshShortcuts(next)
}

func (a *App) forgetMeshShortcut(id string) error {
	a.loadMeshShortcuts()
	if _, ok := a.meshShortcuts[id]; !ok {
		return nil
	}
	next := make(map[string]mesh.Shortcut, len(a.meshShortcuts))
	for key, s := range a.meshShortcuts {
		if key != id {
			next[key] = s
		}
	}
	return a.saveMeshShortcuts(next)
}

func (a *App) saveMeshShortcuts(next map[string]mesh.Shortcut) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := securefs.WriteFile(filepath.Join(a.dir, "mesh-shortcuts.json"), raw, 0600); err != nil {
		return err
	}
	a.meshShortcuts = next
	return nil
}

func (a *App) currentMeshPeer(id string) (mesh.Device, bool) {
	if a.meshClient == nil {
		return mesh.Device{}, false
	}
	for _, d := range a.meshClient.Snapshot().Status.Peers {
		if d.ID == id {
			return d, true
		}
	}
	return mesh.Device{}, false
}

func (a *App) cancelMeshProbe() {
	a.meshProbeMu.Lock()
	defer a.meshProbeMu.Unlock()
	if a.meshProbeCancel != nil {
		a.meshProbeCancel()
	}
	a.meshProbeSerial++
	a.meshProbeBusy = false
	a.meshProbeResult = mesh.ProbeResult{}
}
