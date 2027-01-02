//go:build darwin

package main

import (
	"encoding/json"
	"errors"
	"gopurr/internal/clipboard"
	"gopurr/internal/patch"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeHomePreparationIsPrivateAndPreservesExistingSettings(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0755); err != nil {
		t.Fatal(err)
	}
	if err := prepareNativeHome(home); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(home)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("home is not private", err)
	}
	path := filepath.Join(home, "overrides.json")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var overrides patch.Overrides
	if err := json.Unmarshal(body, &overrides); err != nil {
		t.Fatal(err)
	}
	if overrides.MixedPort < 1 || overrides.MixedPort > 65535 || overrides.TunEnable {
		t.Fatal(overrides)
	}
	if err := prepareNativeHome(home); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(again) != string(body) {
		t.Fatal("existing settings were overwritten")
	}
	info, _ = os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatal("overrides are not private")
	}
}
func TestNativeHomeRejectsLinkedOverrides(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "original")
	if err := os.WriteFile(target, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, "overrides.json")); err != nil {
		t.Fatal(err)
	}
	if err := prepareNativeHome(home); err == nil {
		t.Fatal("linked overrides were accepted")
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0644 {
		t.Fatal("permissions of the linked target changed")
	}
}
func TestNativeParentChecksDirectParent(t *testing.T) {
	if !nativeParentAlive(os.Getppid()) {
		t.Fatal("live direct parent was treated as gone")
	}
	if nativeParentAlive(os.Getpid()) || nativeParentAlive(1) {
		t.Fatal("unrelated process treated as the direct parent")
	}
}

func TestHandleHostClipboardWriteSensitiveAndRemoteTokenProtection(t *testing.T) {
	origPlain := writeHostClipboard
	origSensitive := writeHostSensitiveClipboard
	t.Cleanup(func() {
		writeHostClipboard = origPlain
		writeHostSensitiveClipboard = origSensitive
	})

	var plainCalls []string
	var sensitiveCalls []string
	var sensitiveErr error
	writeHostClipboard = func(text string) error {
		plainCalls = append(plainCalls, text)
		return nil
	}
	writeHostSensitiveClipboard = func(text string) error {
		sensitiveCalls = append(sensitiveCalls, text)
		return sensitiveErr
	}

	token := "remote-bearer-token-9f8e7d"
	tokenFn := func() string { return token }

	// Normal text uses plain clipboard writer.
	if _, err := handleHostClipboardWrite(json.RawMessage(`{"text":"100.64.0.1"}`), tokenFn); err != nil {
		t.Fatalf("plain write failed: %v", err)
	}
	if len(plainCalls) != 1 || plainCalls[0] != "100.64.0.1" || len(sensitiveCalls) != 0 {
		t.Fatalf("unexpected calls for plain write: plain=%v sensitive=%v", plainCalls, sensitiveCalls)
	}

	// Explicit sensitive flag routes to WriteSensitiveText.
	plainCalls, sensitiveCalls = nil, nil
	if _, err := handleHostClipboardWrite(json.RawMessage(`{"text":"secret-note","sensitive":true}`), tokenFn); err != nil {
		t.Fatalf("explicit sensitive write failed: %v", err)
	}
	if len(sensitiveCalls) != 1 || sensitiveCalls[0] != "secret-note" || len(plainCalls) != 0 {
		t.Fatalf("unexpected calls for explicit sensitive write: plain=%v sensitive=%v", plainCalls, sensitiveCalls)
	}

	// Defense-in-depth: copying the active remote token (exact or whitespace-padded)
	// automatically uses WriteSensitiveText even without sensitive:true.
	for _, raw := range []string{
		`{"text":"remote-bearer-token-9f8e7d"}`,
		`{"text":"  remote-bearer-token-9f8e7d\n"}`,
	} {
		plainCalls, sensitiveCalls = nil, nil
		if _, err := handleHostClipboardWrite(json.RawMessage(raw), tokenFn); err != nil {
			t.Fatalf("token write failed for %s: %v", raw, err)
		}
		if len(sensitiveCalls) != 1 || len(plainCalls) != 0 {
			t.Fatalf("remote token leaked to plain writer for %s: plain=%v sensitive=%v", raw, plainCalls, sensitiveCalls)
		}
	}

	// Empty token must not classify empty text as sensitive.
	plainCalls, sensitiveCalls = nil, nil
	if _, err := handleHostClipboardWrite(json.RawMessage(`{"text":""}`), func() string { return "" }); err != nil {
		t.Fatalf("empty write failed: %v", err)
	}
	if len(plainCalls) != 1 || len(sensitiveCalls) != 0 {
		t.Fatalf("empty text misclassified as sensitive: plain=%v sensitive=%v", plainCalls, sensitiveCalls)
	}

	// Fallback to plain writer ONLY when WriteSensitiveText returns clipboard.ErrUnsupported.
	plainCalls, sensitiveCalls = nil, nil
	sensitiveErr = clipboard.ErrUnsupported
	if _, err := handleHostClipboardWrite(json.RawMessage(`{"text":"remote-bearer-token-9f8e7d"}`), tokenFn); err != nil {
		t.Fatalf("unsupported fallback failed: %v", err)
	}
	if len(sensitiveCalls) != 1 || len(plainCalls) != 1 || plainCalls[0] != token {
		t.Fatalf("expected ErrUnsupported fallback: plain=%v sensitive=%v", plainCalls, sensitiveCalls)
	}

	// Non-ErrUnsupported sensitive error fails closed and MUST NOT leak to plain writer.
	plainCalls, sensitiveCalls = nil, nil
	sensitiveErr = errors.New("pasteboard busy")
	if _, err := handleHostClipboardWrite(json.RawMessage(`{"text":"remote-bearer-token-9f8e7d"}`), tokenFn); err == nil {
		t.Fatal("expected error when sensitive writer fails")
	}
	if len(sensitiveCalls) != 1 || len(plainCalls) != 0 {
		t.Fatalf("failed sensitive write leaked to plain writer: plain=%v sensitive=%v", plainCalls, sensitiveCalls)
	}

	// Malformed JSON rejected before touching any writer.
	plainCalls, sensitiveCalls = nil, nil
	sensitiveErr = nil
	if _, err := handleHostClipboardWrite(json.RawMessage(`{bad`), tokenFn); err == nil {
		t.Fatal("expected JSON unmarshal error")
	}
	if len(plainCalls) != 0 || len(sensitiveCalls) != 0 {
		t.Fatalf("malformed JSON invoked clipboard writer: plain=%v sensitive=%v", plainCalls, sensitiveCalls)
	}
}

