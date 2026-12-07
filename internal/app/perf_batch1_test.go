package app

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopurr/internal/kernel"
	"gopurr/internal/patch"
	"gopurr/internal/profile"
	"gopurr/internal/remote"
)

func syncRunOnMain(t *testing.T) {
	t.Helper()
	prev := runOnMain
	runOnMain = func(fn func()) {
		mainGate.Lock()
		defer mainGate.Unlock()
		fn()
	}
	t.Cleanup(func() { runOnMain = prev })
}

func newOfflinePreviewTestApp(t *testing.T) *App {
	t.Helper()
	syncRunOnMain(t)
	dir, err := os.MkdirTemp("", "gp-p1-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("GOPURR_HOME", dir)
	store, err := profile.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := kernel.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "mihomo"), 0o700); err != nil {
		t.Fatal(err)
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

func importTestProfileYAML(t *testing.T, a *App, name, body string) (profile.Profile, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), name+".yaml")
	if err := os.WriteFile(src, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := a.store.AddFile(src, name)
	if err != nil {
		t.Fatal(err)
	}
	return p, filepath.Join(a.dir, "profiles", p.File)
}

func groupMemberNames(groups []remote.Group, groupName string) []string {
	for _, g := range groups {
		if g.Name == groupName {
			out := make([]string, len(g.Members))
			for i, m := range g.Members {
				out[i] = m.Name
			}
			return out
		}
	}
	return nil
}

func TestCloneRemoteGroupsDeepCopiesMembersAndDelays(t *testing.T) {
	d1, d2 := 42, 88
	orig := []remote.Group{{
		Name: "Select",
		Type: "Selector",
		Now:  "HK",
		Members: []remote.Member{
			{Name: "HK", Type: "Shadowsocks", Delay: &d1, DelayKnown: true},
			{Name: "JP", Type: "Trojan", Delay: &d2, DelayKnown: true},
		},
	}}
	cloned := cloneRemoteGroups(orig)
	if !reflect.DeepEqual(cloned, orig) {
		t.Fatalf("cloned mismatch: %+v vs %+v", cloned, orig)
	}
	cloned[0].Now = "JP"
	cloned[0].Members[0].Name = "MUTATED"
	*cloned[0].Members[0].Delay = 999
	cloned[0].Members = append(cloned[0].Members, remote.Member{Name: "EXTRA"})

	if orig[0].Now != "HK" || len(orig[0].Members) != 2 || orig[0].Members[0].Name != "HK" || *orig[0].Members[0].Delay != 42 {
		t.Fatalf("mutating clone corrupted original: %+v", orig)
	}
	if empty := cloneRemoteGroups([]remote.Group{}); empty == nil || len(empty) != 0 {
		t.Fatalf("empty non-nil slice became %#v", empty)
	}
}

