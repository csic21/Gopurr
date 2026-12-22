package clipboard

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strings"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"gopurr/internal/localize"
)

var pngSignature = [8]byte{137, 80, 78, 71, 13, 10, 26, 10}

const (
	dibHeaderV1Size = 40  // BITMAPINFOHEADER
	dibHeaderV2Size = 52  // BITMAPV2INFOHEADER (adds R/G/B masks)
	dibHeaderV3Size = 56  // BITMAPV3INFOHEADER (adds A mask)
	dibHeaderV5Size = 124 // BITMAPV5HEADER

	biRGB            = 0
	biBitfields      = 3
	biAlphaBitfields = 6

	lcsSRGB     = 0x73524742 // 'sRGB'
	lcsGMImages = 4
	maxGIFFrames      = 512
	maxGIFTotalPixels = MaxImagePixels * 2
)

func checkImageBounds(w, h int) error {
	if w <= 0 || h <= 0 || w > MaxImageDim || h > MaxImageDim || int64(w)*int64(h) > MaxImagePixels {
		return errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
	return nil
}

// checkGIFBounds scans GIF block headers without decoding pixels, rejecting
// animated GIFs whose frame count or cumulative decoded pixel area exceeds
// safe memory bounds.
func checkGIFBounds(raw []byte) (int, error) {
	if len(raw) < 13 || (!bytes.HasPrefix(raw, []byte("GIF87a")) && !bytes.HasPrefix(raw, []byte("GIF89a"))) {
		return 0, errors.New("invalid GIF header")
	}
	canvasW := int(binary.LittleEndian.Uint16(raw[6:8]))
	canvasH := int(binary.LittleEndian.Uint16(raw[8:10]))
	if err := checkImageBounds(canvasW, canvasH); err != nil {
		return 0, err
	}
	pos := 13
	if packed := raw[10]; packed&0x80 != 0 {
		gctSize := 3 * (1 << (uint(packed&0x07) + 1))
		if pos+gctSize > len(raw) {
			return 0, errors.New("truncated GIF global color table")
		}
		pos += gctSize
	}
	skipSubBlocks := func() error {
		for {
			if pos >= len(raw) {
				return errors.New("truncated GIF sub-block")
			}
			n := int(raw[pos])
			pos++
			if n == 0 {
				return nil
			}
			if pos+n > len(raw) {
				return errors.New("truncated GIF sub-block data")
			}
			pos += n
		}
	}
	frames := 0
	var totalPixels int64
	for pos < len(raw) {
		switch raw[pos] {
		case 0x3B: // Trailer
			if frames == 0 {
				return 0, errors.New("GIF contains no image frames")
			}
			return frames, nil
		case 0x21: // Extension introducer
			if pos+2 > len(raw) {
				return 0, errors.New("truncated GIF extension")
			}
			pos += 2 // introducer + label
			if err := skipSubBlocks(); err != nil {
				return 0, err
			}
		case 0x2C: // Image descriptor
			if pos+10 > len(raw) {
				return 0, errors.New("truncated GIF image descriptor")
			}
			fw := int(binary.LittleEndian.Uint16(raw[pos+5 : pos+7]))
			fh := int(binary.LittleEndian.Uint16(raw[pos+7 : pos+9]))
			packed := raw[pos+9]
			pos += 10
			if err := checkImageBounds(fw, fh); err != nil {
				return 0, err
			}
			frames++
			if frames > maxGIFFrames {
				return 0, errors.New(localize.Text("剪贴板图片帧数超出安全限制"))
			}
			totalPixels += int64(fw) * int64(fh)
			if totalPixels > maxGIFTotalPixels {
				return 0, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
			}
			if packed&0x80 != 0 {
				lctSize := 3 * (1 << (uint(packed&0x07) + 1))
				if pos+lctSize > len(raw) {
					return 0, errors.New("truncated GIF local color table")
				}
				pos += lctSize
			}
			if pos >= len(raw) {
				return 0, errors.New("truncated GIF LZW minimum code size")
			}
			pos++ // LZW minimum code size
			if err := skipSubBlocks(); err != nil {
				return 0, err
			}
		default:
			return 0, errors.New("invalid GIF block introducer")
		}
	}
	if frames == 0 {
		return 0, errors.New("GIF contains no image frames")
	}
	return frames, nil
}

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
// decompression bombs) and normalizes supported formats (PNG/JPEG/GIF/TIFF/WebP/BMP)
// into canonical PNG bytes bounded by MaxImageBytes. Raw uncompressed formats
// such as macOS Retina TIFFs may be up to MaxRawImageBytes before compression.
func NormalizeImage(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, ErrEmpty
	}
	if len(raw) > MaxRawImageBytes {
		return nil, errors.New(localize.Text("剪贴板图片超过大小上限"))
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New(localize.Text("不支持或损坏的图片格式"))
	}
	if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	if format == "png" {
		if len(raw) > MaxImageBytes {
			return nil, errors.New(localize.Text("剪贴板图片超过 25 MiB 上限"))
		}
		if err := validatePNGStructure(raw); err != nil {
			return nil, errors.New(localize.Text("剪贴板图片解码失败"))
		}
		return append([]byte(nil), raw...), nil
	}
	if format == "gif" {
		if _, err := checkGIFBounds(raw); err != nil {
			return nil, err
		}
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New(localize.Text("剪贴板图片解码失败"))
	}
	return encodeBoundedPNG(img, png.DefaultCompression)
}

