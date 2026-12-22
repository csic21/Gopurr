package clipboard

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func TestImagePayloadFromBytesKeepsStaticGIFAndSkipsAnimation(t *testing.T) {
	one := solidPaletted(color.NRGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{Image: []*image.Paletted{one}, Delay: []int{1}}); err != nil {
		t.Fatal(err)
	}
	wantGIF := append([]byte(nil), buf.Bytes()...)
	payload, ok := imagePayloadFromBytes(append([]byte(nil), buf.Bytes()...))
	if !ok || payload.Kind != KindImage || payload.MIME != MIMEGIF || !bytes.Equal(payload.Data, wantGIF) {
		t.Fatalf("static GIF should paste as a preserved GIF image, ok=%v payload=%+v", ok, payload)
	}

	buf.Reset()
	anim := &gif.GIF{
		Image: []*image.Paletted{one, solidPaletted(color.NRGBA{G: 180, A: 255})},
		Delay: []int{1, 1},
	}
	if err := gif.EncodeAll(&buf, anim); err != nil {
		t.Fatal(err)
	}
	if _, ok := imagePayloadFromBytes(append([]byte(nil), buf.Bytes()...)); ok {
		t.Fatal("animated GIF must stay a file so its frames are preserved")
	}
}

func solidPaletted(c color.Color) *image.Paletted {
	pal := color.Palette{color.Black, c}
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
	for i := range img.Pix {
		img.Pix[i] = 1
	}
	return img
}

func sampleImage(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 13), G: uint8(y * 29), B: 180, A: 255})
		}
	}
	return img
}

func sampleAlphaImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var a uint8
			switch (x + y) % 3 {
			case 0:
				a = 0
			case 1:
				a = 128
			default:
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(40 + x*10), G: uint8(60 + y*12), B: 200, A: a})
		}
	}
	return img
}

func makePNGChunk(typ string, data []byte) []byte {
	out := make([]byte, 12+len(data))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(data)))
	copy(out[4:8], typ)
	copy(out[8:8+len(data)], data)
	binary.BigEndian.PutUint32(out[8+len(data):], crc32.ChecksumIEEE(out[4:8+len(data)]))
	return out
}

// makeMinimalWebP builds a valid 1x1 lossless VP8L WebP image with exact RGBA pixel.
func makeMinimalWebP(r, g, b, a uint8) []byte {
	var bitBuf uint64
	var bitPos uint
	var stream []byte
	putBits := func(val uint32, n uint) {
		bitBuf |= uint64(val) << bitPos
		bitPos += n
		for bitPos >= 8 {
			stream = append(stream, byte(bitBuf))
			bitBuf >>= 8
			bitPos -= 8
		}
	}
	// No transforms, no color cache, no meta prefix codes.
	putBits(0, 1)
	putBits(0, 1)
	putBits(0, 1)
	// Simple 1-symbol 8-bit prefix codes: green, red, blue, alpha.
	for _, sym := range []uint8{g, r, b, a} {
		putBits(1, 1) // simple code
		putBits(0, 1) // num_symbols - 1 = 0
		putBits(1, 1) // is_first_8bits = 1
		putBits(uint32(sym), 8)
	}
	// Distance prefix code: simple 1-symbol 1-bit code = 0.
	putBits(1, 1)
	putBits(0, 1)
	putBits(0, 1)
	putBits(0, 1)
	if bitPos > 0 {
		stream = append(stream, byte(bitBuf))
	}

	vp8l := make([]byte, 5+len(stream))
	vp8l[0] = 0x2f // VP8L signature
	// width-1=0 (14b), height-1=0 (14b), alpha_is_used=1 (1b), version=0 (3b)
	binary.LittleEndian.PutUint32(vp8l[1:5], 1<<28)
	copy(vp8l[5:], stream)

	paddedLen := len(vp8l)
	if paddedLen%2 == 1 {
		paddedLen++
	}
	out := make([]byte, 12+8+paddedLen)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(4+8+paddedLen))
	copy(out[8:12], "WEBP")
	copy(out[12:16], "VP8L")
	binary.LittleEndian.PutUint32(out[16:20], uint32(len(vp8l)))
	copy(out[20:], vp8l)
	return out
}

func TestNormalizeImageAllFormats(t *testing.T) {
	src := sampleImage(16, 12)

	var pngBuf, jpgBuf, gifBuf, tifBuf, bmpBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&gifBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(&tifBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&bmpBuf, src); err != nil {
		t.Fatal(err)
	}
	webpRaw := makeMinimalWebP(210, 140, 70, 255)

	for name, tc := range map[string]struct {
		raw  []byte
		w, h int
	}{
		"png":  {pngBuf.Bytes(), 16, 12},
		"jpeg": {jpgBuf.Bytes(), 16, 12},
		"gif":  {gifBuf.Bytes(), 16, 12},
		"tiff": {tifBuf.Bytes(), 16, 12},
		"bmp":  {bmpBuf.Bytes(), 16, 12},
		"webp": {webpRaw, 1, 1},
	} {
		out, err := NormalizeImage(tc.raw)
		if err != nil {
			t.Fatalf("%s normalize failed: %v", name, err)
		}
		cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(out))
		if err != nil || fmtName != "png" || cfg.Width != tc.w || cfg.Height != tc.h {
			t.Fatalf("%s normalized invalid: fmt=%s cfg=%+v err=%v", name, fmtName, cfg, err)
		}
		if name == "webp" {
			img, err := png.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatalf("decode normalized webp: %v", err)
			}
			got := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
			want := color.NRGBA{R: 210, G: 140, B: 70, A: 255}
			if got != want {
				t.Fatalf("webp pixel mismatch: got %+v want %+v", got, want)
			}
		}
	}
}

