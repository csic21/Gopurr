package clipboard

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type cacheEntry struct {
	id         string
	peerID     string
	dir        string
	rootPaths  []string
	totalSize  int64
	createdAt  time.Time
	lastUsedAt time.Time
	pins       int
	removed    bool
}

// stagingCache manages ephemeral received files (<dir>/clip-cache/recv) and
// outgoing offer snapshots (<dir>/clip-cache/send) with atomic writes, LRU +
// byte-budget eviction, TTL expiry, active refcount pinning, and path-prefix
// echo detection.
type stagingCache struct {
	mu           sync.Mutex
	root         string
	recvRoot     string
	evalRecvRoot string
	sendRoot     string
	ownedRoot    bool // true when root was created in os.TempDir() because Service.dir == ""
	maxItems     int
	maxBytes     int64
	ttl          time.Duration
	now          func() time.Time

	recvItems   map[string]*cacheEntry
	recvBytes   int64
	expiryTimer *time.Timer
	closed      bool
}

func newStagingCache(baseDir string, now func() time.Time) *stagingCache {
	if now == nil {
		now = time.Now
	}
	var root string
	ownedRoot := false
	if baseDir != "" {
		// Clean legacy directories and any crash-leftover cache on startup.
		_ = os.RemoveAll(filepath.Join(baseDir, "clip-stage"))
		_ = os.RemoveAll(filepath.Join(baseDir, "clip-offer"))
		root = filepath.Join(baseDir, "clip-cache")
		_ = os.RemoveAll(root)
	} else {
		if tmp, err := os.MkdirTemp("", "gopurr-clip-cache-*"); err == nil {
			root = tmp
			ownedRoot = true
		} else {
			root = filepath.Join(os.TempDir(), "gopurr-clip-cache")
		}
	}
	recvRoot := filepath.Join(root, "recv")
	sendRoot := filepath.Join(root, "send")
	_ = os.MkdirAll(recvRoot, 0o700)
	_ = os.MkdirAll(sendRoot, 0o700)

	evalRecv := recvRoot
	if resolved, err := filepath.EvalSymlinks(recvRoot); err == nil && resolved != "" {
		evalRecv = resolved
	}
	return &stagingCache{
		root:         root,
		recvRoot:     filepath.Clean(recvRoot),
		evalRecvRoot: filepath.Clean(evalRecv),
		sendRoot:     filepath.Clean(sendRoot),
		ownedRoot:    ownedRoot,
		maxItems:     CacheMaxItems,
		maxBytes:     CacheMaxBytes,
		ttl:          CacheTTL,
		now:          now,
		recvItems:    make(map[string]*cacheEntry),
	}
}

func (c *stagingCache) BeginRecv(itemID string) (string, error) {
	c.mu.Lock()
	closed := c.closed
	recvRoot := c.recvRoot
	c.mu.Unlock()
	if closed {
		return "", errors.New("staging cache closed")
	}
	safeID := sanitizeFileName(itemID)
	if len(safeID) > 48 {
		safeID = safeID[:48]
	}
	if err := os.MkdirAll(recvRoot, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(recvRoot, safeID+"-")
	if err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)
	return dir, nil
}

func (c *stagingCache) AbortRecv(stageDir string) {
	if stageDir != "" {
		_ = os.RemoveAll(stageDir)
	}
}

// EnsureDir creates a validated subdirectory inside stageDir.
func (c *stagingCache) EnsureDir(stageDir, relPath string) (string, error) {
	dest, err := safeJoinContained(stageDir, relPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return "", err
	}
	return dest, nil
}

// WriteAtomicFile writes a received file to a temporary ".part" sibling inside
// stageDir, closes it, and atomically renames it to its final path.
func (c *stagingCache) WriteAtomicFile(stageDir, relPath string, writeFn func(io.Writer) error) (string, error) {
	dest, err := safeJoinContained(stageDir, relPath)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	tok, err := randomToken()
	if err != nil {
		return "", err
	}
	partPath := dest + ".part." + tok[:8]
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	writeErr := writeFn(f)
	closeErr := f.Close()
	if writeErr != nil {
		_ = os.Remove(partPath)
		return "", writeErr
	}
	if closeErr != nil {
		_ = os.Remove(partPath)
		return "", closeErr
	}
	if err := os.Rename(partPath, dest); err != nil {
		_ = os.Remove(partPath)
		return "", err
	}
	return dest, nil
}

