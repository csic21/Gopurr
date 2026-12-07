package configyaml

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestMarshalPreservesPolicyOrderAndScalarSpelling(t *testing.T) {
	raw := []byte("dns:\n  nameserver-policy:\n    z.example: 1.1.1.1\n    a.example: 8.8.8.8\ncredentials:\n  short-id: '01234567'\n  number: 01234567\n")
	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	values["mixed-port"] = 12345
	for i := 0; i < 3; i++ { // patch, initial daemon load, controller reload
		out, err := Marshal(raw, values)
		if err != nil {
			t.Fatal(err)
		}
		text := string(out)
		if strings.Index(text, "z.example:") > strings.Index(text, "a.example:") ||
			!strings.Contains(text, "short-id: '01234567'") || !strings.Contains(text, "number: 01234567") {
			t.Fatalf("round trip %d changed ordered or scalar YAML:\n%s", i, text)
		}
		raw = out
	}
}

func TestMarshalPreservesOverlayOrderAndExpandsAliases(t *testing.T) {
	raw := []byte("defaults: &defaults\n  external-controller: 0.0.0.0:9090\n  secret: unsafe\n<<: *defaults\nproxies: []\n")
	addition := []byte("dns:\n  nameserver-policy:\n    z.example: 1.1.1.1\n    a.example: 8.8.8.8\n")
	values := map[string]any{"defaults": map[string]any{"external-controller": "0.0.0.0:9090", "secret": "unsafe"},
		"proxies": []any{}, "dns": map[string]any{"nameserver-policy": map[string]any{"z.example": "1.1.1.1", "a.example": "8.8.8.8"}}}
	out, err := Marshal(raw, values, addition)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := yaml.Unmarshal(out, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["external-controller"] != nil || decoded["secret"] != nil ||
		strings.Index(string(out), "z.example:") > strings.Index(string(out), "a.example:") {
		t.Fatalf("merge reintroduced stripped fields or reordered overlay:\n%s", out)
	}
}

func TestMarshalRejectsDuplicateAndInvalidKeysAndCyclicAliases(t *testing.T) {
	invalidInputs := []struct {
		name string
		raw  string
	}{
		{"duplicate top-level key", "dns: {}\ndns: {}\n"},
		{"duplicate nested key", "dns:\n  enable: true\n  enable: false\n"},
		{"duplicate merge key", "a: &a\n  x: 1\n<<: *a\n<<: *a\n"},
		{"merge and literal << key", "a: &a\n  x: 1\n<<: *a\n'<<': literal\n"},
		{"sequence map key", "[1, 2]: bad\n"},
		{"mapping map key", "{a: 1}: bad\n"},
		{"invalid merge target scalar", "<<: 123\n"},
		{"invalid merge target sequence", "<<: [123]\n"},
		{"cyclic alias", "a: &a [*a]\n"},
		{"cyclic merge", "a: &a\n  <<: *a\n"},
		{"non-map root", "- item\n"},
		{"multiple docs", "a: 1\n---\nb: 2\n"},
	}
	for _, tc := range invalidInputs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Marshal([]byte(tc.raw), map[string]any{}); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
	if _, err := Marshal([]byte("dns: {}\n"), map[string]any{"dns": map[string]any{}}, []byte("dns: {}\ndns: {}\n")); err == nil {
		t.Fatal("expected error for duplicate key in overlay")
	}

	// Explicit key overriding !!merge and multi-base sequence merge must succeed.
	raw := []byte("base1: &b1\n  x: 1\n  shared: first\nbase2: &b2\n  y: 2\n  shared: second\n<<: [*b1, *b2]\nx: 99\n")
	values := map[string]any{"x": 99, "y": 2, "shared": "first"}
	out, err := Marshal(raw, values)
	if err != nil {
		t.Fatalf("valid merge override failed: %v", err)
	}
	var decoded map[string]any
	if err := yaml.Unmarshal(out, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["x"] != 99 || decoded["y"] != 2 || decoded["shared"] != "first" {
		t.Fatalf("unexpected merge result: %v", decoded)
	}
}

func TestMarshalReconcilePreservesOrderAndStylesOnStringSlicesAndMaps(t *testing.T) {
	raw := []byte("hosts:\n  z.local: '10.0.0.1'\n  a.local: '10.0.0.2'\nrules:\n  - 'DOMAIN,z.example,DIRECT'\n  - 'MATCH,DIRECT'\nmixed-port: 7890\n")
	values := map[string]any{
		"hosts": map[string]any{
			"z.local": "10.0.0.1",
			"a.local": "10.0.0.2",
		},
		"rules":      []string{"DOMAIN,z.example,DIRECT", "MATCH,DIRECT"},
		"mixed-port": 7891,
	}
	out, err := Marshal(raw, values)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if strings.Index(text, "z.local:") > strings.Index(text, "a.local:") {
		t.Fatalf("hosts order changed:\n%s", text)
	}
	if !strings.Contains(text, "z.local: '10.0.0.1'") || !strings.Contains(text, "'DOMAIN,z.example,DIRECT'") {
		t.Fatalf("untouched scalar/sequence styles lost:\n%s", text)
	}
	if !strings.Contains(text, "mixed-port: 7891") {
		t.Fatalf("mixed-port not updated:\n%s", text)
	}

	// Overlay merging updates nested maps without reordering existing hosts keys.
	overlay := []byte("hosts:\n  a.local: '10.0.0.9'\n  m.local: '10.0.0.5'\n")
	values["hosts"] = map[string]any{
		"z.local": "10.0.0.1",
		"a.local": "10.0.0.9",
		"m.local": "10.0.0.5",
	}
	out2, err := Marshal(raw, values, overlay)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := yaml.Unmarshal(out2, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded["hosts"], map[string]any{"z.local": "10.0.0.1", "a.local": "10.0.0.9", "m.local": "10.0.0.5"}) {
		t.Fatalf("overlay merge hosts mismatch: %v", decoded["hosts"])
	}
	s2 := string(out2)
	if strings.Index(s2, "z.local:") > strings.Index(s2, "a.local:") {
		t.Fatalf("overlay merge reordered hosts:\n%s", s2)
	}
}

func BenchmarkConfigYAMLMarshalLarge(b *testing.B) {
	const hostCount = 10000
	const ruleCount = 20000

	var sb strings.Builder
	sb.Grow(hostCount*36 + ruleCount*36 + 128)
	sb.WriteString("mixed-port: 7890\nhosts:\n")
	for i := hostCount - 1; i >= 0; i-- {
		fmt.Fprintf(&sb, "  h-%05d.example.com: '10.0.%d.%d'\n", i, (i/250)%250, (i%250)+1)
	}
	sb.WriteString("rules:\n")
	for i := range ruleCount {
		fmt.Fprintf(&sb, "  - DOMAIN,r-%05d.example.com,DIRECT\n", i)
	}
	raw := []byte(sb.String())

	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		b.Fatal(err)
	}
	values["mixed-port"] = 7891

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out, err := Marshal(raw, values)
		if err != nil {
			b.Fatal(err)
		}
		if len(out) == 0 {
			b.Fatal("empty marshal output")
		}
	}
}