func TestNormalizeImageDesktop25MiBCapAndLargeRawTIFF(t *testing.T) {
	// 1. A valid PNG > 10 MiB and <= 25 MiB must be accepted.
	var baseBuf bytes.Buffer
	if err := png.Encode(&baseBuf, sampleImage(8, 8)); err != nil {
		t.Fatal(err)
	}
	base := baseBuf.Bytes()
	// Insert a 12 MiB tEXt chunk before IEND (12 bytes at tail).
	padChunk := makePNGChunk("tEXt", bytes.Repeat([]byte("a"), 12<<20))
	png12MiB := make([]byte, 0, len(base)+len(padChunk))
	png12MiB = append(png12MiB, base[:len(base)-12]...)
	png12MiB = append(png12MiB, padChunk...)
	png12MiB = append(png12MiB, base[len(base)-12:]...)
	if len(png12MiB) <= 10<<20 || len(png12MiB) > MaxImageBytes {
		t.Fatalf("unexpected test PNG size: %d", len(png12MiB))
	}
	out12, err := NormalizeImage(png12MiB)
	if err != nil {
		t.Fatalf("expected 12 MiB PNG to succeed under 25 MiB cap: %v", err)
	}
	if len(out12) != len(png12MiB) {
		t.Fatalf("12 MiB PNG len mismatch: %d != %d", len(out12), len(png12MiB))
	}

	// 2. A PNG > MaxImageBytes (25 MiB) must be rejected.
	padOver := makePNGChunk("tEXt", bytes.Repeat([]byte("b"), MaxImageBytes))
	pngOver := make([]byte, 0, len(base)+len(padOver))
	pngOver = append(pngOver, base[:len(base)-12]...)
	pngOver = append(pngOver, padOver...)
	pngOver = append(pngOver, base[len(base)-12:]...)
	if _, err := NormalizeImage(pngOver); err == nil {
		t.Fatal("accepted PNG > MaxImageBytes (25 MiB)")
	}

	// 3. A raw uncompressed TIFF > 25 MiB (Retina screenshot) that compresses to
	// a small PNG must succeed (bounded by MaxRawImageBytes = 128 MiB).
	bigImg := image.NewNRGBA(image.Rect(0, 0, 2800, 2400)) // 26.88 MiB raw RGBA
	for i := 0; i < len(bigImg.Pix); i += 4 {
		bigImg.Pix[i+0] = 30
		bigImg.Pix[i+1] = 120
		bigImg.Pix[i+2] = 210
		bigImg.Pix[i+3] = 255
	}
	var rawTIFF bytes.Buffer
	if err := tiff.Encode(&rawTIFF, bigImg, nil); err != nil {
		t.Fatal(err)
	}
	if rawTIFF.Len() <= MaxImageBytes {
		t.Fatalf("expected uncompressed TIFF > 25 MiB, got %d", rawTIFF.Len())
	}
	normBig, err := NormalizeImage(rawTIFF.Bytes())
	if err != nil {
		t.Fatalf("expected 26.8 MiB raw uncompressed TIFF to normalize cleanly: %v", err)
	}
	cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(normBig))
	if err != nil || fmtName != "png" || cfg.Width != 2800 || cfg.Height != 2400 {
		t.Fatalf("unexpected normalized large TIFF: fmt=%s cfg=%+v err=%v", fmtName, cfg, err)
	}
}

func TestNormalizeImageRejectsOversizedDimensionsAndPayloads(t *testing.T) {
	// Fake PNG IHDR claiming 9000x9000 decompression bomb (> MaxImageDim)
	var fake bytes.Buffer
	fake.Write(pngSignature[:])
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], 9000)
	binary.BigEndian.PutUint32(ihdr[4:8], 9000)
	ihdr[8] = 8
	ihdr[9] = 6
	fake.Write(makePNGChunk("IHDR", ihdr[:]))
	if _, err := NormalizeImage(fake.Bytes()); err == nil {
		t.Fatal("accepted oversized PNG dimensions (> MaxImageDim)")
	}

	// Fake PNG IHDR claiming 7000x7000 = 49M pixels (> MaxImagePixels = 32M)
	var fakePixels bytes.Buffer
	fakePixels.Write(pngSignature[:])
	binary.BigEndian.PutUint32(ihdr[0:4], 7000)
	binary.BigEndian.PutUint32(ihdr[4:8], 7000)
	fakePixels.Write(makePNGChunk("IHDR", ihdr[:]))
	if _, err := NormalizeImage(fakePixels.Bytes()); err == nil {
		t.Fatal("accepted PNG exceeding MaxImagePixels")
	}

	if _, err := NormalizeImage(nil); err != ErrEmpty {
		t.Fatalf("empty input err = %v, want ErrEmpty", err)
	}

	tooBig := make([]byte, MaxRawImageBytes+1)
	if _, err := NormalizeImage(tooBig); err == nil {
		t.Fatal("accepted raw payload > MaxRawImageBytes")
	}
}