func TestPreviewGroupsOfflineCacheHitAndCloneSafety(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	p, profilePath := importTestProfileYAML(t, a, "one", `
proxies:
  - {name: HK-01, type: ss, server: hk.example.com, port: 443, cipher: aes-128-gcm, password: secret}
  - {name: JP-01, type: ss, server: jp.example.com, port: 443, cipher: aes-128-gcm, password: secret}
proxy-groups:
  - {name: Proxy, type: select, proxies: [HK-01, JP-01, DIRECT]}
rules:
  - MATCH,Proxy
`)
	if err := a.store.SetActive(p.ID); err != nil {
		t.Fatal(err)
	}

	first := a.previewGroupsOffline()
	if got := groupMemberNames(first, "Proxy"); !reflect.DeepEqual(got, []string{"HK-01", "JP-01", "DIRECT"}) {
		t.Fatalf("first groups = %+v", first)
	}
	if !a.offlinePreview.valid || a.offlinePreview.key.activeID != p.ID {
		t.Fatalf("cache was not populated: %+v", a.offlinePreview.key)
	}

	// Prove a cache hit skips reading/parsing YAML: overwrite with same-length
	// comment bytes while preserving exact size & mtime.
	info, err := a.store.ContentInfo(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, []byte(strings.Repeat("#", int(info.Size()))), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(profilePath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}

	first[0].Now = "CORRUPTED"
	first[0].Members[0].Name = "CORRUPTED"
	first = append(first, remote.Group{Name: "Injected"})

	second := a.previewGroupsOffline()
	if got := groupMemberNames(second, "Proxy"); !reflect.DeepEqual(got, []string{"HK-01", "JP-01", "DIRECT"}) {
		t.Fatalf("mutating returned slice or cache miss corrupted groups: %+v", second)
	}
	for _, g := range second {
		if g.Name == "Injected" || g.Now == "CORRUPTED" {
			t.Fatalf("cached groups leaked caller mutation: %+v", second)
		}
	}
}

func TestPreviewGroupsOfflineInvalidation(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	p1, p1Path := importTestProfileYAML(t, a, "p1", `
proxies:
  - {name: Node-One, type: ss, server: 1.example.com, port: 443, cipher: aes-128-gcm, password: pw}
proxy-groups:
  - {name: GroupOne, type: select, proxies: [Node-One, DIRECT]}
rules:
  - MATCH,GroupOne
`)
	p2, _ := importTestProfileYAML(t, a, "p2", `
proxies:
  - {name: Node-Two, type: ss, server: 2.example.com, port: 443, cipher: aes-128-gcm, password: pw}
proxy-groups:
  - {name: GroupTwo, type: select, proxies: [Node-Two, DIRECT]}
rules:
  - MATCH,GroupTwo
`)
	if err := a.store.SetActive(p1.ID); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "GroupOne"); !reflect.DeepEqual(got, []string{"Node-One", "DIRECT"}) {
		t.Fatalf("initial p1 members = %v", got)
	}

	// 1. Active profile switch
	if err := a.store.SetActive(p2.ID); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "GroupTwo"); !reflect.DeepEqual(got, []string{"Node-Two", "DIRECT"}) {
		t.Fatalf("after SetActive(p2) members = %v", got)
	}

	// Switch back to p1 for subsequent invalidation checks.
	if err := a.store.SetActive(p1.ID); err != nil {
		t.Fatal(err)
	}
	_ = a.previewGroupsOffline()

	// 2. External profile file edit on disk (bump mtime so same-second edits also invalidate).
	editedYAML := `
proxies:
  - {name: Node-Edited, type: ss, server: 1.example.com, port: 443, cipher: aes-128-gcm, password: pw}
proxy-groups:
  - {name: GroupOne, type: select, proxies: [Node-Edited, DIRECT]}
rules:
  - MATCH,GroupOne
`
	if err := os.WriteFile(p1Path, []byte(editedYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(p1Path, future, future); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "GroupOne"); !reflect.DeepEqual(got, []string{"Node-Edited", "DIRECT"}) {
		t.Fatalf("after file edit members = %v", got)
	}

	// 3. Per-profile override edit (ProxyEdits rename)
	renamed := "Node-Renamed"
	if err := a.store.SetOverrides(p1.ID, patch.ProfileOverrides{
		ProxyEdits: &patch.ProxyEdits{
			Nodes: []patch.NodeEdit{{Source: "Node-Edited", Name: &renamed}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "GroupOne"); !reflect.DeepEqual(got, []string{"Node-Renamed", "DIRECT"}) {
		t.Fatalf("after SetOverrides members = %v", got)
	}

	// 4. Global override edit (MergeYAML)
	a.ov.MergeYAML = "proxy-groups:\n  - {name: AddedByGlobal, type: select, proxies: [DIRECT]}\n"
	if got := groupMemberNames(a.previewGroupsOffline(), "AddedByGlobal"); !reflect.DeepEqual(got, []string{"DIRECT"}) {
		t.Fatalf("after global ov edit AddedByGlobal = %v", got)
	}
	a.ov.MergeYAML = ""

	// 5. Provider cache file creation, edit, and removal
	pProv, _ := importTestProfileYAML(t, a, "with-provider", `
proxy-providers:
  sub:
    type: file
    path: providers/sub.yaml
proxy-groups:
  - {name: SubGroup, type: select, use: [sub]}
rules:
  - MATCH,SubGroup
`)
	if err := a.store.SetActive(pProv.ID); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "SubGroup"); len(got) != 0 {
		t.Fatalf("expected 0 provider members before file exists, got %v", got)
	}
	provPath := filepath.Join(a.dir, "mihomo", "providers", "sub.yaml")
	if err := os.MkdirAll(filepath.Dir(provPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(provPath, []byte("proxies:\n  - {name: Prov-A, type: ss}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "SubGroup"); !reflect.DeepEqual(got, []string{"Prov-A"}) {
		t.Fatalf("after provider create members = %v", got)
	}
	if err := os.WriteFile(provPath, []byte("proxies:\n  - {name: Prov-A, type: ss}\n  - {name: Prov-B, type: trojan}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	provFuture := time.Now().Add(4 * time.Second)
	if err := os.Chtimes(provPath, provFuture, provFuture); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "SubGroup"); !reflect.DeepEqual(got, []string{"Prov-A", "Prov-B"}) {
		t.Fatalf("after provider edit members = %v", got)
	}
	if err := os.Remove(provPath); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "SubGroup"); len(got) != 0 {
		t.Fatalf("after provider delete members = %v", got)
	}

	// 6. Active profile cleared -> fallback to cfgText + cfgText invalidation
	if err := a.store.SetActive(""); err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(a.previewGroupsOffline(), "LocalSelect"); !reflect.DeepEqual(got, []string{"LocalNode", "DIRECT"}) {
		t.Fatalf("fallback to cfgText = %v", got)
	}
	a.cfgText = strings.ReplaceAll(a.cfgText, "LocalNode", "LocalNodeV2")
	if got := groupMemberNames(a.previewGroupsOffline(), "LocalSelect"); !reflect.DeepEqual(got, []string{"LocalNodeV2", "DIRECT"}) {
		t.Fatalf("after cfgText edit = %v", got)
	}
}

func TestRunningCachedSnapshotAndWebHostNonBlocking(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	release := make(chan struct{})
	defer close(release)

	var versionCalls atomic.Int32
	ln, err := net.Listen("unix", filepath.Join(a.dir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			versionCalls.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		http.NotFound(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	start := time.Now()
	snap, err := a.NativeSnapshot(context.Background(), "proxies", "")
	if err != nil {
		t.Fatal(err)
	}
	status, err := webHost{a}.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	groups, err := webHost{a}.Groups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("stopped/wedged snapshot+status+groups blocked for %v", elapsed)
	}
	if status.Kernel {
		t.Fatal("expected Kernel=false while wedged without recent liveness")
	}
	if snap["groupsPreview"] != true {
		t.Fatalf("expected groupsPreview=true, got %v", snap["groupsPreview"])
	}
	if got := groupMemberNames(groups, "LocalSelect"); !reflect.DeepEqual(got, []string{"LocalNode", "DIRECT"}) {
		t.Fatalf("offline preview groups = %v", got)
	}
	if versionCalls.Load() > 1 {
		t.Fatalf("coalesced background probes = %d, want <= 1", versionCalls.Load())
	}
}

func TestWebHostStatusUsesCountsAndLiveGroupsWhenRecentlyAlive(t *testing.T) {
	a := newOfflinePreviewTestApp(t)
	var countsCalls, rulesCalls atomic.Int32
	ln, err := net.Listen("unix", filepath.Join(a.dir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"1.19.33"}`))
		case "/gopurr/counts":
			countsCalls.Add(1)
			_, _ = w.Write([]byte(`{"proxies":12,"rules":345,"listeners":2}`))
		case "/proxies":
			_, _ = w.Write([]byte(`{"proxies":{"LiveGroup":{"name":"LiveGroup","type":"Selector","now":"DIRECT","all":["DIRECT"]},"DIRECT":{"name":"DIRECT","type":"Direct"}}}`))
		case "/rules":
			rulesCalls.Add(1)
			http.Error(w, "should not query full rules", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	if h := a.k.Health(time.Second); h != kernel.HealthOK {
		t.Fatalf("Health = %v, want ok", h)
	}
	status, err := webHost{a}.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Kernel || status.Proxies != 12 || status.Rules != 345 {
		t.Fatalf("unexpected live status: %+v", status)
	}
	if countsCalls.Load() != 1 || rulesCalls.Load() != 0 {
		t.Fatalf("countsCalls=%d rulesCalls=%d", countsCalls.Load(), rulesCalls.Load())
	}
	groups, err := webHost{a}.Groups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := groupMemberNames(groups, "LiveGroup"); !reflect.DeepEqual(got, []string{"DIRECT"}) {
		t.Fatalf("expected live groups, got %+v", groups)
	}
}

func BenchmarkPreviewGroupsOffline(b *testing.B) {
	prev := runOnMain
	runOnMain = func(fn func()) { fn() }
	defer func() { runOnMain = prev }()

	dir := b.TempDir()
	store, err := profile.Open(dir)
	if err != nil {
		b.Fatal(err)
	}

	var sb strings.Builder
	sb.WriteString("mixed-port: 7890\nproxies:\n")
	for i := 0; i < 64; i++ {
		fmt.Fprintf(&sb, "  - {name: Node-%02d, type: ss, server: s%02d.example.com, port: 443, cipher: aes-128-gcm, password: pw}\n", i, i)
	}
	sb.WriteString("proxy-groups:\n  - name: Proxy\n    type: select\n    proxies:\n")
	for i := 0; i < 64; i++ {
		fmt.Fprintf(&sb, "      - Node-%02d\n", i)
	}
	sb.WriteString("rules:\n")
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&sb, "  - DOMAIN-SUFFIX,domain-%05d.example.com,Proxy\n", i)
	}
	sb.WriteString("  - MATCH,Proxy\n")

	src := filepath.Join(b.TempDir(), "large.yaml")
	if err := os.WriteFile(src, []byte(sb.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	p, err := store.AddFile(src, "large-10k")
	if err != nil {
		b.Fatal(err)
	}
	if err := store.SetActive(p.ID); err != nil {
		b.Fatal(err)
	}

	a := &App{dir: dir, store: store, ov: patch.Default()}

	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			b.StopTimer()
			a.offlinePreviewMu.Lock()
			a.offlinePreview.valid = false
			a.offlinePreviewMu.Unlock()
			b.StartTimer()

			groups := a.previewGroupsOffline()
			if len(groups) == 0 {
				b.Fatal("empty groups")
			}
		}
	})

	b.Run("cached", func(b *testing.B) {
		if groups := a.previewGroupsOffline(); len(groups) == 0 {
			b.Fatal("empty warm-up groups")
		}
		b.ReportAllocs()
		for b.Loop() {
			groups := a.previewGroupsOffline()
			if len(groups) == 0 {
				b.Fatal("empty groups")
			}
		}
	})
}
