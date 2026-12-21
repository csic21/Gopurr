package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func nativeTestFeed(t *testing.T, manifestJSON map[string]any) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/update.json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(manifestJSON)
	}))
	t.Cleanup(server.Close)
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(t.TempDir(), "Gopurr.app")
	if err := os.MkdirAll(filepath.Join(app, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldFeed, oldKey, oldVersion, oldOS, oldExe := feed, publicKey, versionHook, osVersion, startExe
	feed = server.URL + "/update.json"
	publicKey = base64.StdEncoding.EncodeToString(public)
	versionHook = func() string { return "0.6.138" }
	startExe = filepath.Join(app, "Contents", "Resources", "gopurr-desktop")
	t.Cleanup(func() {
		feed, publicKey, versionHook, osVersion, startExe = oldFeed, oldKey, oldVersion, oldOS, oldExe
	})
}

func TestNativeCheckRefusesReleaseForNewerMacOS(t *testing.T) {
	nativeTestFeed(t, map[string]any{
		"version":   "0.7.0",
		"url":       "https://example.com/gopurr-0.7.0-darwin-arm64.tar.gz",
		"size":      123,
		"signature": "AA==",
		"minOS":     "15.0",
	})
	osVersion = func() (string, error) { return "14.7.1", nil }
	_, err := (Native{}).Check(context.Background())
	var unsupported *UnsupportedOSError
	if !errors.As(err, &unsupported) || unsupported.Required != "15.0" || unsupported.Current != "14.7.1" {
		t.Fatalf("expected unsupported OS error, got %v", err)
	}
}

func TestNativeCheckAllowsMatchingMacOSMinimum(t *testing.T) {
	nativeTestFeed(t, map[string]any{
		"version":   "0.7.0",
		"url":       "https://example.com/gopurr-0.7.0-darwin-arm64.tar.gz",
		"size":      123,
		"signature": "AA==",
		"minOS":     "14.0",
	})
	osVersion = func() (string, error) { return "14.0", nil }
	release, err := (Native{}).Check(context.Background())
	if err != nil || release == nil || release.Version != "0.7.0" {
		t.Fatalf("expected available release, got %+v, %v", release, err)
	}
}
