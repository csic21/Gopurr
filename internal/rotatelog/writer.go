// Package rotatelog bounds local diagnostic logs and coalesces repeated errors.
package rotatelog

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"
)

const MaxBytes int64 = 10 << 20
const KeepFiles = 3 // active file plus two archives

type Writer struct {
	mu          sync.Mutex
	path        string
	file        *os.File
	size, limit int64
	keep        int
	lastNorm    []byte
	repeats     int
	last        time.Time
	closed      bool
}

func Open(path string) (*Writer, error) { return open(path, MaxBytes, KeepFiles) }

func open(path string, limit int64, keep int) (*Writer, error) {
	if limit <= 0 || keep < 1 {
		return nil, fmt.Errorf("invalid log limits")
	}
	w := &Writer{path: path, limit: limit, keep: keep}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	w.file = f
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	w.size = info.Size()
	// Adopt old unlimited logs without retaining hundreds of MB in an archive.
	if w.size > limit {
		data, err := Tail(path, limit)
		if err != nil {
			f.Close()
			return nil, err
		}
		if err = f.Truncate(0); err != nil {
			f.Close()
			return nil, err
		}
		if _, err = f.WriteAt(data, 0); err != nil {
			f.Close()
			return nil, err
		}
		w.size = int64(len(data))
	}
	_, err = f.Seek(0, io.SeekEnd)
	if err != nil {
		f.Close()
		return nil, err
	}
	return w, nil
}

func stripTimestampPrefix(p []byte) []byte {
	if len(p) >= 20 &&
		isASCIIDigit(p[0]) && isASCIIDigit(p[1]) && isASCIIDigit(p[2]) && isASCIIDigit(p[3]) &&
		p[4] == '/' &&
		isASCIIDigit(p[5]) && isASCIIDigit(p[6]) &&
		p[7] == '/' &&
		isASCIIDigit(p[8]) && isASCIIDigit(p[9]) &&
		p[10] == ' ' &&
		isASCIIDigit(p[11]) && isASCIIDigit(p[12]) &&
		p[13] == ':' &&
		isASCIIDigit(p[14]) && isASCIIDigit(p[15]) &&
		p[16] == ':' &&
		isASCIIDigit(p[17]) && isASCIIDigit(p[18]) {
		switch p[19] {
		case ' ':
			return p[20:]
		case '.':
			i := 20
			for i < len(p) && isASCIIDigit(p[i]) {
				i++
			}
			if i > 20 && i < len(p) && p[i] == ' ' {
				return p[i+1:]
			}
		}
		return p
	}
	const timePrefix = `time="`
	if len(p) > len(timePrefix)+1 && bytes.HasPrefix(p, []byte(timePrefix)) {
		for i := len(timePrefix); i < len(p); i++ {
			if p[i] == '"' {
				if i > len(timePrefix) && i+1 < len(p) && p[i+1] == ' ' {
					return p[i+2:]
				}
				break
			}
		}
	}
	return p
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	var norm []byte
	// Logger writes are complete lines. Arbitrary subprocess chunks still rotate
	// correctly, but must not be coalesced unless they are a single whole record.
	if len(p) > 0 && p[len(p)-1] == '\n' && bytes.IndexByte(p[:len(p)-1], '\n') < 0 {
		norm = stripTimestampPrefix(p)
	}
	now := time.Now()
	if len(norm) > 0 && bytes.Equal(norm, w.lastNorm) {
		w.repeats++
		if now.Sub(w.last) < 5*time.Second {
			return len(p), nil
		}
		if err := w.flushRepeats(); err != nil {
			return 0, err
		}
		w.last = now
		return len(p), nil
	}
	if err := w.flushRepeats(); err != nil {
		return 0, err
	}
	if err := w.write(p); err != nil {
		return 0, err
	}
	if len(norm) == 0 {
		w.lastNorm = w.lastNorm[:0]
	} else if cap(w.lastNorm) > 8192 && len(norm) <= 1024 {
		w.lastNorm = append([]byte(nil), norm...)
	} else {
		w.lastNorm = append(w.lastNorm[:0], norm...)
	}
	w.last = now
	return len(p), nil
}

func (w *Writer) flushRepeats() error {
	if w.repeats == 0 {
		return nil
	}
	var buf [64]byte
	msg := append(buf[:0], "Previous log message repeated "...)
	msg = strconv.AppendInt(msg, int64(w.repeats), 10)
	msg = append(msg, " times\n"...)
	if err := w.write(msg); err != nil {
		return err
	}
	w.repeats = 0
	return nil
}

func (w *Writer) write(p []byte) error {
	for len(p) > 0 {
		if w.size >= w.limit {
			if err := w.rotate(); err != nil {
				return err
			}
		}
		count := min(int64(len(p)), w.limit-w.size)
		n, err := w.file.Write(p[:count])
		w.size += int64(n)
		p = p[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func (w *Writer) rotate() error {
	if err := w.file.Close(); err != nil {
		return err
	}
	for i := w.keep - 1; i >= 1; i-- {
		dest := fmt.Sprintf("%s.%d", w.path, i)
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			return w.reopenAfterError(err)
		}
		source := w.path
		if i > 1 {
			source = fmt.Sprintf("%s.%d", w.path, i-1)
		}
		if err := os.Rename(source, dest); err != nil && !os.IsNotExist(err) {
			return w.reopenAfterError(err)
		}
	}
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	w.file, w.size = f, 0
	return nil
}

func (w *Writer) reopenAfterError(cause error) error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		w.file = f
	}
	return cause
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	err := w.flushRepeats()
	w.closed = true
	closeErr := w.file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Tail bounds diagnostic memory use even when reading an old unlimited log.
func Tail(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	offset := max(int64(0), info.Size()-limit)
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if offset > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return data, err
}
