package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func runSanitizeReload(t *testing.T, payload string) (string, string, error) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PUT", "/configs", strings.NewReader(string(body)))
	err = sanitizeReload(r)
	if err != nil {
		return "", "", err
	}
	encoded, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Payload string `json:"payload"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	if out.Path != "" {
		t.Fatalf("sanitized path = %q, want empty", out.Path)
	}
	return out.Payload, r.Header.Get("X-Gopurr-Config-Digest"), nil
}

func TestSanitizeReloadCleanFastPathReusesPayloadVerbatim(t *testing.T) {
	payload := strings.Join([]string{
		"mixed-port: 7890",
		"mode: rule",
		"geo-auto-update: false",
		"geo-update-interval: 12",
		"geox-url:",
		"  mmdb: https://example.invalid/custom.mmdb",
		"  geoip: https://example.invalid/custom-geoip.dat",
		"  geosite: https://example.invalid/custom-geosite.dat",
		"  asn: https://example.invalid/custom-asn.mmdb",
		"dns:",
		"  nameserver-policy:",
		"    z.example: 1.1.1.1",
		"    a.example: 8.8.8.8",
		"credentials:",
		"  short-id: '01234567'",
		"  number: 01234567",
		"proxy-groups:",
		"  - name: Auto",
		"    type: url-test",
		"    proxies: &nodes",
		"      - DIRECT",
		"  - name: Select",
		"    type: select",
		"    proxies: *nodes",
		"rules:",
		"  - DOMAIN-SUFFIX,example.com,Select",
		"  - MATCH,Select",
		"",
	}, "\n")

	out, digest, err := runSanitizeReload(t, payload)
	if err != nil {
		t.Fatal(err)
	}
	if out != payload {
		t.Fatalf("clean fast-path rewrote payload:\ngot:\n%s\nwant:\n%s", out, payload)
	}
	if digest != ConfigDigest([]byte(payload)) {
		t.Fatalf("digest = %q, want %q", digest, ConfigDigest([]byte(payload)))
	}
}

func TestSanitizeReloadStripsAllControllerKeysAndAppliesDefaults(t *testing.T) {
	payload := strings.Join([]string{
		`secret: sub-secret`,
		`"external-controller": 0.0.0.0:9090`,
		`"\u0065xternal-controller-tls": 0.0.0.0:9443`,
		`!!str external-controller-unix: /tmp/bad.sock`,
		`external-controller-pipe: \\.\pipe\bad`,
		`external-controller-custom: foo`,
		`external-doh-server: 127.0.0.1:8053`,
		`external-ui: /tmp/ui`,
		`external-ui-name: metacubexd`,
		`external-ui-url: https://example.invalid/ui.zip`,
		`secret-keep: keep-me`,
		`geo-auto-update: false`,
		`geox-url:`,
		`  mmdb: https://example.invalid/custom.mmdb`,
		`credentials:`,
		`  short-id: '01234567'`,
		`  number: 01234567`,
		`rules:`,
		`  - MATCH,DIRECT`,
		"",
	}, "\n")

	out, digest, err := runSanitizeReload(t, payload)
	if err != nil {
		t.Fatal(err)
	}
	if digest != ConfigDigest([]byte(payload)) {
		t.Fatalf("digest = %q, want %q", digest, ConfigDigest([]byte(payload)))
	}

	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"secret", "external-controller", "external-controller-tls",
		"external-controller-unix", "external-controller-pipe", "external-controller-custom",
		"external-doh-server", "external-ui", "external-ui-name", "external-ui-url",
	} {
		if _, ok := parsed[forbidden]; ok {
			t.Fatalf("forbidden key %q survived sanitization", forbidden)
		}
	}
	if parsed["secret-keep"] != "keep-me" {
		t.Fatalf("unrelated key secret-keep altered: %v", parsed["secret-keep"])
	}
	if parsed["geo-auto-update"] != false {
		t.Fatalf("explicit geo-auto-update overwritten: %v", parsed["geo-auto-update"])
	}
	if parsed["geo-update-interval"] != 24 {
		t.Fatalf("geo-update-interval = %v, want 24", parsed["geo-update-interval"])
	}
	urls, _ := parsed["geox-url"].(map[string]any)
	if urls["mmdb"] != "https://example.invalid/custom.mmdb" {
		t.Fatalf("custom mmdb overwritten: %v", urls)
	}
	for _, k := range []string{"geoip", "geosite", "asn"} {
		if urls[k] == "" || urls[k] == nil {
			t.Fatalf("missing default geox-url[%q]: %v", k, urls)
		}
	}
	if !strings.Contains(out, "short-id: '01234567'") || !strings.Contains(out, "number: 01234567") {
		t.Fatalf("scalar spelling lost:\n%s", out)
	}
}

