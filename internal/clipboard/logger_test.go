package clipboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClipLoggerDoesNotHoldOpenFileHandleAndCoalescesRepeats(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	l := openClipLogger(dir)
	l.Logf(clock, "hello")

	logPath := filepath.Join(dir, "clipboard.log")
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read clipboard.log after first log: %v", err)
	}
	if !strings.Contains(string(got), "clipboard: hello") {
		t.Fatalf("expected hello entry in clipboard.log, got:\n%s", got)
	}

	// Verify no open file handle is held across writes (required for Windows TempDir cleanup).
	if err := os.Remove(logPath); err != nil {
		t.Fatalf("remove clipboard.log while logger open: %v", err)
	}

	l.Logf(clock, "repeat")
	now = now.Add(time.Second)
	l.Logf(clock, "repeat")
	now = now.Add(time.Second)
	l.Logf(clock, "repeat")
	l.Close()

	got, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read clipboard.log after repeats: %v", err)
	}
	if !strings.Contains(string(got), "clipboard: repeat") {
		t.Fatalf("expected repeat entry in clipboard.log, got:\n%s", got)
	}
	if !strings.Contains(string(got), "Previous log message repeated 2 times") {
		t.Fatalf("expected coalesced repeat count in clipboard.log, got:\n%s", got)
	}
}