// preservedImageMIMEs are encodings carried on the wire unchanged instead of
// being transcoded to PNG first.
func isPreservedImageMIME(mime string) bool {
	switch mime {
	case MIMEImage, MIMEJPEG, MIMEWebP, MIMEGIF:
		return true
	}
	return false
}

// prepareImageForWire validates a clipboard image and returns the MIME and
// bytes to put on the wire: PNG/JPEG/WebP/GIF keep their original encoding
// (bounded by MaxImageBytes), everything else is normalized to PNG. The
// returned slice is always a fresh copy; callers may clear raw immediately.
func prepareImageForWire(raw []byte) (string, []byte, error) {
	if len(raw) == 0 {
		return "", nil, ErrEmpty
	}
	if len(raw) > MaxRawImageBytes {
		return "", nil, errors.New(localize.Text("剪贴板图片超过大小上限"))
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", nil, errors.New(localize.Text("不支持或损坏的图片格式"))
	}
	if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
		return "", nil, err
	}
	switch format {
	case "png":
		if len(raw) > MaxImageBytes {
			return "", nil, errors.New(localize.Text("剪贴板图片超过 25 MiB 上限"))
		}
		if err := validatePNGStructure(raw); err != nil {
			return "", nil, errors.New(localize.Text("剪贴板图片解码失败"))
		}
		return MIMEImage, append([]byte(nil), raw...), nil
	case "jpeg":
		if len(raw) > MaxImageBytes {
			return "", nil, errors.New(localize.Text("剪贴板图片超过 25 MiB 上限"))
		}
		if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
			return "", nil, errors.New(localize.Text("剪贴板图片解码失败"))
		}
		return MIMEJPEG, append([]byte(nil), raw...), nil
	case "gif":
		if len(raw) > MaxImageBytes {
			return "", nil, errors.New(localize.Text("剪贴板图片超过 25 MiB 上限"))
		}
		if _, err := checkGIFBounds(raw); err != nil {
			return "", nil, err
		}
		g, err := gif.DecodeAll(bytes.NewReader(raw))
		if err != nil || len(g.Image) == 0 {
			return "", nil, errors.New(localize.Text("剪贴板图片解码失败"))
		}
		return MIMEGIF, append([]byte(nil), raw...), nil
	case "webp":
		if len(raw) > MaxImageBytes {
			return "", nil, errors.New(localize.Text("剪贴板图片超过 25 MiB 上限"))
		}
		if !isWebPContainer(raw) {
			return "", nil, errors.New(localize.Text("剪贴板图片解码失败"))
		}
		return MIMEWebP, append([]byte(nil), raw...), nil
	}
	norm, err := NormalizeImage(raw)
	if err != nil {
		return "", nil, err
	}
	return MIMEImage, norm, nil
}

func isWebPContainer(raw []byte) bool {
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WEBP" {
		return false
	}
	riffSize := binary.LittleEndian.Uint32(raw[4:8])
	return int64(riffSize)+8 <= int64(len(raw))
}

