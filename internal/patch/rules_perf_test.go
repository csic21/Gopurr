package patch

import (
	"fmt"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func buildLargeConfigBytes(proxyCount, ruleCount int) []byte {
	var b strings.Builder
	b.Grow(proxyCount*72 + ruleCount*36 + 512)
	b.WriteString("proxies:\n")
	for i := range proxyCount {
		fmt.Fprintf(&b, "  - {name: node-%d, type: direct}\n", i)
	}
	b.WriteString("proxy-groups:\n")
	b.WriteString("  - {name: Route, type: select, proxies: [node-0]}\n")
	b.WriteString("  - {name: Fallback, type: select, proxies: [DIRECT, node-0]}\n")
	b.WriteString("rule-providers:\n")
	b.WriteString("  custom:\n    type: http\n    behavior: domain\n    url: https://example.invalid/rules.yaml\n")
	b.WriteString("sub-rules:\n")
	b.WriteString("  inner:\n    - DOMAIN,sub.example.com,Route\n    - MATCH,DIRECT\n")
	b.WriteString("rules:\n")
	for i := range ruleCount {
		fmt.Fprintf(&b, "  - DOMAIN,base-%d.example.com,node-%d\n", i, i%proxyCount)
	}
	b.WriteString("  - MATCH,Route\n")
	return []byte(b.String())
}

func buildMergeReplacedRulesYAML(proxyCount, ruleCount int) string {
	var b strings.Builder
	b.Grow(ruleCount*36 + 64)
	b.WriteString("rules:\n")
	for i := range ruleCount {
		fmt.Fprintf(&b, "  - DOMAIN,replaced-%d.example.com,node-%d\n", i, i%proxyCount)
	}
	b.WriteString("  - MATCH,Route\n")
	return b.String()
}

func TestApplyLayersRuleTargetsAndPrependValidation(t *testing.T) {
	base := buildLargeConfigBytes(16, 10)

	// Valid rulesReplaced + valid local/global ExtraRules (including blank lines,
	// proxy names, group names, built-ins, SUB-RULE, and RULE-SET).
	ov := Default()
	ov.MergeYAML = buildMergeReplacedRulesYAML(16, 200)
	ov.ExtraRules = []string{
		"",
		"  ",
		"DOMAIN,global.example.com,node-15",
		"RULE-SET,custom,Fallback",
		"SUB-RULE,(NETWORK,TCP),inner",
		"MATCH,DIRECT",
	}
	local := ProfileOverrides{
		ExtraRules: []string{
			" \t ",
			"DOMAIN-SUFFIX,local.example.com,Route",
			"DOMAIN,builtin.example.com,REJECT-DROP",
		},
	}

	out, err := ApplyLayers(base, ov, local)
	if err != nil {
		t.Fatalf("valid ApplyLayers failed: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	gotRules, _ := doc["rules"].([]any)
	// 2 local non-blank + 4 global non-blank + 201 replaced rules = 207
	if len(gotRules) != 207 {
		t.Fatalf("rules count = %d, want 207", len(gotRules))
	}
	if gotRules[0] != "DOMAIN-SUFFIX,local.example.com,Route" || gotRules[2] != "DOMAIN,global.example.com,node-15" {
		t.Fatalf("unexpected prepended rule order: %v", gotRules[:6])
	}

	// Blank-only ExtraRules must remain a fast no-op leaving replaced rules intact.
	ovBlank := Default()
	ovBlank.MergeYAML = buildMergeReplacedRulesYAML(16, 5)
	ovBlank.ExtraRules = []string{"", " \t "}
	if _, err := ApplyLayers(base, ovBlank, ProfileOverrides{}); err != nil {
		t.Fatalf("blank ExtraRules failed: %v", err)
	}

	invalidCases := []struct {
		name      string
		mergeYAML string
		extra     []string
		wantSub   string
	}{
		{
			name:      "replaced unknown target",
			mergeYAML: "rules:\n  - DOMAIN,ok.example,Route\n  - DOMAIN,bad.example,MissingProxy\n",
			wantSub:   "扩展 YAML 中第 2 条 rules 规则无效",
		},
		{
			name:      "replaced missing sub-rule",
			mergeYAML: "rules:\n  - SUB-RULE,(NETWORK,TCP),missing-sub\n",
			wantSub:   "子规则",
		},
		{
			name:      "replaced missing rule-provider",
			mergeYAML: "rules:\n  - RULE-SET,missing-provider,Route\n",
			wantSub:   "规则集",
		},
		{
			name:    "extra unknown target",
			extra:   []string{"", "DOMAIN,bad.example,NoSuchGroup"},
			wantSub: "第 2 条额外规则无效",
		},
		{
			name:    "extra missing sub-rule",
			extra:   []string{"SUB-RULE,(NETWORK,UDP),unknown-sub"},
			wantSub: "子规则",
		},
		{
			name:    "extra missing rule-provider",
			extra:   []string{"RULE-SET,unknown-provider,DIRECT"},
			wantSub: "规则集",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			badOv := Default()
			badOv.MergeYAML = tc.mergeYAML
			badOv.ExtraRules = tc.extra
			if _, err := ApplyLayers(base, badOv, ProfileOverrides{}); err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestValidateRuleAndValidateRuleWithTargetsParity(t *testing.T) {
	raw := buildLargeConfigBytes(32, 4)
	doc, err := readConfigMap(raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	targets := ruleTargets(doc)
	if len(targets) != 7+2+32 {
		t.Fatalf("targets len = %d, want %d", len(targets), 7+2+32)
	}

	cases := []string{
		"DOMAIN,ok.example.com,node-31",
		"DOMAIN,ok.example.com,Route",
		"DOMAIN,ok.example.com,DIRECT",
		"SUB-RULE,(NETWORK,TCP),inner",
		"RULE-SET,custom,Fallback",
		"DOMAIN,bad.example.com,missing",
		"SUB-RULE,(NETWORK,TCP),missing",
		"RULE-SET,missing,Route",
		"DOMAIN,bad.example.com",
	}
	for _, rule := range cases {
		want := validateRule(doc, rule)
		gotPre := validateRuleWithTargets(doc, targets, rule)
		gotNil := validateRuleWithTargets(doc, nil, rule)
		if (want == nil) != (gotPre == nil) || (want != nil && want.Error() != gotPre.Error()) {
			t.Fatalf("rule %q parity mismatch: validateRule=%v withTargets=%v", rule, want, gotPre)
		}
		if (want == nil) != (gotNil == nil) || (want != nil && want.Error() != gotNil.Error()) {
			t.Fatalf("rule %q nil-targets mismatch: validateRule=%v nilTargets=%v", rule, want, gotNil)
		}
	}
}

func BenchmarkApplyLayersReplacedRules(b *testing.B) {
	const proxyCount = 500
	const ruleCount = 5000
	base := buildLargeConfigBytes(proxyCount, 10)
	ov := Default()
	ov.MergeYAML = buildMergeReplacedRulesYAML(proxyCount, ruleCount)
	ov.ExtraRules = make([]string, 200)
	for i := range ov.ExtraRules {
		ov.ExtraRules[i] = fmt.Sprintf("DOMAIN,extra-%d.example.com,node-%d", i, i%proxyCount)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out, err := ApplyLayers(base, ov, ProfileOverrides{})
		if err != nil {
			b.Fatal(err)
		}
		if len(out) == 0 {
			b.Fatal("empty output")
		}
	}
}

func BenchmarkValidateRules5000x500Proxies(b *testing.B) {
	const proxyCount = 500
	const ruleCount = 5000
	doc, err := readConfigMap(buildLargeConfigBytes(proxyCount, ruleCount), "bench")
	if err != nil {
		b.Fatal(err)
	}
	rules, _ := doc["rules"].([]any)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		targets := ruleTargets(doc)
		for _, r := range rules {
			if err := validateRuleWithTargets(doc, targets, r.(string)); err != nil {
				b.Fatal(err)
			}
		}
	}
}
