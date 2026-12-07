package geodata

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestBaselineIntegrityAndOfflineRepair(t *testing.T) {
	var manifest struct {
		SHA256 map[string]string `json:"sha256"`
	}
	raw, err := os.ReadFile("data/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	// A failed initial download may already have left a truncated cache.
	if err := os.WriteFile(filepath.Join(home, "geoip.metadb"), []byte("truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	for name := range Files {
		data, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate(name, data); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := fmtHash(data); got != manifest.SHA256[name] {
			t.Fatalf("%s hash %s", name, got)
		}
		if err := Validate(name, data[:len(data)/2]); err == nil {
			t.Fatalf("truncated %s accepted", name)
		}
	}
	// An older valid database is still a working cache, not something the
	// bundled baseline should overwrite every time the application launches.
	old := time.Unix(1700000000, 0)
	for name := range Files {
		if err := os.Chtimes(filepath.Join(home, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	for name := range Files {
		info, err := os.Stat(filepath.Join(home, name))
		if err != nil || !info.ModTime().Equal(old) {
			t.Fatalf("working %s replaced: %v %v", name, info, err)
		}
	}
}

func fmtHash(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func TestExistingMMDBAliasAndSymlink(t *testing.T) {
	home := t.TempDir()
	data, err := Bundled("geoip.metadb")
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "Country.mmdb")
	if err := os.WriteFile(alias, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "geoip.metadb")); !os.IsNotExist(err) {
		t.Fatalf("alias ignored: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "database")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, alias); err != nil {
		t.Skip("symlinks unavailable")
	}
	if err := Ensure(home); err == nil {
		t.Fatal("followed database symlink")
	}
	got, _ := os.ReadFile(outside)
	if !bytes.Equal(got, []byte("outside")) {
		t.Fatal("changed symlink target")
	}
}

func TestDefaultsPreserveExplicitPolicyAndSources(t *testing.T) {
	doc := map[string]any{}
	Defaults(doc)
	if doc["geo-auto-update"] != true || doc["geo-update-interval"] != 24 {
		t.Fatalf("defaults: %v", doc)
	}
	urls := doc["geox-url"].(map[string]any)
	if len(urls) != 4 || len(Sources(urls["mmdb"].(string))) != 2 {
		t.Fatalf("sources: %v", urls)
	}
	custom := "https://example.invalid/custom.mmdb"
	doc = map[string]any{"geo-auto-update": false, "geo-update-interval": 12, "geox-url": map[string]any{"mmdb": custom}}
	Defaults(doc)
	if doc["geo-auto-update"] != false || doc["geo-update-interval"] != 12 || doc["geox-url"].(map[string]any)["mmdb"] != custom {
		t.Fatalf("overwrote custom settings: %v", doc)
	}
	if got := Sources(custom); len(got) != 1 || got[0] != custom {
		t.Fatalf("custom dataset replaced: %v", got)
	}
}

func TestEnsureWarmCacheHitSkipsReadAndReceiptWrite(t *testing.T) {
	home := t.TempDir()
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(home, verifiedReceiptFile)
	rInfo, err := os.Lstat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && rInfo.Mode().Perm() != 0o600 {
		t.Fatalf("receipt mode = %o, want 0600", rInfo.Mode().Perm())
	}
	receipt := loadVerifiedReceipt(receiptPath)
	if len(receipt) != len(Files) {
		t.Fatalf("receipt entries = %d, want %d", len(receipt), len(Files))
	}
	for name := range Files {
		e, ok := receipt[name]
		if !ok || e.File == "" || e.Size <= 0 || e.ModTimeNano == 0 {
			t.Fatalf("invalid receipt entry %s: %+v", name, e)
		}
	}

	// Warm hit must not rewrite the receipt file.
	old := time.Unix(1700000000, 0)
	if err := os.Chtimes(receiptPath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	rInfo, err = os.Lstat(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !rInfo.ModTime().Equal(old) {
		t.Fatalf("warm hit rewrote receipt file: got %v, want %v", rInfo.ModTime(), old)
	}

	// Same size and exact recorded mtime skips Validate on warm hit.
	dbPath := filepath.Join(home, "geoip.metadb")
	origInfo, err := os.Lstat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	garbage := bytes.Repeat([]byte("X"), int(origInfo.Size()))
	if err := os.WriteFile(dbPath, garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dbPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, garbage) {
		t.Fatal("warm hit unexpectedly read/validated file despite matching (size, mtime)")
	}

	// Changing mtime invalidates the warm hit and triggers repair.
	newer := origInfo.ModTime().Add(time.Second)
	if err := os.Chtimes(dbPath, newer, newer); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(home); err != nil {
		t.Fatal(err)
	}
	repaired, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate("geoip.metadb", repaired); err != nil {
		t.Fatalf("repaired geoip.metadb invalid: %v", err)
	}
}

func TestEnsureCacheInvalidationAndRepair(t *testing.T) {
	t.Run("corrupt-receipt-rebuilds-without-overwriting-valid-dbs", func(t *testing.T) {
		home := t.TempDir()
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		old := time.Unix(1700000000, 0)
		for name := range Files {
			if err := os.Chtimes(filepath.Join(home, name), old, old); err != nil {
				t.Fatal(err)
			}
		}
		receiptPath := filepath.Join(home, verifiedReceiptFile)
		if err := os.WriteFile(receiptPath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		for name := range Files {
			info, err := os.Lstat(filepath.Join(home, name))
			if err != nil || !info.ModTime().Equal(old) {
				t.Fatalf("valid %s replaced after corrupt receipt: %v %v", name, info, err)
			}
		}
		receipt := loadVerifiedReceipt(receiptPath)
		if len(receipt) != len(Files) {
			t.Fatalf("rebuilt receipt entries = %d, want %d", len(receipt), len(Files))
		}
	})

	t.Run("zero-size-receipt-not-trusted", func(t *testing.T) {
		home := t.TempDir()
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		emptyDB := filepath.Join(home, "GeoIP.dat")
		if err := os.WriteFile(emptyDB, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(emptyDB)
		if err != nil {
			t.Fatal(err)
		}
		receiptPath := filepath.Join(home, verifiedReceiptFile)
		receipt := loadVerifiedReceipt(receiptPath)
		receipt["GeoIP.dat"] = verifiedEntry{File: "GeoIP.dat", Size: 0, ModTimeNano: info.ModTime().UnixNano()}
		encoded, _ := json.Marshal(receipt)
		if err := os.WriteFile(receiptPath, encoded, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		repaired, err := os.ReadFile(emptyDB)
		if err != nil || Validate("GeoIP.dat", repaired) != nil {
			t.Fatalf("zero-size db not repaired: len=%d err=%v", len(repaired), err)
		}
	})

	t.Run("missing-single-db-repaired", func(t *testing.T) {
		home := t.TempDir()
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		asnPath := filepath.Join(home, "ASN.mmdb")
		if err := os.Remove(asnPath); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(asnPath)
		if err != nil || Validate("ASN.mmdb", data) != nil {
			t.Fatalf("missing ASN.mmdb not repaired: %v", err)
		}
	})

	t.Run("alias-country-mmdb-warm-hit", func(t *testing.T) {
		home := t.TempDir()
		data, err := Bundled("geoip.metadb")
		if err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(home, "Country.mmdb")
		if err := os.WriteFile(alias, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		receipt := loadVerifiedReceipt(filepath.Join(home, verifiedReceiptFile))
		if receipt["geoip.metadb"].File != "Country.mmdb" {
			t.Fatalf("alias entry = %+v, want File=Country.mmdb", receipt["geoip.metadb"])
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(alias, []byte("bad"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		repaired, err := os.ReadFile(alias)
		if err != nil || Validate("geoip.metadb", repaired) != nil {
			t.Fatalf("corrupted alias not repaired: %v", err)
		}
	})

	t.Run("symlink-receipt-ignored-and-replaced-safely", func(t *testing.T) {
		home := t.TempDir()
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside-receipt")
		if err := os.WriteFile(outside, []byte(`{"GeoIP.dat":{"file":"GeoIP.dat","size":1,"modTimeNano":1}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		receiptPath := filepath.Join(home, verifiedReceiptFile)
		_ = os.Remove(receiptPath)
		if err := os.Symlink(outside, receiptPath); err != nil {
			t.Skip("symlinks unavailable")
		}
		if err := Ensure(home); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(receiptPath)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("symlink receipt not replaced with regular file: %v %v", info, err)
		}
		gotOutside, err := os.ReadFile(outside)
		if err != nil || string(gotOutside) != `{"GeoIP.dat":{"file":"GeoIP.dat","size":1,"modTimeNano":1}}` {
			t.Fatalf("outside target modified: %q %v", gotOutside, err)
		}
	})
}

func BenchmarkGeodataEnsureWarm(b *testing.B) {
	b.Run("warm", func(b *testing.B) {
		home := b.TempDir()
		if err := Ensure(home); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if err := Ensure(home); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cold", func(b *testing.B) {
		home := b.TempDir()
		if err := Ensure(home); err != nil {
			b.Fatal(err)
		}
		receiptPath := filepath.Join(home, verifiedReceiptFile)
		b.ReportAllocs()
		for b.Loop() {
			_ = os.Remove(receiptPath)
			if err := Ensure(home); err != nil {
				b.Fatal(err)
			}
		}
	})
}
