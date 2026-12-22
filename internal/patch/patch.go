// Package patch applies this app's runtime settings on top of a subscription
// config, so a provider's file never has to be edited by hand.
package patch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"

	"github.com/metacubex/mihomo/common/utils"
	"gopurr/internal/configyaml"

	"go.yaml.in/yaml/v3"

	"gopurr/internal/controllerconfig"
	"gopurr/internal/localize"
)

// Overrides combines app-owned runtime settings with optional user additions.
// Empty ExtraRules and MergeYAML clear those additions on the next Apply.
type Overrides struct {
	MixedPort int    `json:"mixedPort"`
	AllowLAN  bool   `json:"allowLan"`
	IPv6      bool   `json:"ipv6"`
	Unified   bool   `json:"unified"` // unified-delay
	Mode      string `json:"mode"`

	TunEnable   bool   `json:"tunEnable"`
	TunStack    string `json:"tunStack"`
	TunAutoRout bool   `json:"tunAutoRoute"`
	// TunStackMigrated records the one-time darwin move off the old factory
	// stack. While it is false, mixed still means that factory value. After
	// it is true, a manual mixed or system choice is left alone.
	TunStackMigrated bool `json:"tunStackMigrated"`

	// Ephemeral, authenticated tailnet destinations. Never imported from a
	// subscription, persisted as user overrides, or exported in a backup.
	MeshIPs           []string `json:"-"`
	MeshProxyAddress  string   `json:"-"`
	MeshProxyPassword string   `json:"-"`

	ExtraRules  []string           `json:"extraRules,omitempty"`
	MergeYAML   string             `json:"mergeYaml,omitempty"`
	AppRules    []AppRule          `json:"appRules,omitempty"`
	Library     []OverrideTemplate `json:"library,omitempty"`
	TemplateIDs []string           `json:"templateIds,omitempty"`

	// nil follows the subscription and YAML overrides; a non-nil value owns
	// only the fields exposed by the corresponding settings page.
	DNSEnable     *bool            `json:"dnsEnable,omitempty"`
	SnifferEnable *bool            `json:"snifferEnable,omitempty"`
	DNS           *DNSSettings     `json:"dns,omitempty"`
	Sniffer       *SnifferSettings `json:"sniffer,omitempty"`
}

// ProfileOverrides belongs to one subscription. Listener settings stay owned
// by the application even when a subscription has its own YAML additions.
type ProfileOverrides struct {
	ExtraRules  []string     `json:"extraRules,omitempty"`
	MergeYAML   string       `json:"mergeYaml,omitempty"`
	DNSEnable   *bool        `json:"dnsEnable,omitempty"`
	DNS         *DNSSettings `json:"dns,omitempty"`
	TemplateIDs []string     `json:"templateIds,omitempty"`
	ProxyEdits  *ProxyEdits  `json:"proxyEdits,omitempty"`
}

// LegacyFactoryTunStack is the TUN stack Default used before darwin stopped
// handing TCP to sing-tun's system NAT.
const LegacyFactoryTunStack = "mixed"

// DefaultTunStack is the factory TUN stack for a GOOS. Darwin uses gVisor so
// TCP terminates in userspace. mixed and system rewrite TCP through the
// kernel between 198.18.0.1 and 198.18.0.2, and that return path drops the
// TLS payload after the handshake on macOS. Windows keeps mixed.
func DefaultTunStack(goos string) string {
	if goos == "darwin" {
		return "gvisor"
	}
	return LegacyFactoryTunStack
}

// Default is what a fresh install runs with: mixed port 7890, rule mode, TUN
// off until the user asks for it.
func Default() Overrides {
	return DefaultFor(runtime.GOOS)
}

// DefaultFor is Default for an explicit GOOS. Tests use it to lock darwin
// and Windows without depending on the runner.
func DefaultFor(goos string) Overrides {
	return Overrides{
		MixedPort:        7890,
		AllowLAN:         false,
		IPv6:             false,
		Unified:          true,
		Mode:             "rule",
		TunEnable:        false,
		TunStack:         DefaultTunStack(goos),
		TunAutoRout:      true,
		TunStackMigrated: goos == "darwin",
	}
}

// MigrateTunStack performs the one-time darwin migration. A stored mixed or
// empty stack is still the old factory value and becomes gvisor. system, an
// already chosen gvisor, and any choice made after the flag is set stay as
// they are. Other platforms are not modified. The bool is true when the
// stored file should be rewritten.
func MigrateTunStack(ov Overrides, goos string) (Overrides, bool) {
	if goos != "darwin" || ov.TunStackMigrated {
		return ov, false
	}
	if ov.TunStack == "" || ov.TunStack == LegacyFactoryTunStack {
		ov.TunStack = "gvisor"
	}
	ov.TunStackMigrated = true
	return ov, true
}