func TestNormalizeImagePNGStructuralValidation(t *testing.T) {
	var validBuf bytes.Buffer
	if err := png.Encode(&validBuf, sampleImage(16, 12)); err != nil {
		t.Fatal(err)
	}
	valid := validBuf.Bytes()

	got, err := NormalizeImage(valid)
	if err != nil {
		t.Fatalf("valid PNG rejected: %v", err)
	}
	if !bytes.Equal(got, valid) {
		t.Fatal("valid PNG bytes altered")
	}
	got[0] ^= 0xff
	if valid[0] != 137 {
		t.Fatal("NormalizeImage aliased input slice")
	}

	badCRC := append([]byte(nil), valid...)
	badCRC[len(badCRC)-13] ^= 0x01
	if _, err := NormalizeImage(badCRC); err == nil {
		t.Fatal("accepted PNG with bad CRC")
	}

	truncated := append([]byte(nil), valid[:len(valid)-6]...)
	if _, err := NormalizeImage(truncated); err == nil {
		t.Fatal("accepted truncated PNG")
	}

	trailing := append(append([]byte(nil), valid...), 0x00, 0x01)
	if _, err := NormalizeImage(trailing); err == nil {
		t.Fatal("accepted PNG with trailing bytes after IEND")
	}

	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], 4)
	binary.BigEndian.PutUint32(ihdr[4:8], 4)
	ihdr[8] = 8
	ihdr[9] = 6
	var noIDAT bytes.Buffer
	noIDAT.Write(pngSignature[:])
	noIDAT.Write(makePNGChunk("IHDR", ihdr[:]))
	noIDAT.Write(makePNGChunk("IEND", nil))
	if _, err := NormalizeImage(noIDAT.Bytes()); err == nil {
		t.Fatal("accepted PNG without IDAT")
	}

	var emptyIDAT bytes.Buffer
	emptyIDAT.Write(pngSignature[:])
	emptyIDAT.Write(makePNGChunk("IHDR", ihdr[:]))
	emptyIDAT.Write(makePNGChunk("IDAT", nil))
	emptyIDAT.Write(makePNGChunk("IEND", nil))
	if _, err := NormalizeImage(emptyIDAT.Bytes()); err == nil {
		t.Fatal("accepted PNG with only empty IDAT")
	}
}

func TestEncodeTIFFRoundTrip(t *testing.T) {
	// Opaque + alpha NRGBA
	for name, src := range map[string]image.Image{
		"opaque": sampleImage(14, 10),
		"alpha":  sampleAlphaImage(12, 9),
		"paletted_alpha": func() image.Image {
			pal := color.Palette{
				color.NRGBA{R: 0, G: 0, B: 0, A: 0},
				color.NRGBA{R: 220, G: 50, B: 80, A: 140},
				color.NRGBA{R: 10, G: 180, B: 90, A: 255},
			}
			p := image.NewPaletted(image.Rect(0, 0, 6, 4), pal)
			for y := 0; y < 4; y++ {
				for x := 0; x < 6; x++ {
					p.SetColorIndex(x, y, uint8((x+y)%3))
				}
			}
			return p
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			var pngBuf bytes.Buffer
			if err := png.Encode(&pngBuf, src); err != nil {
				t.Fatal(err)
			}
			tifBytes, err := EncodeTIFF(pngBuf.Bytes())
			if err != nil {
				t.Fatalf("EncodeTIFF: %v", err)
			}
			dec, err := tiff.Decode(bytes.NewReader(tifBytes))
			if err != nil {
				t.Fatalf("tiff.Decode: %v", err)
			}
			if dec.Bounds() != src.Bounds() {
				t.Fatalf("bounds mismatch: got %v want %v", dec.Bounds(), src.Bounds())
			}
			for y := 0; y < src.Bounds().Dy(); y++ {
				for x := 0; x < src.Bounds().Dx(); x++ {
					want := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
					got := color.NRGBAModel.Convert(dec.At(x, y)).(color.NRGBA)
					if want.A == 0 {
						if got.A != 0 {
							t.Fatalf("(%d,%d) transparent pixel alpha=%d, want 0", x, y, got.A)
						}
						continue
					}
					if got != want {
						t.Fatalf("(%d,%d) pixel mismatch: got %+v want %+v", x, y, got, want)
					}
				}
			}
		})
	}
}

