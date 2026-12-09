package clipboard

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"testing"
	"time"
)

func TestCFHTMLRoundTrip(t *testing.T) {
	fragment := []byte(`<p>Hello <b>world</b> <a href="https://example.com">link</a></p>`)
	raw := buildCFHTML(fragment)
	got := extractCFHTMLFragment(raw)
	if string(got) != string(fragment) {
		t.Fatalf("CF_HTML round trip = %q, want %q (raw=%q)", got, fragment, raw)
	}
}

func TestSanitizeHTMLFlavorDropsUnusable(t *testing.T) {
	if sanitizeHTMLFlavor([]byte("<p>ok</p>")) == nil {
		t.Fatal("valid fragment dropped")
	}
	if sanitizeHTMLFlavor([]byte("<p>ok</p><script>alert(1)</script>")) != nil {
		t.Fatal("script fragment kept")
	}
	if sanitizeHTMLFlavor([]byte{0xff, 0xfe}) != nil {
		t.Fatal("invalid UTF-8 kept")
	}
	if sanitizeHTMLFlavor(make([]byte, MaxHTMLBytes+1)) != nil {
		t.Fatal("oversized fragment kept")
	}
	if sanitizeHTMLFlavor(nil) != nil {
		t.Fatal("empty fragment kept")
	}
}

func TestHTMLFlavorAndOriginalImagesEndToEnd(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	trC := hub.add("dev-C", "Android")
	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	sysC := &mockSysClipboard{autoWatch: false} // mobile caps: no HTML, no originals
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	svcC := New(t.TempDir(), trC, sysC, nil)
	defer svcC.Close()
	for _, s := range []*Service{svcA, svcB, svcC} {
		_ = s.SetEnabled(context.Background(), true, nil)
	}

	peekMobile := func() Payload {
		t.Helper()
		meta, active, has, err := svcC.PollIncoming(context.Background(), "", 3*time.Second)
		if err != nil || !active || !has {
			t.Fatalf("mobile poll: active=%v has=%v err=%v", active, has, err)
		}
		p, ok := svcC.PeekPending(meta.Token)
		if !ok {
			t.Fatal("mobile peek token expired")
		}
		defer svcC.DismissPending(meta.Token)
		return p
	}

	// HTML flavor reaches the desktop peer, plain text reaches mobile.
	html := []byte(`<p>Hello <b>world</b></p>`)
	if err := svcA.SendPayload(context.Background(), Payload{
		Kind: KindText, Data: []byte("Hello world"), HTML: append([]byte(nil), html...),
	}); err != nil {
		t.Fatal(err)
	}
	writes := sysB.waitWrites(t, 1, 3*time.Second)
	if string(writes[0].Data) != "Hello world" || string(writes[0].HTML) != string(html) {
		t.Fatalf("desktop write = text %q html %q", writes[0].Data, writes[0].HTML)
	}
	got := peekMobile()
	if string(got.Data) != "Hello world" || len(got.HTML) != 0 {
		t.Fatalf("mobile payload = text %q html %q, want text only", got.Data, got.HTML)
	}

	// JPEG keeps its original encoding to desktop, becomes PNG for mobile.
	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, sampleImage(24, 16), &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	wantJPEG := append([]byte(nil), jpegBuf.Bytes()...)
	if err := svcA.SendPayload(context.Background(), Payload{
		Kind: KindImage, MIME: MIMEJPEG, Data: append([]byte(nil), wantJPEG...),
	}); err != nil {
		t.Fatal(err)
	}
	writes = sysB.waitWrites(t, 2, 3*time.Second)
	if writes[1].MIME != MIMEJPEG || !bytes.Equal(writes[1].Data, wantJPEG) {
		t.Fatalf("desktop JPEG write mime=%q equal=%v", writes[1].MIME, bytes.Equal(writes[1].Data, wantJPEG))
	}
	got = peekMobile()
	if got.MIME != MIMEImage || !bytes.HasPrefix(got.Data, pngMagic[:]) {
		t.Fatalf("mobile image mime=%q pngMagic=%v", got.MIME, bytes.HasPrefix(got.Data, pngMagic[:]))
	}
	got.Zero()

	// Animated GIF keeps its encoding (and frames) to the desktop peer.
	one := solidPaletted(color.NRGBA{R: 255, A: 255})
	two := solidPaletted(color.NRGBA{G: 180, A: 255})
	var gifBuf bytes.Buffer
	if err := gif.EncodeAll(&gifBuf, &gif.GIF{Image: []*image.Paletted{one, two}, Delay: []int{5, 5}}); err != nil {
		t.Fatal(err)
	}
	wantGIF := append([]byte(nil), gifBuf.Bytes()...)
	if err := svcA.SendPayload(context.Background(), Payload{
		Kind: KindImage, MIME: MIMEGIF, Data: append([]byte(nil), wantGIF...),
	}); err != nil {
		t.Fatal(err)
	}
	writes = sysB.waitWrites(t, 3, 3*time.Second)
	if writes[2].MIME != MIMEGIF || !bytes.Equal(writes[2].Data, wantGIF) {
		t.Fatalf("desktop GIF write mime=%q equal=%v", writes[2].MIME, bytes.Equal(writes[2].Data, wantGIF))
	}
}
