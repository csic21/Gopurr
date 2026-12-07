package applications

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf16"
)

const (
	bplistMagic   = "bplist00"
	bplistTrailer = 32
	maxPlistDepth = 64
)

var errInvalidBinaryPlist = errors.New("invalid binary plist")

type bplistParser struct {
	data              []byte
	objectTableEnd    int
	offsetTableOffset int
	offsetIntSize     int
	objectRefSize     int
	numObjects        uint64
	topObject         uint64
}

func newBinaryPlistParser(data []byte) (*bplistParser, error) {
	if len(data) < len(bplistMagic)+bplistTrailer {
		return nil, fmt.Errorf("%w: file too short", errInvalidBinaryPlist)
	}
	if string(data[:len(bplistMagic)]) != bplistMagic {
		return nil, fmt.Errorf("%w: bad magic header", errInvalidBinaryPlist)
	}
	trailer := data[len(data)-bplistTrailer:]
	offsetIntSize := int(trailer[6])
	objectRefSize := int(trailer[7])
	if !isValidPlistIntSize(offsetIntSize) || !isValidPlistIntSize(objectRefSize) {
		return nil, fmt.Errorf("%w: invalid integer sizes", errInvalidBinaryPlist)
	}
	numObjects := binary.BigEndian.Uint64(trailer[8:16])
	topObject := binary.BigEndian.Uint64(trailer[16:24])
	offsetTableOffset := binary.BigEndian.Uint64(trailer[24:32])
	if numObjects == 0 || topObject >= numObjects {
		return nil, fmt.Errorf("%w: invalid object counts", errInvalidBinaryPlist)
	}
	offsetTableEnd := uint64(len(data) - bplistTrailer)
	if offsetTableOffset < uint64(len(bplistMagic)) || offsetTableOffset > offsetTableEnd {
		return nil, fmt.Errorf("%w: offset table out of bounds", errInvalidBinaryPlist)
	}
	avail := offsetTableEnd - offsetTableOffset
	if numObjects > avail/uint64(offsetIntSize) {
		return nil, fmt.Errorf("%w: offset table truncated", errInvalidBinaryPlist)
	}
	return &bplistParser{
		data:              data,
		objectTableEnd:    int(offsetTableOffset),
		offsetTableOffset: int(offsetTableOffset),
		offsetIntSize:     offsetIntSize,
		objectRefSize:     objectRefSize,
		numObjects:        numObjects,
		topObject:         topObject,
	}, nil
}

func isValidPlistIntSize(n int) bool {
	return n == 1 || n == 2 || n == 4 || n == 8
}

func (p *bplistParser) readSizedUint(off, size int) (uint64, bool) {
	if off < 0 || size < 1 || size > 8 || size > len(p.data)-off {
		return 0, false
	}
	var v uint64
	for i := 0; i < size; i++ {
		v = (v << 8) | uint64(p.data[off+i])
	}
	return v, true
}

func (p *bplistParser) objectOffset(ref uint64) (int, error) {
	if ref >= p.numObjects {
		return 0, fmt.Errorf("%w: object ref %d out of range", errInvalidBinaryPlist, ref)
	}
	pos := p.offsetTableOffset + int(ref)*p.offsetIntSize
	off, ok := p.readSizedUint(pos, p.offsetIntSize)
	if !ok || off < uint64(len(bplistMagic)) || off >= uint64(p.objectTableEnd) {
		return 0, fmt.Errorf("%w: object offset out of bounds", errInvalidBinaryPlist)
	}
	return int(off), nil
}

func (p *bplistParser) objectRef(pos int) (uint64, error) {
	if pos < len(bplistMagic) || p.objectRefSize > p.objectTableEnd-pos {
		return 0, fmt.Errorf("%w: object ref out of bounds", errInvalidBinaryPlist)
	}
	ref, ok := p.readSizedUint(pos, p.objectRefSize)
	if !ok || ref >= p.numObjects {
		return 0, fmt.Errorf("%w: invalid object ref", errInvalidBinaryPlist)
	}
	return ref, nil
}