func TestPNGToDIBV5AlphaRoundTrip(t *testing.T) {
	src := sampleAlphaImage(13, 11)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	dibV5, err := PNGToDIBV5(pngBuf.Bytes())
	if err != nil {
		t.Fatalf("PNGToDIBV5: %v", err)
	}
	if len(dibV5) != dibHeaderV5Size+13*11*4 {
		t.Fatalf("unexpected DIBV5 len %d", len(dibV5))
	}
	if got := binary.LittleEndian.Uint32(dibV5[0:4]); got != dibHeaderV5Size {
		t.Fatalf("bV5Size = %d, want 124", got)
	}
	if got := binary.LittleEndian.Uint32(dibV5[16:20]); got != biBitfields {
		t.Fatalf("bV5Compression = %d, want BI_BITFIELDS(3)", got)
	}
	if got := binary.LittleEndian.Uint32(dibV5[52:56]); got != 0xFF000000 {
		t.Fatalf("bV5AlphaMask = 0x%x, want 0xFF000000", got)
	}
	if got := binary.LittleEndian.Uint32(dibV5[56:60]); got != lcsSRGB {
		t.Fatalf("bV5CSType = 0x%x, want LCS_sRGB", got)
	}

	roundPNG, err := DIBToPNG(dibV5)
	if err != nil {
		t.Fatalf("DIBToPNG(DIBV5): %v", err)
	}
	dec, err := png.Decode(bytes.NewReader(roundPNG))
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 11; y++ {
		for x := 0; x < 13; x++ {
			want := src.NRGBAAt(x, y)
			got := color.NRGBAModel.Convert(dec.At(x, y)).(color.NRGBA)
			if got != want {
				t.Fatalf("(%d,%d) DIBV5 round-trip mismatch: got %+v want %+v", x, y, got, want)
			}
		}
	}
}

func TestPNGToDIBWhiteCompositing(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 1))
	src.SetNRGBA(0, 0, color.NRGBA{R: 0, G: 0, B: 0, A: 0})        // fully transparent -> pure white
	src.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 0, B: 255, A: 128})    // ~50% blue over white -> (127, 127, 255, 255)
	src.SetNRGBA(2, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 255}) // opaque -> unchanged

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	dib, err := PNGToDIB(pngBuf.Bytes())
	if err != nil {
		t.Fatalf("PNGToDIB: %v", err)
	}
	if got := binary.LittleEndian.Uint32(dib[0:4]); got != dibHeaderV1Size {
		t.Fatalf("biSize = %d, want 40", got)
	}
	if got := binary.LittleEndian.Uint32(dib[16:20]); got != biRGB {
		t.Fatalf("biCompression = %d, want BI_RGB(0)", got)
	}

	roundPNG, err := DIBToPNG(dib)
	if err != nil {
		t.Fatalf("DIBToPNG: %v", err)
	}
	dec, err := png.Decode(bytes.NewReader(roundPNG))
	if err != nil {
		t.Fatal(err)
	}
	p0 := color.NRGBAModel.Convert(dec.At(0, 0)).(color.NRGBA)
	if p0 != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("transparent pixel not white-composited: %+v", p0)
	}
	p1 := color.NRGBAModel.Convert(dec.At(1, 0)).(color.NRGBA)
	if p1.R != 127 || p1.G != 127 || p1.B != 255 || p1.A != 255 {
		t.Fatalf("semi-transparent pixel mismatch: %+v", p1)
	}
	p2 := color.NRGBAModel.Convert(dec.At(2, 0)).(color.NRGBA)
	if p2 != (color.NRGBA{R: 200, G: 100, B: 50, A: 255}) {
		t.Fatalf("opaque pixel mismatch: %+v", p2)
	}
}

