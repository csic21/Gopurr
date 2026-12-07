//go:build darwin && !ios

package clipboard

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

func processCPU() time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0
	}
	return time.Duration(usage.Utime.Nano()) + time.Duration(usage.Stime.Nano())
}

func newTestDarwinClipboard(t *testing.T) *darwinClipboard {
	t.Helper()
	name := fmt.Sprintf("gopurr.clipboard.test.%d.%d", os.Getpid(), time.Now().UnixNano())
	c := &darwinClipboard{pasteboardName: name}
	t.Cleanup(func() {
		c.ClearDeferredFile()
		api, err := loadDarwinPasteboard()
		if err != nil {
			return
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := api.poolPush()
		defer api.poolPop(pool)
		if pb := c.pasteboard(api); pb != 0 {
			pb.Send(objc.RegisterName("releaseGlobally"))
		}
	})
	return c
}

func pasteboardTypeSet(t *testing.T, c *darwinClipboard) map[string]bool {
	t.Helper()
	api, err := loadDarwinPasteboard()
	if err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := api.poolPush()
	defer api.poolPop(pool)

	pb := c.pasteboard(api)
	if pb == 0 {
		t.Fatal("pasteboard unavailable")
	}
	types := pb.Send(api.selTypes)
	out := map[string]bool{}
	if types == 0 {
		return out
	}
	n := objc.Send[uint64](types, api.selCount)
	for i := uint64(0); i < n; i++ {
		s := api.goString(types.Send(api.selObjectAtIndex, i))
		if s != "" {
			out[s] = true
		}
	}
	return out
}

func readPasteboardNSURLPaths(t *testing.T, c *darwinClipboard) []string {
	t.Helper()
	api, err := loadDarwinPasteboard()
	if err != nil {
		t.Fatal(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := api.poolPush()
	defer api.poolPop(pool)

	pb := c.pasteboard(api)
	if pb == 0 {
		t.Fatal("pasteboard unavailable")
	}
	classes := objc.ID(api.clsNSArray).Send(api.selArrayWithObject, objc.ID(api.clsNSURL))
	selReadObjects := objc.RegisterName("readObjectsForClasses:options:")
	objs := pb.Send(selReadObjects, classes, objc.ID(0))
	if objs == 0 {
		return nil
	}
	n := objc.Send[uint64](objs, api.selCount)
	paths := make([]string, 0, int(n))
	for i := uint64(0); i < n; i++ {
		u := objs.Send(api.selObjectAtIndex, i)
		if u == 0 {
			continue
		}
		if fu := u.Send(api.selFilePathURL); fu != 0 {
			u = fu
		}
		if p := api.goString(u.Send(api.selPath)); p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

func TestDarwinWatchSleeps(t *testing.T) {
	sys := newTestDarwinClipboard(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sys.Watch(ctx, func() {})
	}()

	time.Sleep(400 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("Watch returned before cancel")
	default:
	}

	start := processCPU()
	time.Sleep(600 * time.Millisecond)
	used := processCPU() - start

	select {
	case <-done:
		t.Fatal("Watch returned before cancel")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Watch did not return after cancel")
	}
	if used > 200*time.Millisecond {
		t.Fatalf("clipboard watch used %s of CPU during 600ms", used)
	}
}

func TestDarwinWriteKindFileAndDeferredProviderOnPrivatePasteboard(t *testing.T) {
	c := newTestDarwinClipboard(t)

	// Start Watch on the private pasteboard to verify deferred dispatch and
	// anti-echo changeCount handling without touching generalPasteboard.
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()
	var watchEvents atomic.Int32
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		c.Watch(watchCtx, func() {
			watchEvents.Add(1)
		})
	}()
	defer func() {
		watchCancel()
		<-watchDone
	}()
	// Let Watch initialize lastCount and watchActive.
	time.Sleep(50 * time.Millisecond)

	dir := t.TempDir()
	fileName := "测试 报告 (1).pdf"
	filePath := filepath.Join(dir, fileName)
	if err := os.WriteFile(filePath, []byte("%PDF-1.4\nhello gopurr\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sampleImage(8, 8)); err != nil {
		t.Fatal(err)
	}

	// Seed previous text, then previous image, before writing file.
	if err := c.Write(Payload{Kind: KindText, MIME: MIMEText, Data: []byte("stale text")}); err != nil {
		t.Fatalf("Write text: %v", err)
	}
	if err := c.Write(Payload{Kind: KindImage, MIME: MIMEImage, Data: pngBuf.Bytes()}); err != nil {
		t.Fatalf("Write image: %v", err)
	}

	if err := c.Write(Payload{
		Kind:     KindFile,
		MIME:     "application/pdf",
		FilePath: filePath,
		FileName: fileName,
	}); err != nil {
		t.Fatalf("Write KindFile: %v", err)
	}

	types := pasteboardTypeSet(t, c)
	if !types["public.file-url"] {
		t.Fatalf("expected public.file-url in pasteboard types, got %v", types)
	}
	if !types["NSFilenamesPboardType"] {
		t.Fatalf("expected NSFilenamesPboardType in pasteboard types, got %v", types)
	}
	if types["public.utf8-plain-text"] {
		t.Fatalf("unexpected public.utf8-plain-text alongside file URL: %v", types)
	}
	if types["public.png"] {
		t.Fatalf("unexpected public.png alongside file URL: %v", types)
	}

	urls := readPasteboardNSURLPaths(t, c)
	if len(urls) != 1 || urls[0] != filePath {
		t.Fatalf("readObjectsForClasses:@[NSURL] = %v, want [%q]", urls, filePath)
	}

	got, err := c.Read()
	if err != nil {
		t.Fatalf("Read KindFile: %v", err)
	}
	if got.Kind != KindFile || got.FilePath != filePath || got.FileName != fileName {
		t.Fatalf("Read round-trip mismatch: %+v (want path=%q name=%q)", got, filePath, fileName)
	}

	// Now test WriteDeferredFile clears prior image/text and resolves via NSURL and Read.
	for _, seed := range []Payload{
		{Kind: KindText, MIME: MIMEText, Data: []byte("old text before deferred")},
		{Kind: KindImage, MIME: MIMEImage, Data: pngBuf.Bytes()},
	} {
		if err := c.Write(seed); err != nil {
			t.Fatalf("Write seed %s: %v", seed.Kind, err)
		}
		var fetchCalls atomic.Int32
		meta := PendingIncoming{Token: "tok-1", Kind: KindFile, FileName: fileName, Size: 22}
		if err := c.WriteDeferredFile(meta, func(context.Context) (string, error) {
			fetchCalls.Add(1)
			return filePath, nil
		}); err != nil {
			t.Fatalf("WriteDeferredFile after %s: %v", seed.Kind, err)
		}
		if fetchCalls.Load() != 0 {
			t.Fatalf("fetch invoked eagerly (%d) before paste", fetchCalls.Load())
		}
		defTypes := pasteboardTypeSet(t, c)
		if !defTypes["public.file-url"] {
			t.Fatalf("deferred write missing public.file-url: %v", defTypes)
		}
		if defTypes["public.utf8-plain-text"] || defTypes["public.png"] {
			t.Fatalf("deferred write did not clear prior types: %v", defTypes)
		}
		defURLs := readPasteboardNSURLPaths(t, c)
		if len(defURLs) != 1 || defURLs[0] != filePath {
			t.Fatalf("deferred readObjectsForClasses:@[NSURL] = %v, want [%q]", defURLs, filePath)
		}
		if fetchCalls.Load() < 1 {
			t.Fatal("expected deferred fetch callback to be invoked on pasteboard read")
		}
		gotDef, err := c.Read()
		if err != nil {
			t.Fatalf("Read after deferred write: %v", err)
		}
		if gotDef.Kind != KindFile || gotDef.FilePath != filePath || gotDef.FileName != fileName {
			t.Fatalf("Read after deferred mismatch: %+v", gotDef)
		}
	}

	// Repeated WriteDeferredFile + ClearDeferredFile cycles must clean darwinProviders cleanly
	// and ClearDeferredFile must prevent fetch from running on subsequent reads.
	var clearedFetchCalls atomic.Int32
	for i := 0; i < 10; i++ {
		if err := c.WriteDeferredFile(PendingIncoming{Token: fmt.Sprintf("rep-%d", i), Kind: KindFile, FileName: fileName}, func(context.Context) (string, error) {
			clearedFetchCalls.Add(1)
			return filePath, nil
		}); err != nil {
			t.Fatalf("repeat WriteDeferredFile #%d: %v", i, err)
		}
		c.ClearDeferredFile()
	}
	if _, err := c.Read(); err == nil {
		t.Fatal("expected Read after ClearDeferredFile to fail instead of resolving cleared provider")
	}
	if clearedFetchCalls.Load() != 0 {
		t.Fatalf("expected cleared deferred provider not to invoke fetch, got %d", clearedFetchCalls.Load())
	}
	darwinProviderMu.Lock()
	remaining := len(darwinProviders)
	darwinProviderMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected 0 remaining darwinProviders after ClearDeferredFile, got %d", remaining)
	}
	if watchEvents.Load() != 0 {
		t.Fatalf("Watch fired %d echo events for own pasteboard writes", watchEvents.Load())
	}
}
