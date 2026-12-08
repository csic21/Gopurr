package clipboard

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestStagingCacheAtomicWriteLRUPinTTLPurgeAndEchoPath(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	baseDir := t.TempDir()
	// Seed legacy dirs to verify startup cleanup removes them.
	_ = os.MkdirAll(filepath.Join(baseDir, "clip-stage", "old"), 0o700)
	_ = os.MkdirAll(filepath.Join(baseDir, "clip-offer", "old"), 0o700)

	cache := newStagingCache(baseDir, nowFn)
	cache.maxItems = 3
	cache.maxBytes = 100
	cache.ttl = 5 * time.Minute
	defer cache.Close()

	if _, err := os.Stat(filepath.Join(baseDir, "clip-stage")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected legacy clip-stage cleaned on startup")
	}
	if _, err := os.Stat(filepath.Join(baseDir, "clip-offer")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected legacy clip-offer cleaned on startup")
	}

	// 1. Atomic write failure leaves zero .part or target files
	stageFail, err := cache.BeginRecv("item-fail")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cache.WriteAtomicFile(stageFail, "broken.bin", func(w io.Writer) error {
		_, _ = w.Write([]byte("partial"))
		return errors.New("boom")
	}); err == nil {
		t.Fatal("expected atomic write failure")
	}
	entries, _ := os.ReadDir(stageFail)
	if len(entries) != 0 {
		t.Fatalf("expected zero leftovers after failed atomic write, got %v", entries)
	}
	cache.AbortRecv(stageFail)

	// 2. Commit item-1, pin it, verify IsReceivedPath (including symlinked /var on macOS)
	commitOne := func(id, peer, name string, payload []byte) string {
		sd, err := cache.BeginRecv(id)
		if err != nil {
			t.Fatal(err)
		}
		fp, err := cache.WriteAtomicFile(sd, name, func(w io.Writer) error {
			_, err := w.Write(payload)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cache.CommitRecv(id, peer, sd, []string{fp}, int64(len(payload))); err != nil {
			t.Fatal(err)
		}
		return fp
	}

	p1 := commitOne("item-1", "peer-A", "a.bin", bytes.Repeat([]byte("1"), 40))
	if !cache.IsReceivedPath(p1) {
		t.Fatalf("expected IsReceivedPath(%q) == true", p1)
	}
	if resolved, err := filepath.EvalSymlinks(p1); err == nil && !cache.IsReceivedPath(resolved) {
		t.Fatalf("expected IsReceivedPath(%q) == true for symlink-resolved path", resolved)
	}
	if cache.IsReceivedPath(filepath.Join(baseDir, "other.txt")) {
		t.Fatal("non-cache path falsely identified as received path")
	}

	// Pin item-1 so LRU eviction cannot delete it while in use!
	_, _, release1, ok := cache.Pin("item-1")
	if !ok {
		t.Fatal("expected Pin(item-1) to succeed")
	}

	// 3. Commit item-2 (40B) and item-3 (40B) -> total 120B > maxBytes(100B)
	// Evicts item-1 logically, but because item-1 is pinned, p1 MUST remain readable!
	advance(time.Second)
	p2 := commitOne("item-2", "peer-A", "b.bin", bytes.Repeat([]byte("2"), 40))
	advance(time.Second)
	p3 := commitOne("item-3", "peer-B", "c.bin", bytes.Repeat([]byte("3"), 40))

	if _, err := os.Stat(p1); err != nil {
		t.Fatalf("pinned item-1 was unlinked during LRU eviction: %v", err)
	}
	if _, err := os.Stat(p2); err != nil {
		t.Fatalf("item-2 should remain cached: %v", err)
	}
	if _, err := os.Stat(p3); err != nil {
		t.Fatalf("item-3 should remain cached: %v", err)
	}

	// Releasing pin on evicted item-1 deletes it promptly
	release1()
	if _, err := os.Stat(p1); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected evicted item-1 to be removed after unpin")
	}

	// 4. PurgePeer removes only matching peer's files
	cache.PurgePeer("peer-A")
	if _, err := os.Stat(p2); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected peer-A file removed on PurgePeer")
	}
	if _, err := os.Stat(p3); err != nil {
		t.Fatalf("peer-B file should survive PurgePeer(peer-A): %v", err)
	}

	// 5. TTL sweep removes expired entries
	advance(6 * time.Minute)
	cache.SweepExpired()
	if _, err := os.Stat(p3); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected expired item-3 removed on TTL sweep")
	}

	// 6. Send snapshot lives inside <baseDir>/clip-cache/send and cleans up on Close
	srcPath := filepath.Join(t.TempDir(), "snap.png")
	_ = os.WriteFile(srcPath, []byte("snapshot-bytes"), 0o600)
	m, err := ValidateLocalFiles([]string{srcPath})
	if err != nil {
		t.Fatal(err)
	}
	snapDir, snapSources, err := cache.SnapshotSendManifest("offer-1", m)
	if err != nil || len(snapSources) != 1 {
		t.Fatalf("SnapshotSendManifest failed: %v %v", snapSources, err)
	}
	if !pathWithinDir(snapDir, filepath.Join(baseDir, "clip-cache", "send")) {
		t.Fatalf("send snapshot escaped app clip-cache/send: %q", snapDir)
	}
	cache.Close()
	if _, err := os.Stat(filepath.Join(baseDir, "clip-cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected clip-cache completely removed on Close")
	}
}

