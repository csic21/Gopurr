package clipboard

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func sampleImage(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 13), G: uint8(y * 29), B: 180, A: 255})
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

func referenceImageToDIB(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	stride := w * 4
	dib := make([]byte, 40+stride*h)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(h)))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], 0)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(stride*h))
	for y := 0; y < h; y++ {
		dstRow := dib[40+(h-1-y)*stride : 40+(h-y)*stride]
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			dstRow[x*4+0] = c.B
			dstRow[x*4+1] = c.G
			dstRow[x*4+2] = c.R
			dstRow[x*4+3] = c.A
		}
	}
	return dib
}

func TestNormalizeImageAndDIBRoundTrip(t *testing.T) {
	src := sampleImage(16, 12)

	// PNG, JPEG, TIFF, BMP all normalize to valid PNG
	var pngBuf, jpgBuf, tifBuf, bmpBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpgBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(&tifBuf, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := bmp.Encode(&bmpBuf, src); err != nil {
		t.Fatal(err)
	}

	for name, raw := range map[string][]byte{
		"png":  pngBuf.Bytes(),
		"jpeg": jpgBuf.Bytes(),
		"tiff": tifBuf.Bytes(),
		"bmp":  bmpBuf.Bytes(),
	} {
		out, err := NormalizeImage(raw)
		if err != nil {
			t.Fatalf("%s normalize failed: %v", name, err)
		}
		cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(out))
		if err != nil || fmtName != "png" || cfg.Width != 16 || cfg.Height != 12 {
			t.Fatalf("%s normalized invalid: fmt=%s cfg=%+v err=%v", name, fmtName, cfg, err)
		}
	}

	// PNG <-> Windows CF_DIB roundtrip
	dib, err := PNGToDIB(pngBuf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	roundPNG, err := DIBToPNG(dib)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(roundPNG))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 16 || decoded.Bounds().Dy() != 12 {
		t.Fatalf("unexpected DIB roundtrip bounds: %+v", decoded.Bounds())
	}
	if c := color.NRGBAModel.Convert(decoded.At(3, 4)).(color.NRGBA); c.B != 180 || c.A != 255 {
		t.Fatalf("pixel mismatch after DIB roundtrip: %+v", c)
	}
}

func TestNormalizeImageRejectsOversizedDimensionsAndPayloads(t *testing.T) {
	// Fake PNG IHDR claiming 9000x9000 decompression bomb
	var fake bytes.Buffer
	fake.Write([]byte{137, 80, 78, 71, 13, 10, 26, 10})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], 9000)
	binary.BigEndian.PutUint32(ihdr[4:8], 9000)
	ihdr[8] = 8
	ihdr[9] = 6
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	fake.Write(lenBuf[:])
	fake.WriteString("IHDR")
	fake.Write(ihdr[:])
	fake.Write([]byte{0, 0, 0, 0})

	if _, err := NormalizeImage(fake.Bytes()); err == nil {
		t.Fatal("accepted oversized PNG dimensions")
	}

	tooBig := make([]byte, MaxImageBytes+1)
	if _, err := NormalizeImage(tooBig); err == nil {
		t.Fatal("accepted payload > MaxImageBytes")
	}
}

func TestNormalizeImagePNGStructuralValidation(t *testing.T) {
	var validBuf bytes.Buffer
	if err := png.Encode(&validBuf, sampleImage(16, 12)); err != nil {
		t.Fatal(err)
	}
	valid := validBuf.Bytes()

	// Valid PNG returns a fresh copy with identical bytes.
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

	// Bad CRC in IDAT (last byte before IEND)
	badCRC := append([]byte(nil), valid...)
	badCRC[len(badCRC)-13] ^= 0x01
	if _, err := NormalizeImage(badCRC); err == nil {
		t.Fatal("accepted PNG with bad CRC")
	}

	// Truncated PNG before IEND
	truncated := append([]byte(nil), valid[:len(valid)-6]...)
	if _, err := NormalizeImage(truncated); err == nil {
		t.Fatal("accepted truncated PNG")
	}

	// Trailing bytes after IEND
	trailing := append(append([]byte(nil), valid...), 0x00, 0x01)
	if _, err := NormalizeImage(trailing); err == nil {
		t.Fatal("accepted PNG with trailing bytes after IEND")
	}

	// Valid IHDR + IEND with zero IDAT chunks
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

	// Empty-only IDAT
	var emptyIDAT bytes.Buffer
	emptyIDAT.Write(pngSignature[:])
	emptyIDAT.Write(makePNGChunk("IHDR", ihdr[:]))
	emptyIDAT.Write(makePNGChunk("IDAT", nil))
	emptyIDAT.Write(makePNGChunk("IEND", nil))
	if _, err := NormalizeImage(emptyIDAT.Bytes()); err == nil {
		t.Fatal("accepted PNG with only empty IDAT")
	}
}