func TestDIBToPNGFormatsBitfieldsAndPalettes(t *testing.T) {
	t.Run("BI_BITFIELDS_32bpp_RGBA_custom_masks_and_biClrUsed", func(t *testing.T) {
		w, h := 4, 2
		clrUsed := 2
		// 40B header + 12B masks + 2*4B palette + pixels
		offset := 40 + 12 + clrUsed*4
		dib := make([]byte, offset+w*h*4)
		binary.LittleEndian.PutUint32(dib[0:4], 40)
		binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
		binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(-h))) // top-down
		binary.LittleEndian.PutUint16(dib[12:14], 1)
		binary.LittleEndian.PutUint16(dib[14:16], 32)
		binary.LittleEndian.PutUint32(dib[16:20], biBitfields)
		binary.LittleEndian.PutUint32(dib[32:36], uint32(clrUsed))
		// Non-standard RGBA byte order masks: R in low byte, G in byte 1, B in byte 2.
		binary.LittleEndian.PutUint32(dib[40:44], 0x000000FF)
		binary.LittleEndian.PutUint32(dib[44:48], 0x0000FF00)
		binary.LittleEndian.PutUint32(dib[48:52], 0x00FF0000)
		// Write pixel (2,1) = R=210, G=120, B=45
		pxOff := offset + (1*w+2)*4
		binary.LittleEndian.PutUint32(dib[pxOff:pxOff+4], uint32(210)|(uint32(120)<<8)|(uint32(45)<<16))

		out, err := DIBToPNG(dib)
		if err != nil {
			t.Fatalf("DIBToPNG: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		got := color.NRGBAModel.Convert(img.At(2, 1)).(color.NRGBA)
		want := color.NRGBA{R: 210, G: 120, B: 45, A: 255}
		if got != want {
			t.Fatalf("custom RGBA mask mismatch: got %+v want %+v", got, want)
		}
	})

	t.Run("BI_BITFIELDS_16bpp_RGB565", func(t *testing.T) {
		w, h := 3, 2
		stride := ((w*16 + 31) / 32) * 4
		offset := 40 + 12
		dib := make([]byte, offset+stride*h)
		binary.LittleEndian.PutUint32(dib[0:4], 40)
		binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
		binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(-h))) // top-down
		binary.LittleEndian.PutUint16(dib[12:14], 1)
		binary.LittleEndian.PutUint16(dib[14:16], 16)
		binary.LittleEndian.PutUint32(dib[16:20], biBitfields)
		binary.LittleEndian.PutUint32(dib[40:44], 0xF800) // R 5-bit
		binary.LittleEndian.PutUint32(dib[44:48], 0x07E0) // G 6-bit
		binary.LittleEndian.PutUint32(dib[48:52], 0x001F) // B 5-bit
		// Pure red (31,0,0) at (0,0), pure green (0,63,0) at (1,0), pure blue (0,0,31) at (2,0)
		binary.LittleEndian.PutUint16(dib[offset+0:offset+2], 0xF800)
		binary.LittleEndian.PutUint16(dib[offset+2:offset+4], 0x07E0)
		binary.LittleEndian.PutUint16(dib[offset+4:offset+6], 0x001F)

		out, err := DIBToPNG(dib)
		if err != nil {
			t.Fatalf("DIBToPNG 16bpp RGB565: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		if c := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA); c != (color.NRGBA{R: 255, G: 0, B: 0, A: 255}) {
			t.Fatalf("RGB565 red = %+v", c)
		}
		if c := color.NRGBAModel.Convert(img.At(1, 0)).(color.NRGBA); c != (color.NRGBA{R: 0, G: 255, B: 0, A: 255}) {
			t.Fatalf("RGB565 green = %+v", c)
		}
		if c := color.NRGBAModel.Convert(img.At(2, 0)).(color.NRGBA); c != (color.NRGBA{R: 0, G: 0, B: 255, A: 255}) {
			t.Fatalf("RGB565 blue = %+v", c)
		}
	})

	t.Run("DIBV5_custom_RGBA_alpha_top_down", func(t *testing.T) {
		w, h := 2, 2
		dib := make([]byte, dibHeaderV5Size+w*h*4)
		binary.LittleEndian.PutUint32(dib[0:4], dibHeaderV5Size)
		binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
		binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(-h))) // top-down
		binary.LittleEndian.PutUint16(dib[12:14], 1)
		binary.LittleEndian.PutUint16(dib[14:16], 32)
		binary.LittleEndian.PutUint32(dib[16:20], biBitfields)
		binary.LittleEndian.PutUint32(dib[40:44], 0x000000FF) // R
		binary.LittleEndian.PutUint32(dib[44:48], 0x0000FF00) // G
		binary.LittleEndian.PutUint32(dib[48:52], 0x00FF0000) // B
		binary.LittleEndian.PutUint32(dib[52:56], 0xFF000000) // A
		// (1,0) => R=10, G=20, B=30, A=90
		pxOff := dibHeaderV5Size + 1*4
		binary.LittleEndian.PutUint32(dib[pxOff:pxOff+4], uint32(10)|(uint32(20)<<8)|(uint32(30)<<16)|(uint32(90)<<24))

		out, err := DIBToPNG(dib)
		if err != nil {
			t.Fatalf("DIBToPNG V5: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		got := color.NRGBAModel.Convert(img.At(1, 0)).(color.NRGBA)
		want := color.NRGBA{R: 10, G: 20, B: 30, A: 90}
		if got != want {
			t.Fatalf("V5 RGBA pixel = %+v, want %+v", got, want)
		}
	})

	t.Run("indexed_1bpp_4bpp_8bpp", func(t *testing.T) {
		// 1bpp 4x1 bottom-up with 2-color palette
		dib1 := make([]byte, 40+2*4+4)
		binary.LittleEndian.PutUint32(dib1[0:4], 40)
		binary.LittleEndian.PutUint32(dib1[4:8], 4)
		binary.LittleEndian.PutUint32(dib1[8:12], 1)
		binary.LittleEndian.PutUint16(dib1[12:14], 1)
		binary.LittleEndian.PutUint16(dib1[14:16], 1)
		// color 0 = blue (B=255), color 1 = red (R=255)
		dib1[40+0] = 255
		dib1[40+4+2] = 255
		dib1[48] = 0b1010_0000 // pixels: 1, 0, 1, 0
		out1, err := DIBToPNG(dib1)
		if err != nil {
			t.Fatalf("1bpp: %v", err)
		}
		img1, _ := png.Decode(bytes.NewReader(out1))
		if c := color.NRGBAModel.Convert(img1.At(0, 0)).(color.NRGBA); c != (color.NRGBA{R: 255, A: 255}) {
			t.Fatalf("1bpp(0,0) = %+v", c)
		}
		if c := color.NRGBAModel.Convert(img1.At(1, 0)).(color.NRGBA); c != (color.NRGBA{B: 255, A: 255}) {
			t.Fatalf("1bpp(1,0) = %+v", c)
		}

		// 4bpp 2x1 with biClrUsed=3
		dib4 := make([]byte, 40+3*4+4)
		binary.LittleEndian.PutUint32(dib4[0:4], 40)
		binary.LittleEndian.PutUint32(dib4[4:8], 2)
		binary.LittleEndian.PutUint32(dib4[8:12], 1)
		binary.LittleEndian.PutUint16(dib4[12:14], 1)
		binary.LittleEndian.PutUint16(dib4[14:16], 4)
		binary.LittleEndian.PutUint32(dib4[32:36], 3)
		dib4[40+1*4+1] = 200 // color 1 = G=200
		dib4[40+2*4+2] = 220 // color 2 = R=220
		dib4[52] = (1 << 4) | 2
		out4, err := DIBToPNG(dib4)
		if err != nil {
			t.Fatalf("4bpp: %v", err)
		}
		img4, _ := png.Decode(bytes.NewReader(out4))
		if c := color.NRGBAModel.Convert(img4.At(0, 0)).(color.NRGBA); c != (color.NRGBA{G: 200, A: 255}) {
			t.Fatalf("4bpp(0,0) = %+v", c)
		}
		if c := color.NRGBAModel.Convert(img4.At(1, 0)).(color.NRGBA); c != (color.NRGBA{R: 220, A: 255}) {
			t.Fatalf("4bpp(1,0) = %+v", c)
		}

		// 8bpp 2x1 with biClrUsed=2
		dib8 := make([]byte, 40+2*4+4)
		binary.LittleEndian.PutUint32(dib8[0:4], 40)
		binary.LittleEndian.PutUint32(dib8[4:8], 2)
		binary.LittleEndian.PutUint32(dib8[8:12], 1)
		binary.LittleEndian.PutUint16(dib8[12:14], 1)
		binary.LittleEndian.PutUint16(dib8[14:16], 8)
		binary.LittleEndian.PutUint32(dib8[32:36], 2)
		dib8[40+0*4+0] = 10
		dib8[40+0*4+1] = 20
		dib8[40+0*4+2] = 30
		dib8[40+1*4+0] = 40
		dib8[40+1*4+1] = 50
		dib8[40+1*4+2] = 60
		dib8[48] = 0
		dib8[49] = 1
		out8, err := DIBToPNG(dib8)
		if err != nil {
			t.Fatalf("8bpp: %v", err)
		}
		img8, _ := png.Decode(bytes.NewReader(out8))
		if c := color.NRGBAModel.Convert(img8.At(0, 0)).(color.NRGBA); c != (color.NRGBA{R: 30, G: 20, B: 10, A: 255}) {
			t.Fatalf("8bpp(0,0) = %+v", c)
		}
		if c := color.NRGBAModel.Convert(img8.At(1, 0)).(color.NRGBA); c != (color.NRGBA{R: 60, G: 50, B: 40, A: 255}) {
			t.Fatalf("8bpp(1,0) = %+v", c)
		}
	})

	t.Run("24bpp_top_down_and_32bpp_zero_alpha", func(t *testing.T) {
		w, h := 7, 5
		stride24 := ((w*24 + 31) / 32) * 4
		dib24 := make([]byte, 40+stride24*h)
		binary.LittleEndian.PutUint32(dib24[0:4], 40)
		binary.LittleEndian.PutUint32(dib24[4:8], uint32(w))
		binary.LittleEndian.PutUint32(dib24[8:12], uint32(int32(-h)))
		binary.LittleEndian.PutUint16(dib24[12:14], 1)
		binary.LittleEndian.PutUint16(dib24[14:16], 24)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := 40 + y*stride24 + x*3
				dib24[off+0] = uint8(x * 30)
				dib24[off+1] = uint8(y * 40)
				dib24[off+2] = 210
			}
		}
		png24, err := DIBToPNG(dib24)
		if err != nil {
			t.Fatalf("24bpp: %v", err)
		}
		dec24, _ := png.Decode(bytes.NewReader(png24))
		if c := color.NRGBAModel.Convert(dec24.At(4, 3)).(color.NRGBA); c != (color.NRGBA{R: 210, G: 120, B: 120, A: 255}) {
			t.Fatalf("24bpp mismatch: %+v", c)
		}

		dib32 := make([]byte, 40+w*h*4)
		binary.LittleEndian.PutUint32(dib32[0:4], 40)
		binary.LittleEndian.PutUint32(dib32[4:8], uint32(w))
		binary.LittleEndian.PutUint32(dib32[8:12], uint32(h))
		binary.LittleEndian.PutUint16(dib32[12:14], 1)
		binary.LittleEndian.PutUint16(dib32[14:16], 32)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := 40 + (h-1-y)*w*4 + x*4
				dib32[off+0] = 55
				dib32[off+1] = 88
				dib32[off+2] = 199
				dib32[off+3] = 0
			}
		}
		png32, err := DIBToPNG(dib32)
		if err != nil {
			t.Fatalf("32bpp zero-alpha: %v", err)
		}
		dec32, _ := png.Decode(bytes.NewReader(png32))
		if c := color.NRGBAModel.Convert(dec32.At(2, 1)).(color.NRGBA); c != (color.NRGBA{R: 199, G: 88, B: 55, A: 255}) {
			t.Fatalf("32bpp zero-alpha mismatch: %+v", c)
		}
	})
}

