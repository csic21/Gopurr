package clipboard

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"gopurr/internal/localize"
)

// NormalizeImage validates dimensions before full decode (preventing
// decompression bombs) and normalizes supported formats (PNG/JPEG/TIFF/WebP/BMP)
// into PNG bytes bounded by MaxImageBytes.
func NormalizeImage(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, ErrEmpty
	}
	if len(raw) > MaxImageBytes {
		return nil, errors.New(localize.Text("剪贴板图片超过 10 MiB 上限"))
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New(localize.Text("不支持或损坏的图片格式"))
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageDim || cfg.Height > MaxImageDim || int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New(localize.Text("剪贴板图片解码失败"))
	}
	if format == "png" && len(raw) <= MaxImageBytes {
		return append([]byte(nil), raw...), nil
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	if buf.Len() > MaxImageBytes {
		buf.Reset()
		enc.CompressionLevel = png.BestCompression
		if err := enc.Encode(&buf, img); err != nil {
			return nil, err
		}
		if buf.Len() > MaxImageBytes {
			return nil, errors.New(localize.Text("剪贴板图片编码后仍超过 10 MiB 上限"))
		}
	}
	return buf.Bytes(), nil
}

// DIBToPNG converts a Windows CF_DIB payload (BITMAPINFOHEADER + pixels) into a
// validated PNG byte slice.
func DIBToPNG(dib []byte) ([]byte, error) {
	if len(dib) < 40 {
		return nil, errors.New(localize.Text("Windows DIB 图片头无效"))
	}
	hdrSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if hdrSize < 40 || hdrSize > len(dib) {
		return nil, errors.New(localize.Text("Windows DIB 图片头大小无效"))
	}
	w := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	topDown := rawH < 0
	h := rawH
	if topDown {
		h = -h
	}
	if w <= 0 || h <= 0 || w > MaxImageDim || h > MaxImageDim || int64(w)*int64(h) > MaxImagePixels {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
	planes := binary.LittleEndian.Uint16(dib[12:14])
	bpp := int(binary.LittleEndian.Uint16(dib[14:16]))
	compression := binary.LittleEndian.Uint32(dib[16:20])
	if planes != 1 || (bpp != 24 && bpp != 32) {
		return nil, errors.New(localize.Text("不支持的 Windows DIB 色深"))
	}
	const (
		biRGB       = 0
		biBitfields = 3
	)
	offset := hdrSize
	if compression == biBitfields && hdrSize == 40 {
		offset += 12
	} else if compression != biRGB && compression != biBitfields {
		return nil, errors.New(localize.Text("不支持的 Windows DIB 压缩格式"))
	}
	stride := ((w*bpp + 31) / 32) * 4
	need := offset + stride*h
	if offset > len(dib) || stride <= 0 || need > len(dib) || need < offset {
		return nil, errors.New(localize.Text("Windows DIB 像素数据不完整"))
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	bytesPerPx := bpp / 8
	hasAlpha := false
	if bpp == 32 {
		for y := 0; y < h && !hasAlpha; y++ {
			rowOff := offset + y*stride
			for x := 0; x < w; x++ {
				if dib[rowOff+x*4+3] != 0 {
					hasAlpha = true
					break
				}
			}
		}
	}
	for y := 0; y < h; y++ {
		srcY := y
		if !topDown {
			srcY = h - 1 - y
		}
		row := dib[offset+srcY*stride : offset+srcY*stride+w*bytesPerPx]
		for x := 0; x < w; x++ {
			px := row[x*bytesPerPx:]
			a := byte(255)
			if bpp == 32 && hasAlpha {
				a = px[3]
			}
			img.SetNRGBA(x, y, color.NRGBA{R: px[2], G: px[1], B: px[0], A: a})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	if out.Len() > MaxImageBytes {
		return nil, errors.New(localize.Text("剪贴板图片超过 10 MiB 上限"))
	}
	return out.Bytes(), nil
}

// PNGToDIB converts PNG bytes into a Windows CF_DIB (40-byte BITMAPINFOHEADER
// + bottom-up 32-bit BGRA pixels) so native Windows applications can paste it.
func PNGToDIB(pngBytes []byte) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageDim || cfg.Height > MaxImageDim || int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	stride := w * 4
	total := 40 + stride*h
	if total > 128<<20 {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
	dib := make([]byte, total)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(h)))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], 0) // BI_RGB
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
	return dib, nil
}
