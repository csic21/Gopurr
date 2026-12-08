package clipboard

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	dropFilesHeaderSize = 20
	maxDropFilesCount   = 4096
)

// EncodeDropFiles encodes 1..N local paths into a Win32 CF_HDROP buffer
// (20-byte DROPFILES header with pFiles=20 and fWide=1, followed by
// NUL-terminated UTF-16LE paths and a final terminating NUL).
func EncodeDropFiles(paths []string) ([]byte, error) {
	if len(paths) == 0 {
		return nil, errors.New("dropfiles requires at least one path")
	}
	if len(paths) > maxDropFilesCount {
		return nil, errors.New("dropfiles path count exceeds limit")
	}

	encoded := make([][]uint16, 0, len(paths))
	totalUnits := 1 // final double-NUL terminator
	for _, p := range paths {
		if p == "" || strings.TrimSpace(p) == "" {
			return nil, errors.New("dropfiles path cannot be empty")
		}
		if strings.IndexByte(p, 0) >= 0 {
			return nil, errors.New("dropfiles path contains NUL byte")
		}
		if !utf8.ValidString(p) {
			return nil, errors.New("dropfiles path is not valid UTF-8")
		}
		u16 := utf16.Encode([]rune(p))
		encoded = append(encoded, u16)
		totalUnits += len(u16) + 1
	}

	buf := make([]byte, dropFilesHeaderSize+totalUnits*2)
	binary.LittleEndian.PutUint32(buf[0:4], dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(buf[16:20], 1) // fWide = TRUE

	off := dropFilesHeaderSize
	for _, u16 := range encoded {
		for _, v := range u16 {
			binary.LittleEndian.PutUint16(buf[off:off+2], v)
			off += 2
		}
		off += 2 // per-path NUL terminator (zero-initialized)
	}
	return buf, nil
}

// DecodeDropFiles parses a Win32 CF_HDROP (DROPFILES) payload into local paths.
// Supports both UTF-16LE (fWide != 0) and single-byte ANSI/UTF-8 (fWide == 0).
func DecodeDropFiles(buf []byte) ([]string, error) {
	if len(buf) < dropFilesHeaderSize {
		return nil, errors.New("truncated DROPFILES header")
	}
	pFiles := uint64(binary.LittleEndian.Uint32(buf[0:4]))
	fWide := binary.LittleEndian.Uint32(buf[16:20])
	if pFiles < dropFilesHeaderSize || pFiles >= uint64(len(buf)) {
		return nil, errors.New("invalid DROPFILES data offset")
	}
	data := buf[int(pFiles):]

	if fWide != 0 {
		return decodeDropFilesWide(data)
	}
	return decodeDropFilesANSI(data)
}

func decodeDropFilesWide(data []byte) ([]string, error) {
	if len(data) < 2 {
		return nil, errors.New("truncated wide DROPFILES payload")
	}
	var paths []string
	var cur []uint16
	terminated := false

	for i := 0; i+1 < len(data); i += 2 {
		v := binary.LittleEndian.Uint16(data[i : i+2])
		if v == 0 {
			if len(cur) == 0 {
				terminated = true
				break
			}
			s := string(utf16.Decode(cur))
			if strings.TrimSpace(s) == "" {
				return nil, errors.New("empty path in DROPFILES")
			}
			if len(paths) >= maxDropFilesCount {
				return nil, errors.New("DROPFILES path count exceeds limit")
			}
			paths = append(paths, s)
			cur = cur[:0]
			continue
		}
		cur = append(cur, v)
	}
	if !terminated {
		return nil, errors.New("unterminated wide DROPFILES list")
	}
	if len(paths) == 0 {
		return nil, errors.New("empty DROPFILES list")
	}
	return paths, nil
}

func decodeDropFilesANSI(data []byte) ([]string, error) {
	if len(data) < 1 {
		return nil, errors.New("truncated ANSI DROPFILES payload")
	}
	var paths []string
	start := 0
	terminated := false

	for i := 0; i < len(data); i++ {
		if data[i] != 0 {
			continue
		}
		if i == start {
			terminated = true
			break
		}
		seg := data[start:i]
		if !utf8.Valid(seg) {
			return nil, errors.New("invalid UTF-8 in ANSI DROPFILES")
		}
		s := string(seg)
		if strings.TrimSpace(s) == "" {
			return nil, errors.New("empty path in DROPFILES")
		}
		if len(paths) >= maxDropFilesCount {
			return nil, errors.New("DROPFILES path count exceeds limit")
		}
		paths = append(paths, s)
		start = i + 1
	}
	if !terminated {
		return nil, errors.New("unterminated ANSI DROPFILES list")
	}
	if len(paths) == 0 {
		return nil, errors.New("empty DROPFILES list")
	}
	return paths, nil
}