func (p *bplistParser) readLength(off int, lo byte) (uint64, int, error) {
	if lo != 0x0f {
		return uint64(lo), off + 1, nil
	}
	if off+1 >= p.objectTableEnd {
		return 0, 0, fmt.Errorf("%w: truncated extended length", errInvalidBinaryPlist)
	}
	nextMarker := p.data[off+1]
	if nextMarker>>4 != 0x1 {
		return 0, 0, fmt.Errorf("%w: invalid extended length marker", errInvalidBinaryPlist)
	}
	nibble := nextMarker & 0x0f
	if nibble > 3 {
		return 0, 0, fmt.Errorf("%w: unsupported extended length size", errInvalidBinaryPlist)
	}
	byteLen := 1 << nibble
	if byteLen > p.objectTableEnd-(off+2) {
		return 0, 0, fmt.Errorf("%w: truncated extended length integer", errInvalidBinaryPlist)
	}
	val, ok := p.readSizedUint(off+2, byteLen)
	if !ok || (nibble == 3 && val&(1<<63) != 0) {
		return 0, 0, fmt.Errorf("%w: invalid extended length value", errInvalidBinaryPlist)
	}
	return val, off + 2 + byteLen, nil
}

func (p *bplistParser) decodeStringAt(off int) (string, bool, error) {
	if off < len(bplistMagic) || off >= p.objectTableEnd {
		return "", false, fmt.Errorf("%w: string offset out of bounds", errInvalidBinaryPlist)
	}
	marker := p.data[off]
	hi, lo := marker>>4, marker&0x0f
	if hi != 0x5 && hi != 0x6 {
		return "", false, nil
	}
	length, contentOff, err := p.readLength(off, lo)
	if err != nil {
		return "", false, err
	}
	if hi == 0x5 {
		if length > uint64(p.objectTableEnd-contentOff) {
			return "", false, fmt.Errorf("%w: ASCII string out of bounds", errInvalidBinaryPlist)
		}
		return string(p.data[contentOff : contentOff+int(length)]), true, nil
	}
	if length > uint64(p.objectTableEnd-contentOff)/2 {
		return "", false, fmt.Errorf("%w: UTF-16 string out of bounds", errInvalidBinaryPlist)
	}
	n := int(length)
	raw := p.data[contentOff : contentOff+n*2]
	var stack [64]uint16
	var units []uint16
	if n <= len(stack) {
		units = stack[:n]
	} else {
		units = make([]uint16, n)
	}
	for i := range units {
		units[i] = binary.BigEndian.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(units)), true, nil
}

