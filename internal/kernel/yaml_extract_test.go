package kernel

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type testYAMLRuntimeFields struct {
	MixedPort          int            `yaml:"mixed-port"`
	Port               int            `yaml:"port"`
	SocksPort          int            `yaml:"socks-port"`
	ExternalController string         `yaml:"external-controller"`
	Secret             string         `yaml:"secret"`
	Mode               string         `yaml:"mode"`
	Tun                map[string]any `yaml:"tun"`
	Proxies            []any          `yaml:"proxies"`
	ProxyGroups        []struct {
		Name    string   `yaml:"name"`
		Type    string   `yaml:"type"`
		Proxies []string `yaml:"proxies"`
	} `yaml:"proxy-groups"`
	ProxyProviders map[string]any `yaml:"proxy-providers"`
}

func TestExtractTopLevelYAMLKeysParity(t *testing.T) {
	wantRuntime := map[string]bool{
		"mixed-port":          true,
		"port":                true,
		"socks-port":          true,
		"external-controller": true,
		"secret":              true,
		"mode":                true,
		"tun":                 true,
		"proxies":             true,
		"proxy-groups":        true,
		"proxy-providers":     true,
	}

	cases := []struct {
		name         string
		raw          string
		want         map[string]bool
		expectSubset bool
	}{
		{
			name: "crlf-comments-quotes-colons",
			raw: strings.Join([]string{
				"\xEF\xBB\xBF# header comment with \"unclosed quote",
				"--- # document start",
				"\"mixed-port\": 7890 # inline comment",
				"'port': 7891",
				"socks-port: 7892",
				"external-controller: \"127.0.0.1:9090\"",
				"secret: \"sec:ret#123\" # comment with: colon",
				"mode: rule",
				"\"x:skipped\": \"val:ue#keep-out\"",
				"x-plain#not-comment: skip-me",
				"tun:",
				"  enable: true",
				"  auto-route: true",
				"rules:",
				"  - DOMAIN-REGEX,^(a|b)\\.example\\.com$,DIRECT",
				"  - \"DOMAIN,quoted:colon,DIRECT\"",
				"  - MATCH,DIRECT",
				"proxy-groups:",
				"- name: \"Select: HK\"",
				"  type: select",
				"  proxies:",
				"    - DIRECT",
				"... # doc end",
				"# trailing comment after end marker",
			}, "\r\n") + "\r\n",
			want:         wantRuntime,
			expectSubset: true,
		},
		{
			name: "block-scalars-and-multiline-values-in-skipped-blocks",
			raw: `mixed-port: 7890
x-script: |-
  echo "unclosed quote in block scalar
  {unclosed brace in block scalar
  # not a comment
x-nested:
  code: |2
    echo "another unclosed quote
  multi: "line 1
fake-port: 9999
end"
rules: [
"DOMAIN,a.com,DIRECT",
"MATCH,DIRECT"
]
tun:
  enable: true
  auto-route: false
`,
			want:         wantRuntime,
			expectSubset: true,
		},
		{
			name: "multiline-quote-containing-wanted-key-safety-fallback",
			raw: `mixed-port: 7890
x-nested:
  multi: "line 1
mixed-port: 9999
end"
rules:
  - MATCH,DIRECT
tun:
  enable: true
`,
			want: map[string]bool{"mixed-port": true, "tun": true},
		},
		{
			name: "quoted-escaped-key-and-single-quote-escape",
			raw: `"mixed\x2dport": 7895
'it''s:ignored':
  - 1
proxy-groups:
  - name: Auto
    type: url-test
    proxies: [DIRECT]
rules:
  - MATCH,DIRECT
`,
			want:         wantRuntime,
			expectSubset: true,
		},
		{
			name: "flow-style-root-fallback",
			raw:  `{mixed-port: 7890, tun: {enable: true}, rules: [MATCH, DIRECT]}`,
			want: wantRuntime,
		},
		{
			name: "doc-start-inline-flow-fallback",
			raw:  "--- {mixed-port: 7890, mode: rule}\n",
			want: wantRuntime,
		},
		{
			name: "cross-block-anchor-alias-fallback",
			raw: `x-tun: &base-tun
  enable: true
  auto-route: true
tun: *base-tun
rules:
  - MATCH,DIRECT
`,
			want: map[string]bool{"mixed-port": true, "tun": true},
		},
		{
			name: "no-trailing-newline",
			raw:  "rules:\n  - MATCH,DIRECT\nmixed-port: 7890",
			want: map[string]bool{"mixed-port": true, "tun": true},
		},
		{
			name: "mid-scalar-apostrophe-in-proxies-and-groups",
			raw: "proxies:\n" +
				"  - name: Bob's HK\n" +
				"    type: ss\n" +
				"mixed-port: 7890\n" +
				"tun:\n" +
				"  enable: true\n" +
				"proxy-groups:\n" +
				"  - name: Alice's group\n",
			want:         map[string]bool{"mixed-port": true, "tun": true},
			expectSubset: true,
		},
		{
			name: "mid-scalar-apostrophe-top-level-secret",
			raw: "secret: it's\n" +
				"mixed-port: 7890\n" +
				"tun:\n" +
				"  enable: true\n" +
				"foo: don't\n",
			want:         map[string]bool{"mixed-port": true, "tun": true},
			expectSubset: true,
		},
		{
			name: "mid-scalar-unbalanced-brackets-in-rules",
			raw: "rules:\n" +
				"  - DOMAIN-REGEX,^a\\[b,DIRECT\n" +
				"mixed-port: 7890\n" +
				"tun:\n" +
				"  enable: true\n" +
				"x:\n" +
				"  - DOMAIN-REGEX,c\\]d,DIRECT\n",
			want:         map[string]bool{"mixed-port": true, "tun": true},
			expectSubset: true,
		},
		{
			name: "mid-scalar-quotes-and-brackets-in-flow-and-plain",
			raw: "x-flow: [Bob's HK, \"it's ok\", {k: don't}]\n" +
				"x-mid-quote: foo\"bar\n" +
				"x-mid-brace: foo{bar}baz\n" +
				"mixed-port: 7899\n" +
				"proxy-groups:\n" +
				"  - name: Bob's Select\n" +
				"    type: select\n" +
				"    proxies: [DIRECT]\n" +
				"rules:\n" +
				"  - DOMAIN-REGEX,^foo'bar[0-9]+$,DIRECT\n" +
				"  - MATCH,DIRECT\n",
			want:         wantRuntime,
			expectSubset: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rawBytes := []byte(tc.raw)
			filtered := extractTopLevelYAMLKeys(rawBytes, tc.want)
			if tc.expectSubset && (bytes.Contains(filtered, []byte("MATCH,DIRECT")) || bytes.Contains(filtered, []byte("Bob's HK")) || bytes.Contains(filtered, []byte("foo: don't"))) {
				t.Fatalf("filtered YAML unexpectedly retained skipped content: %s", filtered)
			}
			if !tc.expectSubset && tc.name == "flow-style-root-fallback" && !bytes.Equal(filtered, rawBytes) {
				t.Fatalf("expected full raw fallback for flow root")
			}

			var got, want testYAMLRuntimeFields
			if err := yaml.Unmarshal(filtered, &got); err != nil {
				t.Fatalf("unmarshal filtered failed: %v\nfiltered:\n%s", err, filtered)
			}
			if err := yaml.Unmarshal(rawBytes, &want); err != nil {
				t.Fatalf("unmarshal raw failed: %v", err)
			}
			// Zero out fields not requested in tc.want before comparing full structs.
			if !tc.want["mixed-port"] {
				want.MixedPort = 0
			}
			if !tc.want["port"] {
				want.Port = 0
			}
			if !tc.want["socks-port"] {
				want.SocksPort = 0
			}
			if !tc.want["external-controller"] {
				want.ExternalController = ""
			}
			if !tc.want["secret"] {
				want.Secret = ""
			}
			if !tc.want["mode"] {
				want.Mode = ""
			}
			if !tc.want["tun"] {
				want.Tun = nil
			}
			if !tc.want["proxies"] {
				want.Proxies = nil
			}
			if !tc.want["proxy-groups"] {
				want.ProxyGroups = nil
			}
			if !tc.want["proxy-providers"] {
				want.ProxyProviders = nil
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("parity mismatch:\ngot:  %+v\nwant: %+v", got, want)
			}

			var gotExp, wantExp runtimeExpectation
			if err := unmarshalRuntimeExpectation(rawBytes, &gotExp); err != nil {
				t.Fatalf("unmarshalRuntimeExpectation failed: %v", err)
			}
			if err := yaml.Unmarshal(rawBytes, &wantExp); err != nil {
				t.Fatalf("yaml.Unmarshal runtimeExpectation failed: %v", err)
			}
			if gotExp != wantExp {
				t.Fatalf("runtimeExpectation mismatch: got %+v want %+v", gotExp, wantExp)
			}

			var cfg struct {
				Groups []struct {
					Name string `yaml:"name"`
				} `yaml:"proxy-groups"`
			}
			_ = yaml.Unmarshal(rawBytes, &cfg)
			var wantOrder []string
			for _, g := range cfg.Groups {
				wantOrder = append(wantOrder, g.Name)
			}
			gotOrder := configuredGroupOrder(rawBytes)
			if len(wantOrder) > 0 && !reflect.DeepEqual(gotOrder, wantOrder) {
				t.Fatalf("configuredGroupOrder = %v, want %v", gotOrder, wantOrder)
			}
		})
	}
}

