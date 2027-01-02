package app

import (
	"reflect"
	"testing"

	"gopurr/internal/core"
)

func TestProxyModesAndUniqueNodes(t *testing.T) {
	groups := []core.Group{
		{Name: "GLOBAL", Members: []string{"选择", "自动", "HK", "JP", "DIRECT", "REJECT"}},
		{Name: "选择", Members: []string{"自动", "HK", "JP", "DIRECT"}},
		{Name: "自动", Members: []string{"HK", "JP", "HK"}},
		{Name: "隐藏", Hidden: true, Members: []string{"HK"}},
	}
	if got := uniqueNodes(groups); !reflect.DeepEqual(got, []string{"HK", "JP"}) {
		t.Fatalf("duplicate/group count: %v", got)
	}
	if got := visibleGroups(groups, "rule"); len(got) != 2 || got[0].Name != "选择" {
		t.Fatalf("rule groups = %v", got)
	}
	if got := visibleGroups(groups, "global"); len(got) != 1 || got[0].Name != "GLOBAL" {
		t.Fatalf("global groups = %v", got)
	}
}
