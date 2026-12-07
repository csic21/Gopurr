package applications

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

const (
	lnkHeaderSize = 0x4C

	lnkFlagHasLinkTargetIDList = 1 << 0
	lnkFlagHasLinkInfo         = 1 << 1
	lnkFlagHasName             = 1 << 2
	lnkFlagHasRelativePath     = 1 << 3
	lnkFlagIsUnicode           = 1 << 7

	lnkInfoVolumeIDAndLocalBasePath = 1 << 0
)

var (
	errInvalidLNK = errors.New("invalid Windows shortcut")
	lnkCLSID      = [16]byte{0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}
)

// parseWindowsLNK parses an MS-SHLLINK (.lnk) binary shortcut and extracts its
// target path from LinkInfo (preferring Unicode over ANSI) or StringData relative path.
func parseWindowsLNK(data []byte) (string, error) {
	if len(data) < lnkHeaderSize {
		return "", fmt.Errorf("%w: file too short", errInvalidLNK)
	}
	if binary.LittleEndian.Uint32(data[0:4]) != lnkHeaderSize {
		return "", fmt.Errorf("%w: invalid header size", errInvalidLNK)
	}
	if !bytes.Equal(data[4:20], lnkCLSID[:]) {
		return "", fmt.Errorf("%w: invalid LinkCLSID", errInvalidLNK)
	}
	flags := binary.LittleEndian.Uint32(data[20:24])
	pos := lnkHeaderSize

	if flags&lnkFlagHasLinkTargetIDList != 0 {
		if pos+2 > len(data) {
			return "", fmt.Errorf("%w: truncated LinkTargetIDList", errInvalidLNK)
		}
		idListSize := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
		pos += 2
		if idListSize > len(data)-pos {
			return "", fmt.Errorf("%w: LinkTargetIDList out of bounds", errInvalidLNK)
		}
		pos += idListSize
	}

	if flags&lnkFlagHasLinkInfo != 0 {
		if pos+4 > len(data) {
			return "", fmt.Errorf("%w: truncated LinkInfo", errInvalidLNK)
		}
		linkInfoSize := binary.LittleEndian.Uint32(data[pos : pos+4])
		if linkInfoSize < 28 || uint64(linkInfoSize) > uint64(len(data)-pos) {
			return "", fmt.Errorf("%w: LinkInfo out of bounds", errInvalidLNK)
		}
		info := data[pos : pos+int(linkInfoSize)]
		pos += int(linkInfoSize)
		target, err := parseLNKLinkInfo(info)
		if err != nil {
			return "", err
		}
		if target != "" {
			return target, nil
		}
	}

	if flags&lnkFlagHasRelativePath == 0 {
		return "", nil
	}
	isUnicode := flags&lnkFlagIsUnicode != 0
	if flags&lnkFlagHasName != 0 {
		var err error
		_, pos, err = readLNKStringData(data, pos, isUnicode)
		if err != nil {
			return "", err
		}
	}
	relPath, _, err := readLNKStringData(data, pos, isUnicode)
	if err != nil {
		return "", err
	}
	return relPath, nil
}

func parseLNKLinkInfo(info []byte) (string, error) {
	headerSize := binary.LittleEndian.Uint32(info[4:8])
	if headerSize < 28 || int(headerSize) > len(info) {
		return "", fmt.Errorf("%w: invalid LinkInfoHeaderSize", errInvalidLNK)
	}
	infoFlags := binary.LittleEndian.Uint32(info[8:12])
	if infoFlags&lnkInfoVolumeIDAndLocalBasePath == 0 {
		return "", nil
	}

	if headerSize >= 0x24 {
		unicodeOff := binary.LittleEndian.Uint32(info[28:32])
		suffixUnicodeOff := binary.LittleEndian.Uint32(info[32:36])
		if unicodeOff != 0 {
			base, err := readLNKCStringUTF16LE(info, unicodeOff, headerSize)
			if err != nil {
				return "", err
			}
			var suffix string
			if suffixUnicodeOff != 0 {
				suffix, err = readLNKCStringUTF16LE(info, suffixUnicodeOff, headerSize)
				if err != nil {
					return "", err
				}
			}
			if joined := joinLNKPath(base, suffix); joined != "" {
				return joined, nil
			}
		}
	}

	localOff := binary.LittleEndian.Uint32(info[16:20])
	suffixOff := binary.LittleEndian.Uint32(info[24:28])
	if localOff == 0 {
		return "", nil
	}
	base, err := readLNKCStringANSI(info, localOff, headerSize)
	if err != nil {
		return "", err
	}
	var suffix string
	if suffixOff != 0 {
		suffix, err = readLNKCStringANSI(info, suffixOff, headerSize)
		if err != nil {
			return "", err
		}
	}
	return joinLNKPath(base, suffix), nil
}

func readLNKCStringANSI(buf []byte, off, minOff uint32) (string, error) {
	if off < minOff || int(off) >= len(buf) {
		return "", fmt.Errorf("%w: ANSI path out of bounds", errInvalidLNK)
	}
	raw := buf[int(off):]
	end := bytes.IndexByte(raw, 0)
	if end < 0 {
		return "", fmt.Errorf("%w: unterminated ANSI string", errInvalidLNK)
	}
	return string(raw[:end]), nil
}

func readLNKCStringUTF16LE(buf []byte, off, minOff uint32) (string, error) {
	if off < minOff || int(off) >= len(buf) {
		return "", fmt.Errorf("%w: Unicode path out of bounds", errInvalidLNK)
	}
	raw := buf[int(off):]
	var stack [64]uint16
	units := stack[:0]
	for i := 0; i+1 < len(raw); i += 2 {
		u := binary.LittleEndian.Uint16(raw[i : i+2])
		if u == 0 {
			return string(utf16.Decode(units)), nil
		}
		units = append(units, u)
	}
	return "", fmt.Errorf("%w: unterminated UTF-16LE string", errInvalidLNK)
}

func readLNKStringData(data []byte, pos int, unicode bool) (string, int, error) {
	if pos+2 > len(data) {
		return "", pos, fmt.Errorf("%w: truncated StringData", errInvalidLNK)
	}
	charCount := int(binary.LittleEndian.Uint16(data[pos : pos+2]))
	pos += 2
	if !unicode {
		if charCount > len(data)-pos {
			return "", pos, fmt.Errorf("%w: ANSI StringData out of bounds", errInvalidLNK)
		}
		return string(data[pos : pos+charCount]), pos + charCount, nil
	}
	if charCount > (len(data)-pos)/2 {
		return "", pos, fmt.Errorf("%w: Unicode StringData out of bounds", errInvalidLNK)
	}
	raw := data[pos : pos+charCount*2]
	var stack [64]uint16
	var units []uint16
	if charCount <= len(stack) {
		units = stack[:charCount]
	} else {
		units = make([]uint16, charCount)
	}
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(units)), pos + charCount*2, nil
}

func joinLNKPath(base, suffix string) string {
	if suffix == "" {
		return base
	}
	if base == "" {
		return suffix
	}
	if strings.HasSuffix(base, `\`) || strings.HasSuffix(base, "/") || strings.HasPrefix(suffix, `\`) || strings.HasPrefix(suffix, "/") {
		return base + suffix
	}
	return base + `\` + suffix
}