// validateReceivedImage checks an inbound image whose encoding is declared
// by mime: container magic, dimensions/pixel bounds, and a full decode for
// JPEG/GIF (WebP is container-checked, as animated variants may not decode
// with the still-image decoder).
func validateReceivedImage(raw []byte, mime string, maxBytes int) error {
	if len(raw) == 0 || len(raw) > maxBytes {
		return errors.New("invalid image payload size")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid image header")
	}
	if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
		return errors.New("image dimensions exceed safe bounds")
	}
	wantFormat := map[string]string{
		MIMEImage: "png",
		MIMEJPEG:  "jpeg",
		MIMEWebP:  "webp",
		MIMEGIF:   "gif",
	}[mime]
	if wantFormat == "" || format != wantFormat {
		return errors.New("image format does not match declared MIME")
	}
	switch format {
	case "png":
		return validateReceivedPNG(raw, maxBytes)
	case "jpeg":
		if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
			return errors.New("corrupt JPEG pixel stream")
		}
	case "gif":
		if _, err := checkGIFBounds(raw); err != nil {
			return errors.New("corrupt or unsafe GIF stream")
		}
		g, err := gif.DecodeAll(bytes.NewReader(raw))
		if err != nil || len(g.Image) == 0 {
			return errors.New("corrupt GIF stream")
		}
	case "webp":
		if !isWebPContainer(raw) {
			return errors.New("corrupt WebP container")
		}
	}
	return nil
}

func encodeBoundedPNG(img image.Image, initial png.CompressionLevel) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: initial}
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
			return nil, errors.New(localize.Text("剪贴板图片编码后仍超过 25 MiB 上限"))
		}
	}
	return buf.Bytes(), nil
}

// EncodeTIFF decodes a bounded wire image (PNG, JPEG, WebP, or GIF) and
// encodes it as a TIFF representation for macOS pasteboard companion
// compatibility (public.tiff alongside public.png).
func EncodeTIFF(imgBytes []byte) ([]byte, error) {
	img, err := decodeBoundedPNG(imgBytes)
	if err != nil {
		return nil, err
	}

	// Preserve palette alpha and normalize non-zero bounds for x/image/tiff.
	encImg := img
	b := img.Bounds()
	switch img.(type) {
	case *image.NRGBA, *image.RGBA, *image.NRGBA64, *image.RGBA64, *image.Gray, *image.Gray16:
		if b.Min.X != 0 || b.Min.Y != 0 {
			encImg = toNRGBA(img)
		}
	default:
		encImg = toNRGBA(img)
	}

	comp := tiff.Deflate
	if int64(b.Dx())*int64(b.Dy())*4 <= 64<<20 {
		comp = tiff.Uncompressed
	}
	var buf bytes.Buffer
	if err := tiff.Encode(&buf, encImg, &tiff.Options{Compression: comp}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		dstRow := dst.Pix[y*dst.Stride : y*dst.Stride+w*4]
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			dstRow[x*4+0] = c.R
			dstRow[x*4+1] = c.G
			dstRow[x*4+2] = c.B
			dstRow[x*4+3] = c.A
		}
	}
	return dst
}

type bitMaskChannel struct {
	mask  uint32
	shift uint
	max   uint32
}

func parseBitMask(mask uint32) (bitMaskChannel, bool) {
	if mask == 0 {
		return bitMaskChannel{}, true
	}
	shift := uint(bits.TrailingZeros32(mask))
	shifted := mask >> shift
	ones := uint(bits.OnesCount32(mask))
	if ones == 0 || ones > 32 {
		return bitMaskChannel{}, false
	}
	var expected uint32
	if ones == 32 {
		expected = 0xffffffff
	} else {
		expected = (uint32(1) << ones) - 1
	}
	if shifted != expected {
		return bitMaskChannel{}, false
	}
	return bitMaskChannel{mask: mask, shift: shift, max: expected}, true
}

func (c bitMaskChannel) extract8(px uint32) uint8 {
	if c.max == 0 {
		return 0
	}
	v := (px & c.mask) >> c.shift
	if c.max == 255 {
		return uint8(v)
	}
	return uint8((uint64(v)*255 + uint64(c.max)/2) / uint64(c.max))
}