func TestImageToDIBFastPaths(t *testing.T) {
	// Exercise RGBA, YCbCr (all subsample ratios), and Gray fast paths through both DIBV5 and white-composited DIB.
	rgba := image.NewRGBA(image.Rect(2, 1, 14, 11))
	for y := 1; y < 11; y++ {
		for x := 2; x < 14; x++ {
			a := uint8([]int{0, 128, 255}[(x+y)%3])
			rgba.Set(x, y, color.NRGBA{R: uint8(x * 15), G: uint8(y * 17), B: 200, A: a})
		}
	}
	v5, err := imageToDIBV5(rgba)
	if err != nil {
		t.Fatal(err)
	}
	outV5, err := DIBToPNG(v5)
	if err != nil {
		t.Fatal(err)
	}
	decV5, err := png.Decode(bytes.NewReader(outV5))
	if err != nil {
		t.Fatal(err)
	}
	if decV5.Bounds().Dx() != 12 || decV5.Bounds().Dy() != 10 {
		t.Fatalf("unexpected RGBA DIBV5 bounds: %v", decV5.Bounds())
	}

	whiteDIB, err := imageToDIBWhiteOpaque(rgba)
	if err != nil {
		t.Fatal(err)
	}
	outWhite, err := DIBToPNG(whiteDIB)
	if err != nil {
		t.Fatal(err)
	}
	decWhite, _ := png.Decode(bytes.NewReader(outWhite))
	// Pixel at (3, 3) => (x+y)=6 => a=0 => must be pure white
	if c := color.NRGBAModel.Convert(decWhite.At(1, 2)).(color.NRGBA); c != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("RGBA white-matte transparent pixel = %+v", c)
	}

	for _, ratio := range []image.YCbCrSubsampleRatio{
		image.YCbCrSubsampleRatio444,
		image.YCbCrSubsampleRatio422,
		image.YCbCrSubsampleRatio420,
		image.YCbCrSubsampleRatio440,
		image.YCbCrSubsampleRatio411,
		image.YCbCrSubsampleRatio410,
	} {
		yc := image.NewYCbCr(image.Rect(3, 5, 18, 16), ratio)
		for i := range yc.Y {
			yc.Y[i] = uint8((i*37 + 19) & 0xff)
		}
		for i := range yc.Cb {
			yc.Cb[i] = uint8((i*53 + 80) & 0xff)
			yc.Cr[i] = uint8((i*71 + 40) & 0xff)
		}
		if _, err := imageToDIBV5(yc); err != nil {
			t.Fatalf("YCbCr %v DIBV5: %v", ratio, err)
		}
		if _, err := imageToDIBWhiteOpaque(yc); err != nil {
			t.Fatalf("YCbCr %v DIB: %v", ratio, err)
		}
	}

	gray := image.NewGray(image.Rect(0, 0, 11, 9))
	for i := range gray.Pix {
		gray.Pix[i] = uint8(i * 9)
	}
	if _, err := imageToDIBV5(gray); err != nil {
		t.Fatal(err)
	}
	if _, err := imageToDIBWhiteOpaque(gray); err != nil {
		t.Fatal(err)
	}
}

