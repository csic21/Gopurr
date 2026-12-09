package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"gopurr/internal/core"
	"gopurr/internal/mcp"
)

func TestFallbackCandidatesHistoryFirstDirectLast(t *testing.T) {
	g := core.Group{
		Name:    "节点选择",
		Type:    "Selector",
		Now:     "B",
		Members: []string{"DIRECT", "A", "B", "C", "REJECT"},
	}
	got := fallbackCandidates(g, []string{"A", "gone", "C", "REJECT"})
	want := []string{"A", "C", "DIRECT"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

func TestFallbackCandidatesExcludeCurrentAndEmptyHistory(t *testing.T) {
	g := core.Group{Name: "G", Type: "Selector", Now: "A", Members: []string{"A", "B"}}
	got := fallbackCandidates(g, nil)
	if !reflect.DeepEqual(got, []string{"B"}) {
		t.Fatalf("candidates = %v, want [B]", got)
	}
}

func TestResolveLeafFollowsNestedGroups(t *testing.T) {
	groups := []core.Group{
		{Name: "outer", Type: "Selector", Now: "inner", Members: []string{"inner"}},
		{Name: "inner", Type: "Selector", Now: "香港 01", Members: []string{"香港 01"}},
	}
	if got := resolveLeaf(groups, "outer"); got != "香港 01" {
		t.Fatalf("leaf = %q, want 香港 01", got)
	}
	if got := resolveLeaf(groups, "香港 01"); got != "香港 01" {
		t.Fatalf("plain member leaf = %q", got)
	}
	cycle := []core.Group{
		{Name: "x", Type: "Selector", Now: "y"},
		{Name: "y", Type: "Selector", Now: "x"},
	}
	_ = resolveLeaf(cycle, "x") // must terminate; result is a cycle member
}

func TestFBObserveBuildsHistoryFromSelections(t *testing.T) {
	a := &App{}
	groupNow := func(now string) []core.Group {
		return []core.Group{{Name: "G", Type: "Selector", Now: now, Members: []string{"A", "B", "C"}}}
	}
	a.fbObserve(groupNow("A"))
	a.fbRecordSelection("G", "A", "B") // user switch through webSelect
	a.fbObserve(groupNow("B"))         // no duplicate push
	if got := a.fbHistory("G"); !reflect.DeepEqual(got, []string{"A"}) {
		t.Fatalf("history after A->B = %v, want [A]", got)
	}
	a.fbObserve(groupNow("C")) // external switch (dashboard): previous observed B
	if got := a.fbHistory("G"); !reflect.DeepEqual(got, []string{"B", "A"}) {
		t.Fatalf("history after external B->C = %v, want [B A]", got)
	}
	a.fbObserve(nil) // group gone: pruned
	if got := a.fbHistory("G"); len(got) != 0 {
		t.Fatalf("history after prune = %v, want empty", got)
	}
}

func TestMCPSetAutoFallback(t *testing.T) {
	a := &App{}
	got, err := a.MCPInvoke(context.Background(), "set_auto_fallback", json.RawMessage(`{"enabled":true,"checkSeconds":45}`))
	if err != nil {
		t.Fatal(err)
	}
	snap, ok := got.(AutoFallbackSnapshot)
	if !ok || !snap.Enabled || snap.CheckSeconds != 45 {
		t.Fatalf("snapshot = %+v", got)
	}
	if !a.Prefs().AutoFallback || a.Prefs().AutoFallbackCheckSeconds != 45 {
		t.Fatalf("prefs = %+v", a.Prefs())
	}
	if _, err := a.MCPInvoke(context.Background(), "set_auto_fallback", json.RawMessage(`{"checkSeconds":5}`)); err == nil {
		t.Fatal("out-of-range checkSeconds must be rejected")
	}
	if _, err := a.MCPInvoke(context.Background(), "set_auto_fallback", json.RawMessage(`{}`)); err == nil {
		t.Fatal("empty set_auto_fallback must be rejected")
	}
}

func TestMCPUnknownToolIsTyped(t *testing.T) {
	a := &App{}
	_, err := a.MCPInvoke(context.Background(), "definitely_not_a_tool", json.RawMessage(`{}`))
	if !errors.Is(err, mcp.ErrUnknownTool) {
		t.Fatalf("err = %v, want ErrUnknownTool", err)
	}
}

func TestPrefsAutoFallbackIntervalClamped(t *testing.T) {
	if got := normalizePrefs(Prefs{AutoFallbackCheckSeconds: 9999}).AutoFallbackCheckSeconds; got != 300 {
		t.Fatalf("clamped interval = %d, want 300", got)
	}
	if got := normalizePrefs(Prefs{}).AutoFallbackCheckSeconds; got != 30 {
		t.Fatalf("default interval = %d, want 30", got)
	}
	bad := defaultPrefs()
	bad.AutoFallbackCheckSeconds = 5
	if err := validatePrefs(bad); err == nil {
		t.Fatal("validatePrefs must reject intervals below 10s")
	}
}