func (p *bplistParser) decodeObject(ref uint64, depth int) (any, error) {
	if depth > maxPlistDepth {
		return nil, fmt.Errorf("%w: nesting too deep", errInvalidBinaryPlist)
	}
	off, err := p.objectOffset(ref)
	if err != nil {
		return nil, err
	}
	marker := p.data[off]
	hi, lo := marker>>4, marker&0x0f
	switch hi {
	case 0x0:
		switch lo {
		case 0x0:
			return nil, nil
		case 0x8:
			return false, nil
		case 0x9:
			return true, nil
		case 0xf:
			return nil, nil
		default:
			return nil, fmt.Errorf("%w: unknown primitive 0x%02x", errInvalidBinaryPlist, marker)
		}
	case 0x1:
		if lo > 4 {
			return nil, fmt.Errorf("%w: unsupported integer size", errInvalidBinaryPlist)
		}
		byteLen := 1 << lo
		if byteLen > p.objectTableEnd-(off+1) {
			return nil, fmt.Errorf("%w: truncated integer", errInvalidBinaryPlist)
		}
		if byteLen == 16 {
			v, ok := p.readSizedUint(off+9, 8)
			if !ok {
				return nil, fmt.Errorf("%w: truncated 128-bit integer", errInvalidBinaryPlist)
			}
			return int64(v), nil
		}
		v, ok := p.readSizedUint(off+1, byteLen)
		if !ok {
			return nil, fmt.Errorf("%w: truncated integer", errInvalidBinaryPlist)
		}
		return int64(v), nil
	case 0x2:
		if lo != 2 && lo != 3 {
			return nil, fmt.Errorf("%w: unsupported real size", errInvalidBinaryPlist)
		}
		byteLen := 1 << lo
		if byteLen > p.objectTableEnd-(off+1) {
			return nil, fmt.Errorf("%w: truncated real", errInvalidBinaryPlist)
		}
		v, ok := p.readSizedUint(off+1, byteLen)
		if !ok {
			return nil, fmt.Errorf("%w: truncated real", errInvalidBinaryPlist)
		}
		if lo == 2 {
			return float64(math.Float32frombits(uint32(v))), nil
		}
		return math.Float64frombits(v), nil
	case 0x3:
		if lo != 3 || 8 > p.objectTableEnd-(off+1) {
			return nil, fmt.Errorf("%w: truncated date", errInvalidBinaryPlist)
		}
		v, ok := p.readSizedUint(off+1, 8)
		if !ok {
			return nil, fmt.Errorf("%w: truncated date", errInvalidBinaryPlist)
		}
		return math.Float64frombits(v), nil
	case 0x4:
		length, contentOff, err := p.readLength(off, lo)
		if err != nil {
			return nil, err
		}
		if length > uint64(p.objectTableEnd-contentOff) {
			return nil, fmt.Errorf("%w: data out of bounds", errInvalidBinaryPlist)
		}
		return bytes.Clone(p.data[contentOff : contentOff+int(length)]), nil
	case 0x5, 0x6:
		s, _, err := p.decodeStringAt(off)
		return s, err
	case 0x8:
		byteLen := int(lo) + 1
		if byteLen > 8 || byteLen > p.objectTableEnd-(off+1) {
			return nil, fmt.Errorf("%w: UID out of bounds", errInvalidBinaryPlist)
		}
		v, ok := p.readSizedUint(off+1, byteLen)
		if !ok {
			return nil, fmt.Errorf("%w: truncated UID", errInvalidBinaryPlist)
		}
		return v, nil
	case 0xA, 0xC:
		count, contentOff, err := p.readLength(off, lo)
		if err != nil {
			return nil, err
		}
		if count > uint64(p.objectTableEnd-contentOff)/uint64(p.objectRefSize) {
			return nil, fmt.Errorf("%w: array out of bounds", errInvalidBinaryPlist)
		}
		items := make([]any, int(count))
		for i := range items {
			elemRef, err := p.objectRef(contentOff + i*p.objectRefSize)
			if err != nil {
				return nil, err
			}
			elem, err := p.decodeObject(elemRef, depth+1)
			if err != nil {
				return nil, err
			}
			items[i] = elem
		}
		return items, nil
	case 0xD:
		count, contentOff, err := p.readLength(off, lo)
		if err != nil {
			return nil, err
		}
		if count > uint64(p.objectTableEnd-contentOff)/(2*uint64(p.objectRefSize)) {
			return nil, fmt.Errorf("%w: dictionary out of bounds", errInvalidBinaryPlist)
		}
		n := int(count)
		dict := make(map[string]any, n)
		valsStart := contentOff + n*p.objectRefSize
		for i := 0; i < n; i++ {
			keyRef, err := p.objectRef(contentOff + i*p.objectRefSize)
			if err != nil {
				return nil, err
			}
			valRef, err := p.objectRef(valsStart + i*p.objectRefSize)
			if err != nil {
				return nil, err
			}
			keyObj, err := p.decodeObject(keyRef, depth+1)
			if err != nil {
				return nil, err
			}
			key, ok := keyObj.(string)
			if !ok {
				return nil, fmt.Errorf("%w: non-string dictionary key", errInvalidBinaryPlist)
			}
			valObj, err := p.decodeObject(valRef, depth+1)
			if err != nil {
				return nil, err
			}
			dict[key] = valObj
		}
		return dict, nil
	default:
		return nil, fmt.Errorf("%w: unsupported marker 0x%02x", errInvalidBinaryPlist, marker)
	}
}

// parseBinaryPlist decodes a bplist00 binary property list value.
func parseBinaryPlist(data []byte) (any, error) {
	p, err := newBinaryPlistParser(data)
	if err != nil {
		return nil, err
	}
	return p.decodeObject(p.topObject, 0)
}