// DIBToPNG converts a Windows CF_DIB (BITMAPINFOHEADER / V2 / V3 / V4) or
// CF_DIBV5 (BITMAPV5HEADER) payload into canonical PNG bytes. Supports 1/4/8/16/24/32 bpp,
// BI_RGB and BI_BITFIELDS/BI_ALPHABITFIELDS with arbitrary channel masks,
// biClrUsed palette offsets, and top-down or bottom-up row ordering.
func DIBToPNG(dib []byte) ([]byte, error) {
	if len(dib) < dibHeaderV1Size {
		return nil, errors.New(localize.Text("Windows DIB 图片头无效"))
	}
	hdrSize := int(binary.LittleEndian.Uint32(dib[0:4]))
	if hdrSize < dibHeaderV1Size || hdrSize > len(dib) {
		return nil, errors.New(localize.Text("Windows DIB 图片头大小无效"))
	}
	w := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawH32 := int32(binary.LittleEndian.Uint32(dib[8:12]))
	if rawH32 == math.MinInt32 {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}
	topDown := rawH32 < 0
	h := int(rawH32)
	if topDown {
		h = -h
	}
	if err := checkImageBounds(w, h); err != nil {
		return nil, err
	}
	planes := binary.LittleEndian.Uint16(dib[12:14])
	bpp := int(binary.LittleEndian.Uint16(dib[14:16]))
	compression := binary.LittleEndian.Uint32(dib[16:20])
	clrUsed := binary.LittleEndian.Uint32(dib[32:36])

	if planes != 1 {
		return nil, errors.New(localize.Text("不支持的 Windows DIB 格式"))
	}
	switch bpp {
	case 1, 4, 8, 16, 24, 32:
	default:
		return nil, errors.New(localize.Text("不支持的 Windows DIB 色深"))
	}
	switch compression {
	case biRGB:
	case biBitfields, biAlphaBitfields:
		if bpp != 16 && bpp != 32 {
			return nil, errors.New(localize.Text("不支持的 Windows DIB 压缩格式"))
		}
	default:
		return nil, errors.New(localize.Text("不支持的 Windows DIB 压缩格式"))
	}

	var rMask, gMask, bMask, aMask uint32
	paletteOffset := hdrSize
	if compression == biBitfields || compression == biAlphaBitfields {
		if hdrSize == dibHeaderV1Size {
			maskBytes := 12
			if compression == biAlphaBitfields {
				maskBytes = 16
			}
			if hdrSize+maskBytes > len(dib) {
				return nil, errors.New(localize.Text("Windows DIB 位掩码不完整"))
			}
			rMask = binary.LittleEndian.Uint32(dib[40:44])
			gMask = binary.LittleEndian.Uint32(dib[44:48])
			bMask = binary.LittleEndian.Uint32(dib[48:52])
			if compression == biAlphaBitfields {
				aMask = binary.LittleEndian.Uint32(dib[52:56])
			}
			paletteOffset += maskBytes
		} else {
			if hdrSize < dibHeaderV2Size {
				return nil, errors.New(localize.Text("Windows DIB 图片头大小无效"))
			}
			rMask = binary.LittleEndian.Uint32(dib[40:44])
			gMask = binary.LittleEndian.Uint32(dib[44:48])
			bMask = binary.LittleEndian.Uint32(dib[48:52])
			if hdrSize >= dibHeaderV3Size {
				aMask = binary.LittleEndian.Uint32(dib[52:56])
			}
		}
	} else if hdrSize >= dibHeaderV3Size && bpp == 32 {
		// V3/V4/V5 with BI_RGB may still declare an alpha mask.
		aMask = binary.LittleEndian.Uint32(dib[52:56])
	}

	var palette [256]color.NRGBA
	offset := paletteOffset
	if bpp <= 8 {
		nColors := int(clrUsed)
		if nColors == 0 {
			nColors = 1 << bpp
		}
		if nColors < 0 || nColors > 256 {
			return nil, errors.New(localize.Text("Windows DIB 调色板大小无效"))
		}
		palBytes := nColors * 4
		if paletteOffset+palBytes > len(dib) {
			return nil, errors.New(localize.Text("Windows DIB 调色板数据不完整"))
		}
		for i := 0; i < nColors; i++ {
			po := paletteOffset + i*4
			palette[i] = color.NRGBA{
				R: dib[po+2],
				G: dib[po+1],
				B: dib[po+0],
				A: 255,
			}
		}
		for i := nColors; i < 256; i++ {
			palette[i] = color.NRGBA{A: 255}
		}
		offset = paletteOffset + palBytes
	} else if clrUsed > 0 {
		if clrUsed > 65536 {
			return nil, errors.New(localize.Text("Windows DIB 调色板大小无效"))
		}
		palBytes := int64(clrUsed) * 4
		if int64(paletteOffset)+palBytes > int64(len(dib)) {
			return nil, errors.New(localize.Text("Windows DIB 调色板数据不完整"))
		}
		offset = paletteOffset + int(palBytes)
	}

	stride64 := ((int64(w)*int64(bpp) + 31) / 32) * 4
	need64 := int64(offset) + stride64*int64(h)
	if stride64 <= 0 || need64 < int64(offset) || need64 > int64(len(dib)) {
		return nil, errors.New(localize.Text("Windows DIB 像素数据不完整"))
	}
	stride := int(stride64)

	var rCh, gCh, bCh, aCh bitMaskChannel
	if (bpp == 16 || bpp == 32) && (compression == biBitfields || compression == biAlphaBitfields) {
		if rMask == 0 && gMask == 0 && bMask == 0 {
			return nil, errors.New(localize.Text("Windows DIB 位掩码无效"))
		}
		var ok1, ok2, ok3, ok4 bool
		rCh, ok1 = parseBitMask(rMask)
		gCh, ok2 = parseBitMask(gMask)
		bCh, ok3 = parseBitMask(bMask)
		aCh, ok4 = parseBitMask(aMask)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, errors.New(localize.Text("Windows DIB 位掩码无效"))
		}
	} else if bpp == 16 {
		// Standard BI_RGB 16-bit is X1R5G5B5.
		rCh, _ = parseBitMask(0x7C00)
		gCh, _ = parseBitMask(0x03E0)
		bCh, _ = parseBitMask(0x001F)
	}

	hasBI32Alpha := false
	if bpp == 32 && compression == biRGB {
		if aMask != 0 {
			var ok bool
			aCh, ok = parseBitMask(aMask)
			if !ok {
				return nil, errors.New(localize.Text("Windows DIB 位掩码无效"))
			}
			hasBI32Alpha = true
		} else {
			for y := 0; y < h && !hasBI32Alpha; y++ {
				row := dib[offset+y*stride : offset+y*stride+w*4]
				for i := 3; i < len(row); i += 4 {
					if row[i] != 0 {
						hasBI32Alpha = true
						break
					}
				}
			}
		}
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rowWidthBytes := w * 4

	for y := 0; y < h; y++ {
		srcY := y
		if !topDown {
			srcY = h - 1 - y
		}
		srcRow := dib[offset+srcY*stride : offset+srcY*stride+stride]
		dstRow := img.Pix[y*img.Stride : y*img.Stride+rowWidthBytes]
		_ = dstRow[rowWidthBytes-1]

		switch bpp {
		case 32:
			if compression == biRGB && aMask == 0 {
				_ = srcRow[rowWidthBytes-1]
				if hasBI32Alpha {
					for i := 0; i < rowWidthBytes; i += 4 {
						dstRow[i+0] = srcRow[i+2]
						dstRow[i+1] = srcRow[i+1]
						dstRow[i+2] = srcRow[i+0]
						dstRow[i+3] = srcRow[i+3]
					}
				} else {
					for i := 0; i < rowWidthBytes; i += 4 {
						dstRow[i+0] = srcRow[i+2]
						dstRow[i+1] = srcRow[i+1]
						dstRow[i+2] = srcRow[i+0]
						dstRow[i+3] = 255
					}
				}
			} else if compression == biRGB {
				// V3/V4/V5 BI_RGB with explicit aMask.
				_ = srcRow[rowWidthBytes-1]
				for x := 0; x < w; x++ {
					i := x * 4
					px := binary.LittleEndian.Uint32(srcRow[i : i+4])
					dstRow[i+0] = srcRow[i+2]
					dstRow[i+1] = srcRow[i+1]
					dstRow[i+2] = srcRow[i+0]
					dstRow[i+3] = aCh.extract8(px)
				}
			} else if rMask == 0x00FF0000 && gMask == 0x0000FF00 && bMask == 0x000000FF {
				_ = srcRow[rowWidthBytes-1]
				if aMask == 0xFF000000 {
					for i := 0; i < rowWidthBytes; i += 4 {
						dstRow[i+0] = srcRow[i+2]
						dstRow[i+1] = srcRow[i+1]
						dstRow[i+2] = srcRow[i+0]
						dstRow[i+3] = srcRow[i+3]
					}
				} else if aMask == 0 {
					for i := 0; i < rowWidthBytes; i += 4 {
						dstRow[i+0] = srcRow[i+2]
						dstRow[i+1] = srcRow[i+1]
						dstRow[i+2] = srcRow[i+0]
						dstRow[i+3] = 255
					}
				} else {
					for x := 0; x < w; x++ {
						i := x * 4
						px := binary.LittleEndian.Uint32(srcRow[i : i+4])
						dstRow[i+0] = srcRow[i+2]
						dstRow[i+1] = srcRow[i+1]
						dstRow[i+2] = srcRow[i+0]
						dstRow[i+3] = aCh.extract8(px)
					}
				}
			} else {
				_ = srcRow[rowWidthBytes-1]
				for x := 0; x < w; x++ {
					i := x * 4
					px := binary.LittleEndian.Uint32(srcRow[i : i+4])
					dstRow[i+0] = rCh.extract8(px)
					dstRow[i+1] = gCh.extract8(px)
					dstRow[i+2] = bCh.extract8(px)
					if aMask != 0 {
						dstRow[i+3] = aCh.extract8(px)
					} else {
						dstRow[i+3] = 255
					}
				}
			}
		case 24:
			_ = srcRow[w*3-1]
			for si, di := 0, 0; di < rowWidthBytes; si, di = si+3, di+4 {
				dstRow[di+0] = srcRow[si+2]
				dstRow[di+1] = srcRow[si+1]
				dstRow[di+2] = srcRow[si+0]
				dstRow[di+3] = 255
			}
		case 16:
			_ = srcRow[w*2-1]
			for x := 0; x < w; x++ {
				px := uint32(binary.LittleEndian.Uint16(srcRow[x*2 : x*2+2]))
				di := x * 4
				dstRow[di+0] = rCh.extract8(px)
				dstRow[di+1] = gCh.extract8(px)
				dstRow[di+2] = bCh.extract8(px)
				if aMask != 0 {
					dstRow[di+3] = aCh.extract8(px)
				} else {
					dstRow[di+3] = 255
				}
			}
		case 8:
			_ = srcRow[w-1]
			for x := 0; x < w; x++ {
				c := palette[srcRow[x]]
				di := x * 4
				dstRow[di+0] = c.R
				dstRow[di+1] = c.G
				dstRow[di+2] = c.B
				dstRow[di+3] = 255
			}
		case 4:
			for x := 0; x < w; x++ {
				b := srcRow[x>>1]
				var idx byte
				if x&1 == 0 {
					idx = (b >> 4) & 0x0f
				} else {
					idx = b & 0x0f
				}
				c := palette[idx]
				di := x * 4
				dstRow[di+0] = c.R
				dstRow[di+1] = c.G
				dstRow[di+2] = c.B
				dstRow[di+3] = 255
			}
		case 1:
			for x := 0; x < w; x++ {
				idx := (srcRow[x>>3] >> (7 - uint(x&7))) & 1
				c := palette[idx]
				di := x * 4
				dstRow[di+0] = c.R
				dstRow[di+1] = c.G
				dstRow[di+2] = c.B
				dstRow[di+3] = 255
			}
		}
	}

	return encodeBoundedPNG(img, png.BestSpeed)
}