func make100kRulesYAML() []byte {
	var buf bytes.Buffer
	buf.Grow(4 << 20)
	buf.WriteString("mixed-port: 7890\n")
	buf.WriteString("port: 7891\n")
	buf.WriteString("socks-port: 7892\n")
	buf.WriteString("external-controller: 127.0.0.1:9090\n")
	buf.WriteString("secret: test-secret\n")
	buf.WriteString("mode: rule\n")
	buf.WriteString("tun:\n  enable: true\n  auto-route: true\n")
	buf.WriteString("proxies:\n  - {name: HK-01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: pass}\n")
	buf.WriteString("proxy-groups:\n  - {name: Select, type: select, proxies: [HK-01, DIRECT]}\n  - {name: Auto, type: url-test, proxies: [HK-01]}\n")
	buf.WriteString("rule-providers:\n  ads:\n    type: http\n    behavior: domain\n    path: ./rules/ads.yaml\n")
	buf.WriteString("rules:\n")
	for i := range 100000 {
		fmt.Fprintf(&buf, "  - DOMAIN-SUFFIX,site-%06d.example.com,Select\n", i)
	}
	buf.WriteString("  - MATCH,DIRECT\n")
	return buf.Bytes()
}

func BenchmarkExtractTopLevelYAML100kRules(b *testing.B) {
	raw := make100kRulesYAML()

	b.Run("RuntimeExpectation/Before_FullUnmarshal", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var expected runtimeExpectation
			if err := yaml.Unmarshal(raw, &expected); err != nil {
				b.Fatal(err)
			}
			if expected.MixedPort != 7890 || !expected.Tun.Enable {
				b.Fatalf("unexpected: %+v", expected)
			}
		}
	})

	b.Run("RuntimeExpectation/After_ExtractKeys", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var expected runtimeExpectation
			if err := unmarshalRuntimeExpectation(raw, &expected); err != nil {
				b.Fatal(err)
			}
			if expected.MixedPort != 7890 || !expected.Tun.Enable {
				b.Fatalf("unexpected: %+v", expected)
			}
		}
	})

	b.Run("GroupOrder/Before_FullUnmarshal", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var cfg struct {
				Groups []struct {
					Name string `yaml:"name"`
				} `yaml:"proxy-groups"`
			}
			if err := yaml.Unmarshal(raw, &cfg); err != nil {
				b.Fatal(err)
			}
			if len(cfg.Groups) != 2 {
				b.Fatalf("unexpected groups: %d", len(cfg.Groups))
			}
		}
	})

	b.Run("GroupOrder/After_ExtractKeys", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			names := configuredGroupOrder(raw)
			if len(names) != 2 {
				b.Fatalf("unexpected groups: %v", names)
			}
		}
	})
}
