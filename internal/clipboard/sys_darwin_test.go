//go:build darwin && !ios

package clipboard

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"golang.org/x/image/tiff"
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

func pasteboardTypesOrdered(t *testing.T, c *darwinClipboard) []string {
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
	if types == 0 {
		return nil
	}
	n := objc.Send[uint64](types, api.selCount)
	out := make([]string, 0, int(n))
	for i := uint64(0); i < n; i++ {
		if s := api.goString(types.Send(api.selObjectAtIndex, i)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func pasteboardTypeSet(t *testing.T, c *darwinClipboard) map[string]bool {
	t.Helper()
	list := pasteboardTypesOrdered(t, c)
	out := make(map[string]bool, len(list))
	for _, s := range list {
		out[s] = true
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

func assertNSImageDecodesPasteboard(t *testing.T, c *darwinClipboard, wantW, wantH int64) {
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
	clsNSImage := objc.GetClass("NSImage")
	if clsNSImage == 0 {
		t.Fatal("NSImage class unavailable")
	}
	selInitWithPB := objc.RegisterName("initWithPasteboard:")
	selIsValid := objc.RegisterName("isValid")
	selReps := objc.RegisterName("representations")
	selPixelsWide := objc.RegisterName("pixelsWide")
	selPixelsHigh := objc.RegisterName("pixelsHigh")

	img := objc.ID(clsNSImage).Send(api.selAlloc).Send(selInitWithPB, pb)
	if img == 0 {
		t.Fatal("NSImage initWithPasteboard: returned nil")
	}
	defer img.Send(api.selRelease)
	if !objc.Send[bool](img, selIsValid) {
		t.Fatal("NSImage decoded from pasteboard is not valid")
	}
	reps := img.Send(selReps)
	if reps == 0 || objc.Send[uint64](reps, api.selCount) == 0 {
		t.Fatal("NSImage has no image representations")
	}
	rep := reps.Send(api.selObjectAtIndex, uint64(0))
	gotW := objc.Send[int64](rep, selPixelsWide)
	gotH := objc.Send[int64](rep, selPixelsHigh)
	if gotW != wantW || gotH != wantH {
		t.Fatalf("NSImage rep dimensions = %dx%d, want %dx%d", gotW, gotH, wantW, wantH)
	}
}

func writeRawPasteboardItem(t *testing.T, c *darwinClipboard, stringsByUTI map[string]string, dataByUTI map[string][]byte) {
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
	item := objc.ID(api.clsPasteboardItem).Send(api.selNew)
	if item == 0 {
		t.Fatal("NSPasteboardItem alloc failed")
	}
	defer item.Send(api.selRelease)

	for uti, val := range stringsByUTI {
		nsType := api.nsString(uti)
		nsVal := api.nsString(val)
		ok := objc.Send[bool](item, api.selSetStringForType, nsVal, nsType)
		nsVal.Send(api.selRelease)
		nsType.Send(api.selRelease)
		if !ok {
			t.Fatalf("setString failed for %s", uti)
		}
	}
	for uti, val := range dataByUTI {
		nsType := api.nsString(uti)
		nsData := api.nsData(val)
		ok := objc.Send[bool](item, api.selSetDataForType, nsData, nsType)
		nsType.Send(api.selRelease)
		if !ok {
			t.Fatalf("setData failed for %s", uti)
		}
	}

	arr := objc.ID(api.clsNSArray).Send(api.selArrayWithObject, item)
	pb.Send(api.selClearContents)
	if !objc.Send[bool](pb, api.selWriteObjects, arr) {
		t.Fatal("writeObjects failed")
	}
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

	time.Sleep(350 * time.Millisecond)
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

func TestDarwinTextRoundTripAndSensitiveText(t *testing.T) {
	c := newTestDarwinClipboard(t)

	msg := "hello 跨设备剪贴板 🚀\nline 2"
	if err := c.Write(Payload{Kind: KindText, MIME: MIMEText, Data: []byte(msg)}); err != nil {
		t.Fatalf("Write text: %v", err)
	}
	got, err := c.Read()
	if err != nil {
		t.Fatalf("Read text: %v", err)
	}
	if got.Kind != KindText || string(got.Data) != msg {
		t.Fatalf("text round-trip mismatch: kind=%q data=%q", got.Kind, string(got.Data))
	}

	// Sensitive text must remain readable as plain text by paste targets,
	// carry ConcealedType + TransientType, and be rejected by Read() with ErrSensitive.
	secret := "remote-bearer-token-xyz-999"
	if err := c.writeSensitiveText(secret); err != nil {
		t.Fatalf("writeSensitiveText: %v", err)
	}
	types := pasteboardTypeSet(t, c)
	if !types["public.utf8-plain-text"] || !types["org.nspasteboard.ConcealedType"] || !types["org.nspasteboard.TransientType"] {
		t.Fatalf("sensitive write missing expected markers: %v", types)
	}
	api, err := loadDarwinPasteboard()
	if err != nil {
		t.Fatal(err)
	}
	rawText, err := c.readTextBytes(api, 0)
	if err != nil || string(rawText) != secret {
		t.Fatalf("sensitive text not readable by local apps: %q %v", string(rawText), err)
	}
	if _, err := c.Read(); err != ErrSensitive {
		t.Fatalf("Read() after writeSensitiveText = %v, want ErrSensitive", err)
	}
}

func TestDarwinImageFlavorsOrderingAndNSImageDecode(t *testing.T) {
	for name, src := range map[string]image.Image{
		"opaque": sampleImage(24, 18),
		"alpha":  sampleAlphaImage(20, 14),
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestDarwinClipboard(t)
			var pngBuf bytes.Buffer
			if err := png.Encode(&pngBuf, src); err != nil {
				t.Fatal(err)
			}
			if err := c.Write(Payload{Kind: KindImage, MIME: MIMEImage, Data: pngBuf.Bytes()}); err != nil {
				t.Fatalf("Write image: %v", err)
			}

			ordered := pasteboardTypesOrdered(t, c)
			pngIdx, tiffIdx := -1, -1
			for i, uti := range ordered {
				switch uti {
				case "public.png":
					pngIdx = i
				case "public.tiff":
					tiffIdx = i
				case "public.file-url", "public.utf8-plain-text":
					t.Fatalf("unexpected type %q alongside KindImage: %v", uti, ordered)
				}
			}
			if pngIdx < 0 || tiffIdx < 0 || pngIdx > tiffIdx {
				t.Fatalf("expected public.png before public.tiff, got %v", ordered)
			}

			w, h := int64(src.Bounds().Dx()), int64(src.Bounds().Dy())
			assertNSImageDecodesPasteboard(t, c, w, h)

			// Verify TIFF-only AppKit consumers also decode our EncodeTIFF output cleanly.
			api, err := loadDarwinPasteboard()
			if err != nil {
				t.Fatal(err)
			}
			tiffRaw, ok, _ := c.readUTIBytes(api, "public.tiff", MaxRawImageBytes, 0)
			if !ok || len(tiffRaw) == 0 {
				t.Fatal("missing public.tiff bytes on pasteboard")
			}
			cTIFFOnly := newTestDarwinClipboard(t)
			writeRawPasteboardItem(t, cTIFFOnly, nil, map[string][]byte{"public.tiff": tiffRaw})
			assertNSImageDecodesPasteboard(t, cTIFFOnly, w, h)
			gotTIFFOnly, err := cTIFFOnly.Read()
			if err != nil {
				t.Fatalf("Read TIFF-only pasteboard: %v", err)
			}
			if gotTIFFOnly.Kind != KindImage {
				t.Fatalf("TIFF-only Read kind = %q, want KindImage", gotTIFFOnly.Kind)
			}
			if name == "alpha" {
				decTIFF, err := png.Decode(bytes.NewReader(gotTIFFOnly.Data))
				if err != nil {
					t.Fatal(err)
				}
				tp0 := color.NRGBAModel.Convert(decTIFF.At(0, 0)).(color.NRGBA)
				tp1 := color.NRGBAModel.Convert(decTIFF.At(1, 0)).(color.NRGBA)
				if tp0.A != 0 || tp1.A != 128 {
					t.Fatalf("TIFF-only alpha not preserved: p0=%+v p1=%+v", tp0, tp1)
				}
			}

			// Read back via darwinClipboard.Read() and check pixel fidelity.
			got, err := c.Read()
			if err != nil {
				t.Fatalf("Read image: %v", err)
			}
			if got.Kind != KindImage || got.MIME != MIMEImage {
				t.Fatalf("unexpected Read kind/mime: %+v", got)
			}
			dec, err := png.Decode(bytes.NewReader(got.Data))
			if err != nil {
				t.Fatal(err)
			}
			if dec.Bounds() != src.Bounds() {
				t.Fatalf("bounds mismatch: got %v want %v", dec.Bounds(), src.Bounds())
			}
			if name == "alpha" {
				p0 := color.NRGBAModel.Convert(dec.At(0, 0)).(color.NRGBA)
				p1 := color.NRGBAModel.Convert(dec.At(1, 0)).(color.NRGBA)
				if p0.A != 0 || p1.A != 128 {
					t.Fatalf("alpha not preserved: p0=%+v p1=%+v", p0, p1)
				}
			}
		})
	}
}

func TestDarwinReadLargeUncompressedTIFFScreenshot(t *testing.T) {
	c := newTestDarwinClipboard(t)

	// 2200x1400 RGBA uncompressed TIFF ~= 12.3 MiB (> old 10 MiB cap), compresses to <100 KiB PNG.
	big := image.NewNRGBA(image.Rect(0, 0, 2200, 1400))
	for i := 0; i < len(big.Pix); i += 4 {
		big.Pix[i+0] = 40
		big.Pix[i+1] = 100
		big.Pix[i+2] = 180
		big.Pix[i+3] = 255
	}
	var tifBuf bytes.Buffer
	if err := tiff.Encode(&tifBuf, big, nil); err != nil {
		t.Fatal(err)
	}
	if tifBuf.Len() <= 10<<20 {
		t.Fatalf("expected raw TIFF > 10 MiB, got %d", tifBuf.Len())
	}

	writeRawPasteboardItem(t, c, nil, map[string][]byte{"public.tiff": tifBuf.Bytes()})

	got, err := c.Read()
	if err != nil {
		t.Fatalf("Read large uncompressed TIFF: %v", err)
	}
	if got.Kind != KindImage || got.MIME != MIMEImage {
		t.Fatalf("unexpected kind/mime: %s / %s", got.Kind, got.MIME)
	}
	cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil || fmtName != "png" || cfg.Width != 2200 || cfg.Height != 1400 {
		t.Fatalf("unexpected normalized screenshot: fmt=%s cfg=%+v err=%v", fmtName, cfg, err)
	}
}

func TestDarwinReadBrowserCopyImageRichTextGuardAndCorruptFallback(t *testing.T) {
	var tifBuf bytes.Buffer
	if err := tiff.Encode(&tifBuf, sampleImage(10, 8), nil); err != nil {
		t.Fatal(err)
	}

	// 1. Browser "Copy Image" puts TIFF + HTML + plain-text URL (no RTF) -> must read KindImage.
	cBrowser := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cBrowser,
		map[string]string{
			"public.utf8-plain-text": "https://example.com/cat.png",
			"public.html":            `<img src="https://example.com/cat.png">`,
		},
		map[string][]byte{
			"public.tiff": tifBuf.Bytes(),
		},
	)
	gotBrowser, err := cBrowser.Read()
	if err != nil {
		t.Fatalf("Read browser Copy Image: %v", err)
	}
	if gotBrowser.Kind != KindImage {
		t.Fatalf("browser Copy Image read as %q, want %q", gotBrowser.Kind, KindImage)
	}

	// 2. Word/Excel rich text puts RTF + plain text + TIFF preview -> must read KindText.
	cRich := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cRich,
		map[string]string{
			"public.utf8-plain-text": "Quarterly Report\t1234",
			"public.rtf":             `{\rtf1 Quarterly Report}`,
		},
		map[string][]byte{
			"public.tiff": tifBuf.Bytes(),
		},
	)
	gotRich, err := cRich.Read()
	if err != nil {
		t.Fatalf("Read rich text: %v", err)
	}
	if gotRich.Kind != KindText || string(gotRich.Data) != "Quarterly Report\t1234" {
		t.Fatalf("rich text read as kind=%q data=%q, want KindText", gotRich.Kind, string(gotRich.Data))
	}

	// 3. Corrupt public.png must fall through to valid public.tiff instead of aborting.
	cFallback := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cFallback, nil, map[string][]byte{
		"public.png":  []byte("not a valid png"),
		"public.tiff": tifBuf.Bytes(),
	})
	gotFallback, err := cFallback.Read()
	if err != nil {
		t.Fatalf("Read corrupt PNG fallback: %v", err)
	}
	if gotFallback.Kind != KindImage {
		t.Fatalf("corrupt PNG fallback read as %q, want KindImage", gotFallback.Kind)
	}
}

func TestDarwinReadWeChatPicFileFallbackToImage(t *testing.T) {
	var tifBuf bytes.Buffer
	if err := tiff.Encode(&tifBuf, sampleImage(12, 10), nil); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	// 1. WeChat MessageTemp .pic file-url + public.tiff -> must fall through to KindImage.
	picDir := filepath.Join(dir, "MessageTemp", "abc", "Image")
	if err := os.MkdirAll(picDir, 0o755); err != nil {
		t.Fatal(err)
	}
	picPath := filepath.Join(picDir, "deadbeef.pic")
	if err := os.WriteFile(picPath, []byte("opaque"), 0o600); err != nil {
		t.Fatal(err)
	}

	cPic := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cPic,
		map[string]string{"public.file-url": "file://" + picPath},
		map[string][]byte{"public.tiff": tifBuf.Bytes()},
	)
	gotPic, err := cPic.Read()
	if err != nil {
		t.Fatalf("Read WeChat .pic: %v", err)
	}
	if gotPic.Kind != KindImage {
		t.Fatalf("WeChat .pic read as %q, want KindImage", gotPic.Kind)
	}

	// 2. Missing temp file-url + public.tiff -> must fall through to KindImage.
	cMissing := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cMissing,
		map[string]string{"public.file-url": "file://" + filepath.Join(dir, "vanished.png")},
		map[string][]byte{"public.tiff": tifBuf.Bytes()},
	)
	gotMissing, err := cMissing.Read()
	if err != nil {
		t.Fatalf("Read missing file-url + TIFF: %v", err)
	}
	if gotMissing.Kind != KindImage {
		t.Fatalf("missing file-url + TIFF read as %q, want KindImage", gotMissing.Kind)
	}

	// 3. Non-decodable photo.png bytes + icon public.tiff -> must stay KindFile.
	//    A real PNG/JPEG is promoted by TestDarwinReadCopiedImageFileAsImageNotThumbnail.
	realPhoto := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(realPhoto, []byte("png-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	cFinder := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cFinder,
		map[string]string{"public.file-url": "file://" + realPhoto},
		map[string][]byte{"public.tiff": tifBuf.Bytes()},
	)
	gotFinder, err := cFinder.Read()
	if err != nil {
		t.Fatalf("Read Finder photo.png: %v", err)
	}
	if gotFinder.Kind != KindFile || gotFinder.FilePath != realPhoto {
		t.Fatalf("Finder photo.png read as %+v, want KindFile(%q)", gotFinder, realPhoto)
	}
}