func (p *bplistParser) forEachTopDictEntry(fn func(keyOff, valOff int) error) error {
	topOff, err := p.objectOffset(p.topObject)
	if err != nil {
		return err
	}
	marker := p.data[topOff]
	if marker>>4 != 0xD {
		return fmt.Errorf("%w: root object is not a dictionary", errInvalidBinaryPlist)
	}
	count, contentOff, err := p.readLength(topOff, marker&0x0f)
	if err != nil {
		return err
	}
	if count > uint64(p.objectTableEnd-contentOff)/(2*uint64(p.objectRefSize)) {
		return fmt.Errorf("%w: dictionary out of bounds", errInvalidBinaryPlist)
	}
	n := int(count)
	valsStart := contentOff + n*p.objectRefSize
	for i := 0; i < n; i++ {
		keyRef, err := p.objectRef(contentOff + i*p.objectRefSize)
		if err != nil {
			return err
		}
		keyOff, err := p.objectOffset(keyRef)
		if err != nil {
			return err
		}
		valRef, err := p.objectRef(valsStart + i*p.objectRefSize)
		if err != nil {
			return err
		}
		valOff, err := p.objectOffset(valRef)
		if err != nil {
			return err
		}
		if err := fn(keyOff, valOff); err != nil {
			return err
		}
	}
	return nil
}

func (p *bplistParser) asciiBytesAt(off int) ([]byte, bool, error) {
	if off < len(bplistMagic) || off >= p.objectTableEnd {
		return nil, false, fmt.Errorf("%w: string offset out of bounds", errInvalidBinaryPlist)
	}
	marker := p.data[off]
	if marker>>4 != 0x5 {
		return nil, false, nil
	}
	length, contentOff, err := p.readLength(off, marker&0x0f)
	if err != nil {
		return nil, false, err
	}
	if length > uint64(p.objectTableEnd-contentOff) {
		return nil, false, fmt.Errorf("%w: ASCII string out of bounds", errInvalidBinaryPlist)
	}
	return p.data[contentOff : contentOff+int(length)], true, nil
}

// parseBinaryPlistStrings extracts top-level string entries from a bplist00 root
// dictionary without allocating nested arrays, dictionaries, or non-string values.
func parseBinaryPlistStrings(data []byte) (map[string]string, error) {
	p, err := newBinaryPlistParser(data)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, 16)
	err = p.forEachTopDictEntry(func(keyOff, valOff int) error {
		key, isString, err := p.decodeStringAt(keyOff)
		if err != nil {
			return err
		}
		if !isString {
			return fmt.Errorf("%w: non-string dictionary key", errInvalidBinaryPlist)
		}
		if val, ok, err := p.decodeStringAt(valOff); err != nil {
			return err
		} else if ok {
			values[key] = val
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return values, nil
}

type bundlePlistInfo struct {
	executable  string
	displayName string
	name        string
}

func parseBinaryPlistBundleInfo(data []byte) (bundlePlistInfo, error) {
	p, err := newBinaryPlistParser(data)
	if err != nil {
		return bundlePlistInfo{}, err
	}
	var info bundlePlistInfo
	err = p.forEachTopDictEntry(func(keyOff, valOff int) error {
		var dst *string
		if rawKey, isASCII, err := p.asciiBytesAt(keyOff); err != nil {
			return err
		} else if isASCII {
			switch string(rawKey) {
			case "CFBundleExecutable":
				dst = &info.executable
			case "CFBundleDisplayName":
				dst = &info.displayName
			case "CFBundleName":
				dst = &info.name
			}
		} else {
			key, isString, err := p.decodeStringAt(keyOff)
			if err != nil {
				return err
			}
			if !isString {
				return fmt.Errorf("%w: non-string dictionary key", errInvalidBinaryPlist)
			}
			switch key {
			case "CFBundleExecutable":
				dst = &info.executable
			case "CFBundleDisplayName":
				dst = &info.displayName
			case "CFBundleName":
				dst = &info.name
			}
		}
		if dst == nil {
			return nil
		}
		if val, ok, err := p.decodeStringAt(valOff); err != nil {
			return err
		} else if ok {
			*dst = val
		}
		return nil
	})
	if err != nil {
		return bundlePlistInfo{}, err
	}
	return info, nil
}