// NormalizeStoredOverrides decodes overrides.json. Missing fields keep the
// factory values for goos. A file that omits tunStackMigrated has not been
// through the darwin migration, even when DefaultFor would already set the
// flag. changed reports that the file should be rewritten.
func NormalizeStoredOverrides(data []byte, goos string) (Overrides, bool, error) {
	ov := DefaultFor(goos)
	if len(bytes.TrimSpace(data)) == 0 {
		return ov, false, nil
	}
	stored := struct {
		Overrides
		TunStackMigrated *bool `json:"tunStackMigrated"`
	}{Overrides: ov}
	if err := json.Unmarshal(data, &stored); err != nil {
		return Overrides{}, false, err
	}
	ov = stored.Overrides
	if stored.TunStackMigrated != nil {
		ov.TunStackMigrated = *stored.TunStackMigrated
	} else {
		ov.TunStackMigrated = false
	}
	next, changed := MigrateTunStack(ov, goos)
	return next, changed, nil
}

func prepareProfileLayers(raw []byte, library []OverrideTemplate) (map[string]any, error) {
	doc, err := readConfigMap(raw, localize.Text("订阅配置"))
	if err != nil {
		return nil, err
	}
	controllerconfig.Strip(doc)
	if err := ValidateTemplateLibrary(library); err != nil {
		return nil, err
	}
	return doc, nil
}

func applyLocalLayers(doc map[string]any, library []OverrideTemplate, local ProfileOverrides) (bool, error) {
	localTemplateRules, err := applyTemplateYAML(doc, library, local.TemplateIDs)
	if err != nil {
		return false, fmt.Errorf(localize.Text("订阅覆写：%w"), err)
	}
	localRules, err := mergeUserYAML(doc, local.MergeYAML)
	if err != nil {
		return false, fmt.Errorf(localize.Text("订阅覆写：%w"), err)
	}
	if err := applyNetworkFeatures(doc, Overrides{DNS: local.DNS}); err != nil {
		return false, fmt.Errorf(localize.Text("订阅 DNS：%w"), err)
	}
	return localRules || localTemplateRules, nil
}

func validateReplacedRules(doc map[string]any, rulesReplaced bool) error {
	if !rulesReplaced {
		return nil
	}
	rules, _ := doc["rules"].([]any)
	if len(rules) == 0 {
		return nil
	}
	targets := ruleTargets(doc)
	for i, rule := range rules {
		text, ok := rule.(string)
		if !ok {
			return fmt.Errorf(localize.Text("扩展 YAML 中第 %d 条 rules 规则无效: 规则必须为字符串"), i+1)
		}
		if err := validateRuleWithTargets(doc, targets, text); err != nil {
			return fmt.Errorf(localize.Text("扩展 YAML 中第 %d 条 rules 规则无效: %w"), i+1, err)
		}
	}
	return nil
}

func finalizeProfileLayers(doc map[string]any, local ProfileOverrides, extraRules []string, rulesReplaced bool) error {
	if err := applyProxyEditsMode(doc, local.ProxyEdits, true); err != nil {
		return err
	}
	if err := validateConfigStructure(doc); err != nil {
		return err
	}
	if err := validateReplacedRules(doc, rulesReplaced); err != nil {
		return err
	}
	rewritten := RewriteProxyRuleTargets(extraRules, local.ProxyEdits)
	return prependExtraRules(doc, rewritten)
}

// Apply builds a runtime config without changing the subscription bytes. User
// YAML is merged first; application rules precede extra rules, which precede
// the merged profile rules. App-owned network settings win last.
func Apply(raw []byte, ov Overrides) ([]byte, error) {
	return ApplyLayers(raw, ov, ProfileOverrides{})
}

