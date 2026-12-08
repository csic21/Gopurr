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
// rotating <dir>/clipboard.log file without ever logging clipboard contents.
type clipLogger struct {
	mu     sync.Mutex
	w      *rotatelog.Writer
	closed bool
}

func openClipLogger(dir string) *clipLogger {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	w, err := rotatelog.Open(filepath.Join(dir, "clipboard.log"))
	if err != nil {
		return nil
	}
	return &clipLogger{w: w}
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
	line := ts.Format("2006/01/02 15:04:05.000") + " clipboard: " + msg + "\n"

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.w == nil {
		return
	}
	_, _ = l.w.Write([]byte(line))
}

func (l *clipLogger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	w := l.w
	l.w = nil
	l.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
}
