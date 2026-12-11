package patch

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestExportProfileAppliesLocalLayersOnly(t *testing.T) {
	raw := []byte("mixed-port: 7891\nmode: rule\ntun: {enable: true}\nexternal-controller: 127.0.0.1:19090\nsecret: keep-out\n" +
		"proxies:\n  - {name: A, type: direct}\nproxy-groups:\n  - {name: Work, type: select, proxies: [DIRECT, A]}\n" +
		"rules: [\"MATCH,Work\"]\n")
	library := []OverrideTemplate{{ID: "tpl1", Name: "模板", YAML: "profile: {store-selected: true}\n"}}
	local := ProfileOverrides{
		TemplateIDs: []string{"tpl1"},
		MergeYAML:   "dns: {enable: true, nameserver: [223.5.5.5]}\n",
		ExtraRules:  []string{"DOMAIN,local.example,REJECT"},
		ProxyEdits: &ProxyEdits{Nodes: []NodeEdit{{
			Source: "A", Name: strp("A-renamed"),
		}}},
	}
	out, err := ExportProfile(raw, library, local)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if strings.Contains(text, "external-controller") || strings.Contains(text, "keep-out") {
		t.Fatalf("export leaked controller settings:\n%s", text)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	// Application-managed network fields keep the source file's values.
	if doc["mixed-port"] != 7891 || doc["mode"] != "rule" || doc["tun"].(map[string]any)["enable"] != true {
		t.Fatalf("export rewrote managed network settings: %v", doc)
	}
	if doc["profile"].(map[string]any)["store-selected"] != true {
		t.Fatalf("local template was not applied: %v", doc["profile"])
	}
	rules, _ := doc["rules"].([]any)
	if len(rules) != 2 || rules[0] != "DOMAIN,local.example,REJECT" || rules[1] != "MATCH,Work" {
		t.Fatalf("local extra rules not prepended: %v", rules)
	}
	proxies := doc["proxies"].([]any)
	if proxies[0].(map[string]any)["name"] != "A-renamed" {
		t.Fatalf("proxy edit was not applied: %v", proxies)
	}
	groups := doc["proxy-groups"].([]any)
	members := groups[0].(map[string]any)["proxies"].([]any)
	if members[1] != "A-renamed" {
		t.Fatalf("renamed proxy was not rewritten in groups: %v", members)
	}
}

func TestExportProfileRejectsInvalidLocalRules(t *testing.T) {
	raw := []byte("rules: [\"MATCH,DIRECT\"]\n")
	if _, err := ExportProfile(raw, nil, ProfileOverrides{ExtraRules: []string{"DOMAIN,example.com,missing-group"}}); err == nil {
		t.Fatal("export accepted an extra rule with an unknown target")
	}
	if _, err := ExportProfile(raw, nil, ProfileOverrides{MergeYAML: "external-controller-pipe: test"}); err == nil {
		t.Fatal("export accepted a controller override")
	}
}

func TestExportProfilePreservesPlainSubscription(t *testing.T) {
	raw := []byte("# comment\nmixed-port: 7890\nproxies: []\nrules: [\"MATCH,DIRECT\"]\n")
	out, err := ExportProfile(raw, nil, ProfileOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["mixed-port"] != 7890 || len(doc["rules"].([]any)) != 1 {
		t.Fatalf("plain export changed the subscription: %v", doc)
	}
}

func strp(s string) *string { return &s }