func TestDarwinReadCopiedImageFileAsImageNotThumbnail(t *testing.T) {
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	photo := filepath.Join(dir, "vacation.png")
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sampleImage(6, 4)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(photo, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var thumb bytes.Buffer
	if err := tiff.Encode(&thumb, sampleImage(2, 2), nil); err != nil {
		t.Fatal(err)
	}

	c := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, c,
		map[string]string{"public.file-url": (&url.URL{Scheme: "file", Path: photo}).String()},
		map[string][]byte{"public.tiff": thumb.Bytes()},
	)
	got, err := c.Read()
	if err != nil {
		t.Fatalf("Read copied image file: %v", err)
	}
	if got.Kind != KindImage || got.MIME != MIMEImage {
		t.Fatalf("copied image file read as kind=%q mime=%q path=%q, want KindImage", got.Kind, got.MIME, got.FilePath)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil || format != "png" || cfg.Width != 6 || cfg.Height != 4 {
		t.Fatalf("pasted thumbnail or wrong image: format=%s cfg=%+v err=%v", format, cfg, err)
	}

	cWrite := newTestDarwinClipboard(t)
	if err := cWrite.Write(Payload{Kind: KindFile, MIME: MIMEFile, FilePath: photo}); err != nil {
		t.Fatalf("Write image file: %v", err)
	}
	gotWrite, err := cWrite.Read()
	if err != nil {
		t.Fatalf("Read written image file: %v", err)
	}
	if gotWrite.Kind != KindImage {
		t.Fatalf("NSURL image file read as %q, want KindImage", gotWrite.Kind)
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(gotWrite.Data))
	if err != nil || format != "png" || cfg.Width != 6 || cfg.Height != 4 {
		t.Fatalf("NSURL image file decoded as format=%s cfg=%+v err=%v", format, cfg, err)
	}
}

func TestDarwinReadUsesCopiedImageAndSkipsFile(t *testing.T) {
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	filePath := filepath.Join(dir, "企业微信截图.png")
	var fileBuf bytes.Buffer
	if err := png.Encode(&fileBuf, sampleImage(6, 4)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, fileBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var copied bytes.Buffer
	if err := png.Encode(&copied, sampleImage(12, 10)); err != nil {
		t.Fatal(err)
	}
	fileURL := map[string]string{"public.file-url": (&url.URL{Scheme: "file", Path: filePath}).String()}

	// The picture is already on the pasteboard. Its pixels win, and the file
	// (which may live in another app's container) is not opened.
	c := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, c, fileURL, map[string][]byte{"public.png": copied.Bytes()})
	got, err := c.Read()
	if err != nil {
		t.Fatalf("Read copied image: %v", err)
	}
	if got.Kind != KindImage || got.MIME != MIMEImage {
		t.Fatalf("copied image read as kind=%q mime=%q path=%q, want KindImage", got.Kind, got.MIME, got.FilePath)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(got.Data))
	if err != nil || format != "png" || cfg.Width != 12 || cfg.Height != 10 {
		t.Fatalf("used the file instead of the copied image: format=%s cfg=%+v err=%v", format, cfg, err)
	}

	// Same choice when the file itself cannot be read.
	if err := os.Chmod(filePath, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filePath, 0o600) })
	if f, openErr := os.Open(filePath); openErr == nil {
		f.Close()
		t.Fatal("chmod 000 file is still readable; cannot test the permission path")
	}
	cDenied := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cDenied, fileURL, map[string][]byte{"public.png": copied.Bytes()})
	gotDenied, err := cDenied.Read()
	if err != nil {
		t.Fatalf("Read denied file with copied image: %v", err)
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(gotDenied.Data))
	if gotDenied.Kind != KindImage || err != nil || format != "png" || cfg.Width != 12 || cfg.Height != 10 {
		t.Fatalf("denied file with copied image: kind=%s format=%s cfg=%+v err=%v", gotDenied.Kind, format, cfg, err)
	}

	// A TIFF-only thumbnail still prefers the file when the file is readable.
	// When the file is blocked, the thumbnail is better than skipping the copy.
	var thumb bytes.Buffer
	if err := tiff.Encode(&thumb, sampleImage(3, 3), nil); err != nil {
		t.Fatal(err)
	}
	cThumb := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cThumb, fileURL, map[string][]byte{"public.tiff": thumb.Bytes()})
	gotThumb, err := cThumb.Read()
	if err != nil {
		t.Fatalf("Read denied file with thumbnail: %v", err)
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(gotThumb.Data))
	if gotThumb.Kind != KindImage || err != nil || format != "png" || cfg.Width != 3 || cfg.Height != 3 {
		t.Fatalf("denied file with thumbnail: kind=%s format=%s cfg=%+v err=%v", gotThumb.Kind, format, cfg, err)
	}
}

