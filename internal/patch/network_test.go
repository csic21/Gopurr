package patch

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	_ "github.com/metacubex/mihomo/hub/executor" // supplies config's temporaryUpdateGeneral linkname
	"go.yaml.in/yaml/v3"
)

const networkProfile = `dns:
  enable: true
  enhanced-mode: redir-host
  nameserver: [8.8.8.8]
  nameserver-policy:
    '+.example.com': 9.9.9.9
  fake-ip-range: 198.19.0.1/16
sniffer:
  enable: true
  override-destination: true
  sniff:
    HTTP:
      ports: [80]
      override-destination: true
    TLS:
      ports: [443]
rules: ["MATCH,DIRECT"]
`

func TestNetworkFeaturesFollowAndOverride(t *testing.T) {
	ov := Default()
	ov.MergeYAML = "dns:\n  nameserver: [9.9.9.9]\nsniffer:\n  enable: false\n"
	raw, err := Apply([]byte(networkProfile), ov)
	if err != nil {
		t.Fatal(err)
	}
	d, s, err := FeatureSettings(raw)
	if err != nil || !d.Enable || d.EnhancedMode != "redir-host" || !reflect.DeepEqual(d.Nameserver, []string{"9.9.9.9"}) || s.Enable {
		t.Fatalf("follow mode failed: DNS=%+v sniffer=%+v error=%v", d, s, err)
	}
	d = DefaultDNSSettings()
	d.Nameserver = []string{"https://1.1.1.1/dns-query"}
	s = DefaultSnifferSettings()
	s.HTTPPorts, s.QUICPorts = nil, nil
	s.SkipSrcAddress = []string{"10.0.0.8", "fd00::1"}
	ov.DNS, ov.Sniffer = &d, &s
	raw, err = Apply([]byte(networkProfile), ov)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	dns, sniff := doc["dns"].(map[string]any), doc["sniffer"].(map[string]any)
	if dns["fake-ip-range"] != "198.19.0.1/16" || dns["nameserver-policy"] == nil {
		t.Fatalf("unmanaged DNS fields lost: %v", dns)
	}
	protocols := sniff["sniff"].(map[string]any)
	if !reflect.DeepEqual(sniff["skip-src-address"], []any{"10.0.0.8/32", "fd00::1/128"}) {
		t.Fatalf("bare IP ranges not normalized: %v", sniff["skip-src-address"])
	}
	if len(protocols) != 1 || protocols["TLS"].(map[string]any)["override-destination"] != false {
		t.Fatalf("protocol clearing/global destination switch ignored: %v", protocols)
	}
	if values, ok := dns["fallback"].([]any); !ok || len(values) != 0 {
		t.Fatalf("empty list must clear inherited values: %v", dns["fallback"])
	}
	// Both the legacy overrides file and new fields round-trip without turning
	// absent settings into explicit false values.
	body, err := json.Marshal(ov)
	if err != nil {
		t.Fatal(err)
	}
	var restored Overrides
	if err := json.Unmarshal(body, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, ov) {
		t.Fatalf("round trip: %+v", restored)
	}
	ov.DNS, ov.Sniffer = nil, nil
	raw, err = Apply([]byte(networkProfile), ov)
	if err != nil {
		t.Fatal(err)
	}
	d, s, err = FeatureSettings(raw)
	if err != nil || d.EnhancedMode != "redir-host" || s.Enable {
		t.Fatalf("follow reset failed: %s, %v", raw, err)
	}
}

func TestNetworkFeaturesAcceptedByKernel(t *testing.T) {
	previousHome := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	t.Cleanup(func() { C.SetHomeDir(previousHome) })
	ov := Default()
	d, s := DefaultDNSSettings(), DefaultSnifferSettings()
	d.Nameserver = []string{"1.1.1.1", "https://dns.example.com/dns-query#DIRECT"}
	d.DefaultNameserver = []string{"system", "tls://1.1.1.1:853"}
	d.FakeIPFilter = []string{"*.lan", "+.local"}
	s.SkipDomain, s.ForceDomain = []string{"+.push.apple.com"}, []string{"+.example.com"}
	s.SkipSrcAddress, s.SkipDstAddress = []string{"192.168.0.0/16", "10.0.0.8", "fd00::1"}, []string{"91.105.192.0/23"}
	ov.DNS, ov.Sniffer = &d, &s
	raw, err := Apply([]byte("rules: [\"MATCH,DIRECT\"]\n"), ov)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := config.Parse(raw)
	if err != nil {
		t.Fatalf("kernel rejected generated config: %v\n%s", err, raw)
	}
	if !parsed.DNS.Enable || !parsed.Sniffer.Enable {
		t.Fatal("kernel did not enable both features")
	}
}