func benchmarkPNGBytes(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		for x := 0; x < w; x++ {
			row[x*4+0] = uint8((x*3 + y) & 0xff)
			row[x*4+1] = uint8((x + y*5) & 0xff)
			row[x*4+2] = uint8((x ^ y) & 0xff)
			row[x*4+3] = 255
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func BenchmarkNormalizeImagePNG(b *testing.B) {
	raw := benchmarkPNGBytes(1920, 1080)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := NormalizeImage(raw)
		if err != nil {
			b.Fatal(err)
		}
		if len(out) != len(raw) {
			b.Fatalf("unexpected len %d", len(out))
		}
	}
}

func BenchmarkPNGToDIB(b *testing.B) {
	raw := benchmarkPNGBytes(1920, 1080)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dib, err := PNGToDIB(raw)
		if err != nil {
			b.Fatal(err)
		}
		if len(dib) < 40 {
			b.Fatal("short dib")
		}
	}
}

func BenchmarkPNGToDIBV5(b *testing.B) {
	raw := benchmarkPNGBytes(1920, 1080)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dib, err := PNGToDIBV5(raw)
		if err != nil {
			b.Fatal(err)
		}
		if len(dib) < dibHeaderV5Size {
			b.Fatal("short dibv5")
		}
	}
}

