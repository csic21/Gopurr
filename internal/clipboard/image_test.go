package clipboard

import (
	"bytes"
	"encoding/binary"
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