// PNGToDIBV5 converts PNG bytes into a Windows CF_DIBV5 payload (124-byte
// BITMAPV5HEADER with BI_BITFIELDS, explicit BGRA masks, LCS_sRGB color space,
// and bottom-up 32-bit straight-alpha BGRA pixels).
func PNGToDIBV5(pngBytes []byte) ([]byte, error) {
	img, err := decodeBoundedPNG(pngBytes)
	if err != nil {
		return nil, err
	}
	return imageToDIBV5(img)
}

// PNGToDIB converts PNG bytes into a Windows CF_DIB payload (40-byte
// BITMAPINFOHEADER, BI_RGB, bottom-up 32-bit BGRX composited over opaque white)
// so legacy GDI apps (Paint, Office, older chat apps) never render black boxes
// around transparent regions.
func PNGToDIB(pngBytes []byte) ([]byte, error) {
	img, err := decodeBoundedPNG(pngBytes)
	if err != nil {
		return nil, err
	}
	return imageToDIBWhiteOpaque(img)
}

// encodeDIBPair decodes raw once and produces both CF_DIBV5 (straight-alpha
// BGRA) and legacy CF_DIB (BGRX composited over opaque white) payloads.
func encodeDIBPair(raw []byte) (dibV5, dib []byte, err error) {
	img, err := decodeBoundedPNG(raw)
	if err != nil {
		return nil, nil, err
	}
	dibV5, err = imageToDIBV5(img)
	if err != nil {
		return nil, nil, err
	}
	dib, err = imageToDIBWhiteOpaque(img)
	if err != nil {
		clear(dibV5)
		return nil, nil, err
	}
	return dibV5, dib, nil
}

