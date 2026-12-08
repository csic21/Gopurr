package clipboard

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gopurr/internal/localize"
)

const maxDirDepth = 32

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func sanitizeFileName(name string) string {
	// Split on both POSIX and Windows separators regardless of host OS.
	idx := strings.LastIndexAny(name, `/\`)
	if idx >= 0 {
		name = name[idx+1:]
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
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
	// Neutralize Windows reserved device names (e.g. "CON", "CON.tar.gz", "NUL .txt").
	base, _, _ := strings.Cut(cleaned, ".")
	if windowsReservedNames[strings.ToUpper(strings.TrimRight(base, " "))] {
		cleaned = "_" + cleaned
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

// sanitizeRelPath validates and normalizes a forward-slash relative path received
// from a remote peer. It rejects empty paths, absolute paths, drive prefixes,
// backslashes, control characters, "."/"..", and excessive nesting depth.
func sanitizeRelPath(rel string) (string, error) {
	if rel == "" || !utf8.ValidString(rel) {
		return "", errors.New("invalid relative path")
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || strings.ContainsRune(rel, '\\') {
		return "", errors.New("absolute or backslash path rejected")
	}
	// Reject Windows drive prefix like "C:" or "C:/foo".
	if len(rel) >= 2 && rel[1] == ':' && ((rel[0] >= 'a' && rel[0] <= 'z') || (rel[0] >= 'A' && rel[0] <= 'Z')) {
		return "", errors.New("drive prefix rejected")
	}
	for _, r := range rel {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("control character in path")
		}
	}
	parts := strings.Split(rel, "/")
	if len(parts) == 0 || len(parts) > maxDirDepth {
		return "", errors.New("path depth out of bounds")
	}
	out := make([]string, len(parts))
	for i, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid path segment")
		}
		cleanSeg := sanitizeFileName(seg)
		if cleanSeg == "" || cleanSeg == "." || cleanSeg == ".." {
			return "", errors.New("invalid sanitized segment")
		}
		out[i] = cleanSeg
	}
	joined := strings.Join(out, "/")
	if path.Clean(joined) != joined {
		return "", errors.New("non-canonical relative path")
	}
	return joined, nil
}

func disambiguateName(name string, seen map[string]bool) string {
	key := strings.ToLower(name)
	if !seen[key] {
		seen[key] = true
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem = "file"
	}
	for i := 1; i < 10_000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		ck := strings.ToLower(cand)
		if !seen[ck] {
			seen[ck] = true
			return cand
		}
	}
	cand := fmt.Sprintf("%s (%d)%s", stem, time.Now().UnixNano(), ext)
	seen[strings.ToLower(cand)] = true
	return cand
}

func detectFileMIME(p string) string {
	ext := filepath.Ext(p)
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

func offerFingerprint(p string, size int64, modTime time.Time) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", p, size, modTime.UnixNano())))
}

// ValidateLocalFiles inspects 1..N local regular files (including 0-byte files)
// and/or directories, rejecting symlinks, FIFOs, sockets, and devices while
// enforcing MaxFileCount and MaxFileBytes.
func ValidateLocalFiles(paths []string) (FileManifest, error) {
	if len(paths) == 0 {
		return FileManifest{}, errors.New(localize.Text("文件路径无效"))
	}

	seenInput := make(map[string]bool, len(paths))
	cleanInputs := make([]string, 0, len(paths))
	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return FileManifest{}, errors.New(localize.Text("文件路径无效"))
		}
		cleaned := filepath.Clean(trimmed)
		if seenInput[cleaned] {
			continue
		}
		seenInput[cleaned] = true
		cleanInputs = append(cleanInputs, cleaned)
	}
	if len(cleanInputs) == 0 {
		return FileManifest{}, errors.New(localize.Text("文件路径无效"))
	}

	var manifest FileManifest
	fpHash := sha256.New()
	seenTop := make(map[string]bool, len(cleanInputs))

	addEntry := func(entry FileEntry, srcPath string, modTime time.Time) error {
		if len(manifest.Entries) >= MaxFileCount {
			return fmt.Errorf(localize.Text("文件数量超过 %d 项上限"), MaxFileCount)
		}
		if entry.Size < 0 || manifest.TotalSize+entry.Size > MaxFileBytes {
			return errors.New(localize.Text("文件超过 500 MiB 上限"))
		}
		manifest.Entries = append(manifest.Entries, entry)
		manifest.Sources = append(manifest.Sources, srcPath)
		manifest.TotalSize += entry.Size
		_, _ = fmt.Fprintf(fpHash, "%s|%s|%t|%d|%d\n", srcPath, entry.RelPath, entry.IsDir, entry.Size, modTime.UnixNano())
		return nil
	}

	var walkDir func(absDir, relPrefix string, depth int) error
	walkDir = func(absDir, relPrefix string, depth int) error {
		if depth > maxDirDepth {
			return errors.New(localize.Text("目录层级过深"))
		}
		dirEntries, err := os.ReadDir(absDir)
		if err != nil {
			return err
		}
		sort.Slice(dirEntries, func(i, j int) bool {
			return dirEntries[i].Name() < dirEntries[j].Name()
		})
		seenChild := make(map[string]bool, len(dirEntries))
		for _, de := range dirEntries {
			childAbs := filepath.Join(absDir, de.Name())
			info, err := os.Lstat(childAbs)
			if err != nil {
				return err
			}
			mode := info.Mode()
			if mode&os.ModeSymlink != 0 || (!mode.IsRegular() && !mode.IsDir()) {
				return errors.New(localize.Text("不支持同步符号链接或特殊文件"))
			}
			childName := disambiguateName(sanitizeFileName(de.Name()), seenChild)
			childRel := relPrefix + "/" + childName
			if mode.IsDir() {
				if err := addEntry(FileEntry{RelPath: childRel, IsDir: true}, "", info.ModTime()); err != nil {
					return err
				}
				if err := walkDir(childAbs, childRel, depth+1); err != nil {
					return err
				}
				continue
			}
			if err := addEntry(FileEntry{RelPath: childRel, Size: info.Size()}, childAbs, info.ModTime()); err != nil {
				return err
			}
		}
		return nil
	}

	for _, absPath := range cleanInputs {
		info, err := os.Lstat(absPath)
		if err != nil {
			return FileManifest{}, err
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || (!mode.IsRegular() && !mode.IsDir()) {
			return FileManifest{}, errors.New(localize.Text("不支持同步符号链接或特殊文件"))
		}
		topName := disambiguateName(sanitizeFileName(filepath.Base(absPath)), seenTop)
		manifest.Roots = append(manifest.Roots, topName)
		if mode.IsDir() {
			if err := addEntry(FileEntry{RelPath: topName, IsDir: true}, "", info.ModTime()); err != nil {
				return FileManifest{}, err
			}
			if err := walkDir(absPath, topName, 2); err != nil {
				return FileManifest{}, err
			}
			continue
		}
		if err := addEntry(FileEntry{RelPath: topName, Size: info.Size()}, absPath, info.ModTime()); err != nil {
			return FileManifest{}, err
		}
	}

	manifest.FileCount = len(manifest.Entries)
	manifest.DisplayName = formatManifestDisplayName(manifest.Roots)
	if len(manifest.Entries) == 1 && !manifest.Entries[0].IsDir {
		manifest.MIME = detectFileMIME(manifest.Entries[0].RelPath)
	} else {
		manifest.MIME = MIMEFile
	}
	copy(manifest.Fingerprint[:], fpHash.Sum(nil))
	return manifest, nil
}

func formatManifestDisplayName(roots []string) string {
	if len(roots) == 0 {
		return "file"
	}
	if len(roots) == 1 {
		return roots[0]
	}
	return fmt.Sprintf("%s + %d items", roots[0], len(roots)-1)
}

// validateRemoteManifest verifies a manifest received over the wire against
// traversal, duplicate entries, count caps, and byte limits, returning a
// sanitized copy.
func validateRemoteManifest(roots []string, entries []FileEntry, totalSize, maxBytes int64) (FileManifest, error) {
	if len(roots) == 0 || len(roots) > MaxFileCount {
		return FileManifest{}, errors.New("invalid manifest root count")
	}
	if len(entries) == 0 || len(entries) > MaxFileCount {
		return FileManifest{}, errors.New("invalid manifest entry count")
	}
	if totalSize < 0 || totalSize > maxBytes {
		return FileManifest{}, errors.New(localize.Text("文件大小超出限制"))
	}

	cleanRoots := make([]string, 0, len(roots))
	rootSet := make(map[string]bool, len(roots))
	rootLower := make(map[string]bool, len(roots))
	for _, r := range roots {
		clean, err := sanitizeRelPath(r)
		if err != nil || strings.Contains(clean, "/") {
			return FileManifest{}, errors.New("invalid manifest root name")
		}
		low := strings.ToLower(clean)
		if rootLower[low] {
			return FileManifest{}, errors.New("duplicate manifest root")
		}
		rootLower[low] = true
		rootSet[clean] = true
		cleanRoots = append(cleanRoots, clean)
	}

	cleanEntries := make([]FileEntry, 0, len(entries))
	seenRel := make(map[string]bool, len(entries))
	seenRootEntry := make(map[string]bool, len(roots))
	var sumSize int64
	for _, e := range entries {
		clean, err := sanitizeRelPath(e.RelPath)
		if err != nil {
			return FileManifest{}, err
		}
		top := clean
		if slash := strings.IndexByte(clean, '/'); slash >= 0 {
			top = clean[:slash]
		}
		if !rootSet[top] {
			return FileManifest{}, errors.New("manifest entry outside declared roots")
		}
		if clean == top {
			seenRootEntry[top] = true
		}
		low := strings.ToLower(clean)
		if seenRel[low] {
			return FileManifest{}, errors.New("duplicate manifest entry")
		}
		seenRel[low] = true
		if e.IsDir {
			if e.Size != 0 {
				return FileManifest{}, errors.New("directory entry must have zero size")
			}
		} else {
			if e.Size < 0 || sumSize+e.Size > maxBytes {
				return FileManifest{}, errors.New(localize.Text("文件大小超出限制"))
			}
			sumSize += e.Size
		}
		cleanEntries = append(cleanEntries, FileEntry{
			RelPath: clean,
			Size:    e.Size,
			IsDir:   e.IsDir,
			SHA256:  e.SHA256,
		})
	}
	if sumSize != totalSize {
		return FileManifest{}, errors.New("manifest total size mismatch")
	}
	for _, r := range cleanRoots {
		if !seenRootEntry[r] {
			return FileManifest{}, errors.New("declared root missing from entries")
		}
	}

	mimeType := MIMEFile
	if len(cleanEntries) == 1 && !cleanEntries[0].IsDir {
		mimeType = detectFileMIME(cleanEntries[0].RelPath)
	}
	return FileManifest{
		Roots:       cleanRoots,
		Entries:     cleanEntries,
		TotalSize:   totalSize,
		FileCount:   len(cleanEntries),
		DisplayName: formatManifestDisplayName(cleanRoots),
		MIME:        mimeType,
	}, nil
}

func safeJoinContained(baseDir, relPath string) (string, error) {
	cleanRel, err := sanitizeRelPath(relPath)
	if err != nil {
		return "", err
	}
	baseClean := filepath.Clean(baseDir)
	joined := filepath.Clean(filepath.Join(baseClean, filepath.FromSlash(cleanRel)))
	rel, err := filepath.Rel(baseClean, joined)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("path escapes staging root")
	}
	return joined, nil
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

func copyFileStreaming(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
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

// hardlinkOrCopyFile creates a hardlink when possible (preserving the source in
// StagingCache for any app still uploading it) and falls back to streaming copy.
func hardlinkOrCopyFile(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyFileStreaming(src, dst, 0o644)
}

// copyTreeToDest hardlinks or copies a regular file or directory tree from src
// to dst without removing or modifying src.
func copyTreeToDest(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return hardlinkOrCopyFile(src, dst)
	}
	if !info.IsDir() {
		return errors.New("unsupported file type in cache")
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, de := range entries {
		if err := copyTreeToDest(filepath.Join(src, de.Name()), filepath.Join(dst, de.Name())); err != nil {
			_ = os.RemoveAll(dst)
			return err
		}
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
