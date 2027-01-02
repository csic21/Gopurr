package app

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gopurr/internal/patch"
)

func extensionTestApp(t *testing.T) *App {
	t.Helper()
	// Short names also fit macOS's Unix socket path limit in controller tests.
	dir, err := os.MkdirTemp("", "gopurr-ext-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ov := patch.Default()
	ov.ExtraRules = []string{"DOMAIN-SUFFIX,saved.example,DIRECT"}
	ov.MergeYAML = "profile:\n  store-selected: true\n"
	a := &App{
		ov:      ov,
		ovPath:  filepath.Join(dir, "overrides.json"),
		cfgText: "rules:\n  - MATCH,DIRECT\n",
	}
	if err := a.saveOverridesAtomic(); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestExtraRuleLines(t *testing.T) {
	draft := "# keep this comment\r\n DOMAIN,a.example,DIRECT \r\n\r\nDOMAIN,a.example,DIRECT\nDOMAIN,b.example,REJECT\n"
	want := []string{"DOMAIN,a.example,DIRECT", "DOMAIN,a.example,DIRECT", "DOMAIN,b.example,REJECT"}
	if got := extraRuleLines(draft); !reflect.DeepEqual(got, want) {
		t.Fatalf("rule lines = %#v", got)
	}
}

func readExtensionFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