// decodeBoundedPNG decodes a bounded image in PNG or any preserved original
// encoding (JPEG/WebP/GIF). Despite the name it is the shared decoder for
// TIFF/DIB companion generation from wire images.
func decodeBoundedPNG(pngBytes []byte) (image.Image, error) {
	if len(pngBytes) == 0 {
		return nil, ErrEmpty
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, err
	}
	if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(pngBytes))
	return img, err
}

func imageToDIBV5(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if err := checkImageBounds(w, h); err != nil {
		return nil, err
	}
	stride := w * 4
	pixSize := int64(stride) * int64(h)
	total := int64(dibHeaderV5Size) + pixSize
	if total > MaxRawImageBytes+dibHeaderV5Size {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}

	dib := make([]byte, int(total))
	binary.LittleEndian.PutUint32(dib[0:4], dibHeaderV5Size)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(h)))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], biBitfields)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(pixSize))
	binary.LittleEndian.PutUint32(dib[40:44], 0x00FF0000) // bV5RedMask
	binary.LittleEndian.PutUint32(dib[44:48], 0x0000FF00) // bV5GreenMask
	binary.LittleEndian.PutUint32(dib[48:52], 0x000000FF) // bV5BlueMask
	binary.LittleEndian.PutUint32(dib[52:56], 0xFF000000) // bV5AlphaMask
	binary.LittleEndian.PutUint32(dib[56:60], lcsSRGB)    // bV5CSType
	binary.LittleEndian.PutUint32(dib[108:112], lcsGMImages)

	writeBottomUpBGRA(dib[dibHeaderV5Size:], img, false)
	return dib, nil
}