func TestSanitizeReloadFallbackOnAliasesMergeAndNonMappingGeoxURL(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		check   func(t *testing.T, parsed map[string]any)
	}{
		{
			name: "merge-key-alias-cannot-smuggle-controller",
			payload: strings.Join([]string{
				"defaults: &defs",
				"  external-controller: 0.0.0.0:9090",
				"  secret: smuggled",
				"<<: *defs",
				"mixed-port: 7890",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				if _, ok := parsed["external-controller"]; ok {
					t.Fatal("merge alias smuggled external-controller")
				}
				if _, ok := parsed["secret"]; ok {
					t.Fatal("merge alias smuggled secret")
				}
			},
		},
		{
			name: "inline-merge-cannot-smuggle-controller",
			payload: strings.Join([]string{
				"<<:",
				"  secret: inline-smuggled",
				"  external-controller-unix: /tmp/evil.sock",
				"mode: rule",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				if _, ok := parsed["secret"]; ok || parsed["external-controller-unix"] != nil {
					t.Fatal("inline merge smuggled controller fields")
				}
			},
		},
		{
			name: "alias-key-cannot-smuggle-controller",
			payload: strings.Join([]string{
				"k: &ctrl external-controller",
				"*ctrl: 0.0.0.0:9090",
				"mode: rule",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				if _, ok := parsed["external-controller"]; ok {
					t.Fatal("alias key smuggled external-controller")
				}
			},
		},
		{
			name: "anchored-stripped-key-still-resolves-aliases",
			payload: strings.Join([]string{
				"secret: &s leaked",
				"other: *s",
				"nested:",
				"  copy: *s",
				"mode: rule",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				if _, ok := parsed["secret"]; ok {
					t.Fatal("anchored secret survived")
				}
				if parsed["other"] != "leaked" {
					t.Fatalf("other = %v, want leaked", parsed["other"])
				}
			},
		},
		{
			name: "anchored-geox-url-does-not-pollute-alias-targets",
			payload: strings.Join([]string{
				"geox-url: &urls",
				"  mmdb: https://example.invalid/custom.mmdb",
				"nested:",
				"  copy: *urls",
				"mode: rule",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				nested := parsed["nested"].(map[string]any)["copy"].(map[string]any)
				if len(nested) != 1 || nested["mmdb"] != "https://example.invalid/custom.mmdb" {
					t.Fatalf("alias target mutated by defaults: %v", nested)
				}
				urls := parsed["geox-url"].(map[string]any)
				if len(urls) != 4 {
					t.Fatalf("geox-url missing defaults: %v", urls)
				}
			},
		},
		{
			name: "non-mapping-geox-url-replaced",
			payload: strings.Join([]string{
				"geo-auto-update: true",
				"geo-update-interval: 24",
				"geox-url: null",
				"mode: rule",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				urls, ok := parsed["geox-url"].(map[string]any)
				if !ok || len(urls) != 4 {
					t.Fatalf("null geox-url not replaced with defaults: %#v", parsed["geox-url"])
				}
			},
		},
		{
			name: "flow-empty-geox-url-filled",
			payload: strings.Join([]string{
				"geo-auto-update: true",
				"geo-update-interval: 24",
				"geox-url: {}",
				"mode: rule",
			}, "\n"),
			check: func(t *testing.T, parsed map[string]any) {
				urls, ok := parsed["geox-url"].(map[string]any)
				if !ok || len(urls) != 4 {
					t.Fatalf("empty geox-url not filled: %#v", parsed["geox-url"])
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, digest, err := runSanitizeReload(t, tc.payload)
			if err != nil {
				t.Fatalf("sanitizeReload failed: %v", err)
			}
			if digest != ConfigDigest([]byte(tc.payload)) {
				t.Fatalf("digest mismatch")
			}
			var parsed map[string]any
			if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
				t.Fatalf("re-unmarshal failed: %v\n%s", err, out)
			}
			tc.check(t, parsed)
			if !reflect.DeepEqual(parsed["geo-auto-update"], true) && tc.name != "non-mapping-geox-url-replaced" {
				if parsed["geo-auto-update"] == nil || parsed["geo-update-interval"] == nil {
					t.Fatalf("defaults missing: %v", parsed)
				}
			}
		})
	}
}

func TestSanitizeReloadRejectsInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty-json", `{}`},
		{"path-rejected", `{"path":"/etc/passwd","payload":"mode: rule"}`},
		{"empty-yaml", `{"payload":"   \n# comment\n"}`},
		{"null-yaml", `{"payload":"null"}`},
		{"sequence-root", `{"payload":"- a\n- b\n"}`},
		{"multi-doc", `{"payload":"mode: rule\n---\nsecret: bad\n"}`},
		{"duplicate-top-key", `{"payload":"mode: rule\nmode: direct\n"}`},
		{"duplicate-geox-key", `{"payload":"geox-url:\n  mmdb: a\n  mmdb: b\n"}`},
		{"complex-key", `{"payload":"[a]: b\n"}`},
		{"bad-yaml", `{"payload":"mode: [unclosed\n"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("PUT", "/configs", strings.NewReader(tc.body))
			if err := sanitizeReload(r); err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func buildLargeReloadPayload(rulesCount int, withController bool) string {
	var b strings.Builder
	b.Grow(rulesCount*40 + 512)
	b.WriteString("mixed-port: 7890\nmode: rule\nlog-level: warning\n")
	if withController {
		b.WriteString("external-controller: 0.0.0.0:9090\n")
	}
	b.WriteString("geo-auto-update: true\ngeo-update-interval: 24\n")
	b.WriteString("geox-url:\n")
	b.WriteString("  mmdb: https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/release/geoip.metadb\n")
	b.WriteString("  geoip: https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/release/geoip.dat\n")
	b.WriteString("  geosite: https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/release/geosite.dat\n")
	b.WriteString("  asn: https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/release/GeoLite2-ASN.mmdb\n")
	b.WriteString("proxies:\n  - {name: Node1, type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: pass}\n")
	b.WriteString("proxy-groups:\n  - {name: Select, type: select, proxies: [Node1, DIRECT]}\n")
	b.WriteString("rules:\n")
	for i := 0; i < rulesCount-1; i++ {
		fmt.Fprintf(&b, "  - DOMAIN-SUFFIX,d-%06d.example.com,Select\n", i)
	}
	b.WriteString("  - MATCH,Select\n")
	return b.String()
}

func BenchmarkSanitizeReloadLarge(b *testing.B) {
	cleanPayload := buildLargeReloadPayload(20000, false)
	cleanBody, err := json.Marshal(map[string]string{"payload": cleanPayload})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("clean-fast-path", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r := httptest.NewRequest("PUT", "/configs", strings.NewReader(string(cleanBody)))
			if err := sanitizeReload(r); err != nil {
				b.Fatal(err)
			}
			if r.Header.Get("X-Gopurr-Config-Digest") == "" {
				b.Fatal("missing digest header")
			}
		}
	})

	editPayload := buildLargeReloadPayload(20000, true)
	editBody, err := json.Marshal(map[string]string{"payload": editPayload})
	if err != nil {
		b.Fatal(err)
	}

	b.Run("top-edit-fast-path", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r := httptest.NewRequest("PUT", "/configs", strings.NewReader(string(editBody)))
			if err := sanitizeReload(r); err != nil {
				b.Fatal(err)
			}
			if r.Header.Get("X-Gopurr-Config-Digest") == "" {
				b.Fatal("missing digest header")
			}
		}
	})

	b.Run("legacy", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r := httptest.NewRequest("PUT", "/configs", strings.NewReader(string(cleanBody)))
			if err := sanitizeReloadLegacy(r, cleanPayload); err != nil {
				b.Fatal(err)
			}
			if r.Header.Get("X-Gopurr-Config-Digest") == "" {
				b.Fatal("missing digest header")
			}
		}
	})
}
