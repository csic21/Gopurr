package rotatelog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestRotationBoundsOldAndNewLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	os.WriteFile(path, bytes.Repeat([]byte("old\n"), 1000), 0600)
	w, err := open(path, 128, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err = w.Write(bytes.Repeat([]byte{byte(i + 65)}, 90)); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(path + "*")
	if len(files) != 3 {
		t.Fatalf("files=%v", files)
	}
	for _, p := range files {
		st, _ := os.Stat(p)
		if st.Size() > 128 {
			t.Fatalf("unbounded file %s: %d", p, st.Size())
		}
	}
}
func TestDuplicateRecordsKeepCountAndLastDifferentError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	w, err := open(path, 1024, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		w.Write([]byte("2026/11/02 20:00:00 connection canceled\n"))
	}
	w.Write([]byte("time=\"2026-11-02\" level=error changed error\n"))
	w.Close()
	data, _ := os.ReadFile(path)
	if strings.Count(string(data), "connection canceled") != 1 || !strings.Contains(string(data), "repeated 99 times") || !strings.Contains(string(data), "changed error") {
		t.Fatalf("lost diagnostic: %s", data)
	}
	if _, err = w.Write([]byte("closed")); err == nil {
		t.Fatal("write after close succeeded")
	}
}
func TestEmptyWrite(t *testing.T) {
	w, err := open(filepath.Join(t.TempDir(), "log"), 32, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err = w.Write(nil); err != nil {
		t.Fatal(err)
	}
}

func TestStripTimestampPrefixMatchesRegex(t *testing.T) {
	re := regexp.MustCompile(`^(?:\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)? |time="[^"]+" )`)
	cases := []string{
		"",
		"\n",
		"plain message\n",
		"2026/11/02 20:00:00 hello world\n",
		"2026/11/02 20:00:00.123456 hello fractional\n",
		"2026/11/02 20:00:00. invalid trailing dot\n",
		"2026/11/02 20:00:00nospace\n",
		"2026/11/02 20:00:00 \n",
		`time="2026-11-02T20:00:00Z" level=error msg="boom"` + "\n",
		`time="" level=info empty quote` + "\n",
		`time="2026-11-02"nospace` + "\n",
		`prefix time="2026-11-02" level=info` + "\n",
	}
	for _, tc := range cases {
		got := string(stripTimestampPrefix([]byte(tc)))
		want := re.ReplaceAllString(tc, "")
		if got != want {
			t.Fatalf("stripTimestampPrefix(%q) = %q, want %q", tc, got, want)
		}
	}
}

func TestDuplicateZeroAllocsAndImmediateTailVisibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	w, err := open(path, 4096, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	line1 := []byte("2026/11/02 20:00:00.123456 connection canceled\n")
	line2 := []byte("2026/11/02 20:00:01.654321 connection canceled\n")
	if _, err := w.Write(line1); err != nil {
		t.Fatal(err)
	}
	// Tail must see newly written line immediately without Close().
	tail, err := Tail(path, 1024)
	if err != nil || !bytes.Contains(tail, []byte("connection canceled")) {
		t.Fatalf("Tail did not see write immediately: tail=%q err=%v", tail, err)
	}

	var dupCalls int
	allocs := testing.AllocsPerRun(100, func() {
		dupCalls++
		if _, err := w.Write(line2); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("duplicate Write allocated %.2f allocs/op, want 0", allocs)
	}

	// Simulate >=5s elapsed so periodic repeat flush triggers and formats cleanly.
	w.mu.Lock()
	w.last = time.Now().Add(-6 * time.Second)
	w.mu.Unlock()
	if _, err := w.Write(line2); err != nil {
		t.Fatal(err)
	}
	wantSummary := fmt.Sprintf("Previous log message repeated %d times\n", dupCalls+1)
	tail, err = Tail(path, 1024)
	if err != nil || !strings.Contains(string(tail), wantSummary) {
		t.Fatalf("periodic repeat summary missing from Tail: %q (want %q) err=%v", tail, wantSummary, err)
	}
}

func BenchmarkRotateLogDuplicate(b *testing.B) {
	path := filepath.Join(b.TempDir(), "dup.log")
	w, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()

	lineA := []byte(`time="2026-12-07T15:00:00.123456Z" level=warning msg="dial tcp 100.70.0.2:443: i/o timeout"` + "\n")
	lineB := []byte(`time="2026-12-07T15:00:01.654321Z" level=warning msg="dial tcp 100.70.0.2:443: i/o timeout"` + "\n")
	if _, err := w.Write(lineA); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		msg := lineA
		if i&1 == 1 {
			msg = lineB
		}
		if _, err := w.Write(msg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRotateLogUnique(b *testing.B) {
	path := filepath.Join(b.TempDir(), "uniq.log")
	w, err := open(path, MaxBytes, KeepFiles)
	if err != nil {
		b.Fatal(err)
	}
	defer w.Close()

	lines := make([][]byte, 256)
	for i := range lines {
		lines[i] = []byte(fmt.Sprintf("2026/12/07 15:00:%02d.%06d unique event payload number=%04d\n", i%60, i*137, i))
	}
	if _, err := w.Write(lines[0]); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if _, err := w.Write(lines[i&255]); err != nil {
			b.Fatal(err)
		}
	}
}
