package applications

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"unicode/utf16"
)

func testBundle(t *testing.T, path, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleDisplayName</key><string>` + name + `</string><key>CFBundleExecutable</key><string>Main</string><key>Nested</key><dict><key>CFBundleExecutable</key><string>Wrong</string></dict></dict></plist>`
	if err := os.WriteFile(filepath.Join(path, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "Contents", "MacOS", "Main"), []byte("fixture, never executed"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func testBinaryBundle(t *testing.T, path string, entries map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(path, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "Contents", "Info.plist"), buildTestBinaryPlist(entries), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "Contents", "MacOS", "Main"), []byte("fixture, never executed"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// buildTestBinaryPlist encodes Go maps/slices/strings/bools/ints into a valid
// bplist00 byte stream so tests and benchmarks work cross-platform without plutil.
func buildTestBinaryPlist(root any) []byte {
	var buf bytes.Buffer
	buf.WriteString("bplist00")
	var offsets []uint64

	writeCount := func(hi byte, count int) {
		if count < 0x0f {
			buf.WriteByte(hi | byte(count))
			return
		}
		buf.WriteByte(hi | 0x0f)
		switch {
		case count <= 0xff:
			buf.WriteByte(0x10)
			buf.WriteByte(byte(count))
		case count <= 0xffff:
			buf.WriteByte(0x11)
			_ = binary.Write(&buf, binary.BigEndian, uint16(count))
		default:
			buf.WriteByte(0x12)
			_ = binary.Write(&buf, binary.BigEndian, uint32(count))
		}
	}

	isASCII := func(s string) bool {
		for i := 0; i < len(s); i++ {
			if s[i] > 0x7f {
				return false
			}
		}
		return true
	}

	var writeObj func(v any) uint64
	writeObj = func(v any) uint64 {
		switch val := v.(type) {
		case nil:
			idx := uint64(len(offsets))
			offsets = append(offsets, uint64(buf.Len()))
			buf.WriteByte(0x00)
			return idx
		case bool:
			idx := uint64(len(offsets))
			offsets = append(offsets, uint64(buf.Len()))
			if val {
				buf.WriteByte(0x09)
			} else {
				buf.WriteByte(0x08)
			}
			return idx
		case int:
			idx := uint64(len(offsets))
			offsets = append(offsets, uint64(buf.Len()))
			buf.WriteByte(0x13)
			_ = binary.Write(&buf, binary.BigEndian, int64(val))
			return idx
		case string:
			idx := uint64(len(offsets))
			offsets = append(offsets, uint64(buf.Len()))
			if isASCII(val) {
				writeCount(0x50, len(val))
				buf.WriteString(val)
			} else {
				units := utf16.Encode([]rune(val))
				writeCount(0x60, len(units))
				for _, u := range units {
					_ = binary.Write(&buf, binary.BigEndian, u)
				}
			}
			return idx
		case []any:
			refs := make([]uint64, len(val))
			for i, item := range val {
				refs[i] = writeObj(item)
			}
			idx := uint64(len(offsets))
			offsets = append(offsets, uint64(buf.Len()))
			writeCount(0xA0, len(val))
			for _, ref := range refs {
				_ = binary.Write(&buf, binary.BigEndian, uint16(ref))
			}
			return idx
		case map[string]any:
			keys := make([]string, 0, len(val))
			for k := range val {
				keys = append(keys, k)
			}
			keyRefs := make([]uint64, len(keys))
			valRefs := make([]uint64, len(keys))
			for i, k := range keys {
				keyRefs[i] = writeObj(k)
				valRefs[i] = writeObj(val[k])
			}
			idx := uint64(len(offsets))
			offsets = append(offsets, uint64(buf.Len()))
			writeCount(0xD0, len(keys))
			for _, ref := range keyRefs {
				_ = binary.Write(&buf, binary.BigEndian, uint16(ref))
			}
			for _, ref := range valRefs {
				_ = binary.Write(&buf, binary.BigEndian, uint16(ref))
			}
			return idx
		default:
			panic(fmt.Sprintf("unsupported plist test type %T", v))
		}
	}

	topRef := writeObj(root)
	offsetTableOffset := uint64(buf.Len())
	for _, off := range offsets {
		_ = binary.Write(&buf, binary.BigEndian, uint32(off))
	}
	var trailer [32]byte
	trailer[6] = 4 // offsetIntSize
	trailer[7] = 2 // objectRefSize
	binary.BigEndian.PutUint64(trailer[8:16], uint64(len(offsets)))
	binary.BigEndian.PutUint64(trailer[16:24], topRef)
	binary.BigEndian.PutUint64(trailer[24:32], offsetTableOffset)
	buf.Write(trailer[:])
	return buf.Bytes()
}

type testLNKSpec struct {
	idListSize    uint16
	includeInfo   bool
	localANSI     string
	suffixANSI    string
	localUnicode  string
	suffixUnicode string
	name          string
	relPath       string
	stringUnicode bool
}

func buildTestLNK(spec testLNKSpec) []byte {
	var flags uint32
	if spec.idListSize > 0 {
		flags |= lnkFlagHasLinkTargetIDList
	}
	if spec.includeInfo {
		flags |= lnkFlagHasLinkInfo
	}
	if spec.name != "" {
		flags |= lnkFlagHasName
	}
	if spec.relPath != "" {
		flags |= lnkFlagHasRelativePath
	}
	if spec.stringUnicode {
		flags |= lnkFlagIsUnicode
	}

	var buf bytes.Buffer
	var hdr [lnkHeaderSize]byte
	binary.LittleEndian.PutUint32(hdr[0:4], lnkHeaderSize)
	copy(hdr[4:20], lnkCLSID[:])
	binary.LittleEndian.PutUint32(hdr[20:24], flags)
	buf.Write(hdr[:])

	if spec.idListSize > 0 {
		_ = binary.Write(&buf, binary.LittleEndian, spec.idListSize)
		buf.Write(make([]byte, spec.idListSize))
	}

	if spec.includeInfo {
		useUnicode := spec.localUnicode != "" || spec.suffixUnicode != ""
		infoHdrSize := uint32(28)
		if useUnicode {
			infoHdrSize = 36
		}
		var body bytes.Buffer
		var localOff, suffixOff, localUniOff, suffixUniOff uint32
		if spec.localANSI != "" {
			localOff = infoHdrSize + uint32(body.Len())
			body.WriteString(spec.localANSI)
			body.WriteByte(0)
		}
		if spec.suffixANSI != "" {
			suffixOff = infoHdrSize + uint32(body.Len())
			body.WriteString(spec.suffixANSI)
			body.WriteByte(0)
		} else {
			suffixOff = infoHdrSize + uint32(body.Len())
			body.WriteByte(0)
		}
		if useUnicode {
			if spec.localUnicode != "" {
				localUniOff = infoHdrSize + uint32(body.Len())
				for _, u := range utf16.Encode([]rune(spec.localUnicode)) {
					_ = binary.Write(&body, binary.LittleEndian, u)
				}
				_ = binary.Write(&body, binary.LittleEndian, uint16(0))
			}
			if spec.suffixUnicode != "" {
				suffixUniOff = infoHdrSize + uint32(body.Len())
				for _, u := range utf16.Encode([]rune(spec.suffixUnicode)) {
					_ = binary.Write(&body, binary.LittleEndian, u)
				}
				_ = binary.Write(&body, binary.LittleEndian, uint16(0))
			}
		}
		totalSize := infoHdrSize + uint32(body.Len())
		infoHdr := make([]byte, infoHdrSize)
		binary.LittleEndian.PutUint32(infoHdr[0:4], totalSize)
		binary.LittleEndian.PutUint32(infoHdr[4:8], infoHdrSize)
		binary.LittleEndian.PutUint32(infoHdr[8:12], lnkInfoVolumeIDAndLocalBasePath)
		binary.LittleEndian.PutUint32(infoHdr[16:20], localOff)
		binary.LittleEndian.PutUint32(infoHdr[24:28], suffixOff)
		if useUnicode {
			binary.LittleEndian.PutUint32(infoHdr[28:32], localUniOff)
			binary.LittleEndian.PutUint32(infoHdr[32:36], suffixUniOff)
		}
		buf.Write(infoHdr)
		buf.Write(body.Bytes())
	}

	writeStr := func(s string) {
		if spec.stringUnicode {
			units := utf16.Encode([]rune(s))
			_ = binary.Write(&buf, binary.LittleEndian, uint16(len(units)))
			for _, u := range units {
				_ = binary.Write(&buf, binary.LittleEndian, u)
			}
		} else {
			_ = binary.Write(&buf, binary.LittleEndian, uint16(len(s)))
			buf.WriteString(s)
		}
	}
	if spec.name != "" {
		writeStr(spec.name)
	}
	if spec.relPath != "" {
		writeStr(spec.relPath)
	}
	return buf.Bytes()
}

func TestDiscoveryKeepsBundleBoundaries(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "Suite", "Browser.app")
	testBundle(t, first, "Browser &amp; Work")
	testBundle(t, filepath.Join(first, "Contents", "Frameworks", "Browser Helper.app"), "Browser Helper")
	testBundle(t, filepath.Join(root, "Other.app"), "Other")
	if err := os.Symlink(first, filepath.Join(root, "Alias.app")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Broken.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	apps, err := scanBundles(context.Background(), []string{root, filepath.Join(root, "Missing")})
	if err != nil || len(apps) != 2 {
		t.Fatalf("discovery = %+v, %v", apps, err)
	}
	wantPath, _ := filepath.EvalSymlinks(first)
	if apps[0].Name != "Browser & Work" || apps[0].Path != wantPath || apps[0].Executable != filepath.Join(wantPath, "Contents", "MacOS", "Main") {
		t.Fatalf("metadata or symlink deduplication failed: %+v", apps[0])
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanBundles(ctx, []string{root}); err == nil {
		t.Fatal("cancelled discovery succeeded")
	}
}

func TestInspectBinaryPlistAndExecutable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Apple binary plist conversion")
	}
	path := filepath.Join(t.TempDir(), "应用, [Test].app")
	testBundle(t, path, "应用")
	if data, err := exec.Command("/usr/bin/plutil", "-convert", "binary1", filepath.Join(path, "Contents", "Info.plist")).CombinedOutput(); err != nil {
		t.Fatalf("fixture plist: %s, %v", data, err)
	}
	app, err := Inspect(context.Background(), path)
	if err != nil || app.Name != "应用" || !app.IsBundle() {
		t.Fatalf("binary bundle = %+v, %v", app, err)
	}
	single, err := Inspect(context.Background(), app.Executable)
	if err != nil || single.IsBundle() || single.Path != app.Executable {
		t.Fatalf("single helper selection = %+v, %v", single, err)
	}
	if _, err := Inspect(context.Background(), filepath.Join(path, "Contents", "Info.plist")); err == nil {
		t.Fatal("accepted a non-executable file")
	}
}

func TestParseBinaryPlistValuesAndBundleInfo(t *testing.T) {
	raw := buildTestBinaryPlist(map[string]any{
		"CFBundleExecutable":            "Main",
		"CFBundleDisplayName":           "猫猫代理 🚀 Long Chinese App Name",
		"CFBundleName":                  "FallbackName",
		"LSUIElement":                   true,
		"LSBackgroundOnly":              false,
		"CFBundleInfoDictionaryVersion": "6.0",
		"CFBundleURLTypes":              []any{"http", "https", "socks5"},
		"Nested": map[string]any{
			"CFBundleExecutable": "Wrong",
		},
	})
	decoded, err := parseBinaryPlist(raw)
	if err != nil {
		t.Fatal(err)
	}
	dict, ok := decoded.(map[string]any)
	if !ok {
		t.Fatalf("decoded type = %T, want map[string]any", decoded)
	}
	if dict["CFBundleDisplayName"] != "猫猫代理 🚀 Long Chinese App Name" {
		t.Fatalf("UTF-16BE display name = %v", dict["CFBundleDisplayName"])
	}
	if dict["LSUIElement"] != true || dict["LSBackgroundOnly"] != false {
		t.Fatalf("bool decoding mismatch: %v / %v", dict["LSUIElement"], dict["LSBackgroundOnly"])
	}
	if !reflect.DeepEqual(dict["CFBundleURLTypes"], []any{"http", "https", "socks5"}) {
		t.Fatalf("array decoding mismatch: %v", dict["CFBundleURLTypes"])
	}

	info, err := parseBinaryPlistBundleInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	if info.executable != "Main" || info.displayName != "猫猫代理 🚀 Long Chinese App Name" || info.name != "FallbackName" {
		t.Fatalf("bundle info mismatch: %+v", info)
	}

	bundlePath := filepath.Join(t.TempDir(), "PureGo.app")
	testBinaryBundle(t, bundlePath, map[string]any{
		"CFBundleExecutable":  "Main",
		"CFBundleDisplayName": "猫猫代理",
		"Nested":              map[string]any{"CFBundleExecutable": "Wrong"},
	})
	app, err := Inspect(context.Background(), bundlePath)
	if err != nil || app.Name != "猫猫代理" {
		t.Fatalf("Inspect pure-Go bplist = %+v, %v", app, err)
	}
}

func TestParseBinaryPlistRejectsMalformedInputs(t *testing.T) {
	valid := buildTestBinaryPlist(map[string]any{"CFBundleExecutable": "Main"})

	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"too short", []byte("bplist00")},
		{"bad magic", append([]byte("bplist01"), valid[8:]...)},
		{"bad offset int size", func() []byte {
			b := bytes.Clone(valid)
			b[len(b)-32+6] = 3
			return b
		}()},
		{"bad object ref size", func() []byte {
			b := bytes.Clone(valid)
			b[len(b)-32+7] = 0
			return b
		}()},
		{"huge numObjects OOM guard", func() []byte {
			b := bytes.Clone(valid)
			binary.BigEndian.PutUint64(b[len(b)-32+8:len(b)-32+16], ^uint64(0))
			return b
		}()},
		{"topObject out of range", func() []byte {
			b := bytes.Clone(valid)
			binary.BigEndian.PutUint64(b[len(b)-32+16:len(b)-32+24], 999)
			return b
		}()},
		{"offsetTableOffset out of bounds", func() []byte {
			b := bytes.Clone(valid)
			binary.BigEndian.PutUint64(b[len(b)-32+24:len(b)-32+32], 4)
			return b
		}()},
		{"object offset pointing before header", func() []byte {
			b := bytes.Clone(valid)
			offPos := int(binary.BigEndian.Uint64(b[len(b)-32+24 : len(b)-32+32]))
			binary.BigEndian.PutUint32(b[offPos:offPos+4], 2)
			return b
		}()},
		{"cyclic dict reference", func() []byte {
			// Single object: dict at offset 8 with 1 entry pointing to ref 0 -> ref 0.
			var b bytes.Buffer
			b.WriteString("bplist00")
			b.Write([]byte{0xD1, 0x00, 0x00}) // dict count=1, key=0, val=0
			offTable := uint64(b.Len())
			b.WriteByte(8) // offset of obj 0
			var tr [32]byte
			tr[6] = 1
			tr[7] = 1
			binary.BigEndian.PutUint64(tr[8:16], 1)
			binary.BigEndian.PutUint64(tr[16:24], 0)
			binary.BigEndian.PutUint64(tr[24:32], offTable)
			b.Write(tr[:])
			return b.Bytes()
		}()},
		{"overflowing UTF-16BE string length", func() []byte {
			var b bytes.Buffer
			b.WriteString("bplist00")
			b.Write([]byte{0x6f, 0x13}) // UTF-16BE extended length 8-byte int
			_ = binary.Write(&b, binary.BigEndian, uint64(0x7fffffffffffffff))
			offTable := uint64(b.Len())
			b.WriteByte(8)
			var tr [32]byte
			tr[6] = 1
			tr[7] = 1
			binary.BigEndian.PutUint64(tr[8:16], 1)
			binary.BigEndian.PutUint64(tr[16:24], 0)
			binary.BigEndian.PutUint64(tr[24:32], offTable)
			b.Write(tr[:])
			return b.Bytes()
		}()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseBinaryPlist(tc.data); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if _, err := parseBinaryPlistBundleInfo(tc.data); err == nil {
				t.Fatalf("expected bundle info error for %s", tc.name)
			}
		})
	}
}

func TestParseWindowsLNK(t *testing.T) {
	t.Run("ANSI LinkInfo skipping IDList", func(t *testing.T) {
		raw := buildTestLNK(testLNKSpec{
			idListSize:  24,
			includeInfo: true,
			localANSI:   `C:\Program Files\App\app.exe`,
		})
		got, err := parseWindowsLNK(raw)
		if err != nil || got != `C:\Program Files\App\app.exe` {
			t.Fatalf("parseWindowsLNK = %q, %v", got, err)
		}
	})

	t.Run("Unicode LinkInfo with suffix", func(t *testing.T) {
		raw := buildTestLNK(testLNKSpec{
			idListSize:    16,
			includeInfo:   true,
			localANSI:     `C:\Program Files\fallback.exe`,
			localUnicode:  `C:\Program Files\猫猫代理`,
			suffixUnicode: `gopurr.exe`,
		})
		got, err := parseWindowsLNK(raw)
		if err != nil || got != `C:\Program Files\猫猫代理\gopurr.exe` {
			t.Fatalf("parseWindowsLNK Unicode = %q, %v", got, err)
		}
	})

	t.Run("StringData relative path fallback ANSI and Unicode", func(t *testing.T) {
		rawANSI := buildTestLNK(testLNKSpec{
			name:    "My Shortcut",
			relPath: `..\App\tool.exe`,
		})
		if got, err := parseWindowsLNK(rawANSI); err != nil || got != `..\App\tool.exe` {
			t.Fatalf("ANSI relative path = %q, %v", got, err)
		}
		rawUni := buildTestLNK(testLNKSpec{
			name:          "快捷方式",
			relPath:       `..\猫猫\gopurr.exe`,
			stringUnicode: true,
		})
		if got, err := parseWindowsLNK(rawUni); err != nil || got != `..\猫猫\gopurr.exe` {
			t.Fatalf("Unicode relative path = %q, %v", got, err)
		}
	})

	t.Run("scanWindowsStartMenu walks lnk files without PowerShell", func(t *testing.T) {
		root := t.TempDir()
		menu := filepath.Join(root, "Programs")
		appDir := filepath.Join(root, "Bin")
		if err := os.MkdirAll(filepath.Join(menu, "Sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}
		exePath := filepath.Join(appDir, "gopurr.exe")
		if err := os.WriteFile(exePath, []byte("mz"), 0o644); err != nil {
			t.Fatal(err)
		}
		docPath := filepath.Join(appDir, "readme.txt")
		if err := os.WriteFile(docPath, []byte("hi"), 0o644); err != nil {
			t.Fatal(err)
		}
		lnk1 := buildTestLNK(testLNKSpec{includeInfo: true, localUnicode: exePath})
		lnkDup := buildTestLNK(testLNKSpec{includeInfo: true, localANSI: exePath})
		lnkDoc := buildTestLNK(testLNKSpec{includeInfo: true, localANSI: docPath})
		if err := os.WriteFile(filepath.Join(menu, "Gopurr.lnk"), lnk1, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(menu, "Sub", "Gopurr Duplicate.lnk"), lnkDup, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(menu, "Readme.lnk"), lnkDoc, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(menu, "Corrupt.lnk"), []byte("bad"), 0o644); err != nil {
			t.Fatal(err)
		}
		apps, err := scanWindowsStartMenu(context.Background(), []string{menu, filepath.Join(root, "Missing")})
		if err != nil || len(apps) != 1 || apps[0].Name != "Gopurr" || apps[0].Executable != exePath {
			t.Fatalf("scanWindowsStartMenu = %+v, %v", apps, err)
		}
	})
}

func TestParseWindowsLNKRejectsMalformedInputs(t *testing.T) {
	valid := buildTestLNK(testLNKSpec{idListSize: 10, includeInfo: true, localANSI: `C:\app.exe`})
	cases := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"short header", make([]byte, 20)},
		{"wrong header size", func() []byte {
			b := bytes.Clone(valid)
			binary.LittleEndian.PutUint32(b[0:4], 0x40)
			return b
		}()},
		{"wrong CLSID", func() []byte {
			b := bytes.Clone(valid)
			b[4] ^= 0xff
			return b
		}()},
		{"truncated IDList", valid[:lnkHeaderSize+4]},
		{"IDList overflows buffer", func() []byte {
			b := bytes.Clone(valid[:lnkHeaderSize+2])
			binary.LittleEndian.PutUint16(b[lnkHeaderSize:], 0xFFFF)
			return b
		}()},
		{"LinkInfo size exceeds buffer", func() []byte {
			b := bytes.Clone(valid)
			infoPos := lnkHeaderSize + 2 + 10
			binary.LittleEndian.PutUint32(b[infoPos:infoPos+4], 9999)
			return b
		}()},
		{"LinkInfo missing NUL terminator", func() []byte {
			b := buildTestLNK(testLNKSpec{includeInfo: true, localANSI: `C:\app.exe`})
			b[len(b)-1] = 'x'
			b[len(b)-2] = 'x'
			return b
		}()},
		{"StringData count exceeds buffer", func() []byte {
			b := buildTestLNK(testLNKSpec{relPath: "app.exe", stringUnicode: true})
			binary.LittleEndian.PutUint16(b[lnkHeaderSize:lnkHeaderSize+2], 0xFFFF)
			return b
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseWindowsLNK(tc.data); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func BenchmarkParseBinaryPlist(b *testing.B) {
	raw := buildTestBinaryPlist(map[string]any{
		"CFBundleExecutable":         "Gopurr",
		"CFBundleDisplayName":        "猫猫代理",
		"CFBundleName":               "Gopurr",
		"CFBundleIdentifier":         "io.github.gopurr",
		"CFBundleShortVersionString": "1.2.3",
		"CFBundleVersion":            "123",
		"LSMinimumSystemVersion":     "13.0",
		"NSHumanReadableCopyright":   "Copyright 2026",
		"LSUIElement":                true,
		"CFBundleURLTypes":           []any{"http", "https", "clash"},
		"NSAppTransportSecurity":     map[string]any{"NSAllowsArbitraryLoads": true},
	})
	b.ReportAllocs()
	for b.Loop() {
		info, err := parseBinaryPlistBundleInfo(raw)
		if err != nil || info.executable != "Gopurr" || info.displayName != "猫猫代理" {
			b.Fatalf("unexpected result: %+v, %v", info, err)
		}
	}
}

func BenchmarkParseWindowsLNK(b *testing.B) {
	raw := buildTestLNK(testLNKSpec{
		idListSize:   64,
		includeInfo:  true,
		localANSI:    `C:\Program Files\Gopurr\gopurr.exe`,
		localUnicode: `C:\Program Files\猫猫代理\gopurr.exe`,
	})
	b.ReportAllocs()
	for b.Loop() {
		target, err := parseWindowsLNK(raw)
		if err != nil || target == "" {
			b.Fatalf("unexpected result: %q, %v", target, err)
		}
	}
}

func BenchmarkDiscoverMacOS(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 64; i++ {
		appDir := filepath.Join(root, fmt.Sprintf("App%02d.app", i))
		if i%2 == 0 {
			if err := os.MkdirAll(filepath.Join(appDir, "Contents", "MacOS"), 0o755); err != nil {
				b.Fatal(err)
			}
			plist := fmt.Sprintf(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleDisplayName</key><string>App %02d</string><key>CFBundleExecutable</key><string>Main</string></dict></plist>`, i)
			if err := os.WriteFile(filepath.Join(appDir, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(appDir, "Contents", "MacOS", "Main"), []byte("x"), 0o755); err != nil {
				b.Fatal(err)
			}
		} else {
			if err := os.MkdirAll(filepath.Join(appDir, "Contents", "MacOS"), 0o755); err != nil {
				b.Fatal(err)
			}
			raw := buildTestBinaryPlist(map[string]any{
				"CFBundleDisplayName": fmt.Sprintf("应用 %02d", i),
				"CFBundleExecutable":  "Main",
			})
			if err := os.WriteFile(filepath.Join(appDir, "Contents", "Info.plist"), raw, 0o644); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(appDir, "Contents", "MacOS", "Main"), []byte("x"), 0o755); err != nil {
				b.Fatal(err)
			}
		}
		helperDir := filepath.Join(appDir, "Contents", "Frameworks", "Helper.app", "Contents", "MacOS")
		if err := os.MkdirAll(helperDir, 0o755); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		apps, err := scanBundles(context.Background(), []string{root})
		if err != nil || len(apps) != 64 {
			b.Fatalf("scanBundles = %d, %v", len(apps), err)
		}
	}
}
