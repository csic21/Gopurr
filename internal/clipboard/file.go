package clipboard

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"gopurr/internal/localize"
)

func sanitizeFileName(name string) string {
	// Split on both POSIX and Windows separators regardless of host OS.
	idx := strings.LastIndexAny(name, `/\`)
	if idx >= 0 {
		name = name[idx+1:]
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimSpace(b.String())
	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "file"
	}
	const maxNameBytes = 180
	if len(cleaned) > maxNameBytes {
		ext := filepath.Ext(cleaned)
		if len(ext) > 32 {
			ext = ""
		}
		stem := strings.TrimSuffix(cleaned, ext)
		budget := maxNameBytes - len(ext)
		if budget < 1 {
			budget = maxNameBytes
			ext = ""
		}
		for len(stem) > budget {
			_, size := utf8.DecodeLastRuneInString(stem)
			if size <= 0 {
				break
			}
			stem = stem[:len(stem)-size]
		}
		stem = strings.TrimRight(stem, ". ")
		if stem == "" {
			stem = "file"
		}
		cleaned = stem + ext
	}
	return cleaned
}

func detectFileMIME(path string) string {
	ext := filepath.Ext(path)
	if ext != "" {
		if m := mime.TypeByExtension(ext); m != "" {
			if semi := strings.IndexByte(m, ';'); semi >= 0 {
				m = strings.TrimSpace(m[:semi])
			}
			if m != "" {
				return m
			}
		}
	}
	return MIMEFile
}

func offerFingerprint(path string, size int64, modTime time.Time) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", path, size, modTime.UnixNano())))
}

func validateLocalFile(path string) (os.FileInfo, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New(localize.Text("文件路径无效"))
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(localize.Text("仅支持同步单个普通文件"))
	}
	if info.Size() <= 0 {
		return nil, errors.New(localize.Text("不支持发送空文件"))
	}
	if info.Size() > MaxFileBytes {
		return nil, errors.New(localize.Text("文件超过 500 MiB 上限"))
	}
	return info, nil
}

func uniqueDestPath(dir, fileName string) string {
	safe := sanitizeFileName(fileName)
	ext := filepath.Ext(safe)
	stem := strings.TrimSuffix(safe, ext)
	if stem == "" {
		stem = "file"
	}
	candidate := filepath.Join(dir, safe)
	if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
		return candidate
	}
	for i := 1; i < 10_000; i++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Lstat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, time.Now().UnixNano(), ext))
}

func defaultDownloadsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New(localize.Text("无法定位下载目录"))
	}
	return filepath.Join(home, "Downloads", "Gopurr"), nil
}

func copyFileStreaming(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	buf := make([]byte, StreamChunkBytes)
	_, copyErr := io.CopyBuffer(out, in, buf)
	clear(buf)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	return nil
}

func formatBytes64(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