func TestDarwinFileMultiFileDirectoryZeroByteAndAntiEcho(t *testing.T) {
	c := newTestDarwinClipboard(t)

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
	time.Sleep(50 * time.Millisecond)

	dir := t.TempDir()
	// Resolve any /var -> /private/var symlink so paths match NSURL.filePathURL.path.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	pdfPath := filepath.Join(dir, "测试 报告 (1).pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\nhello gopurr\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "folder 资料")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "inside.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sampleImage(8, 8)); err != nil {
		t.Fatal(err)
	}

	// Seed text and image first to ensure clearContents strips stale types.
	if err := c.Write(Payload{Kind: KindText, MIME: MIMEText, Data: []byte("stale text")}); err != nil {
		t.Fatalf("Write text: %v", err)
	}
	if err := c.Write(Payload{Kind: KindImage, MIME: MIMEImage, Data: pngBuf.Bytes()}); err != nil {
		t.Fatalf("Write image: %v", err)
	}

	// 1. Single file round-trip.
	if err := c.Write(Payload{Kind: KindFile, MIME: "application/pdf", FilePath: pdfPath}); err != nil {
		t.Fatalf("Write single file: %v", err)
	}
	types := pasteboardTypeSet(t, c)
	if !types["public.file-url"] || !types["NSFilenamesPboardType"] {
		t.Fatalf("expected public.file-url and NSFilenamesPboardType, got %v", types)
	}
	if types["public.utf8-plain-text"] || types["public.png"] {
		t.Fatalf("unexpected stale types alongside file URL: %v", types)
	}
	if urls := readPasteboardNSURLPaths(t, c); !reflect.DeepEqual(urls, []string{pdfPath}) {
		t.Fatalf("NSURL paths = %v, want [%q]", urls, pdfPath)
	}
	gotSingle, err := c.Read()
	if err != nil {
		t.Fatalf("Read single file: %v", err)
	}
	if gotSingle.Kind != KindFile || gotSingle.FilePath != pdfPath || !reflect.DeepEqual(gotSingle.Paths(), []string{pdfPath}) {
		t.Fatalf("single file Read mismatch: %+v", gotSingle)
	}

	// 2. Multi-file + directory + 0-byte file round-trip.
	multiPaths := []string{pdfPath, emptyPath, subDir}
	if err := c.Write(Payload{Kind: KindFile, MIME: MIMEFile, FilePaths: multiPaths}); err != nil {
		t.Fatalf("Write multi-file/dir: %v", err)
	}
	types = pasteboardTypeSet(t, c)
	if !types["public.file-url"] || !types["NSFilenamesPboardType"] {
		t.Fatalf("multi-file missing expected types: %v", types)
	}
	if urls := readPasteboardNSURLPaths(t, c); !reflect.DeepEqual(urls, multiPaths) {
		t.Fatalf("multi-file NSURL paths = %v, want %v", urls, multiPaths)
	}
	gotMulti, err := c.Read()
	if err != nil {
		t.Fatalf("Read multi-file/dir: %v", err)
	}
	if gotMulti.Kind != KindFile || gotMulti.FilePath != pdfPath || !reflect.DeepEqual(gotMulti.Paths(), multiPaths) {
		t.Fatalf("multi-file Read mismatch: %+v (want %v)", gotMulti, multiPaths)
	}

	// 2b. Legacy NSFilenamesPboardType-only fallback read (without public.file-url).
	cLegacy := newTestDarwinClipboard(t)
	func() {
		api, err := loadDarwinPasteboard()
		if err != nil {
			t.Fatal(err)
		}
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := api.poolPush()
		defer api.poolPop(pool)
		pb := cLegacy.pasteboard(api)
		nsNamesType := api.nsString("NSFilenamesPboardType")
		defer nsNamesType.Send(api.selRelease)
		arr := objc.ID(api.clsNSMutableArray).Send(api.selArrayWithCapacity, uint64(2))
		for _, fp := range []string{pdfPath, subDir} {
			ns := api.nsString(fp)
			arr.Send(api.selAddObject, ns)
			ns.Send(api.selRelease)
		}
		typesArr := objc.ID(api.clsNSArray).Send(api.selArrayWithObject, nsNamesType)
		selDeclare := objc.RegisterName("declareTypes:owner:")
		selSetPlist := objc.RegisterName("setPropertyList:forType:")
		pb.Send(selDeclare, typesArr, objc.ID(0))
		if !objc.Send[bool](pb, selSetPlist, arr, nsNamesType) {
			t.Fatal("setPropertyList NSFilenamesPboardType failed")
		}
	}()
	gotLegacy, err := cLegacy.Read()
	if err != nil {
		t.Fatalf("Read legacy NSFilenamesPboardType: %v", err)
	}
	if gotLegacy.Kind != KindFile || !reflect.DeepEqual(gotLegacy.Paths(), []string{pdfPath, subDir}) {
		t.Fatalf("legacy NSFilenamesPboardType mismatch: %+v", gotLegacy)
	}

	// Wait > 1 watch poll interval; own writes must have triggered ZERO echo events.
	time.Sleep(350 * time.Millisecond)
	if n := watchEvents.Load(); n != 0 {
		t.Fatalf("Watch fired %d echo events for own pasteboard writes", n)
	}

	// 3. External write (bypassing c.Write) MUST trigger Watch callback.
	writeRawPasteboardItem(t, c, map[string]string{"public.utf8-plain-text": "external copy"}, nil)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if watchEvents.Load() > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if watchEvents.Load() == 0 {
		t.Fatal("Watch did not detect external pasteboard change")
	}
}