func imageToDIBWhiteOpaque(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if err := checkImageBounds(w, h); err != nil {
		return nil, err
	}
	stride := w * 4
	pixSize := int64(stride) * int64(h)
	total := int64(dibHeaderV1Size) + pixSize
	if total > MaxRawImageBytes+dibHeaderV1Size {
		return nil, errors.New(localize.Text("剪贴板图片尺寸超出安全限制"))
	}

	dib := make([]byte, int(total))
	binary.LittleEndian.PutUint32(dib[0:4], dibHeaderV1Size)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(h)))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	binary.LittleEndian.PutUint32(dib[16:20], biRGB)
	binary.LittleEndian.PutUint32(dib[20:24], uint32(pixSize))

	writeBottomUpBGRA(dib[dibHeaderV1Size:], img, true)
	return dib, nil
}

func compositeOverWhite(c, a uint8) uint8 {
	if a == 255 {
		return c
	}
	if a == 0 {
		return 255
	}
	return uint8((uint32(c)*uint32(a) + 255*uint32(255-a) + 127) / 255)
}

func compositePremulOverWhite(p, a uint8) uint8 {
	v := uint32(p) + uint32(255-a)
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func writeBottomUpBGRA(dst []byte, img image.Image, whiteMatte bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	stride := w * 4

	switch src := img.(type) {
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			off := src.PixOffset(b.Min.X, b.Min.Y+y)
			srcRow := src.Pix[off : off+stride]
			dstRow := dst[(h-1-y)*stride : (h-y)*stride]
			_ = srcRow[stride-1]
			_ = dstRow[stride-1]
			if whiteMatte {
				for i := 0; i < stride; i += 4 {
					a := srcRow[i+3]
					dstRow[i+0] = compositeOverWhite(srcRow[i+2], a)
					dstRow[i+1] = compositeOverWhite(srcRow[i+1], a)
					dstRow[i+2] = compositeOverWhite(srcRow[i+0], a)
					dstRow[i+3] = 0xff
				}
			} else {
				for i := 0; i < stride; i += 4 {
					dstRow[i+0] = srcRow[i+2]
					dstRow[i+1] = srcRow[i+1]
					dstRow[i+2] = srcRow[i+0]
					dstRow[i+3] = srcRow[i+3]
				}
			}
		}
	case *image.RGBA:
		for y := 0; y < h; y++ {
			off := src.PixOffset(b.Min.X, b.Min.Y+y)
			srcRow := src.Pix[off : off+stride]
			dstRow := dst[(h-1-y)*stride : (h-y)*stride]
			_ = srcRow[stride-1]
			_ = dstRow[stride-1]
			if whiteMatte {
				for i := 0; i < stride; i += 4 {
					a := srcRow[i+3]
					dstRow[i+0] = compositePremulOverWhite(srcRow[i+2], a)
					dstRow[i+1] = compositePremulOverWhite(srcRow[i+1], a)
					dstRow[i+2] = compositePremulOverWhite(srcRow[i+0], a)
					dstRow[i+3] = 0xff
				}
			} else {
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
		}
	case *image.YCbCr:
		for y := 0; y < h; y++ {
			sy := b.Min.Y + y
			yOff := src.YOffset(b.Min.X, sy)
			dstRow := dst[(h-1-y)*stride : (h-y)*stride]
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
			dstRow := dst[(h-1-y)*stride : (h-y)*stride]
			_ = dstRow[stride-1]
			for x := 0; x < w; x++ {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				if whiteMatte {
					dstRow[x*4+0] = compositeOverWhite(c.B, c.A)
					dstRow[x*4+1] = compositeOverWhite(c.G, c.A)
					dstRow[x*4+2] = compositeOverWhite(c.R, c.A)
					dstRow[x*4+3] = 0xff
				} else {
					dstRow[x*4+0] = c.B
					dstRow[x*4+1] = c.G
					dstRow[x*4+2] = c.R
					dstRow[x*4+3] = c.A
				}
			}
		}
	}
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

// shouldFallbackFileToImage checks whether a single file-URL/CF_HDROP path
// paired with an image flavor on the clipboard looks like a missing or
// internal chat-app cache image (such as WeChat/QQ MessageTemp `.pic` files)
// that should fall through to the bitmap image reader instead of syncing as a file.
func shouldFallbackFileToImage(p string) bool {
	if strings.TrimSpace(p) == "" {
		return true
	}
	info, err := os.Lstat(p)
	if err != nil {
		return true
	}
	if info.IsDir() {
		return false
	}
	ext := strings.ToLower(filepath.Ext(p))
	switch ext {
	case ".pic", ".tmp", ".temp", ".dat", ".cache":
		return true
	case "":
		low := strings.ToLower(filepath.ToSlash(p))
		for _, hint := range []string{"/messagetemp/", "/temp/", "/tmp/", "/caches/", "/appdata/local/temp/", "wechat", "tencent"} {
			if strings.Contains(low, hint) {
				return true
			}
		}
	}
	return false
}

func isRasterImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".heic", ".heif":
		return true
	default:
		return false
	}
}