func TestImageToDIBAndDIBToPNGFastPathsBitExact(t *testing.T) {
	// 1. *image.NRGBA with non-zero Bounds.Min
	nrgba := image.NewNRGBA(image.Rect(3, 5, 19, 17))
	for y := 5; y < 17; y++ {
		for x := 3; x < 19; x++ {
			nrgba.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 11), G: uint8(y * 13), B: 99, A: uint8((x + y) * 17)})
		}
	}
	gotNRGBA, err := imageToDIB(nrgba)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotNRGBA, referenceImageToDIB(nrgba)) {
		t.Fatal("*image.NRGBA DIB mismatch against reference")
	}

	// 2. *image.RGBA including A=0, A=255, and partial alpha
	rgba := image.NewRGBA(image.Rect(2, 1, 18, 15))
	for y := 1; y < 15; y++ {
		for x := 2; x < 18; x++ {
			var a uint8
			switch (x + y) % 3 {
			case 0:
				a = 0
			case 1:
				a = 255
			default:
				a = 123
			}
			c := color.NRGBA{R: uint8(x * 15), G: uint8(y * 17), B: 200, A: a}
			rgba.Set(x, y, c)
		}
	}
	gotRGBA, err := imageToDIB(rgba)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotRGBA, referenceImageToDIB(rgba)) {
		t.Fatal("*image.RGBA DIB mismatch against reference")
	}

	// 3. *image.YCbCr across subsample ratios with odd Rect.Min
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
		gotYC, err := imageToDIB(yc)
		if err != nil {
			t.Fatalf("ratio %v: %v", ratio, err)
		}
		if !bytes.Equal(gotYC, referenceImageToDIB(yc)) {
			t.Fatalf("*image.YCbCr ratio %v DIB mismatch against reference", ratio)
		}
	}

	// 4. Fallback (*image.Gray)
	gray := image.NewGray(image.Rect(0, 0, 11, 9))
	for i := range gray.Pix {
		gray.Pix[i] = uint8(i * 9)
	}
	gotGray, err := imageToDIB(gray)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotGray, referenceImageToDIB(gray)) {
		t.Fatal("*image.Gray DIB mismatch against reference")
	}

	// 5. DIBToPNG: 24-bit top-down odd width (tests row padding) & 32-bit zero-alpha
	w, h := 7, 5
	stride24 := ((w*24 + 31) / 32) * 4
	dib24 := make([]byte, 40+stride24*h)
	binary.LittleEndian.PutUint32(dib24[0:4], 40)
	binary.LittleEndian.PutUint32(dib24[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib24[8:12], uint32(int32(-h))) // top-down
	binary.LittleEndian.PutUint16(dib24[12:14], 1)
	binary.LittleEndian.PutUint16(dib24[14:16], 24)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := 40 + y*stride24 + x*3
			dib24[off+0] = uint8(x * 30) // B
			dib24[off+1] = uint8(y * 40) // G
			dib24[off+2] = 210           // R
		}
	}
	png24, err := DIBToPNG(dib24)
	if err != nil {
		t.Fatalf("DIBToPNG 24bpp: %v", err)
	}
	dec24, err := png.Decode(bytes.NewReader(png24))
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(dec24.At(4, 3)).(color.NRGBA); c != (color.NRGBA{R: 210, G: 120, B: 120, A: 255}) {
		t.Fatalf("24bpp top-down pixel mismatch: %+v", c)
	}

	dib32NoAlpha := make([]byte, 40+w*h*4)
	binary.LittleEndian.PutUint32(dib32NoAlpha[0:4], 40)
	binary.LittleEndian.PutUint32(dib32NoAlpha[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib32NoAlpha[8:12], uint32(int32(h)))
	binary.LittleEndian.PutUint16(dib32NoAlpha[12:14], 1)
	binary.LittleEndian.PutUint16(dib32NoAlpha[14:16], 32)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := 40 + (h-1-y)*w*4 + x*4
			dib32NoAlpha[off+0] = 55
			dib32NoAlpha[off+1] = 88
			dib32NoAlpha[off+2] = 199
			dib32NoAlpha[off+3] = 0
		}
	}
	png32, err := DIBToPNG(dib32NoAlpha)
	if err != nil {
		t.Fatalf("DIBToPNG 32bpp zero-alpha: %v", err)
	}
	dec32, err := png.Decode(bytes.NewReader(png32))
	if err != nil {
		t.Fatal(err)
	}
	if c := color.NRGBAModel.Convert(dec32.At(2, 1)).(color.NRGBA); c != (color.NRGBA{R: 199, G: 88, B: 55, A: 255}) {
		t.Fatalf("32bpp zero-alpha pixel mismatch: %+v", c)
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

func BenchmarkDIBToPNG(b *testing.B) {
	raw := benchmarkPNGBytes(1920, 1080)
	dib, err := PNGToDIB(raw)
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