// ApplyLayers composes source, global additions, subscription additions, then
// application network settings. Subscription rules precede global rules.
func ApplyLayers(raw []byte, ov Overrides, local ProfileOverrides) ([]byte, error) {
	doc, err := prepareProfileLayers(raw, ov.Library)
	if err != nil {
		return nil, err
	}
	rulesReplaced, err := applyTemplateYAML(doc, ov.Library, ov.TemplateIDs)
	if err != nil {
		return nil, err
	}
	inlineRules, err := mergeUserYAML(doc, ov.MergeYAML)
	if err != nil {
		return nil, err
	}
	rulesReplaced = rulesReplaced || inlineRules
	if err := applyNetworkFeatures(doc, Overrides{DNS: ov.DNS, Sniffer: ov.Sniffer}); err != nil {
		return nil, err
	}
	localRulesReplaced, err := applyLocalLayers(doc, ov.Library, local)
	if err != nil {
		return nil, err
	}
	rulesReplaced = rulesReplaced || localRulesReplaced
	dnsEnable := ov.DNSEnable
	if local.DNSEnable != nil {
		dnsEnable = local.DNSEnable
	}
	if err := applyNetworkFeatures(doc, Overrides{DNSEnable: dnsEnable, SnifferEnable: ov.SnifferEnable}); err != nil {
		return nil, err
	}
	extraRules := append(append([]string{}, local.ExtraRules...), ov.ExtraRules...)
	if err := finalizeProfileLayers(doc, local, extraRules, rulesReplaced); err != nil {
		return nil, err
	}
	appRules := append([]AppRule(nil), ov.AppRules...)
	for i := range appRules {
		appRules[i].Target = local.ProxyEdits.Target(appRules[i].Target)
	}
	if err := prependAppRules(doc, appRules); err != nil {
		return nil, err
	}

	if ov.MixedPort > 0 {
		doc["mixed-port"] = ov.MixedPort
		// The mixed listener serves both HTTP and SOCKS. Subscription files
		// often put their HTTP listener on this same port, which would claim
		// it before mihomo can start the mixed listener.
		delete(doc, "port")
		delete(doc, "socks-port")
		delete(doc, "redir-port")
		delete(doc, "tproxy-port")
		if listeners, ok := doc["listeners"].([]any); ok {
			for _, item := range listeners {
				listener, ok := item.(map[string]any)
				if !ok {
					continue
				}
				ports, err := utils.NewUnsignedRanges[uint16](fmt.Sprint(listener["port"]))
				if err == nil && len(ports) > 0 && ports.Check(uint16(ov.MixedPort)) {
					return nil, fmt.Errorf(localize.Text("自定义入站 %q 的端口 %d 与应用混合端口冲突，请修改入站端口"), listener["name"], ov.MixedPort)
				}
			}
		}
	}
	doc["allow-lan"] = ov.AllowLAN
	doc["ipv6"] = ov.IPv6
	doc["unified-delay"] = ov.Unified
	if ov.Mode != "" {
		doc["mode"] = ov.Mode
	}

	tun, _ := doc["tun"].(map[string]any)
	if tun == nil {
		tun = map[string]any{}
	}
	tun["enable"] = ov.TunEnable
	if ov.TunEnable {
		if ov.TunStack != "" {
			tun["stack"] = ov.TunStack
		}
		tun["auto-detect-interface"] = true
		tun["auto-route"] = ov.TunAutoRout
		defaultTunOptions(tun, runtime.GOOS)
	}
	doc["tun"] = tun
	if err := applyMeshRoutes(doc, ov); err != nil {
		return nil, err
	}
	if dns, _ := doc["dns"].(map[string]any); ov.TunEnable && dns != nil && dns["enable"] == false {
		return nil, fmt.Errorf("%s", localize.Text("TUN 模式需要内置 DNS，请先关闭 TUN，再关闭 DNS"))
	}

	// A TUN device needs a DNS the kernel answers locally.
	if ov.TunEnable {
		dns, _ := doc["dns"].(map[string]any)
		if dns == nil {
			dns = map[string]any{}
		}
		if _, ok := dns["enable"]; !ok {
			dns["enable"] = true
		}
		if _, ok := dns["enhanced-mode"]; !ok {
			dns["enhanced-mode"] = "fake-ip"
		}
		if _, ok := dns["fake-ip-range"]; !ok {
			dns["fake-ip-range"] = "198.18.0.1/16"
		}
		doc["dns"] = dns
	}

	out, err := configyaml.Marshal(raw, doc, []byte(ov.MergeYAML))
	if err != nil {
		return nil, fmt.Errorf(localize.Text("生成运行配置失败: %w"), err)
	}
	return out, nil
}

func defaultTunOptions(tun map[string]any, platform string) {
	if _, ok := tun["dns-hijack"]; !ok {
		tun["dns-hijack"] = []any{"any:53", "tcp://any:53"}
	}
	if platform == "windows" {
		if _, ok := tun["strict-route"]; !ok {
			tun["strict-route"] = true
		}
		if _, ok := tun["device"]; !ok {
			tun["device"] = "Gopurr"
		}
	}
}

// MixedPort reads the mixed port a config would listen on, for the system
// proxy step.
func MixedPort(raw []byte) int {
	var doc struct {
		MixedPort any `yaml:"mixed-port"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return 0
	}
	switch v := doc.MixedPort.(type) {
	case int:
		return v
	case uint64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}
