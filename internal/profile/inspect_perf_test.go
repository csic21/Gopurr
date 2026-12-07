package profile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gopurr/internal/patch"
)

func buildLargeProfileYAML(proxyCount, ruleCount int) []byte {
	var b strings.Builder
	b.Grow(proxyCount*96 + ruleCount*36 + 256)
	b.WriteString("proxies:\n")
	for i := range proxyCount {
		fmt.Fprintf(&b, "  - {name: node-%d, type: ss, server: 10.0.%d.%d, port: %d, cipher: aes-128-gcm, password: pass}\n",
			i, (i/250)%250, (i%250)+1, 10000+i)
	}
	b.WriteString("proxy-groups:\n  - {name: Proxy, type: select, proxies: [node-0]}\nrules:\n")
	for i := range ruleCount {
		fmt.Fprintf(&b, "  - DOMAIN,host-%d.example.com,Proxy\n", i)
	}
	b.WriteString("  - MATCH,Proxy\n")
	return []byte(b.String())
}

func padYAMLToSize(base string, targetSize int) []byte {
	if len(base) > targetSize {
		panic(fmt.Sprintf("base YAML length %d exceeds target size %d", len(base), targetSize))
	}
	if len(base) == targetSize {
		return []byte(base)
	}
	diff := targetSize - len(base)
	if diff == 1 {
		return []byte(base + "\n")
	}
	return []byte(base + "#" + strings.Repeat("x", diff-2) + "\n")
}

