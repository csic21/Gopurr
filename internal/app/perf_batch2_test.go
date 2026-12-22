package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopurr/internal/applications"
	"gopurr/internal/kernel"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
	"gopurr/internal/remote"
)

func newBatch2BenchApp(tb testing.TB) *App {
	tb.Helper()
	prev := runOnMain
	runOnMain = func(fn func()) {
		mainGate.Lock()
		defer mainGate.Unlock()
		fn()
	}
	tb.Cleanup(func() { runOnMain = prev })

	dir, err := os.MkdirTemp("", "gp-p2-")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	tb.Setenv("GOPURR_HOME", dir)

	store, err := profile.Open(dir)
	if err != nil {
		tb.Fatal(err)
	}
	mgr, err := kernel.NewManager(dir)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "mihomo"), 0o700); err != nil {
		tb.Fatal(err)
	}
	return &App{
		dir:     dir,
		store:   store,
		mgr:     mgr,
		k:       kernel.New(mgr),
		ov:      patch.Default(),
		ovPath:  filepath.Join(dir, "overrides.json"),
		cfgText: "mixed-port: 7890\nproxies:\n  - {name: LocalNode, type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: pw}\nproxy-groups:\n  - {name: LocalSelect, type: select, proxies: [LocalNode, DIRECT]}\nrules:\n  - MATCH,LocalSelect\n",
	}
}

