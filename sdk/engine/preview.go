package engine

import (
	"path/filepath"

	"gopurr/internal/patch"
	"gopurr/internal/preview"
)

// A disconnected read must not construct mihomo adapters/providers: doing so
// can create health-check tasks. Read only the saved YAML and local cache.
func (e *Engine) previewGroupsLocked() (GroupList, error) {
	result := GroupList{Groups: []Group{}, Preview: true}
	id := e.store.ActiveID()
	if id == "" {
		return result, nil
	}
	p, err := e.store.Get(id)
	if err != nil {
		return result, err
	}
	raw, err := e.store.Content(id)
	if err != nil {
		return result, err
	}
	local := patch.ProfileOverrides{}
	if p.Overrides != nil {
		local = *p.Overrides
	}
	raw, err = patch.ApplyLayers(raw, patch.Default(), local)
	if err != nil {
		return result, failure("invalid_config", "无法读取已保存配置中的节点")
	}
	res, err := preview.ParseGroups(raw, preview.Options{
		KernelHome:      filepath.Join(e.home, "mihomo"),
		MaxDocBytes:     MaxDocumentBytes,
		SavedSelections: e.manualSelections[id],
	})
	if err != nil {
		return result, failure("invalid_config", "无法读取已保存配置中的节点")
	}
	result.Incomplete = res.Incomplete
	result.Groups = make([]Group, len(res.Groups))
	for i, g := range res.Groups {
		members := make([]Member, len(g.Members))
		for j, m := range g.Members {
			members[j] = Member{Name: m.Name, Type: m.Type}
		}
		result.Groups[i] = Group{
			Name:    g.Name,
			Type:    g.Type,
			Now:     g.Now,
			Hidden:  g.Hidden,
			Members: members,
		}
	}
	return result, nil
}