func TestResolveDarwinBundleFrontend(t *testing.T) {
	root := t.TempDir()
	makeExe := func(path string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}

	// Production Gopurr.app layout.
	prodApp := filepath.Join(root, "Gopurr.app")
	prodBackend := filepath.Join(prodApp, "Contents", "Resources", "nsh", "assets", "gopurr-desktop")
	prodFrontend := filepath.Join(prodApp, "Contents", "MacOS", "Gopurr")
	makeExe(prodBackend, 0o755)
	makeExe(prodFrontend, 0o755)
	got, err := resolveDarwinBundleFrontend(prodBackend)
	if err != nil || got != prodFrontend {
		t.Fatalf("prod frontend = %q, %v; want %q", got, err, prodFrontend)
	}

	// Lab GopurrLab.app layout with another executable alongside prefers bundle stem.
	labApp := filepath.Join(root, "GopurrLab.app")
	labBackend := filepath.Join(labApp, "Contents", "Resources", "nsh", "assets", "gopurr-desktop")
	labFrontend := filepath.Join(labApp, "Contents", "MacOS", "GopurrLab")
	makeExe(labBackend, 0o755)
	makeExe(labFrontend, 0o755)
	makeExe(filepath.Join(labApp, "Contents", "MacOS", "Gopurr"), 0o755)
	got, err = resolveDarwinBundleFrontend(labBackend)
	if err != nil || got != labFrontend {
		t.Fatalf("lab frontend = %q, %v; want %q", got, err, labFrontend)
	}

	// Custom-named bundle with a single executable.
	customApp := filepath.Join(root, "Custom.app")
	customBackend := filepath.Join(customApp, "Contents", "Resources", "nsh", "assets", "gopurr-desktop")
	customFrontend := filepath.Join(customApp, "Contents", "MacOS", "RenamedBinary")
	makeExe(customBackend, 0o755)
	makeExe(customFrontend, 0o755)
	makeExe(filepath.Join(customApp, "Contents", "MacOS", "notes.txt"), 0o644)
	got, err = resolveDarwinBundleFrontend(customBackend)
	if err != nil || got != customFrontend {
		t.Fatalf("custom frontend = %q, %v; want %q", got, err, customFrontend)
	}

	// Ambiguous executables without matching stem/Gopurr/GopurrLab fail clearly.
	ambigApp := filepath.Join(root, "Ambig.app")
	ambigBackend := filepath.Join(ambigApp, "Contents", "Resources", "nsh", "assets", "gopurr-desktop")
	makeExe(ambigBackend, 0o755)
	makeExe(filepath.Join(ambigApp, "Contents", "MacOS", "One"), 0o755)
	makeExe(filepath.Join(ambigApp, "Contents", "MacOS", "Two"), 0o755)
	if _, err := resolveDarwinBundleFrontend(ambigBackend); err == nil {
		t.Fatal("expected error for ambiguous Contents/MacOS executables")
	}

	// Non-bundle path and relative path fail clearly.
	for _, bad := range []string{filepath.Join(root, "bin", "gopurr-desktop"), "relative/gopurr-desktop"} {
		if _, err := resolveDarwinBundleFrontend(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
