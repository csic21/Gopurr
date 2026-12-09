package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDirectAutoFallbackRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "prefs.json", `{"autoFallback":false,"testURL":"https://example.com","custom":123}`+"\n")
	b := &DirectBackend{Home: dir}

	got, err := b.Invoke(context.Background(), "get_auto_fallback", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	if m["enabled"] != false || m["checkSeconds"] != 30 {
		t.Fatalf("initial autoFallback = %v", m)
	}

	got, err = b.Invoke(context.Background(), "set_auto_fallback", json.RawMessage(`{"enabled":true,"checkSeconds":45}`))
	if err != nil {
		t.Fatal(err)
	}
	m = got.(map[string]any)
	if m["enabled"] != true || m["checkSeconds"] != 45 {
		t.Fatalf("updated autoFallback = %v", m)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "prefs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var prefs map[string]any
	if err := json.Unmarshal(raw, &prefs); err != nil {
		t.Fatal(err)
	}
	if prefs["autoFallback"] != true || prefs["autoFallbackCheckSeconds"] != float64(45) {
		t.Fatalf("persisted prefs = %v", prefs)
	}
	if prefs["custom"] != float64(123) {
		t.Fatalf("unrelated prefs keys must survive: %v", prefs)
	}

	if _, err := b.Invoke(context.Background(), "set_auto_fallback", json.RawMessage(`{"checkSeconds":5}`)); err == nil {
		t.Fatal("checkSeconds below the minimum must be rejected")
	}
	if _, err := b.Invoke(context.Background(), "set_auto_fallback", json.RawMessage(`{}`)); err == nil {
		t.Fatal("empty set_auto_fallback must be rejected")
	}
}

func TestDirectKernelToolsRequireSecretFile(t *testing.T) {
	b := &DirectBackend{Home: t.TempDir()}
	if _, err := b.Invoke(context.Background(), "list_proxy_groups", json.RawMessage(`{}`)); err == nil {
		t.Fatal("kernel tools without a secret file must fail honestly")
	}
	if _, err := b.Invoke(context.Background(), "set_tun", json.RawMessage(`{"enabled":true}`)); err == nil {
		t.Fatal("set_tun must never be served by the direct backend")
	}
}

func TestCompositeFallsBackToDirectProfilesWithoutLeakingURLs(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "profiles.json", `{"profiles":[{"id":"a","name":"Daily","kind":"url","url":"https://secret.example/sub?token=hunter2","updated":"2026-01-01T00:00:00Z"}],"active":"a"}`+"\n")
	backend := NewCompositeBackend(dir)
	got, err := backend.Invoke(context.Background(), "list_profiles", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "secret.example") || strings.Contains(string(raw), "hunter2") {
		t.Fatalf("profile URL leaked into MCP result: %s", raw)
	}
	if !strings.Contains(string(raw), "Daily") {
		t.Fatalf("profile missing from result: %s", raw)
	}
}