// CommitRecv registers a finalized received item in the LRU cache and runs
// capacity/TTL eviction without unlinking any pinned items.
func (c *stagingCache) CommitRecv(itemID, peerID, stageDir string, rootPaths []string, totalSize int64) (*cacheEntry, error) {
	var toDelete []string
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = os.RemoveAll(stageDir)
		return nil, errors.New("staging cache closed")
	}
	now := c.now()
	if prev, ok := c.recvItems[itemID]; ok {
		delete(c.recvItems, itemID)
		if !prev.removed {
			c.recvBytes -= prev.totalSize
			prev.removed = true
		}
		if prev.pins == 0 && prev.dir != stageDir {
			toDelete = append(toDelete, prev.dir)
		}
	}
	entry := &cacheEntry{
		id:         itemID,
		peerID:     peerID,
		dir:        stageDir,
		rootPaths:  append([]string(nil), rootPaths...),
		totalSize:  totalSize,
		createdAt:  now,
		lastUsedAt: now,
	}
	c.recvItems[itemID] = entry
	c.recvBytes += totalSize
	toDelete = append(toDelete, c.evictLocked(now, itemID)...)
	c.armExpiryTimerLocked(now)
	c.mu.Unlock()

	for _, d := range toDelete {
		_ = os.RemoveAll(d)
	}
	return entry, nil
}

// Pin increments the refcount for itemID so LRU/TTL/dismiss cannot unlink its
// files while a caller is reading or copying them. The returned release func is
// idempotent and always releases the exact pinned entry.
func (c *stagingCache) Pin(itemID string) (rootPaths []string, totalSize int64, release func(), ok bool) {
	c.mu.Lock()
	e, exists := c.recvItems[itemID]
	if !exists || e.removed {
		c.mu.Unlock()
		return nil, 0, nil, false
	}
	e.pins++
	e.lastUsedAt = c.now()
	roots := append([]string(nil), e.rootPaths...)
	size := e.totalSize
	c.mu.Unlock()

	var once sync.Once
	release = func() {
		once.Do(func() {
			var removeDir string
			c.mu.Lock()
			if e.pins > 0 {
				e.pins--
			}
			if e.removed && e.pins == 0 {
				if c.recvItems[e.id] == e {
					delete(c.recvItems, e.id)
				}
				removeDir = e.dir
			}
			c.mu.Unlock()
			if removeDir != "" {
				_ = os.RemoveAll(removeDir)
			}
		})
	}
	return roots, size, release, true
}

// Remove immediately removes itemID from the cache (or defers disk removal
// until active pins drop to zero).
func (c *stagingCache) Remove(itemID string) {
	var removeDir string
	c.mu.Lock()
	if e, exists := c.recvItems[itemID]; exists {
		delete(c.recvItems, itemID)
		if !e.removed {
			c.recvBytes -= e.totalSize
			e.removed = true
		}
		if e.pins == 0 {
			removeDir = e.dir
		}
	}
	c.armExpiryTimerLocked(c.now())
	c.mu.Unlock()
	if removeDir != "" {
		_ = os.RemoveAll(removeDir)
	}
}

// PurgePeer removes all cached items received from peerID (or all peers if peerID == "").
func (c *stagingCache) PurgePeer(peerID string) {
	var toDelete []string
	c.mu.Lock()
	for id, e := range c.recvItems {
		if peerID == "" || e.peerID == peerID {
			delete(c.recvItems, id)
			if !e.removed {
				c.recvBytes -= e.totalSize
				e.removed = true
			}
			if e.pins == 0 {
				toDelete = append(toDelete, e.dir)
			}
		}
	}
	c.armExpiryTimerLocked(c.now())
	c.mu.Unlock()
	for _, d := range toDelete {
		_ = os.RemoveAll(d)
	}
}

func (c *stagingCache) SweepExpired() {
	var toDelete []string
	c.mu.Lock()
	if !c.closed {
		now := c.now()
		toDelete = c.evictLocked(now, "")
		c.armExpiryTimerLocked(now)
	}
	c.mu.Unlock()
	for _, d := range toDelete {
		_ = os.RemoveAll(d)
	}
}

