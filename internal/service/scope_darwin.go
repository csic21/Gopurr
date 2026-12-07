package service

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

type plistMeta struct {
	size    int64
	modNano int64
	ino     uint64
	ctime   syscall.Timespec
	mode    os.FileMode
}

type plistScopeCacheEntry struct {
	valid   bool
	plist   string
	dir     string
	meta    plistMeta
	matched bool
}

var (
	plistScopeMu    sync.RWMutex
	plistScopeCache plistScopeCacheEntry
)

func ForDataDir(dir string) bool {
	return forDataDirPlist(PlistPath(), dir)
}

func forDataDirPlist(plistPath, dir string) bool {
	info, err := os.Stat(plistPath)
	if err != nil || info.IsDir() {
		invalidatePlistScopeCache(plistPath)
		return false
	}
	meta := readPlistMeta(info)

	plistScopeMu.RLock()
	if plistScopeCache.valid &&
		plistScopeCache.plist == plistPath &&
		plistScopeCache.dir == dir &&
		plistScopeCache.meta == meta {
		matched := plistScopeCache.matched
		plistScopeMu.RUnlock()
		return matched
	}
	plistScopeMu.RUnlock()

	f, err := os.Open(plistPath)
	if err != nil {
		invalidatePlistScopeCache(plistPath)
		return false
	}
	openInfo, statErr := f.Stat()
	raw, readErr := io.ReadAll(f)
	_ = f.Close()
	if statErr != nil || readErr != nil || openInfo.IsDir() {
		invalidatePlistScopeCache(plistPath)
		return false
	}
	openMeta := readPlistMeta(openInfo)

	var needle bytes.Buffer
	needle.WriteString("<string>")
	_ = xml.EscapeText(&needle, []byte(filepath.Join(dir, "runtime.yaml")))
	needle.WriteString("</string>")
	matched := bytes.Contains(raw, needle.Bytes())

	plistScopeMu.Lock()
	plistScopeCache = plistScopeCacheEntry{
		valid:   true,
		plist:   plistPath,
		dir:     dir,
		meta:    openMeta,
		matched: matched,
	}
	plistScopeMu.Unlock()
	return matched
}

func invalidatePlistScopeCache(plistPath string) {
	plistScopeMu.Lock()
	if plistScopeCache.valid && plistScopeCache.plist == plistPath {
		plistScopeCache = plistScopeCacheEntry{}
	}
	plistScopeMu.Unlock()
}

func readPlistMeta(info os.FileInfo) plistMeta {
	m := plistMeta{
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
		mode:    info.Mode(),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		m.ino = st.Ino
		m.ctime = st.Ctimespec
	}
	return m
}