func startMockKernelServer(tb testing.TB, a *App, rulesJSON, proxiesJSON *atomic.Value) {
	tb.Helper()
	ln, err := net.Listen("unix", filepath.Join(a.dir, "core.sock"))
	if err != nil {
		tb.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/version":
			_, _ = w.Write([]byte(`{"version":"1.19.33"}`))
		case r.URL.Path == "/gopurr/counts":
			_, _ = w.Write([]byte(`{"proxies":50,"rules":500,"listeners":1}`))
		case r.URL.Path == "/proxies":
			_, _ = w.Write(proxiesJSON.Load().([]byte))
		case strings.HasPrefix(r.URL.Path, "/proxies/") && r.Method == http.MethodPut:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/rules":
			_, _ = w.Write(rulesJSON.Load().([]byte))
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	tb.Cleanup(func() { _ = srv.Close() })
	if h := a.k.Health(time.Second); h != kernel.HealthOK {
		tb.Fatalf("kernel Health = %v, want ok", h)
	}
}

func buildMockProxiesPayload(groupCount, memberCount int, selected string, delay int) []byte {
	proxies := map[string]any{}
	allMembers := make([]string, memberCount)
	for i := 0; i < memberCount; i++ {
		name := fmt.Sprintf("Node-%03d", i)
		allMembers[i] = name
		proxies[name] = map[string]any{
			"name":    name,
			"type":    "Shadowsocks",
			"history": []map[string]any{{"delay": delay + i}},
		}
	}
	for g := 0; g < groupCount; g++ {
		gName := fmt.Sprintf("Group-%02d", g)
		proxies[gName] = map[string]any{
			"name": gName,
			"type": "Selector",
			"now":  selected,
			"all":  allMembers,
		}
	}
	body, _ := json.Marshal(map[string]any{"proxies": proxies})
	return body
}

func buildMockRulesPayload(count int, adapter string) []byte {
	type rawRule struct {
		Type    string `json:"type"`
		Payload string `json:"payload"`
		Proxy   string `json:"proxy"`
	}
	rules := make([]rawRule, count)
	for i := 0; i < count; i++ {
		rules[i] = rawRule{
			Type:    "DomainSuffix",
			Payload: fmt.Sprintf("d-%06d.example.com", i),
			Proxy:   adapter,
		}
	}
	body, _ := json.Marshal(map[string]any{"rules": rules})
	return body
}

func TestNativeSnapshotIncrementalAndSlimGroups(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	p, _ := importTestProfileYAML(t, a, "main", `
proxies:
  - {name: Node-000, type: ss, server: 1.example.com, port: 443, cipher: aes-128-gcm, password: pw}
proxy-groups:
  - {name: Group-00, type: select, proxies: [Node-000, DIRECT]}
rules:
  - MATCH,Group-00
`)
	if err := a.store.SetActive(p.ID); err != nil {
		t.Fatal(err)
	}

	// Stopped kernel: verify groupsPreview stays accurate even when groups is omitted as unchanged.
	stoppedSnap, err := a.NativeSnapshotIncremental(context.Background(), "overview", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if stoppedSnap["groupsPreview"] != true {
		t.Fatalf("expected groupsPreview=true, got %v", stoppedSnap["groupsPreview"])
	}
	stoppedRevs := stoppedSnap["revisions"].(map[string]string)
	if !strings.HasPrefix(stoppedRevs["groups"], "slim:") {
		t.Fatalf("expected slim groups revision on overview, got %q", stoppedRevs["groups"])
	}
	stoppedSnap2, err := a.NativeSnapshotIncremental(context.Background(), "overview", "", stoppedRevs)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasGroups := stoppedSnap2["groups"]; hasGroups {
		t.Fatal("expected omitted groups when slim revision matched")
	}
	if stoppedSnap2["groupsPreview"] != true {
		t.Fatalf("expected groupsPreview=true even when groups omitted, got %v", stoppedSnap2["groupsPreview"])
	}

	// Running kernel: test slim vs full groups, incremental omission, and invalidation.
	var rulesVal, proxiesVal atomic.Value
	rulesVal.Store(buildMockRulesPayload(200, "Group-00"))
	proxiesVal.Store(buildMockProxiesPayload(4, 20, "Node-000", 50))
	startMockKernelServer(t, a, &rulesVal, &proxiesVal)

	ov1, err := a.NativeSnapshotIncremental(context.Background(), "overview", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ovGroups := ov1["groups"].([]any)
	if len(ovGroups) != 4 {
		t.Fatalf("expected 4 groups, got %d", len(ovGroups))
	}
	for _, item := range ovGroups {
		g := item.(remote.Group)
		if len(g.Members) != 0 {
			t.Fatalf("expected slim overview group %q to have 0 members, got %d", g.Name, len(g.Members))
		}
	}
	ovRevs := ov1["revisions"].(map[string]string)
	if !strings.HasPrefix(ovRevs["groups"], "slim:") {
		t.Fatalf("expected slim prefix, got %q", ovRevs["groups"])
	}
	if _, hasUnchanged := ov1["unchanged"]; hasUnchanged {
		t.Fatalf("unexpected unchanged on nil known: %v", ov1["unchanged"])
	}

	// Switching to proxies while passing slim revision must NOT skip full members.
	px1, err := a.NativeSnapshotIncremental(context.Background(), "proxies", "", ovRevs)
	if err != nil {
		t.Fatal(err)
	}
	pxRevs := px1["revisions"].(map[string]string)
	if !strings.HasPrefix(pxRevs["groups"], "full:") {
		t.Fatalf("expected full prefix on proxies, got %q", pxRevs["groups"])
	}
	pxGroups, ok := px1["groups"].([]any)
	if !ok || len(pxGroups) != 4 {
		t.Fatalf("expected full groups on proxies, got %T %v", px1["groups"], px1["groups"])
	}
	if gotMembers := len(pxGroups[0].(remote.Group).Members); gotMembers != 20 {
		t.Fatalf("expected 20 full members on proxies, got %d", gotMembers)
	}
	unchangedPx, _ := px1["unchanged"].([]string)
	if !slices.Equal(unchangedPx, []string{"profiles"}) {
		t.Fatalf("expected only profiles unchanged when switching slim->full, got %v", unchangedPx)
	}

	// Repeating proxies with full revision omits groups and profiles.
	px2, err := a.NativeSnapshotIncremental(context.Background(), "proxies", "", pxRevs)
	if err != nil {
		t.Fatal(err)
	}
	if _, has := px2["groups"]; has {
		t.Fatal("expected groups omitted when full revision matches")
	}
	if _, has := px2["profiles"]; has {
		t.Fatal("expected profiles omitted when revision matches")
	}
	unchangedPx2 := px2["unchanged"].([]string)
	if !slices.Contains(unchangedPx2, "groups") || !slices.Contains(unchangedPx2, "profiles") {
		t.Fatalf("expected groups and profiles in unchanged, got %v", unchangedPx2)
	}

	// Rules page: nativeRule slice + incremental via NativeCall.
	rules1, err := a.NativeSnapshotIncremental(context.Background(), "rules", p.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	eff, ok := rules1["effectiveRules"].([]nativeRule)
	if !ok || len(eff) != 200 || eff[0].Adapter != "Group-00" || eff[0].Payload != "d-000000.example.com" {
		t.Fatalf("unexpected effectiveRules: %T len=%d", rules1["effectiveRules"], len(eff))
	}
	encodedRules, err := json.Marshal(eff[:1])
	if err != nil || !strings.Contains(string(encodedRules), `"type":"DomainSuffix"`) || !strings.Contains(string(encodedRules), `"adapter":"Group-00"`) {
		t.Fatalf("unexpected JSON for nativeRule: %s %v", encodedRules, err)
	}
	rulesGroups := rules1["groups"].([]any)
	if len(rulesGroups[0].(remote.Group).Members) != 0 {
		t.Fatal("expected slim groups on rules page")
	}
	rulesRevs := rules1["revisions"].(map[string]string)
	knownJSON, _ := json.Marshal(map[string]any{"page": "rules", "scopeId": p.ID, "known": rulesRevs})
	rules2Raw, err := a.NativeCall(context.Background(), "desktop.snapshot", knownJSON)
	if err != nil {
		t.Fatal(err)
	}
	rules2 := rules2Raw.(map[string]any)
	if _, has := rules2["effectiveRules"]; has {
		t.Fatal("expected effectiveRules omitted when known revision matches")
	}
	if _, has := rules2["groups"]; has {
		t.Fatal("expected groups omitted on rules when slim revision matches")
	}

	// Changing kernel rules + groups invalidates revisions after kernel cache invalidate.
	rulesVal.Store(buildMockRulesPayload(200, "DIRECT"))
	proxiesVal.Store(buildMockProxiesPayload(4, 20, "Node-001", 50))
	if err := a.k.Select("Group-00", "Node-001"); err != nil {
		t.Fatal(err)
	}
	rules3, err := a.NativeSnapshotIncremental(context.Background(), "rules", p.ID, rulesRevs)
	if err != nil {
		t.Fatal(err)
	}
	rules3Revs := rules3["revisions"].(map[string]string)
	if rules3Revs["effectiveRules"] == rulesRevs["effectiveRules"] {
		t.Fatal("expected effectiveRules revision change after kernel rule update")
	}
	if rules3Revs["groups"] == rulesRevs["groups"] {
		t.Fatal("expected groups slim revision change after group selection change")
	}
	eff3 := rules3["effectiveRules"].([]nativeRule)
	if eff3[0].Adapter != "DIRECT" {
		t.Fatalf("expected updated rule adapter DIRECT, got %q", eff3[0].Adapter)
	}
}

func TestNativeSnapshotNonActiveScopeFeatureCacheAndInvalidation(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	var profiles []profile.Profile
	var paths []string
	for i := 0; i < 10; i++ {
		body := fmt.Sprintf("dns:\n  enable: true\n  nameserver: [10.0.0.%d]\nrules:\n  - MATCH,DIRECT\n", i+1)
		p, path := importTestProfileYAML(t, a, fmt.Sprintf("scope-%d", i), body)
		profiles = append(profiles, p)
		paths = append(paths, path)
	}
	if err := a.store.SetActive(profiles[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.effectiveFeatures(); err != nil {
		t.Fatal(err)
	}
	activeKeyBefore := a.featureKey

	// Warm scope cache for non-active profile[1].
	snap1, err := a.NativeSnapshot(context.Background(), "rules", profiles[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	dns1 := snap1["features"].(map[string]any)["dns"].(patch.DNSSettings)
	if !reflect.DeepEqual(dns1.Nameserver, []string{"10.0.0.2"}) {
		t.Fatalf("unexpected scoped DNS: %v", dns1.Nameserver)
	}
	if a.featureKey != activeKeyBefore {
		t.Fatal("non-active scope snapshot mutated active feature cache key")
	}

	// Prove cache hit skips disk read/YAML parse by preserving size & mtime with comment bytes.
	info, err := a.store.ContentInfo(profiles[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[1], []byte(strings.Repeat("#", int(info.Size()))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(paths[1], info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	snapHit, err := a.NativeSnapshot(context.Background(), "rules", profiles[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	dnsHit := snapHit["features"].(map[string]any)["dns"].(patch.DNSSettings)
	if !reflect.DeepEqual(dnsHit.Nameserver, []string{"10.0.0.2"}) || snapHit["features"].(map[string]any)["error"] != "" {
		t.Fatalf("expected non-active scope cache hit, got %+v", snapHit["features"])
	}

	// 1. Invalidate via external file modification on disk.
	edited := "dns:\n  enable: true\n  nameserver: [10.0.99.2]\nrules:\n  - MATCH,DIRECT\n"
	if err := os.WriteFile(paths[1], []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(paths[1], future, future); err != nil {
		t.Fatal(err)
	}
	snapEdited, err := a.NativeSnapshot(context.Background(), "rules", profiles[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if ns := snapEdited["features"].(map[string]any)["dns"].(patch.DNSSettings).Nameserver; !reflect.DeepEqual(ns, []string{"10.0.99.2"}) {
		t.Fatalf("disk edit did not invalidate non-active scope cache: %v", ns)
	}

	// 2. Invalidate via per-profile override change.
	overrideDNS := patch.DefaultDNSSettings()
	overrideDNS.Nameserver = []string{"8.8.4.4"}
	if err := a.store.SetOverrides(profiles[1].ID, patch.ProfileOverrides{DNS: &overrideDNS}); err != nil {
		t.Fatal(err)
	}
	snapOverride, err := a.NativeSnapshot(context.Background(), "rules", profiles[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if ns := snapOverride["features"].(map[string]any)["dns"].(patch.DNSSettings).Nameserver; !reflect.DeepEqual(ns, []string{"8.8.4.4"}) {
		t.Fatalf("SetOverrides did not invalidate non-active scope cache: %v", ns)
	}
	if err := a.store.SetOverrides(profiles[1].ID, patch.ProfileOverrides{}); err != nil {
		t.Fatal(err)
	}

	// 3. Invalidate via direct global a.ov mutation.
	globalDNS := patch.DefaultDNSSettings()
	globalDNS.Nameserver = []string{"1.0.0.1"}
	a.ov.DNS = &globalDNS
	snapGlobal, err := a.NativeSnapshot(context.Background(), "rules", profiles[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if ns := snapGlobal["features"].(map[string]any)["dns"].(patch.DNSSettings).Nameserver; !reflect.DeepEqual(ns, []string{"1.0.0.1"}) {
		t.Fatalf("direct a.ov mutation did not invalidate non-active scope cache: %v", ns)
	}
	a.ov.DNS = nil

	// 4. Bounded cache size <= 8 across 9 non-active scopes.
	for i := 1; i < len(profiles); i++ {
		s, err := a.NativeSnapshot(context.Background(), "rules", profiles[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("10.0.0.%d", i+1)
		if i == 1 {
			want = "10.0.99.2"
		}
		if ns := s["features"].(map[string]any)["dns"].(patch.DNSSettings).Nameserver; !reflect.DeepEqual(ns, []string{want}) {
			t.Fatalf("scope %d returned %v, want %s", i, ns, want)
		}
	}
	if len(a.scopeFeatures) != maxScopeFeatureCache {
		t.Fatalf("expected bounded scopeFeatures len=%d, got %d", maxScopeFeatureCache, len(a.scopeFeatures))
	}
}

func TestFeatureSignatureDetectsDirectOverridesMutations(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	base := a.featureSignature()

	mutations := []struct {
		name string
		fn   func(*patch.Overrides)
	}{
		{"MixedPort", func(o *patch.Overrides) { o.MixedPort = 7891 }},
		{"AllowLAN", func(o *patch.Overrides) { o.AllowLAN = true }},
		{"IPv6", func(o *patch.Overrides) { o.IPv6 = true }},
		{"Unified", func(o *patch.Overrides) { o.Unified = false }},
		{"Mode", func(o *patch.Overrides) { o.Mode = "global" }},
		{"TunEnable", func(o *patch.Overrides) { o.TunEnable = true }},
		{"TunStack", func(o *patch.Overrides) { o.TunStack = "system" }},
		{"TunAutoRout", func(o *patch.Overrides) { o.TunAutoRout = false }},
		{"TunStackMigrated", func(o *patch.Overrides) { o.TunStackMigrated = !o.TunStackMigrated }},
		{"ExtraRules", func(o *patch.Overrides) { o.ExtraRules = []string{"DOMAIN,a.test,DIRECT"} }},
		{"MergeYAML", func(o *patch.Overrides) { o.MergeYAML = "log-level: debug" }},
		{"AppRules", func(o *patch.Overrides) {
			o.AppRules = []patch.AppRule{{Application: applications.Application{Name: "App", Path: "/Applications/App.app", Executable: "/Applications/App.app/Contents/MacOS/App"}, Target: "DIRECT", IncludeHelpers: true}}
		}},
		{"Library", func(o *patch.Overrides) {
			o.Library = []patch.OverrideTemplate{{ID: "t1", Name: "T1", YAML: "dns: {enable: false}"}}
		}},
		{"TemplateIDs", func(o *patch.Overrides) { o.TemplateIDs = []string{"t1"} }},
		{"DNSEnable", func(o *patch.Overrides) { v := false; o.DNSEnable = &v }},
		{"SnifferEnable", func(o *patch.Overrides) { v := true; o.SnifferEnable = &v }},
		{"DNS", func(o *patch.Overrides) {
			d := patch.DefaultDNSSettings()
			d.Nameserver = []string{"9.9.9.9"}
			o.DNS = &d
		}},
		{"Sniffer", func(o *patch.Overrides) {
			s := patch.DefaultSnifferSettings()
			s.SkipDomain = []string{"+.example.com"}
			o.Sniffer = &s
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			saved := cloneOverrides(a.ov)
			defer func() { a.ov = saved }()
			tc.fn(&a.ov)
			got := a.featureSignature()
			if got == base {
				t.Fatalf("featureSignature did not change on %s mutation", tc.name)
			}
		})
	}
}

func TestProxyEditorTargetAndMemberOptions(t *testing.T) {
	a := &App{
		proxyEditorState: proxyEditorState{
			proxyEditorNodes: map[string]*proxyNodeForm{
				"One":       {Source: "One", Name: "One-Renamed"},
				"Missing":   {Source: "Missing", Name: "Ghost", Missing: true},
				"CustomKey": {Source: "FallbackNode", Name: "FallbackNode-Renamed"},
			},
			proxyEditorGroups: map[string]*proxyGroupForm{
				"Choice":    {Source: "Choice", Name: "Choice-Renamed"},
				"Deleted":   {Source: "Deleted", Name: "Deleted-Renamed", Deleted: true},
				"AltKey":    {Source: "FallbackGroup", Name: "FallbackGroup-Renamed"},
				"Duplicate": {Source: "Duplicate", Name: "One-Renamed"},
			},
			proxyEditorNodeOrder:  []string{"One", "Missing", "CustomKey"},
			proxyEditorGroupOrder: []string{"Choice", "Deleted", "AltKey", "Duplicate"},
		},
	}

	if got := a.proxyEditorTarget("One"); got != "One-Renamed" {
		t.Fatalf("direct node lookup = %q", got)
	}
	if got := a.proxyEditorTarget("Choice"); got != "Choice-Renamed" {
		t.Fatalf("direct group lookup = %q", got)
	}
	if got := a.proxyEditorTarget("Deleted"); got != "Deleted" {
		t.Fatalf("deleted group should keep original name, got %q", got)
	}
	if got := a.proxyEditorTarget("FallbackNode"); got != "FallbackNode-Renamed" {
		t.Fatalf("fallback node lookup = %q", got)
	}
	if got := a.proxyEditorTarget("FallbackGroup"); got != "FallbackGroup-Renamed" {
		t.Fatalf("fallback group lookup = %q", got)
	}
	if got := a.proxyEditorTarget("DIRECT"); got != "DIRECT" {
		t.Fatalf("builtin lookup = %q", got)
	}

	opts := a.proxyMemberOptions(a.proxyEditorGroups["AltKey"])
	want := []string{"DIRECT", "REJECT", "One-Renamed", "FallbackNode-Renamed", "Choice-Renamed"}
	if !reflect.DeepEqual(opts, want) {
		t.Fatalf("proxyMemberOptions = %v, want %v", opts, want)
	}
}

func buildLargeProxyEditorYAML(nodeCount, groupCount int) string {
	var sb strings.Builder
	sb.WriteString("mixed-port: 7890\nproxies:\n")
	for i := 0; i < nodeCount; i++ {
		fmt.Fprintf(&sb, "  - {name: Node-%04d, type: vmess, server: s%04d.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111, cipher: auto, tls: true, network: ws, ws-opts: {path: /ws, headers: {Host: h%04d.example.com}}}\n", i, i, i)
	}
	sb.WriteString("proxy-groups:\n")
	for g := 0; g < groupCount; g++ {
		fmt.Fprintf(&sb, "  - name: Group-%02d\n    type: select\n    proxies:\n      - DIRECT\n", g)
		for i := 0; i < min(50, nodeCount); i++ {
			fmt.Fprintf(&sb, "      - Node-%04d\n", (g*23+i)%nodeCount)
		}
	}
	sb.WriteString("rules:\n  - MATCH,Group-00\n")
	return sb.String()
}

func TestNativeProxyEditorParity1000NodesAndOffMainGate(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	body := buildLargeProxyEditorYAML(1000, 10)
	p, _ := importTestProfileYAML(t, a, "large-editor", body)
	if err := a.store.SetActive(p.ID); err != nil {
		t.Fatal(err)
	}

	renamedNode := "Node-0000-Local"
	renamedGroup := "Group-00-Local"
	edits := &patch.ProxyEdits{
		Nodes: []patch.NodeEdit{
			{
				Source: "Node-0000",
				Name:   &renamedNode,
				Options: map[string]any{
					"ws-opts": map[string]any{
						"headers": map[string]any{"Host": "override.example.com"},
					},
				},
			},
		},
		Groups: []patch.GroupEdit{
			{
				Source:        "Group-00",
				Name:          &renamedGroup,
				AppendMembers: []string{"Node-0999"},
			},
		},
	}
	if err := a.store.SetOverrides(p.ID, patch.ProfileOverrides{ProxyEdits: edits}); err != nil {
		t.Fatal(err)
	}

	// Track runOnMain invocations to confirm nativeProxyEditor enters main only for brief snapshot.
	var mainCalls atomic.Int32
	prevRunOnMain := runOnMain
	runOnMain = func(fn func()) {
		mainCalls.Add(1)
		mainGate.Lock()
		defer mainGate.Unlock()
		fn()
	}
	defer func() { runOnMain = prevRunOnMain }()

	resAny, err := a.NativeCall(context.Background(), "desktop.proxies.editor", json.RawMessage(fmt.Sprintf(`{"id":%q}`, p.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if calls := mainCalls.Load(); calls != 1 {
		t.Fatalf("expected exactly 1 brief runOnMain call, got %d", calls)
	}

	res := resAny.(map[string]any)
	nodes := res["nodes"].([]any)
	groups := res["groups"].([]any)
	if len(nodes) != 1000 || len(groups) != 10 {
		t.Fatalf("unexpected counts: nodes=%d groups=%d", len(nodes), len(groups))
	}

	n0 := nodes[0].(map[string]any)
	if n0["source"] != "Node-0000" || n0["name"] != renamedNode || n0["edited"] != true {
		t.Fatalf("unexpected edited node[0]: %+v", n0)
	}
	n0Opts := n0["options"].(map[string]any)
	wsHeaders := n0Opts["ws-opts"].(map[string]any)["headers"].(map[string]any)
	if wsHeaders["Host"] != "override.example.com" || n0Opts["tls"] != true {
		t.Fatalf("unexpected node[0] nested options: %+v", n0Opts)
	}
	n0Base := n0["base"].(map[string]any)
	if n0Base["name"] != "Node-0000" {
		t.Fatalf("unexpected node[0] base: %+v", n0Base)
	}

	n1 := nodes[1].(map[string]any)
	n1Opts := n1["options"].(map[string]any)
	if n1Opts["type"] != "vmess" || n1Opts["network"] != "ws" || n1Opts["tls"] != true {
		t.Fatalf("unexpected node[1] options: %+v", n1Opts)
	}

	g0 := groups[0].(map[string]any)
	if g0["source"] != "Group-00" || g0["name"] != renamedGroup || g0["edited"] != true {
		t.Fatalf("unexpected group[0]: %+v", g0)
	}
	inherited := g0["inheritedMembers"].([]string)
	if inherited[1] != renamedNode {
		t.Fatalf("expected inherited[1] rewritten to %q, got %q", renamedNode, inherited[1])
	}
	members := g0["members"].([]string)
	if members[1] != renamedNode || members[len(members)-1] != "Node-0999" {
		t.Fatalf("unexpected group[0] members: %v", members[:3])
	}

	// Verify openProfileProxyEditor still populates f.Advanced synchronously for Go UI compatibility.
	a.openProfileProxyEditor(p.ID)
	if !a.showProxyEditor {
		t.Fatalf("openProfileProxyEditor failed: %s", a.notice)
	}
	if !strings.Contains(a.proxyEditorNodes["Node-0000"].Advanced, "override.example.com") {
		t.Fatalf("expected synchronous Advanced YAML in Go UI editor, got %q", a.proxyEditorNodes["Node-0000"].Advanced)
	}
}

func BenchmarkNativeSnapshotRulesIncremental(b *testing.B) {
	a := newBatch2BenchApp(b)
	p, _ := func() (profile.Profile, string) {
		src := filepath.Join(b.TempDir(), "bench.yaml")
		if err := os.WriteFile(src, []byte("proxies:\n  - {name: Node-000, type: ss, server: 1.1.1.1, port: 443, cipher: aes-128-gcm, password: pw}\nproxy-groups:\n  - {name: Group-00, type: select, proxies: [Node-000, DIRECT]}\nrules:\n  - MATCH,Group-00\n"), 0o600); err != nil {
			b.Fatal(err)
		}
		pr, err := a.store.AddFile(src, "bench")
		if err != nil {
			b.Fatal(err)
		}
		return pr, filepath.Join(a.dir, "profiles", pr.File)
	}()
	if err := a.store.SetActive(p.ID); err != nil {
		b.Fatal(err)
	}

	var rulesVal, proxiesVal atomic.Value
	rulesVal.Store(buildMockRulesPayload(100000, "Group-00"))
	proxiesVal.Store(buildMockProxiesPayload(10, 100, "Node-000", 40))
	startMockKernelServer(b, a, &rulesVal, &proxiesVal)

	warm, err := a.NativeSnapshotIncremental(context.Background(), "rules", p.ID, nil)
	if err != nil {
		b.Fatal(err)
	}
	known := warm["revisions"].(map[string]string)

	b.Run("full", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			snap, err := a.NativeSnapshotIncremental(context.Background(), "rules", p.ID, nil)
			if err != nil {
				b.Fatal(err)
			}
			if len(snap["effectiveRules"].([]nativeRule)) != 100000 {
				b.Fatal("unexpected rule count")
			}
		}
	})

	b.Run("incremental_unchanged", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			snap, err := a.NativeSnapshotIncremental(context.Background(), "rules", p.ID, known)
			if err != nil {
				b.Fatal(err)
			}
			if _, ok := snap["effectiveRules"]; ok {
				b.Fatal("expected effectiveRules omitted")
			}
		}
	})
}

func BenchmarkFeatureSignature(b *testing.B) {
	a := newBatch2BenchApp(b)
	for i := 0; i < 20; i++ {
		a.ov.Library = append(a.ov.Library, patch.OverrideTemplate{
			ID:   fmt.Sprintf("tpl-%02d", i),
			Name: fmt.Sprintf("Template %02d", i),
			YAML: strings.Repeat("rules:\n  - DOMAIN-SUFFIX,example.com,DIRECT\n", 40),
		})
	}
	for i := 0; i < 50; i++ {
		a.ov.AppRules = append(a.ov.AppRules, patch.AppRule{
			Application: applications.Application{
				Name:       fmt.Sprintf("App %02d", i),
				Path:       fmt.Sprintf("/Applications/App%02d.app", i),
				Executable: fmt.Sprintf("/Applications/App%02d.app/Contents/MacOS/App%02d", i, i),
			},
			Target:         "DIRECT",
			IncludeHelpers: true,
		})
	}
	for i := 0; i < 200; i++ {
		a.ov.ExtraRules = append(a.ov.ExtraRules, fmt.Sprintf("DOMAIN-SUFFIX,rule-%03d.example.com,DIRECT", i))
	}
	d := patch.DefaultDNSSettings()
	s := patch.DefaultSnifferSettings()
	a.ov.DNS, a.ov.Sniffer = &d, &s
	_ = a.featureSignature()

	b.ReportAllocs()
	for b.Loop() {
		_ = a.featureSignature()
	}
}

func BenchmarkNativeProxyEditorOpen(b *testing.B) {
	a := newBatch2BenchApp(b)
	src := filepath.Join(b.TempDir(), "editor-1k.yaml")
	if err := os.WriteFile(src, []byte(buildLargeProxyEditorYAML(1000, 20)), 0o600); err != nil {
		b.Fatal(err)
	}
	p, err := a.store.AddFile(src, "editor-1k")
	if err != nil {
		b.Fatal(err)
	}
	if err := a.store.SetActive(p.ID); err != nil {
		b.Fatal(err)
	}
	rawParams, _ := json.Marshal(map[string]any{"id": p.ID})

	b.ReportAllocs()
	for b.Loop() {
		res, err := a.NativeCall(context.Background(), "desktop.proxies.editor", rawParams)
		if err != nil {
			b.Fatal(err)
		}
		if len(res.(map[string]any)["nodes"].([]any)) != 1000 {
			b.Fatal("unexpected node count")
		}
	}
}

func TestWebSelectCloseGroupAndFallback(t *testing.T) {
	t.Run("supported-fast-path-and-guards", func(t *testing.T) {
		a := newBatch2BenchApp(t)
		ln, err := net.Listen("unix", filepath.Join(a.dir, "core.sock"))
		if err != nil {
			t.Fatal(err)
		}
		var (
			rejectSelect     atomic.Bool
			closeGroupStatus atomic.Int32
			closeGroupCalls  atomic.Int32
			connListCalls    atomic.Int32
			connDeleteCalls  atomic.Int32
			lastClosedGroup  atomic.Value
		)
		closeGroupStatus.Store(http.StatusOK)

		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/version":
				_, _ = w.Write([]byte(`{"version":"1.19.33"}`))
			case r.Method == http.MethodGet && r.URL.Path == "/proxies":
				_, _ = w.Write(buildMockProxiesPayload(1, 2, "Node-000", 30))
			case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
				if rejectSelect.Load() {
					http.Error(w, "rejected", http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodPost && r.URL.Path == "/gopurr/connections/close-group":
				closeGroupCalls.Add(1)
				var body struct {
					Group string `json:"group"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode close-group body: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				lastClosedGroup.Store(body.Group)
				status := int(closeGroupStatus.Load())
				if status != http.StatusOK {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"closed":5}`))
			case r.Method == http.MethodGet && r.URL.Path == "/connections":
				connListCalls.Add(1)
				_, _ = w.Write([]byte(`{"connections":[{"id":"c1","chains":["Group-00","Node-000"]}]}`))
			case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
				connDeleteCalls.Add(1)
				w.WriteHeader(http.StatusNoContent)
			default:
				http.NotFound(w, r)
			}
		})}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		if h := a.k.Health(time.Second); h != kernel.HealthOK {
			t.Fatalf("kernel Health = %v, want ok", h)
		}

		// 1. Supported close-group endpoint succeeds with 0 fallback requests and clean notice.
		a.prefs.CloseOnSwitch = true
		if err := a.webSelect("Group-00", "Node-001"); err != nil {
			t.Fatalf("webSelect failed: %v", err)
		}
		if closeGroupCalls.Load() != 1 || connListCalls.Load() != 0 || connDeleteCalls.Load() != 0 {
			t.Fatalf("unexpected calls after fast-path switch: closeGroup=%d list=%d del=%d", closeGroupCalls.Load(), connListCalls.Load(), connDeleteCalls.Load())
		}
		if got, _ := lastClosedGroup.Load().(string); got != "Group-00" {
			t.Fatalf("closed group = %q, want Group-00", got)
		}
		if a.notice != "" {
			t.Fatalf("expected empty notice on clean switch, got %q", a.notice)
		}

		// 2. Unchanged selection must not close connections.
		if err := a.webSelect("Group-00", "Node-000"); err != nil {
			t.Fatalf("unchanged webSelect failed: %v", err)
		}
		if closeGroupCalls.Load() != 1 {
			t.Fatalf("unchanged selection called close-group (%d)", closeGroupCalls.Load())
		}

		// 3. CloseOnSwitch=false must not close connections.
		a.pmu.Lock()
		a.prefs.CloseOnSwitch = false
		a.pmu.Unlock()
		if err := a.webSelect("Group-00", "Node-001"); err != nil {
			t.Fatalf("webSelect with CloseOnSwitch=false failed: %v", err)
		}
		if closeGroupCalls.Load() != 1 {
			t.Fatalf("CloseOnSwitch=false called close-group (%d)", closeGroupCalls.Load())
		}

		// 4. Failed Select must not call close-group or legacy /connections cleanup.
		a.pmu.Lock()
		a.prefs.CloseOnSwitch = true
		a.pmu.Unlock()
		rejectSelect.Store(true)
		if err := a.webSelect("Group-00", "Node-001"); err == nil {
			t.Fatal("expected error when Select fails")
		}
		if closeGroupCalls.Load() != 1 || connListCalls.Load() != 0 || connDeleteCalls.Load() != 0 {
			t.Fatalf("failed Select triggered connection cleanup: closeGroup=%d list=%d del=%d", closeGroupCalls.Load(), connListCalls.Load(), connDeleteCalls.Load())
		}

		// 5. Supported endpoint returning transient 503 reports notice without falling back to /connections.
		rejectSelect.Store(false)
		closeGroupStatus.Store(http.StatusServiceUnavailable)
		if err := a.webSelect("Group-00", "Node-001"); err != nil {
			t.Fatalf("webSelect returned error when only close-group failed: %v", err)
		}
		if closeGroupCalls.Load() != 2 || connListCalls.Load() != 0 || connDeleteCalls.Load() != 0 {
			t.Fatalf("503 close-group triggered unexpected fallback: closeGroup=%d list=%d del=%d", closeGroupCalls.Load(), connListCalls.Load(), connDeleteCalls.Load())
		}
		if !strings.Contains(a.notice, tr("节点已切换，部分旧连接未能断开: ")) {
			t.Fatalf("expected close-group failure notice, got %q", a.notice)
		}
	})

	for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusMethodNotAllowed} {
		t.Run(fmt.Sprintf("fallback-%d", status), func(t *testing.T) {
			a := newBatch2BenchApp(t)
			ln, err := net.Listen("unix", filepath.Join(a.dir, "core.sock"))
			if err != nil {
				t.Fatal(err)
			}
			var (
				rejectSelect    atomic.Bool
				closeGroupCalls atomic.Int32
				connListCalls   atomic.Int32
				mu              sync.Mutex
				deleted         []string
			)
			srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/version":
					_, _ = w.Write([]byte(`{"version":"1.19.33"}`))
				case r.Method == http.MethodGet && r.URL.Path == "/proxies":
					_, _ = w.Write(buildMockProxiesPayload(1, 2, "Node-000", 30))
				case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
					if rejectSelect.Load() {
						http.Error(w, "rejected", http.StatusBadRequest)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodPost && r.URL.Path == "/gopurr/connections/close-group":
					closeGroupCalls.Add(1)
					w.WriteHeader(status)
				case r.Method == http.MethodGet && r.URL.Path == "/connections":
					connListCalls.Add(1)
					_, _ = w.Write([]byte(`{"connections":[{"id":"c1","chains":["Group-00","Node-000"]},{"id":"c2","chains":["OtherGroup","Node-000"]}]}`))
				case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections/"):
					mu.Lock()
					deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/connections/"))
					mu.Unlock()
					w.WriteHeader(http.StatusNoContent)
				default:
					http.NotFound(w, r)
				}
			})}
			go func() { _ = srv.Serve(ln) }()
			t.Cleanup(func() { _ = srv.Close() })
			if h := a.k.Health(time.Second); h != kernel.HealthOK {
				t.Fatalf("kernel Health = %v, want ok", h)
			}

			a.prefs.CloseOnSwitch = true
			if err := a.webSelect("Group-00", "Node-001"); err != nil {
				t.Fatalf("first fallback webSelect failed: %v", err)
			}
			mu.Lock()
			gotDeleted := slices.Clone(deleted)
			mu.Unlock()
			if closeGroupCalls.Load() != 1 || connListCalls.Load() != 1 || !slices.Equal(gotDeleted, []string{"c1"}) {
				t.Fatalf("first fallback got closeGroup=%d list=%d deleted=%v", closeGroupCalls.Load(), connListCalls.Load(), gotDeleted)
			}
			if a.notice != "" {
				t.Fatalf("expected clean fallback notice, got %q", a.notice)
			}

			// Second fallback caches unsupported close-group and skips re-probing.
			if err := a.webSelect("Group-00", "Node-001"); err != nil {
				t.Fatalf("second fallback webSelect failed: %v", err)
			}
			mu.Lock()
			gotDeleted = slices.Clone(deleted)
			mu.Unlock()
			if closeGroupCalls.Load() != 1 || connListCalls.Load() != 2 || !slices.Equal(gotDeleted, []string{"c1", "c1"}) {
				t.Fatalf("second fallback got closeGroup=%d list=%d deleted=%v", closeGroupCalls.Load(), connListCalls.Load(), gotDeleted)
			}

			// Failed Select does not close connections even in fallback mode.
			rejectSelect.Store(true)
			if err := a.webSelect("Group-00", "Node-001"); err == nil {
				t.Fatal("expected error when Select fails in fallback mode")
			}
			mu.Lock()
			gotDeleted = slices.Clone(deleted)
			mu.Unlock()
			if connListCalls.Load() != 2 || len(gotDeleted) != 2 {
				t.Fatalf("failed Select triggered fallback cleanup: list=%d deleted=%v", connListCalls.Load(), gotDeleted)
			}
		})
	}
}