// imagePayloadFromBytes turns a single raster file's bytes into the same
// canonical PNG payload used for screenshots. Animated GIFs return ok=false
// so the original file (and its animation) is transferred unchanged.
func imagePayloadFromBytes(raw []byte) (Payload, bool) {
	defer clear(raw)
	if len(raw) == 0 || int64(len(raw)) > MaxRawImageBytes {
		return Payload{}, false
	}
	if len(raw) >= 6 && bytes.HasPrefix(raw, []byte("GIF8")) {
		frames, err := checkGIFBounds(raw)
		if err != nil || frames > 1 {
			return Payload{}, false
		}
	}
	mime, data, err := prepareImageForWire(raw)
	if err != nil {
		return Payload{}, false
	}
	return Payload{
		Kind:   KindImage,
		MIME:   mime,
		Data:   data,
		SHA256: sha256.Sum256(data),
	}, true
}

// imagePayloadFromFile reads one local raster image. A permission error is
// returned so the caller can explain it; other mismatches return ok=false
// and a nil error so the file can still be synced as a file.
func imagePayloadFromFile(path string) (Payload, bool, error) {
	if !isRasterImageName(path) {
		return Payload{}, false, nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return Payload{}, false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxRawImageBytes {
		return Payload{}, false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Payload{}, false, err
	}
	if int64(len(raw)) > MaxRawImageBytes {
		clear(raw)
		return Payload{}, false, nil
	}
	payload, ok := imagePayloadFromBytes(raw)
	return payload, ok, nil
}

func friendlyFileReadError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrPermission) {
		return errors.New(localize.Text("无法读取该文件，请在系统设置的隐私与安全性中允许 Gopurr 访问此文件夹"))
	}
	return err
}

func imagePayloadFromManifest(m FileManifest) (Payload, bool, error) {
	if len(m.Entries) != 1 || len(m.Sources) != 1 || m.Entries[0].IsDir {
		return Payload{}, false, nil
	}
	if !isRasterImageName(m.Sources[0]) && !isRasterImageName(m.Entries[0].RelPath) {
		return Payload{}, false, nil
	}
	return imagePayloadFromFile(m.Sources[0])
}
