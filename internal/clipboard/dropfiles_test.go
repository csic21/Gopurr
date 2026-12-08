package clipboard

import (
	"encoding/binary"
	"reflect"
	"testing"
)

func TestEncodeDecodeDropFilesRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
	}{
		{
			name:  "single path",
			paths: []string{`C:\Users\karl\Desktop\report.pdf`},
		},
		{
			name: "multiple paths with spaces and Unicode",
			paths: []string{
				`C:\Users\karl\Documents\测试 报告 (1).pdf`,
				`D:\Projects\my app\图片 🎉\photo.png`,
				`\\server\share\dir with spaces\sub folder`,
			},
		},
		{
			name: "surrogate pairs and long path",
			paths: []string{
				`C:\Temp\😀🚀_emoji_file.txt`,
				`C:\Temp\a\b\c\d\e\f\g\h\i\j\k\l\m\n\o\p\q\r\s\t\u\v\w\x\y\z\file.bin`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := EncodeDropFiles(tc.paths)
			if err != nil {
				t.Fatalf("EncodeDropFiles: %v", err)
			}
			if len(raw) < dropFilesHeaderSize+4 {
				t.Fatalf("encoded buffer too short: %d", len(raw))
			}
			if gotOff := binary.LittleEndian.Uint32(raw[0:4]); gotOff != 20 {
				t.Fatalf("pFiles = %d, want 20", gotOff)
			}
			if gotWide := binary.LittleEndian.Uint32(raw[16:20]); gotWide != 1 {
				t.Fatalf("fWide = %d, want 1", gotWide)
			}
			got, err := DecodeDropFiles(raw)
			if err != nil {
				t.Fatalf("DecodeDropFiles: %v", err)
			}
			if !reflect.DeepEqual(got, tc.paths) {
				t.Fatalf("round-trip mismatch:\n got: %#v\nwant: %#v", got, tc.paths)
			}
		})
	}
}

func TestDecodeDropFilesANSI(t *testing.T) {
	payload := "C:\\a.txt\x00C:\\dir\\b file.png\x00\x00"
	buf := make([]byte, 20+len(payload))
	binary.LittleEndian.PutUint32(buf[0:4], 20)
	binary.LittleEndian.PutUint32(buf[16:20], 0) // ANSI
	copy(buf[20:], payload)

	got, err := DecodeDropFiles(buf)
	if err != nil {
		t.Fatalf("DecodeDropFiles ANSI: %v", err)
	}
	want := []string{`C:\a.txt`, `C:\dir\b file.png`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestEncodeDropFilesRejectsInvalid(t *testing.T) {
	invalid := [][]string{
		nil,
		{},
		{""},
		{"   "},
		{`C:\ok.txt`, ""},
		{"C:\\bad\x00path.txt"},
		{"C:\\bad\xffutf8.txt"},
	}
	for i, paths := range invalid {
		if _, err := EncodeDropFiles(paths); err == nil {
			t.Fatalf("case %d (%#v): expected error", i, paths)
		}
	}
}

func TestDecodeDropFilesRejectsMalformed(t *testing.T) {
	// Valid base buffer to mutate
	valid, err := EncodeDropFiles([]string{`C:\one.txt`})
	if err != nil {
		t.Fatal(err)
	}

	// Missing final NUL terminator
	noDoubleNul := append([]byte(nil), valid[:len(valid)-2]...)
	// Truncated mid-path
	truncatedMid := append([]byte(nil), valid[:len(valid)-5]...)
	// Bad pFiles < 20
	badOffsetLow := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint32(badOffsetLow[0:4], 16)
	// Bad pFiles >= len
	badOffsetHigh := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint32(badOffsetHigh[0:4], uint32(len(valid)))
	// Empty list (just double-NUL)
	emptyList := make([]byte, 24)
	binary.LittleEndian.PutUint32(emptyList[0:4], 20)
	binary.LittleEndian.PutUint32(emptyList[16:20], 1)

	cases := map[string][]byte{
		"nil":              nil,
		"short_header":     make([]byte, 19),
		"no_double_nul":    noDoubleNul,
		"truncated_mid":    truncatedMid,
		"offset_too_small": badOffsetLow,
		"offset_oob":       badOffsetHigh,
		"empty_list":       emptyList,
	}
	for name, buf := range cases {
		if got, err := DecodeDropFiles(buf); err == nil {
			t.Fatalf("%s: expected error, got %#v", name, got)
		}
	}
}
