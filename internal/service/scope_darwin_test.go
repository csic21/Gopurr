package service

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func testPlistBody(dataDir string) []byte {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(filepath.Join(dataDir, "runtime.yaml")))
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>/Library/Application Support/Gopurr/gopurr-core</string>
		<string>--core</string>
		<string>--config</string>
		<string>%s</string>
	</array>
</dict>
</plist>
`, Label, escaped.String()))
}

func TestForDataDirPlistMatchesAndInvalidates(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "data & <A>")
	dirB := filepath.Join(t.TempDir(), "data-B")
	plistPath := filepath.Join(t.TempDir(), Label+".plist")

	if forDataDirPlist(plistPath, dirA) {
		t.Fatal("missing plist returned true")
	}

	if err := os.WriteFile(plistPath, testPlistBody(dirA), 0o644); err != nil {
		t.Fatal(err)
	}
	if !forDataDirPlist(plistPath, dirA) {
		t.Fatal("matching plist with XML-escaped path returned false")
	}
	// Repeat call hits cache.
	if !forDataDirPlist(plistPath, dirA) {
		t.Fatal("cached matching plist returned false")
	}
	// Different dir must miss cache and return false.
	if forDataDirPlist(plistPath, dirB) {
		t.Fatal("non-matching dir returned true")
	}
	if !forDataDirPlist(plistPath, dirA) {
		t.Fatal("dirA returned false after dirB miss")
	}

	// Same file size with updated modTimeNano must invalidate cache.
	// Note: keep exact same byte length when replacing dirA with dirC.
	dirX := filepath.Join(filepath.Dir(dirA), "data & <X>")
	bodyX := testPlistBody(dirX)
	if len(bodyX) != len(testPlistBody(dirA)) {
		t.Fatalf("test setup expected equal lengths: %d vs %d", len(bodyX), len(testPlistBody(dirA)))
	}
	if err := os.WriteFile(plistPath, bodyX, 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(plistPath, future, future); err != nil {
		t.Fatal(err)
	}
	if forDataDirPlist(plistPath, dirA) {
		t.Fatal("stale true returned after equal-size overwrite + modTime change")
	}
	if !forDataDirPlist(plistPath, dirX) {
		t.Fatal("new dirX not detected after invalidation")
	}

	// Atomic rename replacement (new inode) must invalidate even with matching mtime.
	tmp := plistPath + ".tmp"
	if err := os.WriteFile(tmp, testPlistBody(dirB), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, future, future); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, plistPath); err != nil {
		t.Fatal(err)
	}
	if forDataDirPlist(plistPath, dirX) {
		t.Fatal("stale true returned after atomic replacement")
	}
	if !forDataDirPlist(plistPath, dirB) {
		t.Fatal("dirB not detected after atomic replacement")
	}

	// Removing plist must not return stale true.
	if err := os.Remove(plistPath); err != nil {
		t.Fatal(err)
	}
	if forDataDirPlist(plistPath, dirB) {
		t.Fatal("removed plist returned stale true")
	}

	// Directory at plistPath must return false cleanly.
	if err := os.Mkdir(plistPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if forDataDirPlist(plistPath, dirB) {
		t.Fatal("directory at plistPath returned true")
	}
}

func TestForDataDirUnreadableDoesNotCacheStaleTrue(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses chmod 0000")
	}
	dir := filepath.Join(t.TempDir(), "data")
	plistPath := filepath.Join(t.TempDir(), Label+".plist")
	if err := os.WriteFile(plistPath, testPlistBody(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	if !forDataDirPlist(plistPath, dir) {
		t.Fatal("readable plist returned false")
	}
	if err := os.Chmod(plistPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(plistPath, 0o644) })
	if forDataDirPlist(plistPath, dir) {
		t.Fatal("unreadable plist returned stale true")
	}
	if err := os.Chmod(plistPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if !forDataDirPlist(plistPath, dir) {
		t.Fatal("restored readable plist returned false")
	}
}

func TestForDataDirUsesPlistPath(t *testing.T) {
	old := plistDir
	plistDir = t.TempDir()
	defer func() { plistDir = old }()

	dir := filepath.Join(t.TempDir(), "app-data")
	if ForDataDir(dir) {
		t.Fatal("empty plistDir returned true")
	}
	if err := os.WriteFile(PlistPath(), testPlistBody(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	if !ForDataDir(dir) {
		t.Fatal("ForDataDir returned false for installed plist")
	}
}

func TestForDataDirPlistConcurrentRace(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")
	plistPath := filepath.Join(t.TempDir(), Label+".plist")
	if err := os.WriteFile(plistPath, testPlistBody(dirA), 0o644); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 50 {
				if id == 0 {
					if i%2 == 0 {
						_ = os.WriteFile(plistPath, testPlistBody(dirA), 0o644)
					} else {
						_ = os.WriteFile(plistPath, testPlistBody(dirB), 0o644)
					}
				} else {
					_ = forDataDirPlist(plistPath, dirA)
					_ = forDataDirPlist(plistPath, dirB)
				}
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkForDataDir(b *testing.B) {
	dir := filepath.Join(b.TempDir(), "data")
	plistPath := filepath.Join(b.TempDir(), Label+".plist")
	if err := os.WriteFile(plistPath, testPlistBody(dir), 0o644); err != nil {
		b.Fatal(err)
	}
	if !forDataDirPlist(plistPath, dir) {
		b.Fatal("expected match")
	}

	b.Run("CachedHit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !forDataDirPlist(plistPath, dir) {
				b.Fatal("expected cached match")
			}
		}
	})

	b.Run("UncachedRead", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			raw, err := os.ReadFile(plistPath)
			if err != nil {
				b.Fatal(err)
			}
			var path bytes.Buffer
			_ = xml.EscapeText(&path, []byte(filepath.Join(dir, "runtime.yaml")))
			if !bytes.Contains(raw, append([]byte("<string>"), append(path.Bytes(), []byte("</string>")...)...)) {
				b.Fatal("expected match")
			}
		}
	})
}
