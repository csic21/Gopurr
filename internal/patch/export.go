package patch

import (
	"fmt"

	"gopurr/internal/configyaml"
	"gopurr/internal/localize"
)

// ExportProfile builds a standalone subscription file from a profile's cached
// YAML plus that profile's own layers: its templates, hand-written merge YAML,
// DNS settings, proxy edits, and extra rules. Global additions (app rules,
// global templates/rules/DNS) and application-managed network settings
// (mixed port, TUN, mode, allow-lan) are deliberately not applied, so the
// exported file keeps the source file's own values and imports cleanly into
// other Mihomo clients without this app's listeners or mesh routes baked in.
// Controller keys are stripped. library only resolves local.TemplateIDs.
func ExportProfile(raw []byte, library []OverrideTemplate, local ProfileOverrides) ([]byte, error) {
	doc, err := prepareProfileLayers(raw, library)
	if err != nil {
		return nil, err
	}
	rulesReplaced, err := applyLocalLayers(doc, library, local)
	if err != nil {
		return nil, err
	}
	if err := applyNetworkFeatures(doc, Overrides{DNSEnable: local.DNSEnable}); err != nil {
		return nil, fmt.Errorf(localize.Text("订阅 DNS：%w"), err)
	}
	if err := finalizeProfileLayers(doc, local, local.ExtraRules, rulesReplaced); err != nil {
		return nil, err
	}
	out, err := configyaml.Marshal(raw, doc, []byte(local.MergeYAML))
	if err != nil {
		return nil, fmt.Errorf(localize.Text("生成导出配置失败: %w"), err)
	}
	return out, nil
}
