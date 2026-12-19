package patch

import (
	"fmt"

	"gopurr/internal/configyaml"
	"gopurr/internal/controllerconfig"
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
	doc, err := readConfigMap(raw, localize.Text("订阅配置"))
	if err != nil {
		return nil, err
	}
	controllerconfig.Strip(doc)
	if err := ValidateTemplateLibrary(library); err != nil {
		return nil, err
	}
	rulesReplaced, err := applyTemplateYAML(doc, library, local.TemplateIDs)
	if err != nil {
		return nil, fmt.Errorf(localize.Text("订阅覆写：%w"), err)
	}
	inlineRules, err := mergeUserYAML(doc, local.MergeYAML)
	if err != nil {
		return nil, fmt.Errorf(localize.Text("订阅覆写：%w"), err)
	}
	rulesReplaced = rulesReplaced || inlineRules
	if err := applyNetworkFeatures(doc, Overrides{DNS: local.DNS}); err != nil {
		return nil, fmt.Errorf(localize.Text("订阅 DNS：%w"), err)
	}
	if err := applyNetworkFeatures(doc, Overrides{DNSEnable: local.DNSEnable}); err != nil {
		return nil, fmt.Errorf(localize.Text("订阅 DNS：%w"), err)
	}
	if err := applyProxyEditsMode(doc, local.ProxyEdits, true); err != nil {
		return nil, err
	}
	if err := validateConfigStructure(doc); err != nil {
		return nil, err
	}
	if rulesReplaced {
		rules, _ := doc["rules"].([]any)
		if len(rules) > 0 {
			targets := ruleTargets(doc)
			for i, rule := range rules {
				text, _ := rule.(string)
				if err := validateRuleWithTargets(doc, targets, text); err != nil {
					return nil, fmt.Errorf(localize.Text("扩展 YAML 中第 %d 条 rules 规则无效: %w"), i+1, err)
				}
			}
		}
	}
	extraRules := RewriteProxyRuleTargets(local.ExtraRules, local.ProxyEdits)
	if err := prependExtraRules(doc, extraRules); err != nil {
		return nil, err
	}
	out, err := configyaml.Marshal(raw, doc, []byte(local.MergeYAML))
	if err != nil {
		return nil, fmt.Errorf(localize.Text("生成导出配置失败: %w"), err)
	}
	return out, nil
}
