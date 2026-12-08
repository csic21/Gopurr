package clipboard

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopurr/internal/rotatelog"
)

// clipLogger writes timestamped operational metadata lines to a bounded
// rotating <dir>/clipboard.log file without holding an open file handle
// across writes or ever logging clipboard contents.
type clipLogger struct {
	mu       sync.Mutex
	dir      string
	closed   bool
	hasLast  bool
	lastMsg  string
	repeats  int
	lastTime time.Time
}

func openClipLogger(dir string) *clipLogger {
	if dir == "" {
		return nil
	}
	return &clipLogger{dir: dir}
}

func (l *clipLogger) Logf(now func() time.Time, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	msg = strings.TrimRight(msg, "\r\n")
	msg = strings.ReplaceAll(msg, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")

	if l == nil {
		log.Printf("clipboard: %s", msg)
		return
	}

	ts := time.Now()
	if now != nil {
		ts = now()
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.hasLast && msg == l.lastMsg && ts.Sub(l.lastTime) >= 0 && ts.Sub(l.lastTime) < 5*time.Second {
		l.repeats++
		return
	}

	var b strings.Builder
	if l.repeats > 0 {
		fmt.Fprintf(&b, "Previous log message repeated %d times\n", l.repeats)
		l.repeats = 0
	}
	b.WriteString(ts.Format("2006/01/02 15:04:05.000"))
	b.WriteString(" clipboard: ")
	b.WriteString(msg)
	b.WriteByte('\n')

	l.hasLast = true
	l.lastMsg = msg
	l.lastTime = ts
	l.appendStringLocked(b.String())
}

func (l *clipLogger) appendStringLocked(s string) {
	if l.dir == "" || s == "" {
		return
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return
	}
	w, err := rotatelog.Open(filepath.Join(l.dir, "clipboard.log"))
	if err != nil {
		return
	}
	_, _ = w.Write([]byte(s))
	_ = w.Close()
}

func (l *clipLogger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	if l.repeats > 0 {
		l.appendStringLocked(fmt.Sprintf("Previous log message repeated %d times\n", l.repeats))
		l.repeats = 0
	}
}