func TestBaseNodeCountCacheHitAndStructLiteral(t *testing.T) {
	dir := t.TempDir()
	profilesDir := filepath.Join(dir, "profiles")
	if err := os.MkdirAll(profilesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	threeNodes := "proxies:\n  - {name: n1, type: direct}\n  - {name: n2, type: direct}\n  - {name: n3, type: direct}\nrules: ['MATCH,DIRECT']\n"
	path := filepath.Join(profilesDir, "lit.yaml")
	if err := os.WriteFile(path, []byte(threeNodes), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	// Zero-value Store literal with nil baseCountCache must initialize lazily.
	s := &Store{dir: dir}
	p := Profile{ID: "lit", Name: "Literal", Kind: KindFile, File: "lit.yaml"}

	if got := s.InspectProfile(p); got.NodeCount != 3 {
		t.Fatalf("initial NodeCount = %d, want 3", got.NodeCount)
	}
	entry, ok := s.baseCountCache["lit"]
	if !ok || entry.count != 3 || entry.file != "lit.yaml" || entry.size != info.Size() || entry.modTime != info.ModTime().UnixNano() {
		t.Fatalf("unexpected cache entry: %+v (ok=%v)", entry, ok)
	}

	// Replace disk content with 1 node padded to the exact same size and restore
	// the original mtime: cache hit must return 3 without reading/parsing YAML.
	oneNode := "proxies:\n  - {name: n1, type: direct}\nrules: ['MATCH,DIRECT']\n"
	padded := padYAMLToSize(oneNode, len(threeNodes))
	if err := os.WriteFile(path, padded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := s.InspectProfile(p); got.NodeCount != 3 {
		t.Fatalf("cache hit NodeCount = %d, want cached 3", got.NodeCount)
	}

	// Advancing mtime with the exact same byte size must invalidate the cache.
	nextTime := info.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(path, nextTime, nextTime); err != nil {
		t.Fatal(err)
	}
	if got := s.InspectProfile(p); got.NodeCount != 1 {
		t.Fatalf("mtime-invalidated NodeCount = %d, want 1", got.NodeCount)
	}
}

func TestBaseNodeCountInvalidationOnUpdateRefreshExternalAndRemove(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	local, err := store.CreateLocal(context.Background(), "Local", []patch.ProxyNode{
		{Name: "N1", Type: "trojan", Server: "a.example", Port: 443, Options: map[string]any{"password": "p"}},
		{Name: "N2", Type: "trojan", Server: "b.example", Port: 443, Options: map[string]any{"password": "p"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.InspectProfile(local); got.NodeCount != 2 {
		t.Fatalf("initial local NodeCount = %d, want 2", got.NodeCount)
	}

	// UpdateContentContext must drop the cached entry and expose updated count.
	updatedYAML := buildLargeProfileYAML(4, 10)
	local, err = store.UpdateContentContext(context.Background(), local.ID, updatedYAML, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	_, stillCachedAfterUpdate := store.baseCountCache[local.ID]
	store.mu.Unlock()
	if stillCachedAfterUpdate {
		t.Fatal("UpdateContentContext left stale entry in baseCountCache")
	}
	if got := store.InspectProfile(local); got.NodeCount != 4 {
		t.Fatalf("post-update NodeCount = %d, want 4", got.NodeCount)
	}

	// External size change must invalidate cache.
	diskPath := filepath.Join(dir, "profiles", local.File)
	if err := os.WriteFile(diskPath, buildLargeProfileYAML(6, 5), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := store.InspectProfile(local); got.NodeCount != 6 {
		t.Fatalf("post-external-edit NodeCount = %d, want 6", got.NodeCount)
	}

	// RefreshCheckedContext must drop cache entry and expose refreshed count.
	srcPath := filepath.Join(t.TempDir(), "src.yaml")
	if err := os.WriteFile(srcPath, buildLargeProfileYAML(1, 5), 0o600); err != nil {
		t.Fatal(err)
	}
	fileProfile, err := store.AddFile(srcPath, "FromFile")
	if err != nil {
		t.Fatal(err)
	}
	if got := store.InspectProfile(fileProfile); got.NodeCount != 1 {
		t.Fatalf("initial file profile NodeCount = %d, want 1", got.NodeCount)
	}
	if err := os.WriteFile(srcPath, buildLargeProfileYAML(5, 5), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Refresh(fileProfile.ID); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	_, stillCachedAfterRefresh := store.baseCountCache[fileProfile.ID]
	store.mu.Unlock()
	if stillCachedAfterRefresh {
		t.Fatal("Refresh left stale entry in baseCountCache")
	}
	if got := store.InspectProfile(fileProfile); got.NodeCount != 5 {
		t.Fatalf("post-refresh NodeCount = %d, want 5", got.NodeCount)
	}

	// RemoveContext must delete cache entry.
	if err := store.RemoveContext(context.Background(), fileProfile.ID); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	_, stillCachedAfterRemove := store.baseCountCache[fileProfile.ID]
	store.mu.Unlock()
	if stillCachedAfterRemove {
		t.Fatal("RemoveContext left deleted profile in baseCountCache")
	}
	if got := store.InspectProfile(fileProfile); got.NodeCount != 0 {
		t.Fatalf("removed profile NodeCount = %d, want 0", got.NodeCount)
	}
}

func TestInspectProfilesParityAndAggregates(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if empty := store.InspectProfiles(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("InspectProfiles(nil) = %#v, want empty non-nil map", empty)
	}

	writeSrc := func(name string, nodes int) Profile {
		p := filepath.Join(t.TempDir(), name+".yaml")
		if err := os.WriteFile(p, buildLargeProfileYAML(nodes, 20), 0o600); err != nil {
			t.Fatal(err)
		}
		item, err := store.AddFile(p, name)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}

	s1 := writeSrc("SourceA", 5)
	s2 := writeSrc("SourceB", 3)
	s3 := writeSrc("Standalone", 4)

	newName := "node-0-renamed"
	if err := store.SetOverrides(s1.ID, patch.ProfileOverrides{
		ExtraRules:  []string{"DOMAIN,a.example,DIRECT", "DOMAIN,b.example,DIRECT"},
		TemplateIDs: []string{"tpl-1"},
		ProxyEdits: &patch.ProxyEdits{
			Nodes: []patch.NodeEdit{
				{Source: "", LocalID: "local-1", Name: strPtr("Local1")},
				{Source: "", LocalID: "local-2", Name: strPtr("Local2"), Delete: true},
				{Source: "node-0", Name: &newName},
				{Source: "node-1", Delete: true},
			},
			Groups: []patch.GroupEdit{
				{Source: "Proxy", AppendMembers: []string{"Local1"}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	store.SetProfileError(s2.ID, "temporary fetch error")

	agg1, _, err := store.SaveAggregate("", "AggOne", AggregateSpec{
		Sources: []AggregateSource{{ID: s1.ID, Prefix: "A|"}, {ID: s2.ID, Prefix: "B|"}},
		Include: "node",
		Exclude: "skip",
		Dedupe:  true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	agg2, _, err := store.SaveAggregate("", "AggTwo", AggregateSpec{
		Sources: []AggregateSource{{ID: s1.ID}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	items := store.List()
	batch := store.InspectProfiles(items)
	if len(batch) != len(items) {
		t.Fatalf("InspectProfiles len = %d, want %d", len(batch), len(items))
	}
	for _, p := range items {
		want := store.InspectProfile(p)
		got, ok := batch[p.ID]
		if !ok {
			t.Fatalf("missing inspect entry for %s", p.ID)
		}
		if got.DependentAggregates == nil {
			t.Fatalf("profile %s DependentAggregates is nil, want non-nil slice", p.ID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("InspectProfiles parity mismatch for %s:\n got=%+v\nwant=%+v", p.ID, got, want)
		}
	}

	if got := batch[s1.ID]; got.NodeCount != 5 || got.LocalNodeCount != 1 || got.EditedNodeCount != 1 ||
		got.EditedGroupCount != 1 || got.ExtraRuleCount != 2 || got.TemplateCount != 1 || len(got.DependentAggregates) != 2 {
		t.Fatalf("unexpected inspected overrides/dependents for s1: %+v", got)
	}
	if got := batch[s2.ID]; got.LastError != "temporary fetch error" || len(got.DependentAggregates) != 1 || got.DependentAggregates[0].ID != agg1.ID {
		t.Fatalf("unexpected inspected s2: %+v", got)
	}
	if got := batch[s3.ID]; len(got.DependentAggregates) != 0 || got.NodeCount != 4 {
		t.Fatalf("unexpected inspected s3: %+v", got)
	}
	if got := batch[agg1.ID]; got.Aggregate == nil || len(got.Aggregate.Sources) != 2 ||
		got.Aggregate.Sources[0].Name != "SourceA" || got.Aggregate.Sources[1].Name != "SourceB" || !got.Aggregate.Dedupe {
		t.Fatalf("unexpected aggregate summary for agg1: %+v", got)
	}
	if got := batch[agg2.ID]; got.Aggregate == nil || len(got.Aggregate.Sources) != 1 || got.Aggregate.Sources[0].Name != "SourceA" {
		t.Fatalf("unexpected aggregate summary for agg2: %+v", got)
	}
}

func TestInspectProfilesConcurrentRace(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p1, err := store.CreateLocal(context.Background(), "P1", []patch.ProxyNode{
		{Name: "A", Type: "trojan", Server: "a.example", Port: 443, Options: map[string]any{"password": "p"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := store.CreateLocal(context.Background(), "P2", []patch.ProxyNode{
		{Name: "B", Type: "trojan", Server: "b.example", Port: 443, Options: map[string]any{"password": "p"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := store.List()
	body2 := buildLargeProfileYAML(3, 50)
	body1 := buildLargeProfileYAML(1, 50)

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				switch (id + i) % 4 {
				case 0:
					res := store.InspectProfiles(items)
					if len(res) != 2 {
						t.Errorf("unexpected inspect count %d", len(res))
					}
				case 1:
					_ = store.InspectProfile(p1)
				case 2:
					body := body1
					if i%2 == 0 {
						body = body2
					}
					_, _ = store.UpdateContentContext(context.Background(), p2.ID, body, nil, nil)
				case 3:
					if i%2 == 0 {
						store.SetProfileError(p1.ID, "err")
					} else {
						store.SetProfileError(p1.ID, "")
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

func strPtr(s string) *string { return &s }

func setupInspectBenchStore(b *testing.B, profileCount, proxiesPerProfile, rulesPerProfile int) (*Store, []Profile) {
	b.Helper()
	store, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	raw := buildLargeProfileYAML(proxiesPerProfile, rulesPerProfile)
	srcIDs := make([]AggregateSource, 0, 3)
	for i := range profileCount {
		p, err := store.AddBytesChecked(fmt.Sprintf("Sub-%d", i), append(append([]byte{}, raw...), fmt.Sprintf("# id=%d\n", i)...), nil)
		if err != nil {
			b.Fatal(err)
		}
		if i < 3 {
			srcIDs = append(srcIDs, AggregateSource{ID: p.ID, Prefix: fmt.Sprintf("S%d|", i)})
		}
	}
	if _, _, err := store.SaveAggregate("", "AggBench", AggregateSpec{Sources: srcIDs}, nil); err != nil {
		b.Fatal(err)
	}
	items := store.List()
	// Warm the baseNodeCount cache once before timing cached inspection.
	_ = store.InspectProfiles(items)
	return store, items
}

func BenchmarkInspectProfileCached(b *testing.B) {
	store, items := setupInspectBenchStore(b, 10, 100, 5000)
	target := items[0]
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res := store.InspectProfile(target)
		if res.NodeCount == 0 {
			b.Fatal("unexpected zero NodeCount")
		}
	}
}

func BenchmarkInspectProfiles(b *testing.B) {
	store, items := setupInspectBenchStore(b, 10, 100, 5000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res := store.InspectProfiles(items)
		if len(res) != len(items) {
			b.Fatalf("len = %d, want %d", len(res), len(items))
		}
	}
}