func TestNetworkFeaturesValidation(t *testing.T) {
	for _, raw := range []string{"0", "65536", "-1", "80,", "90-80", "80--90", "443;80", "abc", "+80"} {
		if _, err := ParseSniffPorts(raw); err == nil {
			t.Errorf("accepted ports %q", raw)
		}
	}
	if got, err := ParseSniffPorts(" 80, 443,8080-8880 "); err != nil || !reflect.DeepEqual(got, []string{"80", "443", "8080-8880"}) {
		t.Fatalf("valid port set: %v, %v", got, err)
	}
	for _, value := range []string{"1.1.1.1", "2001:4860:4860::8888", "system", "tls://1.1.1.1:853", "https://1.1.1.1/dns-query"} {
		if err := validateDNSServer(value, true); err != nil {
			t.Errorf("valid bootstrap %q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"https://", "https://dns.example.com/dns-query", "1.1.1.1:70000", "bogus://1.1.1.1", "bad address"} {
		if err := validateDNSServer(value, true); err == nil {
			t.Errorf("accepted invalid bootstrap %q", value)
		}
	}
	ov := Default()
	d := DefaultDNSSettings()
	d.Enable, ov.TunEnable = false, true
	ov.DNS = &d
	if _, err := Apply([]byte(networkProfile), ov); err == nil || !strings.Contains(err.Error(), "TUN") {
		t.Fatalf("DNS/TUN conflict accepted: %v", err)
	}
	s := DefaultSnifferSettings()
	s.SkipDstAddress = []string{"192.168.0.0/99"}
	if err := s.Validate(); err == nil {
		t.Fatal("accepted invalid skipped CIDR")
	}
	s.SkipDstAddress = nil
	s.HTTPPorts, s.TLSPorts, s.QUICPorts = nil, nil, nil
	if err := s.Validate(); err == nil {
		t.Fatal("enabled sniffer without protocols accepted")
	}
}

func TestNetworkFeatureDefaultsMatchKernelAndLegacyPorts(t *testing.T) {
	d, s, err := FeatureSettings([]byte("rules: [\"MATCH,DIRECT\"]\n"))
	defaults := config.DefaultRawConfig()
	if err != nil || d.Enable || s.Enable || d.EnhancedMode != defaults.DNS.EnhancedMode.String() ||
		!reflect.DeepEqual(d.Nameserver, defaults.DNS.NameServer) || s.OverrideDestination != defaults.Sniffer.OverrideDest {
		t.Fatalf("display differs from kernel defaults: %+v, %+v, %v", d, s, err)
	}
	_, s, err = FeatureSettings([]byte("sniffer: {enable: true, sniff: {TLS: {}}}\n"))
	if err != nil || len(s.HTTPPorts) != 0 || !reflect.DeepEqual(s.TLSPorts, []string{"1-65535"}) {
		t.Fatalf("all-port protocol changed: %+v %v", s, err)
	}
	_, s, err = FeatureSettings([]byte("sniffer: {enable: true, sniffing: [tls], port-whitelist: [443, 8443]}\n"))
	if err != nil || !reflect.DeepEqual(s.TLSPorts, []string{"443", "8443"}) || len(s.HTTPPorts) > 0 {
		t.Fatalf("legacy ports lost: %+v %v", s, err)
	}
}

func TestQuickFeaturePolicyKeepsInheritedParametersLive(t *testing.T) {
	on, off := true, false
	ov := Default()
	ov.SnifferEnable = &on
	local := ProfileOverrides{DNSEnable: &off, MergeYAML: "sniffer:\n  enable: false\n"}
	for _, server := range []string{"8.8.8.8", "1.1.1.1"} {
		source := strings.ReplaceAll(networkProfile, "8.8.8.8", server)
		raw, err := ApplyLayers([]byte(source), ov, local)
		if err != nil {
			t.Fatal(err)
		}
		dns, sniff, err := FeatureSettings(raw)
		if err != nil || dns.Enable || !sniff.Enable || !reflect.DeepEqual(dns.Nameserver, []string{server}) {
			t.Fatalf("quick policy pinned parameters or lost enable precedence: %s %v", raw, err)
		}
		if !strings.Contains(string(raw), "nameserver-policy") {
			t.Fatal("unexposed DNS parameters lost")
		}
	}
	local.DNSEnable, ov.SnifferEnable = nil, nil
	raw, err := ApplyLayers([]byte(networkProfile), ov, local)
	if err != nil {
		t.Fatal(err)
	}
	dns, sniff, _ := FeatureSettings(raw)
	if !dns.Enable || sniff.Enable {
		t.Fatal("follow did not restore layered source values")
	}
	ov.TunEnable, local.DNSEnable = true, &off
	if _, err := ApplyLayers([]byte(networkProfile), ov, local); err == nil {
		t.Fatal("quick policy bypassed TUN DNS requirement")
	}
}

func TestQuickFeaturePolicySuppliesDefaultsWithoutPersistingThem(t *testing.T) {
	on := true
	ov := Default()
	ov.DNSEnable, ov.SnifferEnable = &on, &on
	raw, err := Apply([]byte("proxies: []\nrules: [MATCH,DIRECT]\n"), ov)
	if err != nil {
		t.Fatal(err)
	}
	dns, sniff, err := FeatureSettings(raw)
	if err != nil || !dns.Enable || !sniff.Enable || len(dns.Nameserver) == 0 || len(sniff.TLSPorts) == 0 {
		t.Fatalf("quick enable missing runtime defaults: %s %v", raw, err)
	}
	saved, _ := json.Marshal(ov)
	if strings.Contains(string(saved), "nameserver") || ov.DNS != nil || ov.Sniffer != nil {
		t.Fatal("runtime defaults leaked into saved overrides")
	}
}

func TestFeatureSettingsAnchorsMergeKeysAndErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "top-level merge key",
			raw:  "defaults: &defs\n  dns:\n    enable: true\n    enhanced-mode: redir-host\n    nameserver: [9.9.9.9]\n  sniffer:\n    enable: true\n    sniff:\n      TLS:\n        ports: [443]\n<<: *defs\nrules: [MATCH,DIRECT]\n",
		},
		{
			name: "dns alias node",
			raw:  "shared-dns: &dns\n  enable: true\n  nameserver: [1.1.1.1]\ndns: *dns\nsniffer:\n  enable: true\n",
		},
		{
			name: "dns nested merge and internal alias",
			raw:  "base: &b\n  enable: true\ndns:\n  <<: *b\n  nameserver: &ns [8.8.8.8]\n  fallback: *ns\n",
		},
		{
			name: "sniffer alias from external anchor",
			raw:  "proto: &p\n  ports: [80, 8080]\nsniffer:\n  enable: true\n  sniff:\n    HTTP: *p\n",
		},
		{
			name: "unrelated anchors in proxies and rules",
			raw:  "dns:\n  enable: true\n  nameserver: [8.8.8.8]\nsniffer:\n  enable: true\nproxies:\n  - &p {name: n1, type: direct}\n  - *p\nrules: [MATCH,DIRECT]\n",
		},
		{
			name: "missing dns and sniffer",
			raw:  "rules:\n  - DOMAIN,example.com,DIRECT\n  - MATCH,DIRECT\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotDNS, gotSniffer, gotErr := FeatureSettings([]byte(tc.raw))
			if gotErr != nil {
				t.Fatalf("FeatureSettings(%s) unexpected error: %v", tc.name, gotErr)
			}
			cfg, err := config.UnmarshalRawConfig([]byte(tc.raw))
			if err != nil {
				t.Fatalf("UnmarshalRawConfig(%s) unexpected error: %v", tc.name, err)
			}
			if gotDNS.Enable != cfg.DNS.Enable || gotDNS.EnhancedMode != cfg.DNS.EnhancedMode.String() || !reflect.DeepEqual(gotDNS.Nameserver, cfg.DNS.NameServer) || !reflect.DeepEqual(gotDNS.Fallback, cfg.DNS.Fallback) {
				t.Fatalf("DNS mismatch: got=%+v cfg=%+v", gotDNS, cfg.DNS)
			}
			if gotSniffer.Enable != cfg.Sniffer.Enable {
				t.Fatalf("Sniffer enable mismatch: got=%v want=%v", gotSniffer.Enable, cfg.Sniffer.Enable)
			}
		})
	}

	for _, bad := range []string{
		"dns: [unclosed",
		"[]",
		"dns:\n  enable: not-a-bool\n",
		"dns: {enable: true}\ndns: {enable: false}\n",
		"dns:\n  enable: true\n  enable: false\n",
	} {
		if _, _, err := FeatureSettings([]byte(bad)); err == nil {
			t.Errorf("expected error for invalid YAML %q", bad)
		}
	}
}

func BenchmarkFeatureSettingsLargeConfig(b *testing.B) {
	largeBody := buildLargeConfigBytes(100, 20000)
	raw := append([]byte(networkProfile), '\n')
	// networkProfile already ends with rules: ["MATCH,DIRECT"]; replace with 20k rules.
	idx := strings.Index(string(raw), "rules:")
	raw = append(raw[:idx], largeBody...)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		d, s, err := FeatureSettings(raw)
		if err != nil || !d.Enable || !s.Enable {
			b.Fatalf("FeatureSettings failed: d=%+v s=%+v err=%v", d, s, err)
		}
	}
}
