package clipboard

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"gopurr/internal/localize"
)

var pngSignature = [8]byte{137, 80, 78, 71, 13, 10, 26, 10}

// validatePNGStructure validates the PNG container signature, chunk boundaries,
// IEEE CRC-32 checksums over [type||data], IHDR-first/IEND-last ordering with
// no trailing bytes, and at least one non-empty IDAT chunk without decompressing
// the pixel grid.
func validatePNGStructure(raw []byte) error {
	if len(raw) < len(pngSignature)+12 || !bytes.Equal(raw[:8], pngSignature[:]) {
		return errors.New("invalid PNG signature")
	}
	pos := 8
	chunkIdx := 0
	seenIHDR := false
	seenIDAT := false
	seenIEND := false

	for pos < len(raw) {
		if seenIEND {
			return errors.New("trailing bytes after PNG IEND")
		}
		if len(raw)-pos < 12 {
			return errors.New("truncated PNG chunk")
		}
		chunkLen := uint64(binary.BigEndian.Uint32(raw[pos : pos+4]))
		if chunkLen > 0x7fffffff || chunkLen > uint64(len(raw)-pos-12) {
			return errors.New("PNG chunk length out of bounds")
		}
		typ := raw[pos+4 : pos+8]
		for _, c := range typ {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
				return errors.New("invalid PNG chunk type")
			}
		}
		dataStart := pos + 8
		dataEnd := dataStart + int(chunkLen)
		wantCRC := binary.BigEndian.Uint32(raw[dataEnd : dataEnd+4])
		if crc32.ChecksumIEEE(raw[pos+4:dataEnd]) != wantCRC {
			return errors.New("PNG chunk CRC mismatch")
		}
		switch {
		case chunkIdx == 0:
			if string(typ) != "IHDR" || chunkLen != 13 {
				return errors.New("PNG missing valid leading IHDR")
			}
			seenIHDR = true
		case string(typ) == "IHDR":
			return errors.New("duplicate PNG IHDR")
		case string(typ) == "IDAT":
			if chunkLen > 0 {
				seenIDAT = true
			}
		case string(typ) == "IEND":
			if chunkLen != 0 {
				return errors.New("non-empty PNG IEND")
			}
			seenIEND = true
		}
		pos = dataEnd + 4
		chunkIdx++
	}
	if !seenIHDR || !seenIDAT || !seenIEND {
		return errors.New("incomplete PNG chunk stream")
	}
	return nil
}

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
	if format == "png" {
		if err := validatePNGStructure(raw); err != nil {
			return nil, errors.New(localize.Text("剪贴板图片解码失败"))
		}
		return append([]byte(nil), raw...), nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New(localize.Text("剪贴板图片解码失败"))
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
			row := dib[offset+y*stride : offset+y*stride+w*4]
			for i := 3; i < len(row); i += 4 {
				if row[i] != 0 {
					hasAlpha = true
					break
				}
			}
		}
	}
	rowWidthBytes := w * 4
	for y := 0; y < h; y++ {
		srcY := y
		if !topDown {
			srcY = h - 1 - y
		}
		srcRow := dib[offset+srcY*stride : offset+srcY*stride+w*bytesPerPx]
		dstRow := img.Pix[y*img.Stride : y*img.Stride+rowWidthBytes]
		_ = dstRow[rowWidthBytes-1]
		switch {
		case bpp == 32 && hasAlpha:
			_ = srcRow[rowWidthBytes-1]
			for i := 0; i < rowWidthBytes; i += 4 {
				dstRow[i+0] = srcRow[i+2]
				dstRow[i+1] = srcRow[i+1]
				dstRow[i+2] = srcRow[i+0]
				dstRow[i+3] = srcRow[i+3]
			}
		case bpp == 32:
			_ = srcRow[rowWidthBytes-1]
			for i := 0; i < rowWidthBytes; i += 4 {
				dstRow[i+0] = srcRow[i+2]
				dstRow[i+1] = srcRow[i+1]
				dstRow[i+2] = srcRow[i+0]
				dstRow[i+3] = 255
			}
		default:
			_ = srcRow[w*3-1]
			for si, di := 0, 0; di < rowWidthBytes; si, di = si+3, di+4 {
				dstRow[di+0] = srcRow[si+2]
				dstRow[di+1] = srcRow[si+1]
				dstRow[di+2] = srcRow[si+0]
				dstRow[di+3] = 255
			}
		}
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, img); err != nil {
		return nil, err
	}
	if out.Len() > MaxImageBytes {
		out.Reset()
		enc.CompressionLevel = png.BestCompression
		if err := enc.Encode(&out, img); err != nil {
			return nil, err
		}
		if out.Len() > MaxImageBytes {
			return nil, errors.New(localize.Text("剪贴板图片超过 10 MiB 上限"))
		}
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
	return imageToDIB(img)
}