func BenchmarkDIBToPNG(b *testing.B) {
	raw := benchmarkPNGBytes(1920, 1080)
	dib, err := PNGToDIBV5(raw)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(dib)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := DIBToPNG(dib)
		if err != nil {
			b.Fatal(err)
		}
		if len(out) == 0 {
			b.Fatal("empty png")
		}
	}
}

func TestEncodeTIFFAcceptsPreservedFormats(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 220, G: 80, B: 40, A: 255})
		}
	}

	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	jpgTIFF, err := EncodeTIFF(jpgBuf.Bytes())
	if err != nil {
		t.Fatalf("EncodeTIFF(jpeg): %v", err)
	}
	decodedJPG, err := tiff.Decode(bytes.NewReader(jpgTIFF))
	if err != nil {
		t.Fatalf("tiff.Decode(jpeg tiff): %v", err)
	}
	if decodedJPG.Bounds().Dx() != 8 || decodedJPG.Bounds().Dy() != 6 {
		t.Fatalf("jpeg TIFF bounds = %v, want 8x6", decodedJPG.Bounds())
	}

	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	gifTIFF, err := EncodeTIFF(gifBuf.Bytes())
	if err != nil {
		t.Fatalf("EncodeTIFF(gif): %v", err)
	}
	decodedGIF, err := tiff.Decode(bytes.NewReader(gifTIFF))
	if err != nil {
		t.Fatalf("tiff.Decode(gif tiff): %v", err)
	}
	if decodedGIF.Bounds().Dx() != 8 || decodedGIF.Bounds().Dy() != 6 {
		t.Fatalf("gif TIFF bounds = %v, want 8x6", decodedGIF.Bounds())
	}
}

func TestEncodeDIBPairMatchesSingleEncoders(t *testing.T) {
	raw := benchmarkPNGBytes(32, 24)
	wantV5, err := PNGToDIBV5(raw)
	if err != nil {
		t.Fatal(err)
	}
	wantDIB, err := PNGToDIB(raw)
	if err != nil {
		t.Fatal(err)
	}
	gotV5, gotDIB, err := encodeDIBPair(raw)
	if err != nil {
		t.Fatalf("encodeDIBPair: %v", err)
	}
	if !bytes.Equal(gotV5, wantV5) {
		t.Fatal("encodeDIBPair V5 mismatch")
	}
	if !bytes.Equal(gotDIB, wantDIB) {
		t.Fatal("encodeDIBPair DIB mismatch")
	}
}

func TestCheckGIFBoundsGuardsBombs(t *testing.T) {
	writeGIFHeader := func(buf *bytes.Buffer, w, h uint16) {
		buf.WriteString("GIF89a")
		_ = binary.Write(buf, binary.LittleEndian, w)
		_ = binary.Write(buf, binary.LittleEndian, h)
		buf.Write([]byte{0x00, 0x00, 0x00}) // no GCT
	}
	writeFrame := func(buf *bytes.Buffer, w, h uint16) {
		buf.WriteByte(0x2C)
		_ = binary.Write(buf, binary.LittleEndian, uint16(0))
		_ = binary.Write(buf, binary.LittleEndian, uint16(0))
		_ = binary.Write(buf, binary.LittleEndian, w)
		_ = binary.Write(buf, binary.LittleEndian, h)
		buf.WriteByte(0x00) // no LCT
		buf.WriteByte(0x02) // LZW min code size
		buf.WriteByte(0x00) // empty sub-block terminator
	}

	var oneFrame bytes.Buffer
	writeGIFHeader(&oneFrame, 4, 4)
	writeFrame(&oneFrame, 4, 4)
	buf := oneFrame
	buf.WriteByte(0x3B)
	if n, err := checkGIFBounds(buf.Bytes()); err != nil || n != 1 {
		t.Fatalf("1-frame GIF: n=%d err=%v", n, err)
	}

	var frameBomb bytes.Buffer
	writeGIFHeader(&frameBomb, 1, 1)
	for i := 0; i <= maxGIFFrames; i++ {
		writeFrame(&frameBomb, 1, 1)
	}
	frameBomb.WriteByte(0x3B)
	if _, err := checkGIFBounds(frameBomb.Bytes()); err == nil {
		t.Fatal("expected frame count bomb error")
	}

	var pixelBomb bytes.Buffer
	writeGIFHeader(&pixelBomb, 4096, 4096)
	// 5 * (4096*4096) = 80M pixels > maxGIFTotalPixels (64M)
	for i := 0; i < 5; i++ {
		writeFrame(&pixelBomb, 4096, 4096)
	}
	pixelBomb.WriteByte(0x3B)
	if _, err := checkGIFBounds(pixelBomb.Bytes()); err == nil {
		t.Fatal("expected total pixel bomb error")
	}
}