func (c *stagingCache) evictLocked(now time.Time, protectID string) []string {
	var toDelete []string
	var candidates []*cacheEntry

	activeCount := 0
	for id, e := range c.recvItems {
		if e.removed {
			delete(c.recvItems, id)
			continue
		}
		if id != protectID && c.ttl > 0 && now.Sub(e.lastUsedAt) >= c.ttl {
			delete(c.recvItems, id)
			c.recvBytes -= e.totalSize
			e.removed = true
			if e.pins == 0 {
				toDelete = append(toDelete, e.dir)
			}
			continue
		}
		activeCount++
		if id != protectID {
			candidates = append(candidates, e)
		}
	}

	if activeCount <= c.maxItems && c.recvBytes <= c.maxBytes {
		return toDelete
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].lastUsedAt.Before(candidates[j].lastUsedAt)
	})
	for _, e := range candidates {
		if activeCount <= c.maxItems && c.recvBytes <= c.maxBytes {
			break
		}
		delete(c.recvItems, e.id)
		c.recvBytes -= e.totalSize
		activeCount--
		e.removed = true
		if e.pins == 0 {
			toDelete = append(toDelete, e.dir)
		}
	}
	return toDelete
}

func (c *stagingCache) armExpiryTimerLocked(now time.Time) {
	if c.expiryTimer != nil {
		c.expiryTimer.Stop()
		c.expiryTimer = nil
	}
	if c.closed || c.ttl <= 0 {
		return
	}
	var earliest time.Time
	for _, e := range c.recvItems {
		if e.removed {
			continue
		}
		exp := e.lastUsedAt.Add(c.ttl)
		if earliest.IsZero() || exp.Before(earliest) {
			earliest = exp
		}
	}
	if earliest.IsZero() {
		return
	}
	wait := earliest.Sub(now)
	if wait < 10*time.Millisecond {
		wait = 10 * time.Millisecond
	}
	c.expiryTimer = time.AfterFunc(wait, c.SweepExpired)
}

// IsReceivedPath returns true if p lies inside the received staging cache
// directory (handling macOS /var -> /private/var symlinks).
func (c *stagingCache) IsReceivedPath(p string) bool {
	if p == "" {
		return false
	}
	cleaned := filepath.Clean(p)
	if pathWithinDir(cleaned, c.recvRoot) || pathWithinDir(cleaned, c.evalRecvRoot) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		resClean := filepath.Clean(resolved)
		if pathWithinDir(resClean, c.recvRoot) || pathWithinDir(resClean, c.evalRecvRoot) {
			return true
		}
	}
	return false
}

func pathWithinDir(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// SnapshotSendManifest copies regular source files into <sendRoot>/<offerID>/
// so short-lived or disposable temp files remain readable across newer copies.
func (c *stagingCache) SnapshotSendManifest(offerID string, m FileManifest) (snapDir string, sources []string, err error) {
	c.mu.Lock()
	closed := c.closed
	sendRoot := c.sendRoot
	c.mu.Unlock()
	if closed {
		return "", nil, errors.New("staging cache closed")
	}
	safeID := sanitizeFileName(offerID)
	if err := os.MkdirAll(sendRoot, 0o700); err != nil {
		return "", nil, err
	}
	snapDir = filepath.Join(sendRoot, safeID)
	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		return "", nil, err
	}
	sources = make([]string, len(m.Entries))
	for i, e := range m.Entries {
		if e.IsDir {
			if _, err := c.EnsureDir(snapDir, e.RelPath); err != nil {
				_ = os.RemoveAll(snapDir)
				return "", nil, err
			}
			continue
		}
		src := m.Sources[i]
		dest, err := safeJoinContained(snapDir, e.RelPath)
		if err != nil {
			_ = os.RemoveAll(snapDir)
			return "", nil, err
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			_ = os.RemoveAll(snapDir)
			return "", nil, err
		}
		if err := copyFileStreaming(src, dest, 0o600); err != nil {
			_ = os.RemoveAll(snapDir)
			return "", nil, err
		}
		st, statErr := os.Stat(dest)
		if statErr != nil || st.Size() != e.Size {
			_ = os.RemoveAll(snapDir)
			return "", nil, errors.New("file changed while snapshotting clipboard offer")
		}
		sources[i] = dest
	}
	return snapDir, sources, nil
}

func (c *stagingCache) RemoveSendSnapshot(snapDir string) {
	if snapDir != "" {
		_ = os.RemoveAll(snapDir)
	}
}

func (c *stagingCache) Close() {
	c.mu.Lock()
	c.closed = true
	if c.expiryTimer != nil {
		c.expiryTimer.Stop()
		c.expiryTimer = nil
	}
	c.recvItems = make(map[string]*cacheEntry)
	c.recvBytes = 0
	root := c.root
	c.mu.Unlock()
	if root != "" {
		_ = os.RemoveAll(root)
	}
}