func imageToDIB(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > MaxImageDim || h > MaxImageDim || int64(w)*int64(h) > MaxImagePixels {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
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

	switch src := img.(type) {
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			off := src.PixOffset(b.Min.X, b.Min.Y+y)
			srcRow := src.Pix[off : off+stride]
			dstRow := dib[40+(h-1-y)*stride : 40+(h-y)*stride]
			_ = srcRow[stride-1]
			_ = dstRow[stride-1]
			for i := 0; i < stride; i += 4 {
				dstRow[i+0] = srcRow[i+2]
				dstRow[i+1] = srcRow[i+1]
				dstRow[i+2] = srcRow[i+0]
				dstRow[i+3] = srcRow[i+3]
			}
		}
	case *image.RGBA:
		for y := 0; y < h; y++ {
			off := src.PixOffset(b.Min.X, b.Min.Y+y)
			srcRow := src.Pix[off : off+stride]
			dstRow := dib[40+(h-1-y)*stride : 40+(h-y)*stride]
			_ = srcRow[stride-1]
			_ = dstRow[stride-1]
			for i := 0; i < stride; i += 4 {
				a := srcRow[i+3]
				switch a {
				case 0xff:
					dstRow[i+0] = srcRow[i+2]
					dstRow[i+1] = srcRow[i+1]
					dstRow[i+2] = srcRow[i+0]
					dstRow[i+3] = 0xff
				case 0:
					dstRow[i+0] = 0
					dstRow[i+1] = 0
					dstRow[i+2] = 0
					dstRow[i+3] = 0
				default:
					a32 := uint32(a)
					dstRow[i+0] = uint8(((uint32(srcRow[i+2]) * 0xffff) / a32) >> 8)
					dstRow[i+1] = uint8(((uint32(srcRow[i+1]) * 0xffff) / a32) >> 8)
					dstRow[i+2] = uint8(((uint32(srcRow[i+0]) * 0xffff) / a32) >> 8)
					dstRow[i+3] = a
				}
			}
		}
	case *image.YCbCr:
		for y := 0; y < h; y++ {
			sy := b.Min.Y + y
			yOff := src.YOffset(b.Min.X, sy)
			dstRow := dib[40+(h-1-y)*stride : 40+(h-y)*stride]
			_ = dstRow[stride-1]
			switch src.SubsampleRatio {
			case image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio440:
				cOff := src.COffset(b.Min.X, sy)
				yRow := src.Y[yOff : yOff+w]
				cbRow := src.Cb[cOff : cOff+w]
				crRow := src.Cr[cOff : cOff+w]
				for x := 0; x < w; x++ {
					r, g, bl := ycbcrToRGB8(yRow[x], cbRow[x], crRow[x])
					di := x * 4
					dstRow[di+0] = bl
					dstRow[di+1] = g
					dstRow[di+2] = r
					dstRow[di+3] = 0xff
				}
			default:
				yRow := src.Y[yOff : yOff+w]
				for x := 0; x < w; x++ {
					ci := src.COffset(b.Min.X+x, sy)
					r, g, bl := ycbcrToRGB8(yRow[x], src.Cb[ci], src.Cr[ci])
					di := x * 4
					dstRow[di+0] = bl
					dstRow[di+1] = g
					dstRow[di+2] = r
					dstRow[di+3] = 0xff
				}
			}
		}
	default:
		for y := 0; y < h; y++ {
			dstRow := dib[40+(h-1-y)*stride : 40+(h-y)*stride]
			_ = dstRow[stride-1]
			for x := 0; x < w; x++ {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				dstRow[x*4+0] = c.B
				dstRow[x*4+1] = c.G
				dstRow[x*4+2] = c.R
				dstRow[x*4+3] = c.A
			}
		}
	}
	return dib, nil
}

func ycbcrToRGB8(y, cb, cr uint8) (r, g, b uint8) {
	yy1 := int32(y) * 0x10101
	cb1 := int32(cb) - 128
	cr1 := int32(cr) - 128

	rv := yy1 + 91881*cr1
	if uint32(rv)&0xff000000 == 0 {
		rv >>= 8
	} else {
		rv = ^(rv >> 31) & 0xffff
	}
	gv := yy1 - 22554*cb1 - 46802*cr1
	if uint32(gv)&0xff000000 == 0 {
		gv >>= 8
	} else {
		gv = ^(gv >> 31) & 0xffff
	}
	bv := yy1 + 116130*cb1
	if uint32(bv)&0xff000000 == 0 {
		bv >>= 8
	} else {
		bv = ^(bv >> 31) & 0xffff
	}
	return uint8(rv >> 8), uint8(gv >> 8), uint8(bv >> 8)
}