func TestDarwinReadGenerationMismatchAbortsSensitiveTOCTOU(t *testing.T) {
	api, err := loadDarwinPasteboard()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct helper generation mismatch check for both text and image reads.
	cDirect := newTestDarwinClipboard(t)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sampleImage(8, 8)); err != nil {
		t.Fatal(err)
	}
	if err := cDirect.Write(Payload{Kind: KindImage, MIME: MIMEImage, Data: pngBuf.Bytes()}); err != nil {
		t.Fatalf("Write image: %v", err)
	}
	cDirect.mu.Lock()
	staleImgCount := cDirect.readChangeCountLocked(api)
	cDirect.mu.Unlock()
	if err := cDirect.writeSensitiveText("direct-secret-1"); err != nil {
		t.Fatalf("writeSensitiveText: %v", err)
	}
	if raw, ok, changed := cDirect.readUTIBytes(api, "public.png", MaxRawImageBytes, staleImgCount); !changed || ok || len(raw) != 0 {
		t.Fatalf("expected changed=true on stale image count, got ok=%v changed=%v len=%d", ok, changed, len(raw))
	}
	if data, err := cDirect.readTextBytes(api, staleImgCount); err != ErrEmpty || len(data) != 0 {
		t.Fatalf("expected ErrEmpty on stale text count, got data=%q err=%v", string(data), err)
	}

	// 2. End-to-end Read() TOCTOU on plain text: secret written right after Step 1
	// sensitivity check must abort Read() with ErrEmpty and never leak plaintext.
	cTextTOCTOU := newTestDarwinClipboard(t)
	if err := cTextTOCTOU.Write(Payload{Kind: KindText, MIME: MIMEText, Data: []byte("public text")}); err != nil {
		t.Fatalf("Write initial text: %v", err)
	}
	cTextTOCTOU.afterStep1 = func() {
		if err := cTextTOCTOU.writeSensitiveText("top-secret-password"); err != nil {
			t.Errorf("writeSensitiveText in hook: %v", err)
		}
	}
	if got, err := cTextTOCTOU.Read(); err != ErrEmpty || len(got.Data) != 0 {
		t.Fatalf("text TOCTOU expected ErrEmpty, got payload=%+v err=%v", got, err)
	}

	// 3. End-to-end Read() TOCTOU on image->text fallback: initial pasteboard has
	// corrupt public.png + plain text; secret written after Step 1 must abort in
	// Step 3 on generation mismatch instead of continuing into Step 4.
	cImgTOCTOU := newTestDarwinClipboard(t)
	writeRawPasteboardItem(t, cImgTOCTOU,
		map[string]string{"public.utf8-plain-text": "fallback text"},
		map[string][]byte{"public.png": []byte("corrupt png")},
	)
	cImgTOCTOU.afterStep1 = func() {
		if err := cImgTOCTOU.writeSensitiveText("top-secret-token"); err != nil {
			t.Errorf("writeSensitiveText in hook: %v", err)
		}
	}
	if got, err := cImgTOCTOU.Read(); err != ErrEmpty || len(got.Data) != 0 {
		t.Fatalf("image->text TOCTOU expected ErrEmpty, got payload=%+v err=%v", got, err)
	}
}