func TestStagingCacheKeepPriorItemsAcrossNewerCopies(t *testing.T) {
	cache := newStagingCache(t.TempDir(), time.Now)
	defer cache.Close()

	var paths []string
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("item-%d", i)
		sd, err := cache.BeginRecv(id)
		if err != nil {
			t.Fatal(err)
		}
		fp, err := cache.WriteAtomicFile(sd, fmt.Sprintf("file-%d.png", i), func(w io.Writer) error {
			_, err := w.Write([]byte("png-content"))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cache.CommitRecv(id, "peer-1", sd, []string{fp}, 11); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, fp)
	}
	// All 6 items (<= CacheMaxItems=16) MUST still exist on disk simultaneously.
	for i, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("prior staged file #%d (%s) was deleted prematurely: %v", i, p, err)
		}
	}
}

func TestStagingCacheRepeatedAndCollidingItemIDsNeverSelfDeleteOrGoNegative(t *testing.T) {
	cache := newStagingCache(t.TempDir(), time.Now)
	defer cache.Close()

	writeAndCommit := func(itemID, fileName string, body []byte) (stageDir, filePath string) {
		sd, err := cache.BeginRecv(itemID)
		if err != nil {
			t.Fatal(err)
		}
		fp, err := cache.WriteAtomicFile(sd, fileName, func(w io.Writer) error {
			_, err := w.Write(body)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cache.CommitRecv(itemID, "peer-A", sd, []string{fp}, int64(len(body))); err != nil {
			t.Fatal(err)
		}
		return sd, fp
	}

	// 1. Commit "foo" and pin it; colliding BeginRecv("../foo") must get a distinct dir,
	// and aborting it must NOT destroy the pinned first item.
	sd1, fp1 := writeAndCommit("foo", "v1.bin", bytes.Repeat([]byte("A"), 50))
	_, _, release1, ok := cache.Pin("foo")
	if !ok {
		t.Fatal("expected Pin(foo) to succeed")
	}

	sdCollide, err := cache.BeginRecv("../foo")
	if err != nil {
		t.Fatal(err)
	}
	if sdCollide == sd1 {
		t.Fatalf("colliding BeginRecv reused active dir %q", sd1)
	}
	cache.AbortRecv(sdCollide)
	if data, err := os.ReadFile(fp1); err != nil || len(data) != 50 {
		t.Fatalf("aborting colliding BeginRecv damaged pinned item: err=%v len=%d", err, len(data))
	}

	// 2. Remove pinned "foo" (entry stays alive until unpin), then re-commit "foo"
	// with new bytes; recvBytes must NEVER double-subtract or go negative, and the
	// newly committed dir must NOT self-delete.
	cache.Remove("foo")
	sd2, fp2 := writeAndCommit("foo", "v2.bin", bytes.Repeat([]byte("B"), 30))
	if sd2 == sd1 {
		t.Fatalf("repeated CommitRecv reused dir %q", sd1)
	}
	if data, err := os.ReadFile(fp2); err != nil || string(data) != string(bytes.Repeat([]byte("B"), 30)) {
		t.Fatalf("re-committed item was self-deleted or corrupted: err=%v len=%d", err, len(data))
	}
	// Replace unpinned "foo" with v3 -> v2 deleted, v3 intact!
	sd3, fp3 := writeAndCommit("foo", "v3.bin", bytes.Repeat([]byte("C"), 20))
	if sd3 == sd2 {
		t.Fatalf("v3 reused v2 dir %q", sd2)
	}
	if _, err := os.Stat(fp2); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected superseded unpinned v2 dir to be cleaned up")
	}
	if data, err := os.ReadFile(fp3); err != nil || len(data) != 20 {
		t.Fatalf("v3 was self-deleted on same-ID commit: err=%v len=%d", err, len(data))
	}

	cache.mu.Lock()
	gotBytes := cache.recvBytes
	cache.mu.Unlock()
	if gotBytes != 20 {
		t.Fatalf("expected recvBytes == 20, got %d", gotBytes)
	}

	// Unpinning old v1 deletes only sd1 and leaves v3 + recvBytes intact.
	release1()
	if _, err := os.Stat(fp1); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected removed v1 cleaned up after release1")
	}
	if _, err := os.Stat(fp3); err != nil {
		t.Fatalf("release1 unexpectedly removed v3: %v", err)
	}
	cache.mu.Lock()
	gotBytes = cache.recvBytes
	cache.mu.Unlock()
	if gotBytes != 20 {
		t.Fatalf("expected recvBytes == 20 after release1, got %d", gotBytes)
	}
}
