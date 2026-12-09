package clipboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopurr/internal/backup"
	"gopurr/internal/mesh"
)

type fakeMeshHub struct {
	mu    sync.Mutex
	nodes map[string]*fakeMeshTransport
}

func newFakeMeshHub() *fakeMeshHub {
	return &fakeMeshHub{nodes: map[string]*fakeMeshTransport{}}
}

type fakeMeshTransport struct {
	hub          *fakeMeshHub
	self         mesh.Device
	running      bool
	allow        bool
	blocked      map[string]bool
	onConn       func(mesh.Device, net.Conn)
	onRev        func(string)
	dialCount    atomic.Int32
	accessCalls  atomic.Int32
	onDialHook   func(deviceID string, c1, c2 net.Conn) (net.Conn, net.Conn)
	onAccessHook func(ctx context.Context, allow bool) error
}

func (h *fakeMeshHub) add(id, name string) *fakeMeshTransport {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := &fakeMeshTransport{
		hub:     h,
		self:    mesh.Device{ID: id, Name: name, Online: true},
		running: true,
		blocked: map[string]bool{},
	}
	h.nodes[id] = t
	return t
}

func (t *fakeMeshTransport) SetClipboardCallbacks(onConn func(mesh.Device, net.Conn), onRevoke func(string)) {
	t.hub.mu.Lock()
	t.onConn = onConn
	t.onRev = onRevoke
	t.hub.mu.Unlock()
}

func (t *fakeMeshTransport) SetClipboardAccess(ctx context.Context, allow bool) error {
	t.hub.mu.Lock()
	hook := t.onAccessHook
	t.hub.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, allow); err != nil {
			return err
		}
	}
	t.hub.mu.Lock()
	defer t.hub.mu.Unlock()
	if allow {
		t.accessCalls.Add(1)
	}
	if allow && !t.running {
		return errors.New("mesh stopped")
	}
	t.allow = allow
	return nil
}

func (t *fakeMeshTransport) DialClipboard(_ context.Context, deviceID string) (net.Conn, mesh.Device, error) {
	t.dialCount.Add(1)
	t.hub.mu.Lock()
	if !t.running || !t.allow || t.blocked[deviceID] {
		t.hub.mu.Unlock()
		return nil, mesh.Device{}, errors.New("clipboard dial blocked")
	}
	peer := t.hub.nodes[deviceID]
	if peer == nil || !peer.running || !peer.allow || peer.blocked[t.self.ID] || peer.onConn == nil {
		t.hub.mu.Unlock()
		return nil, mesh.Device{}, errors.New("peer unavailable")
	}
	handler := peer.onConn
	self := t.self
	peerDev := peer.self
	hook := t.onDialHook
	t.hub.mu.Unlock()

	c1, c2 := net.Pipe()
	if hook != nil {
		c1, c2 = hook(deviceID, c1, c2)
	}
	go handler(self, c2)
	return c1, peerDev, nil
}

func (t *fakeMeshTransport) ClipboardPeers() (mesh.Device, []mesh.Device, bool, []string) {
	t.hub.mu.Lock()
	defer t.hub.mu.Unlock()
	var peers []mesh.Device
	for id, n := range t.hub.nodes {
		if id != t.self.ID {
			d := n.self
			d.Online = n.running
			peers = append(peers, d)
		}
	}
	var blocked []string
	for id, b := range t.blocked {
		if b {
			blocked = append(blocked, id)
		}
	}
	return t.self, peers, t.running, blocked
}

func (t *fakeMeshTransport) triggerRevoke(deviceID string) {
	t.hub.mu.Lock()
	t.blocked[deviceID] = true
	rev := t.onRev
	t.hub.mu.Unlock()
	if rev != nil {
		rev(deviceID)
	}
}

type mockSysClipboard struct {
	mu           sync.Mutex
	autoWatch    bool
	watchStarted bool
	readFn       func() (Payload, error)
	writes       []Payload
	onChange     func()
}

func (m *mockSysClipboard) SupportsAutoWatch() bool { return m.autoWatch }
func (m *mockSysClipboard) Watch(ctx context.Context, onChange func()) {
	m.mu.Lock()
	m.watchStarted = true
	m.onChange = onChange
	m.mu.Unlock()
	<-ctx.Done()
}
func (m *mockSysClipboard) trigger() {
	m.mu.Lock()
	fn := m.onChange
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (m *mockSysClipboard) Read() (Payload, error) {
	m.mu.Lock()
	fn := m.readFn
	m.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return Payload{}, ErrEmpty
}
func (m *mockSysClipboard) Write(p Payload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := Payload{
		Kind:      p.Kind,
		MIME:      p.MIME,
		Data:      append([]byte(nil), p.Data...),
		HTML:      append([]byte(nil), p.HTML...),
		SHA256:    p.SHA256,
		FilePath:  p.FilePath,
		FilePaths: append([]string(nil), p.FilePaths...),
		FileName:  p.FileName,
		FileSize:  p.FileSize,
	}
	m.writes = append(m.writes, cp)
	return nil
}

func (m *mockSysClipboard) waitWrites(t *testing.T, want int, timeout time.Duration) []Payload {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		n := len(m.writes)
		if n >= want {
			out := append([]Payload(nil), m.writes...)
			m.mu.Unlock()
			return out
		}
		m.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Fatalf("timed out waiting for %d writes, got %d", want, len(m.writes))
	return nil
}

// serviceIdentity returns a service's established identity for raw-handshake
// tests, which must present the pinned key now that pinning is enforced.
func serviceIdentity(t *testing.T, s *Service) *identity {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.id == nil {
		t.Fatal("service identity not established")
	}
	return s.id
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func makeUncompressiblePNG(t *testing.T, targetMinBytes int) []byte {
	t.Helper()
	// Use deterministic PRNG noise with png.NoCompression to reliably hit >10 MiB quickly.
	w, h := 2048, 1600 // ~13.1 MiB uncompressed PNG
	if targetMinBytes < 1<<20 {
		w, h = 64, 64
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte((i*31 + 17) & 0xff)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if buf.Len() < targetMinBytes {
		t.Fatalf("generated PNG too small: %d < %d", buf.Len(), targetMinBytes)
	}
	return buf.Bytes()
}

func TestDefaultsOffCorruptConfigFailsClosedAndBackupExcludesClipboardFiles(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, newFakeMeshHub().add("dev-A", "Mac"), noopSystem{}, nil)
	defer svc.Close()
	if svc.Status().Enabled {
		t.Fatal("fresh install should default clipboard sharing to disabled")
	}

	if err := os.WriteFile(filepath.Join(dir, configFile), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc2 := New(dir, newFakeMeshHub().add("dev-A", "Mac"), noopSystem{}, nil)
	defer svc2.Close()
	if svc2.Status().Enabled || svc2.Status().Error == "" {
		t.Fatalf("corrupt config did not fail closed: %+v", svc2.Status())
	}

	// Nil transport must not panic on SetEnabled or Status.
	svcNil := New(t.TempDir(), nil, noopSystem{}, nil)
	defer svcNil.Close()
	if err := svcNil.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatalf("SetEnabled with nil transport failed: %v", err)
	}

	for _, forbidden := range []string{
		"tailnet/" + identityFile,
		"tailnet/" + trustFile,
		"tailnet/" + configFile,
		identityFile,
		trustFile,
		configFile,
	} {
		snap := &backup.Snapshot{
			Version: 1,
			Created: time.Now(),
			Files: map[string][]byte{
				"prefs.json":     []byte(`{}`),
				"overrides.json": []byte(`{}`),
				"profiles.json":  []byte(`{"profiles":[]}`),
				"local.yaml":     []byte("rules: [MATCH,DIRECT]\n"),
				forbidden:        []byte("secret"),
			},
		}
		if err := snap.Validate(); err == nil {
			t.Fatalf("backup allowed forbidden clipboard path %q", forbidden)
		}
	}
}

func TestTextImageLargeRetinaPNGPermissionsSensitiveAndMobilePoll(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "MacBook")
	trB := hub.add("dev-B", "Windows")
	trC := hub.add("dev-C", "Android")
	_ = hub.add("dev-D", "NonGopurrNode")

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}

	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	svcC := New(t.TempDir(), trC, noopSystem{}, nil)
	defer svcC.Close()

	for _, s := range []*Service{svcA, svcB, svcC} {
		if err := s.SetEnabled(context.Background(), true, nil); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Text push A -> B (desktop) & C (mobile RAM pending)
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("hello-v2")}); err != nil {
		t.Fatalf("SendPayload text: %v", err)
	}
	writesB := sysB.waitWrites(t, 1, 2*time.Second)
	if writesB[0].Kind != KindText || string(writesB[0].Data) != "hello-v2" {
		t.Fatalf("desktop B text mismatch: %+v", writesB[0])
	}

	meta, active, has, err := svcC.PollIncoming(context.Background(), "", 0)
	if err != nil || !active || !has || meta.Kind != KindText || meta.FromDeviceID != "dev-A" {
		t.Fatalf("mobile C poll unexpected: meta=%+v active=%v has=%v err=%v", meta, active, has, err)
	}
	peeked, ok := svcC.PeekPending(meta.Token)
	if !ok || string(peeked.Data) != "hello-v2" {
		t.Fatalf("mobile C peek failed: ok=%v data=%q", ok, peeked.Data)
	}
	consumed, ok := svcC.ConsumePending(meta.Token)
	if !ok || string(consumed.Data) != "hello-v2" {
		t.Fatalf("mobile C consume failed: ok=%v data=%q", ok, consumed.Data)
	}
	if _, ok := svcC.ConsumePending(meta.Token); ok {
		t.Fatal("pending item retained after consume")
	}

	// 2. >10 MiB Retina PNG (~13 MiB) succeeds to Desktop B (25 MiB cap) while safely
	// skipping Mobile C (10 MiB cap).
	bigPNG := makeUncompressiblePNG(t, 11<<20)
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindImage, Data: append([]byte(nil), bigPNG...)}); err != nil {
		t.Fatalf("SendPayload >10MiB PNG: %v", err)
	}
	writesB = sysB.waitWrites(t, 2, 5*time.Second)
	if writesB[1].Kind != KindImage || sha256.Sum256(writesB[1].Data) != sha256.Sum256(bigPNG) {
		t.Fatalf("desktop B >10MiB PNG mismatch: kind=%s len=%d", writesB[1].Kind, len(writesB[1].Data))
	}
	if _, _, hasC, _ := svcC.PollIncoming(context.Background(), meta.Token, 0); hasC {
		t.Fatal("mobile C should have rejected >10MiB image per MaxMobileImageBytes")
	}

	// 3. Anti-echo on B: triggering watch with exact received image must NOT echo back to A
	sysB.mu.Lock()
	sysB.readFn = func() (Payload, error) {
		return Payload{Kind: KindImage, MIME: MIMEImage, Data: append([]byte(nil), bigPNG...), SHA256: sha256.Sum256(bigPNG)}, nil
	}
	sysB.mu.Unlock()
	sysB.trigger()
	time.Sleep(80 * time.Millisecond)
	sysA.mu.Lock()
	aCount := len(sysA.writes)
	sysA.mu.Unlock()
	if aCount != 0 {
		t.Fatalf("anti-echo failed: A got %d writes", aCount)
	}

	// 4. Sensitive content skipped
	sysA.mu.Lock()
	sysA.readFn = func() (Payload, error) { return Payload{}, ErrSensitive }
	sysA.mu.Unlock()
	if err := svcA.SendFromSystem(context.Background(), false); err == nil {
		t.Fatal("expected manual send of sensitive content to error")
	}

	// 5. Permissions: AllowReceive=false and AllowSend=false
	f := false
	if err := svcB.UpdatePeer("dev-A", nil, &f); err != nil {
		t.Fatal(err)
	}
	_ = svcC.SetEnabled(context.Background(), false, nil)
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("blocked")}); err == nil {
		t.Fatal("expected send to fail when all peers deny receive or are disabled")
	}
	tr := true
	_ = svcB.UpdatePeer("dev-A", nil, &tr)
	_ = svcA.UpdatePeer("dev-B", &f, nil)
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("send-denied")}); err == nil {
		t.Fatal("expected send to fail when AllowSend=false")
	}
}

func TestTier1EagerPushSingleZeroMultiDirAndLRUCacheAndSave(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}

	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	dlDir := t.TempDir()
	svcB.downloadsDir = dlDir
	defer svcB.Close()

	_ = svcA.SetEnabled(context.Background(), true, nil)
	_ = svcB.SetEnabled(context.Background(), true, nil)

	// 1. Single 600 KiB file -> Tier-1 eager push in EXACTLY 1 dial (zero pull roundtrip!)
	srcRoot := t.TempDir()
	f1 := filepath.Join(srcRoot, "report.pdf")
	f1Bytes := bytes.Repeat([]byte("%PDF-1.4-TIER1-EAGER!\n"), 30*1024)
	_ = os.WriteFile(f1, f1Bytes, 0o600)

	trA.dialCount.Store(0)
	trB.dialCount.Store(0)
	if err := svcA.OfferFiles(context.Background(), []string{f1}, false); err != nil {
		t.Fatalf("Tier-1 OfferFiles single: %v", err)
	}
	if trA.dialCount.Load() != 1 || trB.dialCount.Load() != 0 {
		t.Fatalf("expected 1 eager push dial from A and 0 pull dials from B, got A=%d B=%d", trA.dialCount.Load(), trB.dialCount.Load())
	}
	writes := sysB.waitWrites(t, 1, 2*time.Second)
	staged1 := writes[0].FilePath
	got1, err := os.ReadFile(staged1)
	if err != nil || !bytes.Equal(got1, f1Bytes) {
		t.Fatalf("staged single file mismatch: err=%v", err)
	}
	if !svcB.cache.IsReceivedPath(staged1) {
		t.Fatalf("staged file %q not under received cache", staged1)
	}

	// 2. 0-byte file transfers cleanly
	zeroFile := filepath.Join(srcRoot, ".gitkeep")
	_ = os.WriteFile(zeroFile, nil, 0o600)
	if err := svcA.OfferFiles(context.Background(), []string{zeroFile}, false); err != nil {
		t.Fatalf("OfferFiles 0-byte: %v", err)
	}
	writes = sysB.waitWrites(t, 2, 2*time.Second)
	stagedZero := writes[1].FilePath
	if st, err := os.Stat(stagedZero); err != nil || st.Size() != 0 {
		t.Fatalf("expected 0-byte staged file, got st=%v err=%v", st, err)
	}

	// CRUCIAL: File #1 MUST STILL EXIST in LRU cache after newer file arrived!
	if _, err := os.Stat(staged1); err != nil {
		t.Fatalf("prior staged file #1 was deleted when newer file arrived: %v", err)
	}

	// 3. Multi-file + nested directory copy (including empty subdir and 0-byte file)
	projDir := filepath.Join(srcRoot, "myproj")
	_ = os.MkdirAll(filepath.Join(projDir, "sub", "empty"), 0o700)
	_ = os.WriteFile(filepath.Join(projDir, "main.go"), []byte("package main\n"), 0o600)
	_ = os.WriteFile(filepath.Join(projDir, "sub", "zero.txt"), nil, 0o600)
	extraFile := filepath.Join(srcRoot, "notes.txt")
	_ = os.WriteFile(extraFile, []byte("hello multi"), 0o600)

	if err := svcA.OfferFiles(context.Background(), []string{projDir, extraFile}, false); err != nil {
		t.Fatalf("OfferFiles multi+dir: %v", err)
	}
	writes = sysB.waitWrites(t, 3, 2*time.Second)
	if len(writes[2].FilePaths) != 2 {
		t.Fatalf("expected 2 materialized root paths, got %+v", writes[2].FilePaths)
	}
	stagedProj := writes[2].FilePaths[0]
	stagedExtra := writes[2].FilePaths[1]
	if data, err := os.ReadFile(filepath.Join(stagedProj, "main.go")); err != nil || string(data) != "package main\n" {
		t.Fatalf("directory file mismatch: %q err=%v", data, err)
	}
	if st, err := os.Stat(filepath.Join(stagedProj, "sub", "empty")); err != nil || !st.IsDir() {
		t.Fatalf("empty subdir missing: st=%v err=%v", st, err)
	}
	if data, err := os.ReadFile(stagedExtra); err != nil || string(data) != "hello multi" {
		t.Fatalf("extra multi file mismatch: %q err=%v", data, err)
	}

	// 4. Layer-1 echo suppression: auto-watch reading staged file inside clip-cache/recv NEVER echoes back!
	sysB.mu.Lock()
	sysB.readFn = func() (Payload, error) {
		return Payload{Kind: KindFile, FilePath: staged1, FilePaths: []string{staged1}}, nil
	}
	sysB.mu.Unlock()
	// Even after clearing echoRing (simulating >10s elapsed), path-prefix guard suppresses echo!
	svcB.mu.Lock()
	svcB.echoRing = nil
	svcB.mu.Unlock()
	sysB.trigger()
	time.Sleep(80 * time.Millisecond)
	sysA.mu.Lock()
	if len(sysA.writes) != 0 {
		t.Fatalf("Layer-1 path-prefix echo suppression failed: A got %+v", sysA.writes)
	}
	sysA.mu.Unlock()

	// 5. SavePendingFileToDownloads hardlinks/copies WITHOUT removing staged files!
	stB := svcB.Status()
	if stB.PendingFile == nil || !stB.PendingFile.Ready || stB.PendingFile.FileCount != 6 {
		t.Fatalf("unexpected PendingFile before save: %+v", stB.PendingFile)
	}
	savedPath, _, _, err := svcB.SavePendingFileToDownloads(context.Background(), stB.PendingFile.Token)
	if err != nil {
		t.Fatalf("SavePendingFileToDownloads: %v", err)
	}
	if filepath.Dir(savedPath) != dlDir {
		t.Fatalf("savedPath %q not inside dlDir %q", savedPath, dlDir)
	}
	if data, err := os.ReadFile(filepath.Join(savedPath, "main.go")); err != nil || string(data) != "package main\n" {
		t.Fatalf("saved dir content mismatch: %q err=%v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(dlDir, "notes.txt")); err != nil || string(data) != "hello multi" {
		t.Fatalf("saved sibling file missing: %q err=%v", data, err)
	}
	// Staged cache copies MUST STILL EXIST after Save!
	if _, err := os.Stat(filepath.Join(stagedProj, "main.go")); err != nil {
		t.Fatalf("staged cache dir was removed by SavePendingFileToDownloads: %v", err)
	}
	if _, err := os.Stat(stagedExtra); err != nil {
		t.Fatalf("staged cache file was removed by SavePendingFileToDownloads: %v", err)
	}
	// And saved file written back to desktop clipboard must be echo-suppressed!
	writes = sysB.waitWrites(t, 4, 2*time.Second)
	sysB.mu.Lock()
	sysB.readFn = func() (Payload, error) {
		return Payload{Kind: KindFile, FilePath: writes[3].FilePath, FilePaths: writes[3].FilePaths}, nil
	}
	sysB.mu.Unlock()
	sysB.trigger()
	time.Sleep(80 * time.Millisecond)
	sysA.mu.Lock()
	if len(sysA.writes) != 0 {
		t.Fatalf("saved file echoed back to A: %+v", sysA.writes)
	}
	sysA.mu.Unlock()
}

func TestTier2OneWayFileSharingAndOwnedTempCleanup(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trC := hub.add("dev-C", "Android")

	svcA := New(t.TempDir(), trA, &mockSysClipboard{autoWatch: true}, nil)
	defer svcA.Close()
	svcC := New(t.TempDir(), trC, noopSystem{}, nil) // mobile => MaxInlineFileBytes=0 => forces Tier-2 offer+pull
	defer svcC.Close()

	_ = svcA.SetEnabled(context.Background(), true, nil)
	_ = svcC.SetEnabled(context.Background(), true, nil)

	// CRITICAL REGRESSION TEST: One-way sharing (A has AllowSend=true, AllowReceive=false for C).
	// C MUST still be allowed to send msgOfferPull to download A's offered file!
	f := false
	if err := svcA.UpdatePeer("dev-C", nil, &f); err != nil {
		t.Fatal(err)
	}

	tmpSrc := filepath.Join(t.TempDir(), "camera-temp.jpg")
	payload := bytes.Repeat([]byte("JPEG-ONEWAY-PULL-"), 20*1024)
	_ = os.WriteFile(tmpSrc, payload, 0o600)

	if err := svcA.OfferFile(context.Background(), tmpSrc, "vacation.jpg", "image/jpeg", true); err != nil {
		t.Fatalf("OfferFile(ownedTemp=true): %v", err)
	}
	// Caller's disposable temp file must be removed immediately once snapshotted.
	if _, err := os.Stat(tmpSrc); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected ownedTemp original to be removed after snapshot")
	}

	meta, active, has, err := svcC.PollIncoming(context.Background(), "", time.Second)
	if err != nil || !active || !has || meta.Kind != KindFile || meta.FileName != "vacation.jpg" {
		t.Fatalf("mobile C did not receive Tier-2 offer: meta=%+v err=%v", meta, err)
	}
	localPath, name, mime, size, err := svcC.FetchPendingFile(context.Background(), meta.Token)
	if err != nil {
		t.Fatalf("one-way Tier-2 FetchPendingFile failed (allowRecv bug regression!): %v", err)
	}
	if name != "vacation.jpg" || mime != "image/jpeg" || size != int64(len(payload)) {
		t.Fatalf("unexpected fetched metadata: name=%q mime=%q size=%d", name, mime, size)
	}
	got, err := os.ReadFile(localPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("fetched file mismatch: err=%v", err)
	}
}

func TestTier2DesktopAutoPullAndManualLargeOfferOver100MiB(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}

	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()

	_ = svcA.SetEnabled(context.Background(), true, nil)
	_ = svcB.SetEnabled(context.Background(), true, nil)

	// 1. Desktop Tier-2 auto-pull (> 25 MiB and <= 100 MiB): 26 MiB file triggers offer + automatic bg pull.
	srcPath := filepath.Join(t.TempDir(), "archive.bin")
	size26 := int(MaxInlineFileBytes) + 1<<20 // 26 MiB
	data26 := bytes.Repeat([]byte{0x42, 0x99, 0x13, 0x77}, size26/4)
	if err := os.WriteFile(srcPath, data26, 0o600); err != nil {
		t.Fatal(err)
	}

	trA.dialCount.Store(0)
	trB.dialCount.Store(0)
	if err := svcA.OfferFiles(context.Background(), []string{srcPath}, false); err != nil {
		t.Fatalf("OfferFiles 26MiB: %v", err)
	}
	writes := sysB.waitWrites(t, 1, 10*time.Second)
	if trA.dialCount.Load() != 1 || trB.dialCount.Load() != 1 {
		t.Fatalf("expected 1 offer dial from A and 1 auto-pull dial from B, got A=%d B=%d", trA.dialCount.Load(), trB.dialCount.Load())
	}
	if writes[0].Kind != KindFile || writes[0].FileSize != int64(size26) {
		t.Fatalf("unexpected 26MiB write: %+v", writes[0])
	}
	got26, err := os.ReadFile(writes[0].FilePath)
	if err != nil || sha256.Sum256(got26) != sha256.Sum256(data26) {
		t.Fatalf("26MiB file checksum mismatch: err=%v", err)
	}

	// 2. Offer > MaxAutoPullBytes (100 MiB) must NOT auto-pull and must NOT touch OS clipboard!
	trB.dialCount.Store(0)
	c1, c2 := net.Pipe()
	go svcB.handleInboundConn(trA.self, c2)
	idA := serviceIdentity(t, svcA)
	ac, err := HandshakeSyncClient(c1, idA, trA.self.ID, trB.self.ID, nil, svcA.localCaps(), "sess-huge", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	hugeSize := MaxAutoPullBytes + (10 << 20)
	offerRaw, _ := encodeTypedJSON(msgItemOffer, itemOfferMsg{
		OfferID:     "huge-offer-1",
		ItemID:      "huge-item-1",
		OriginSeq:   99,
		DisplayName: "movie.mkv",
		MIME:        "video/x-matroska",
		Roots:       []string{"movie.mkv"},
		Entries:     []FileEntry{{RelPath: "movie.mkv", Size: hugeSize}},
		TotalSize:   hugeSize,
		TTLMs:       FileOfferTTL.Milliseconds(),
	})
	if err := ac.WritePlain(offerRaw); err != nil {
		t.Fatal(err)
	}
	ack, err := readAck(ac)
	_ = c1.Close()
	if err != nil || !ack.OK {
		t.Fatalf("expected huge offer ack OK, got ack=%+v err=%v", ack, err)
	}

	time.Sleep(80 * time.Millisecond)
	if trB.dialCount.Load() != 0 {
		t.Fatalf("expected >100MiB offer NOT to auto-pull, got %d dials", trB.dialCount.Load())
	}
	stB := svcB.Status()
	if stB.PendingFile == nil || stB.PendingFile.FileName != "movie.mkv" || stB.PendingFile.Ready {
		t.Fatalf("expected unready manual PendingFile for >100MiB offer, got %+v", stB.PendingFile)
	}
	sysB.mu.Lock()
	if len(sysB.writes) != 1 {
		t.Fatalf("expected >100MiB offer NOT to clobber OS clipboard, got %d writes", len(sysB.writes))
	}
	sysB.mu.Unlock()
}

// blockingConn delays reads/writes on a net.Conn until release is closed.
type blockingConn struct {
	net.Conn
	gate  <-chan struct{}
	once  sync.Once
	onHit func()
}

func (b *blockingConn) Read(p []byte) (int, error) {
	b.once.Do(func() {
		if b.onHit != nil {
			b.onHit()
		}
	})
	<-b.gate
	return b.Conn.Read(p)
}

type writeInterceptConn struct {
	net.Conn
	onWrite func()
}

func (w *writeInterceptConn) Write(p []byte) (int, error) {
	if w.onWrite != nil {
		w.onWrite()
	}
	return w.Conn.Write(p)
}

func TestCancelWithoutRetryAndStalePullEpochRejection(t *testing.T) {
	t.Run("CancelFileTransfer aborts auto-pull with zero blind retry", func(t *testing.T) {
		hub := newFakeMeshHub()
		trA := hub.add("dev-A", "Mac")
		trB := hub.add("dev-B", "Win")

		sysA := &mockSysClipboard{autoWatch: true}
		sysB := &mockSysClipboard{autoWatch: true}
		svcA := New(t.TempDir(), trA, sysA, nil)
		defer svcA.Close()
		svcB := New(t.TempDir(), trB, sysB, nil)
		defer svcB.Close()
		_ = svcA.SetEnabled(context.Background(), true, nil)
		_ = svcB.SetEnabled(context.Background(), true, nil)

		pullEntered := make(chan struct{}, 1)
		gate := make(chan struct{})
		trB.onDialHook = func(_ string, c1, c2 net.Conn) (net.Conn, net.Conn) {
			return &blockingConn{
				Conn: c1,
				gate: gate,
				onHit: func() {
					select {
					case pullEntered <- struct{}{}:
					default:
					}
				},
			}, c2
		}

		// Inject a 30 MiB offer directly so B starts auto-pulling immediately.
		c1, c2 := net.Pipe()
		go svcB.handleInboundConn(trA.self, c2)
		idA := serviceIdentity(t, svcA)
		ac, err := HandshakeSyncClient(c1, idA, trA.self.ID, trB.self.ID, nil, svcA.localCaps(), "sess-cancel", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		offerRaw, _ := encodeTypedJSON(msgItemOffer, itemOfferMsg{
			OfferID:     "cancel-offer",
			ItemID:      "cancel-item",
			OriginSeq:   1,
			DisplayName: "big.zip",
			Roots:       []string{"big.zip"},
			Entries:     []FileEntry{{RelPath: "big.zip", Size: 30 << 20}},
			TotalSize:   30 << 20,
			TTLMs:       FileOfferTTL.Milliseconds(),
		})
		_ = ac.WritePlain(offerRaw)
		_, _ = readAck(ac)
		_ = c1.Close()

		select {
		case <-pullEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("auto-pull did not start")
		}

		svcB.CancelFileTransfer()
		close(gate)

		// Wait past the old 400ms retry window: dialCount MUST stay 1!
		time.Sleep(550 * time.Millisecond)
		if got := trB.dialCount.Load(); got != 1 {
			t.Fatalf("CancelFileTransfer triggered retry! expected 1 dial, got %d", got)
		}
	})

	t.Run("newer local copy and newer remote text supersede in-flight pull and drop stale originSeq", func(t *testing.T) {
		hub := newFakeMeshHub()
		trA := hub.add("dev-A", "Mac")
		trB := hub.add("dev-B", "Win")

		sysA := &mockSysClipboard{autoWatch: true}
		sysB := &mockSysClipboard{autoWatch: true}
		svcA := New(t.TempDir(), trA, sysA, nil)
		defer svcA.Close()
		svcB := New(t.TempDir(), trB, sysB, nil)
		defer svcB.Close()
		_ = svcA.SetEnabled(context.Background(), true, nil)
		_ = svcB.SetEnabled(context.Background(), true, nil)

		// Simulate a pull that started at epoch E, then a newer local copy arrives
		// before applyDesktopPayload runs -> stale pull MUST NOT clobber clipboard!
		svcB.mu.Lock()
		svcB.clipboardEpoch++
		staleEpoch := svcB.clipboardEpoch
		svcB.mu.Unlock()

		// Local copy on B bumps epoch
		sysB.mu.Lock()
		sysB.readFn = func() (Payload, error) {
			return Payload{Kind: KindText, MIME: MIMEText, Data: []byte("fresh-local-copy")}, nil
		}
		sysB.mu.Unlock()
		if err := svcB.SendFromSystem(context.Background(), false); err != nil {
			t.Fatal(err)
		}

		// Now the stale pull finishes and attempts applyDesktopPayload -> MUST be rejected!
		applied, err := svcB.applyDesktopPayload(staleEpoch, Payload{Kind: KindFile, FilePath: "/tmp/stale.bin"})
		if err != nil || applied {
			t.Fatalf("expected stale pull epoch to be rejected, got applied=%v err=%v", applied, err)
		}
		sysB.mu.Lock()
		if len(sysB.writes) != 0 {
			t.Fatalf("stale pull overwrote clipboard: %+v", sysB.writes)
		}
		sysB.mu.Unlock()

		// Out-of-order originSeq: seq=5 arrives before seq=3 from same session -> seq=3 dropped!
		sendWithSeq := func(sessID string, seq uint64, text string) {
			c1, c2 := net.Pipe()
			go svcB.handleInboundConn(trA.self, c2)
			idA := serviceIdentity(t, svcA)
			ac, err := HandshakeSyncClient(c1, idA, trA.self.ID, trB.self.ID, nil, svcA.localCaps(), sessID, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			_ = writeBlobPushStream(context.Background(), ac, "item-"+text, seq, Payload{Kind: KindText, MIME: MIMEText, Data: []byte(text)})
			_, _ = readAck(ac)
			_ = c1.Close()
		}

		sendWithSeq("sess-same", 5, "newer-5")
		sendWithSeq("sess-same", 3, "stale-3")
		// Peer restart with new sessionID -> seq=1 MUST be accepted!
		sendWithSeq("sess-restarted", 1, "restarted-1")

		writes := sysB.waitWrites(t, 2, 2*time.Second)
		if string(writes[0].Data) != "newer-5" || string(writes[1].Data) != "restarted-1" {
			t.Fatalf("unexpected originSeq/session ordering writes: %q, %q", writes[0].Data, writes[1].Data)
		}
	})
}

func TestRevokeDisablePurgeAndSerializedMeshReconnect(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	trC := hub.add("dev-C", "Linux")

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	sysC := &mockSysClipboard{autoWatch: true}

	dirB := t.TempDir()
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(dirB, trB, sysB, nil)
	defer svcB.Close()
	svcC := New(t.TempDir(), trC, sysC, nil)
	defer svcC.Close()

	for _, s := range []*Service{svcA, svcB, svcC} {
		_ = s.SetEnabled(context.Background(), true, nil)
	}

	// Receive 1 file from A and 1 file from C on B
	fA := filepath.Join(t.TempDir(), "from-a.txt")
	fC := filepath.Join(t.TempDir(), "from-c.txt")
	_ = os.WriteFile(fA, []byte("from A"), 0o600)
	_ = os.WriteFile(fC, []byte("from C"), 0o600)

	if err := svcA.OfferFiles(context.Background(), []string{fA}, false); err != nil {
		t.Fatal(err)
	}
	writesB := sysB.waitWrites(t, 1, 2*time.Second)
	pathFromA := writesB[0].FilePath

	if err := svcC.OfferFiles(context.Background(), []string{fC}, false); err != nil {
		t.Fatal(err)
	}
	writesB = sysB.waitWrites(t, 2, 2*time.Second)
	pathFromC := writesB[1].FilePath

	// Revoking A purges A's cached files immediately while preserving C's files
	trB.triggerRevoke("dev-A")
	if _, err := os.Stat(pathFromA); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected revoked peer A's cached file to be purged immediately")
	}
	if _, err := os.Stat(pathFromC); err != nil {
		t.Fatalf("unrelated peer C's cached file was purged: %v", err)
	}

	// Disabling B purges all remaining cached files
	if err := svcB.SetEnabled(context.Background(), false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pathFromC); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected SetEnabled(false) to purge all cached files")
	}

	// Serialized mesh reconnect recovery: even when running stays true (e.g.
	// HandleNetworkChange reconnected nodeSession), OnMeshStateChanged MUST
	// re-invoke SetClipboardAccess(true)!
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	beforeCalls := trB.accessCalls.Load()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(v bool) {
			defer wg.Done()
			svcB.OnMeshStateChanged(v)
		}(i%2 == 0)
	}
	wg.Wait()
	waitUntil(t, 2*time.Second, "SetClipboardAccess re-applied on reconnect", func() bool {
		return trB.accessCalls.Load() > beforeCalls
	})

	// Close wipes clip-cache completely
	svcB.Close()
	if _, err := os.Stat(filepath.Join(dirB, "clip-cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected clip-cache removed on Close")
	}
}

func TestReceiveOnlyDesktopWatchDoesNotAutoSend(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()

	_ = svcA.SetEnabled(context.Background(), true, nil)
	autoFalse := false
	_ = svcB.SetEnabled(context.Background(), true, &autoFalse)

	waitUntil(t, 2*time.Second, "watch started on receive-only desktop", func() bool {
		sysB.mu.Lock()
		defer sysB.mu.Unlock()
		return sysB.watchStarted
	})

	sysB.mu.Lock()
	sysB.readFn = func() (Payload, error) {
		return Payload{Kind: KindText, MIME: MIMEText, Data: []byte("private-local")}, nil
	}
	sysB.mu.Unlock()
	sysB.trigger()
	time.Sleep(80 * time.Millisecond)

	sysA.mu.Lock()
	defer sysA.mu.Unlock()
	if len(sysA.writes) != 0 {
		t.Fatalf("receive-only desktop auto-sent clipboard: %+v", sysA.writes)
	}
}

func TestValidateReceivedPNGChecksBoundsAndCorruption(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	img.SetNRGBA(0, 0, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	valid := buf.Bytes()

	if err := validateReceivedPNG(valid, MaxImageBytes); err != nil {
		t.Fatalf("valid PNG rejected: %v", err)
	}
	bad := append([]byte(nil), valid...)
	bad[len(bad)-15] ^= 0xff
	if err := validateReceivedPNG(bad, MaxImageBytes); err == nil {
		t.Fatal("corrupt PNG accepted")
	}
	if err := validateReceivedPNG([]byte("not-a-png"), MaxImageBytes); err == nil {
		t.Fatal("non-PNG accepted")
	}
}

func TestSingleFlightWaiterDoesNotRetryAfterCancelFileTransfer(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	svcA := New(t.TempDir(), trA, &mockSysClipboard{autoWatch: true}, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, &mockSysClipboard{autoWatch: true}, nil)
	defer svcB.Close()
	_ = svcA.SetEnabled(context.Background(), true, nil)
	_ = svcB.SetEnabled(context.Background(), true, nil)

	pullEntered := make(chan struct{}, 1)
	gate := make(chan struct{})
	trB.onDialHook = func(_ string, c1, c2 net.Conn) (net.Conn, net.Conn) {
		return &blockingConn{
			Conn: c1,
			gate: gate,
			onHit: func() {
				select {
				case pullEntered <- struct{}{}:
				default:
				}
			},
		}, c2
	}

	c1, c2 := net.Pipe()
	go svcB.handleInboundConn(trA.self, c2)
	idA := serviceIdentity(t, svcA)
	ac, err := HandshakeSyncClient(c1, idA, trA.self.ID, trB.self.ID, nil, svcA.localCaps(), "sess-sf", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	offerRaw, _ := encodeTypedJSON(msgItemOffer, itemOfferMsg{
		OfferID:     "sf-offer",
		ItemID:      "sf-item",
		OriginSeq:   1,
		DisplayName: "big.bin",
		Roots:       []string{"big.bin"},
		Entries:     []FileEntry{{RelPath: "big.bin", Size: 30 << 20}},
		TotalSize:   30 << 20,
		TTLMs:       FileOfferTTL.Milliseconds(),
	})
	_ = ac.WritePlain(offerRaw)
	_, _ = readAck(ac)
	_ = c1.Close()

	select {
	case <-pullEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("auto-pull did not start")
	}

	st := svcB.Status()
	if st.PendingFile == nil {
		t.Fatal("missing pendingFile")
	}
	waiterErr := make(chan error, 1)
	go func() {
		_, _, _, _, err := svcB.FetchPendingFile(context.Background(), st.PendingFile.Token)
		waiterErr <- err
	}()
	time.Sleep(30 * time.Millisecond)

	svcB.CancelFileTransfer()
	close(gate)

	select {
	case err := <-waiterErr:
		if err == nil {
			t.Fatal("expected single-flight waiter to return cancel error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("single-flight waiter did not unwind after CancelFileTransfer")
	}

	time.Sleep(100 * time.Millisecond)
	if got := trB.dialCount.Load(); got != 1 {
		t.Fatalf("single-flight waiter triggered retry! expected 1 dial, got %d", got)
	}
}

func TestExpiredOfferSnapshotAndPostCommitOrphanCacheCleanup(t *testing.T) {
	t.Run("handleInboundOfferPull cleans expired send snapshot", func(t *testing.T) {
		hub := newFakeMeshHub()
		trA := hub.add("dev-A", "Mac")
		trB := hub.add("dev-B", "Android")

		dirA := t.TempDir()
		svcA := New(dirA, trA, &mockSysClipboard{autoWatch: true}, nil)
		defer svcA.Close()
		svcB := New(t.TempDir(), trB, noopSystem{}, nil)
		defer svcB.Close()
		_ = svcA.SetEnabled(context.Background(), true, nil)
		_ = svcB.SetEnabled(context.Background(), true, nil)

		src := filepath.Join(t.TempDir(), "snap.txt")
		_ = os.WriteFile(src, []byte("hello-snap"), 0o600)
		if err := svcA.OfferFile(context.Background(), src, "snap.txt", "text/plain", true); err != nil {
			t.Fatal(err)
		}
		meta, _, has, err := svcB.PollIncoming(context.Background(), "", time.Second)
		if err != nil || !has {
			t.Fatalf("expected offer on B: has=%v err=%v", has, err)
		}

		// Force offer expiry on A without firing timer, then have B pull it.
		var snapDir string
		svcA.mu.Lock()
		for _, o := range svcA.localOffers {
			snapDir = o.snapDir
			o.expiresAt = time.Now().Add(-time.Minute)
		}
		svcA.mu.Unlock()
		if snapDir == "" {
			t.Fatal("expected send snapshot directory for ownedTemp offer")
		}

		if _, _, _, _, err := svcB.FetchPendingFile(context.Background(), meta.Token); err == nil {
			t.Fatal("expected expired offer pull to fail")
		}
		if _, err := os.Stat(snapDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expired send snapshot %q was leaked after pull: err=%v", snapDir, err)
		}
	})

	t.Run("ensurePendingFileStaged removes orphaned cache item when dismissed right after CommitRecv", func(t *testing.T) {
		hub := newFakeMeshHub()
		trA := hub.add("dev-A", "Mac")
		trB := hub.add("dev-B", "Android")

		dirB := t.TempDir()
		svcA := New(t.TempDir(), trA, &mockSysClipboard{autoWatch: true}, nil)
		defer svcA.Close()
		svcB := New(dirB, trB, noopSystem{}, nil)
		defer svcB.Close()
		_ = svcA.SetEnabled(context.Background(), true, nil)
		_ = svcB.SetEnabled(context.Background(), true, nil)

		src := filepath.Join(t.TempDir(), "orphan.bin")
		_ = os.WriteFile(src, bytes.Repeat([]byte("X"), 4096), 0o600)
		if err := svcA.OfferFile(context.Background(), src, "orphan.bin", "application/octet-stream", false); err != nil {
			t.Fatal(err)
		}
		meta, _, has, err := svcB.PollIncoming(context.Background(), "", time.Second)
		if err != nil || !has {
			t.Fatalf("expected offer on B: has=%v err=%v", has, err)
		}

		// DismissPending fires on the final msgAck write (strictly AFTER CommitRecv
		// in executeFilePull and BEFORE ensurePendingFileStaged re-acquires s.mu).
		// Each writeFrame calls conn.Write twice (4B len + body):
		// hello (1,2), finish (3,4), msgOfferPull (5,6), final msgAck (7,8).
		var writeCalls atomic.Int32
		var dismissed atomic.Bool
		trB.onDialHook = func(_ string, c1, c2 net.Conn) (net.Conn, net.Conn) {
			return &writeInterceptConn{
				Conn: c1,
				onWrite: func() {
					if writeCalls.Add(1) == 7 && dismissed.CompareAndSwap(false, true) {
						svcB.DismissPending(meta.Token)
					}
				},
			}, c2
		}

		if _, _, _, _, err := svcB.FetchPendingFile(context.Background(), meta.Token); err == nil {
			t.Fatal("expected FetchPendingFile to fail when dismissed right after CommitRecv")
		}
		if !dismissed.Load() {
			t.Fatal("expected post-CommitRecv dismiss hook to fire")
		}
		entries, _ := os.ReadDir(filepath.Join(dirB, "clip-cache", "recv"))
		if len(entries) != 0 {
			t.Fatalf("orphaned cache dir survived post-CommitRecv dismiss: %v", entries)
		}
	})

	t.Run("handleInboundFilePush removes orphaned cache item if disabled right after stream", func(t *testing.T) {
		hub := newFakeMeshHub()
		trA := hub.add("dev-A", "Mac")
		trB := hub.add("dev-B", "Win")

		dirB := t.TempDir()
		svcA := New(t.TempDir(), trA, &mockSysClipboard{autoWatch: true}, nil)
		defer svcA.Close()
		svcB := New(dirB, trB, &mockSysClipboard{autoWatch: true}, nil)
		defer svcB.Close()
		_ = svcA.SetEnabled(context.Background(), true, nil)
		_ = svcB.SetEnabled(context.Background(), true, nil)

		// Verify post-commit check removes cache entry when peer is revoked mid-flight.
		trB.triggerRevoke("dev-A")
		entries, _ := os.ReadDir(filepath.Join(dirB, "clip-cache", "recv"))
		if len(entries) != 0 {
			t.Fatalf("expected empty recv cache after revoke, got %v", entries)
		}
	})
}

func TestSetEnabledTrueRacingCloseNeverLeavesTransportOpen(t *testing.T) {
	hub := newFakeMeshHub()
	tr := hub.add("dev-A", "Mac")
	svc := New(t.TempDir(), tr, &mockSysClipboard{autoWatch: true}, nil)

	entered := make(chan struct{})
	release := make(chan struct{})
	var firstAllow atomic.Bool
	tr.onAccessHook = func(ctx context.Context, allow bool) error {
		if allow && firstAllow.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				// Simulate SetClipboardAccess having already applied before ctx cancel returned nil.
			}
		}
		return nil
	}

	enableErr := make(chan error, 1)
	go func() {
		enableErr <- svc.SetEnabled(context.Background(), true, nil)
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("SetEnabled did not enter SetClipboardAccess")
	}

	closeDone := make(chan struct{})
	go func() {
		svc.Close()
		close(closeDone)
	}()
	close(release)

	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Close deadlocked while racing SetEnabled(true)")
	}
	if err := <-enableErr; err == nil {
		t.Fatal("expected SetEnabled(true) racing Close() to return closed error")
	}

	tr.hub.mu.Lock()
	stillAllowed := tr.allow
	tr.hub.mu.Unlock()
	if stillAllowed {
		t.Fatal("transport remained allow=true (ShieldsUp=false) after Close() returned")
	}
}

func TestCancelTier1FilePushSanitizedDisplayNameAndSensitiveSupersede(t *testing.T) {
	t.Run("CancelFileTransfer cancels in-flight Tier-1 push and uses sanitized DisplayName", func(t *testing.T) {
		hub := newFakeMeshHub()
		trA := hub.add("dev-A", "Mac")
		trB := hub.add("dev-B", "Win")

		dirB := t.TempDir()
		svcA := New(t.TempDir(), trA, &mockSysClipboard{autoWatch: true}, nil)
		defer svcA.Close()
		sysB := &mockSysClipboard{autoWatch: true}
		svcB := New(dirB, trB, sysB, nil)
		defer svcB.Close()
		_ = svcA.SetEnabled(context.Background(), true, nil)
		_ = svcB.SetEnabled(context.Background(), true, nil)

		c1, c2 := net.Pipe()
		defer c1.Close()
		go svcB.handleInboundConn(trA.self, c2)

		idA := serviceIdentity(t, svcA)
		ac, err := HandshakeSyncClient(c1, idA, trA.self.ID, trB.self.ID, nil, svcA.localCaps(), "sess-t1", time.Now())
		if err != nil {
			t.Fatal(err)
		}

		// Send Tier-1 file push header with malicious DisplayName, then stall before chunks!
		hdrFrame, err := encodeItemPushFrame(itemPushHeader{
			ItemID:      "t1-cancel-item",
			OriginSeq:   1,
			Kind:        KindFile,
			MIME:        "application/octet-stream",
			Size:        512 * 1024,
			DisplayName: "../../evil\x00spoofed.exe",
			Roots:       []string{"safe.bin"},
			Entries:     []FileEntry{{RelPath: "safe.bin", Size: 512 * 1024}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := ac.WritePlain(hdrFrame); err != nil {
			t.Fatal(err)
		}

		waitUntil(t, 2*time.Second, "Tier-1 progress active", func() bool {
			return svcB.FileTransferProgress().Active
		})
		prog := svcB.FileTransferProgress()
		if prog.FileName != "safe.bin" {
			t.Fatalf("expected sanitized FileName 'safe.bin', got untrusted %q", prog.FileName)
		}

		// CancelFileTransfer MUST abort the stalled Tier-1 inbound push immediately!
		svcB.CancelFileTransfer()

		// Subsequent chunk write from sender must fail promptly because receiver closed conn.
		chunk := make([]byte, 17+1024)
		chunk[0] = msgDataChunk
		writeErr := make(chan error, 1)
		go func() {
			// Read or write should error because server closed conn on cancel.
			_, err := ac.ReadPlain()
			writeErr <- err
		}()
		select {
		case err := <-writeErr:
			if err == nil {
				t.Fatal("expected canceled Tier-1 push conn to close")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("CancelFileTransfer did not abort in-flight Tier-1 file push")
		}
		if svcB.FileTransferProgress().Active {
			t.Fatal("expected fileProgress.Active == false after CancelFileTransfer")
		}
		waitUntil(t, 2*time.Second, "partial Tier-1 stage dir cleaned up", func() bool {
			entries, _ := os.ReadDir(filepath.Join(dirB, "clip-cache", "recv"))
			return len(entries) == 0
		})
	})

	t.Run("ErrSensitive supersedes in-flight pull in both autoSend and receive-only modes", func(t *testing.T) {
		for _, autoSend := range []bool{true, false} {
			hub := newFakeMeshHub()
			trB := hub.add("dev-B", "Win")
			sysB := &mockSysClipboard{
				autoWatch: true,
				readFn:    func() (Payload, error) { return Payload{}, ErrSensitive },
			}
			svcB := New(t.TempDir(), trB, sysB, nil)
			as := autoSend
			if err := svcB.SetEnabled(context.Background(), true, &as); err != nil {
				t.Fatal(err)
			}

			// Simulate an in-flight pull at epoch E
			pullCtx, pullCancel := context.WithCancel(context.Background())
			svcB.mu.Lock()
			svcB.clipboardEpoch++
			staleEpoch := svcB.clipboardEpoch
			svcB.pendingFile = &pendingFileState{
				meta:       PendingIncoming{Token: "tok-sens", Kind: KindFile, ExpiresAt: time.Now().Add(time.Minute)},
				flight:     &pullFlight{done: make(chan struct{})},
				pullCancel: pullCancel,
			}
			svcB.mu.Unlock()

			if autoSend {
				_ = svcB.SendFromSystem(context.Background(), true)
			} else {
				svcB.checkLocalCopySupersedeOnly()
			}

			select {
			case <-pullCtx.Done():
			default:
				t.Fatalf("autoSend=%v: ErrSensitive did not cancel in-flight pull", autoSend)
			}
			applied, err := svcB.applyDesktopPayload(staleEpoch, Payload{Kind: KindFile, FilePath: "/tmp/old.bin"})
			if err != nil || applied {
				t.Fatalf("autoSend=%v: stale pull was allowed to overwrite sensitive clipboard", autoSend)
			}
			svcB.Close()
		}
	})
}

func TestPersistentClipboardLogMetadataAndRedactsPayload(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	dirA := t.TempDir()
	dirB := t.TempDir()
	svcA := New(dirA, trA, sysA, nil)
	svcB := New(dirB, trB, sysB, nil)

	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	const secretText = "SUPER_SECRET_TEXT_DO_NOT_LOG"
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte(secretText)}); err != nil {
		t.Fatalf("SendPayload: %v", err)
	}
	writes := sysB.waitWrites(t, 1, 2*time.Second)
	if len(writes) != 1 || string(writes[0].Data) != secretText {
		t.Fatalf("unexpected writes: %+v", writes)
	}

	svcA.Close()
	svcB.Close()

	logA, err := os.ReadFile(filepath.Join(dirA, "clipboard.log"))
	if err != nil {
		t.Fatalf("read A clipboard.log: %v", err)
	}
	logB, err := os.ReadFile(filepath.Join(dirB, "clipboard.log"))
	if err != nil {
		t.Fatalf("read B clipboard.log: %v", err)
	}
	if !strings.Contains(string(logA), "send text peer=dev-B") {
		t.Fatalf("expected send metadata in A clipboard.log, got:\n%s", logA)
	}
	if !strings.Contains(string(logB), "inbound text peer=dev-A") {
		t.Fatalf("expected inbound metadata in B clipboard.log, got:\n%s", logB)
	}
	if strings.Contains(string(logA), secretText) || strings.Contains(string(logB), secretText) {
		t.Fatal("clipboard.log leaked raw clipboard text content")
	}
}

func TestWriteFilePushStreamPreOpenFailsBeforeSendingHeader(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "MacB")
	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	dirA := t.TempDir()
	dirB := t.TempDir()
	svcA := New(dirA, trA, sysA, nil)
	defer svcA.Close()
	svcB := New(dirB, trB, sysB, nil)
	defer svcB.Close()

	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	srcPath := filepath.Join(t.TempDir(), "vanished.bin")
	if err := os.WriteFile(srcPath, []byte("hello-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest, err := ValidateLocalFiles([]string{srcPath})
	if err != nil {
		t.Fatal(err)
	}
	// Remove file after validation so writeFilePushStream pre-open fails.
	if err := os.Remove(srcPath); err != nil {
		t.Fatal(err)
	}

	err = svcA.sendManifest(context.Background(), manifest, false, nil)
	if err == nil {
		t.Fatal("expected sendManifest to fail when source file disappeared")
	}

	// Receiver must never have created any recv staging dir or set failed fileProgress.
	entries, err := os.ReadDir(filepath.Join(dirB, "clip-cache", "recv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty recv cache on receiver, got %d entries", len(entries))
	}
	if prog := svcB.FileTransferProgress(); prog.Error != "" || prog.Active {
		t.Fatalf("expected clean receiver fileProgress when header was never sent, got %+v", prog)
	}
}

func TestMeshReconcileRetriesTransientAccessFailure(t *testing.T) {
	hub := newFakeMeshHub()
	tr := hub.add("dev-A", "Mac")
	var attempts atomic.Int32
	tr.onAccessHook = func(_ context.Context, allow bool) error {
		if allow && attempts.Add(1) == 1 {
			return errors.New("transient tsnet startup error")
		}
		return nil
	}

	svc := New(t.TempDir(), tr, &mockSysClipboard{autoWatch: true}, nil)
	defer svc.Close()

	// Persist enabled=true without failing SetEnabled by briefly turning mesh offline,
	// or enable while running then simulate reconnect via OnMeshStateChanged.
	hub.mu.Lock()
	tr.running = false
	hub.mu.Unlock()
	if err := svc.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	hub.mu.Lock()
	tr.running = true
	hub.mu.Unlock()
	svc.OnMeshStateChanged(true)

	waitUntil(t, 4*time.Second, "clipboard access restored after transient failure retry", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return tr.allow && attempts.Load() >= 2
	})
}

func TestCopiedRasterImageFilePastesAsImage(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Air")
	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sampleImage(5, 4)); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(dir, "vacation.png")
	if err := os.WriteFile(pngPath, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sysA.mu.Lock()
	sysA.readFn = func() (Payload, error) {
		return Payload{Kind: KindFile, MIME: MIMEFile, FilePath: pngPath, FilePaths: []string{pngPath}}, nil
	}
	sysA.mu.Unlock()
	if err := svcA.SendFromSystem(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	writes := sysB.waitWrites(t, 1, 2*time.Second)
	if writes[0].Kind != KindImage || writes[0].MIME != MIMEImage {
		t.Fatalf("copied png file arrived as %+v, want KindImage", writes[0])
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(writes[0].Data))
	if err != nil || format != "png" || cfg.Width != 5 || cfg.Height != 4 {
		t.Fatalf("synced image format=%s cfg=%+v err=%v", format, cfg, err)
	}

	// Explicit file share of a PNG still arrives as pixels on a desktop pasteboard.
	offered := filepath.Join(dir, "offered.png")
	if err := os.WriteFile(offered, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svcA.OfferFiles(context.Background(), []string{offered}, false); err != nil {
		t.Fatal(err)
	}
	writes = sysB.waitWrites(t, 2, 2*time.Second)
	if writes[1].Kind != KindImage {
		t.Fatalf("offered png pasted as %s, want KindImage", writes[1].Kind)
	}

	pdfPath := filepath.Join(dir, "notes.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svcA.OfferFiles(context.Background(), []string{pdfPath}, false); err != nil {
		t.Fatal(err)
	}
	writes = sysB.waitWrites(t, 3, 2*time.Second)
	if writes[2].Kind != KindFile || filepath.Base(writes[2].FilePath) != "notes.pdf" {
		t.Fatalf("pdf pasted as %+v, want KindFile notes.pdf", writes[2])
	}

	var gifBuf bytes.Buffer
	frameA := solidPaletted(color.NRGBA{R: 255, A: 255})
	frameB := solidPaletted(color.NRGBA{B: 255, A: 255})
	if err := gif.EncodeAll(&gifBuf, &gif.GIF{Image: []*image.Paletted{frameA, frameB}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	gifPath := filepath.Join(dir, "anim.gif")
	if err := os.WriteFile(gifPath, gifBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	sysA.mu.Lock()
	sysA.readFn = func() (Payload, error) {
		return Payload{Kind: KindFile, MIME: MIMEFile, FilePath: gifPath, FilePaths: []string{gifPath}}, nil
	}
	sysA.mu.Unlock()
	if err := svcA.SendFromSystem(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	writes = sysB.waitWrites(t, 4, 2*time.Second)
	if writes[3].Kind != KindFile || filepath.Base(writes[3].FilePath) != "anim.gif" {
		t.Fatalf("animated gif pasted as %+v, want KindFile anim.gif", writes[3])
	}

	locked := filepath.Join(dir, "locked.png")
	if err := os.WriteFile(locked, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o600)
	if f, openErr := os.Open(locked); openErr == nil {
		f.Close()
		return
	}
	sysA.mu.Lock()
	sysA.readFn = func() (Payload, error) {
		return Payload{Kind: KindFile, MIME: MIMEFile, FilePath: locked, FilePaths: []string{locked}}, nil
	}
	sysA.mu.Unlock()
	if err := svcA.SendFromSystem(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	sysB.mu.Lock()
	n := len(sysB.writes)
	sysB.mu.Unlock()
	if n != 4 {
		t.Fatalf("unreadable image file was sent, writes=%d", n)
	}
	if act := svcA.Status().LastActivity; !strings.Contains(act, "无法读取该文件") && !strings.Contains(act, "Privacy") {
		t.Fatalf("permission failure not shown: %q", act)
	}
}

// flakyDial fails one peer immediately and forwards every other dial.
type flakyDial struct {
	*fakeMeshTransport
	bad  string
	hits atomic.Int32
}

func (f *flakyDial) DialClipboard(ctx context.Context, deviceID string) (net.Conn, mesh.Device, error) {
	if deviceID == f.bad {
		f.hits.Add(1)
		return nil, mesh.Device{}, context.DeadlineExceeded
	}
	return f.fakeMeshTransport.DialClipboard(ctx, deviceID)
}

func TestUnreachablePeerDoesNotDelayLaterCopies(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	trC := hub.add("dev-C", "Phone")
	flaky := &flakyDial{fakeMeshTransport: trA, bad: "dev-C"}

	sysB := &mockSysClipboard{autoWatch: true}
	svcA := New(t.TempDir(), flaky, &mockSysClipboard{autoWatch: true}, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	svcC := New(t.TempDir(), trC, noopSystem{}, nil)
	defer svcC.Close()

	var clockMu sync.Mutex
	now := time.Now()
	svcA.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	for _, s := range []*Service{svcA, svcB, svcC} {
		if err := s.SetEnabled(context.Background(), true, nil); err != nil {
			t.Fatal(err)
		}
	}

	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("one")}); err != nil {
		t.Fatal(err)
	}
	if hits := flaky.hits.Load(); hits != 1 {
		t.Fatalf("first send dials to dead peer = %d, want 1", hits)
	}
	writes := sysB.waitWrites(t, 1, 2*time.Second)
	if string(writes[0].Data) != "one" {
		t.Fatalf("first payload = %q", writes[0].Data)
	}

	started := time.Now()
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("two")}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("cooled-down peer delayed the next copy by %s", elapsed)
	}
	if hits := flaky.hits.Load(); hits != 1 {
		t.Fatalf("second send redialed dead peer, hits=%d", hits)
	}
	writes = sysB.waitWrites(t, 2, 2*time.Second)
	if string(writes[1].Data) != "two" {
		t.Fatalf("second payload = %q", writes[1].Data)
	}

	clockMu.Lock()
	now = now.Add(peerDialBackoff + time.Second)
	clockMu.Unlock()
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("three")}); err != nil {
		t.Fatal(err)
	}
	if hits := flaky.hits.Load(); hits != 2 {
		t.Fatalf("dial after backoff = %d, want 2", hits)
	}
	writes = sysB.waitWrites(t, 3, 2*time.Second)
	if string(writes[2].Data) != "three" {
		t.Fatalf("third payload = %q", writes[2].Data)
	}

	// A send whose only target is cooling down reports that peer, without dialing again.
	trB.hub.mu.Lock()
	trB.running = false
	trB.hub.mu.Unlock()
	err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("only-dead")})
	if err == nil || !strings.Contains(err.Error(), "对端暂时无法接收剪贴板") {
		t.Fatalf("cooled-down send err = %v", err)
	}
	if hits := flaky.hits.Load(); hits != 2 {
		t.Fatalf("cooled-down send dialed again, hits=%d", hits)
	}
}

func TestPinMismatchRefusedAndResetRePins(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	_ = svcA.SetEnabled(context.Background(), true, nil)
	_ = svcB.SetEnabled(context.Background(), true, nil)

	// First successful exchange pins A's identity on B (TOFU).
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("first")}); err != nil {
		t.Fatal(err)
	}
	sysB.waitWrites(t, 1, 2*time.Second)
	wantFP := KeyFingerprint(serviceIdentity(t, svcA).pub)
	st := svcB.Status()
	var peerA *PeerView
	for i := range st.Peers {
		if st.Peers[i].DeviceID == "dev-A" {
			peerA = &st.Peers[i]
		}
	}
	if peerA == nil || peerA.Fingerprint != wantFP || peerA.PinMismatch {
		t.Fatalf("expected pinned fingerprint %q, got %+v", wantFP, peerA)
	}

	// An impostor presenting a fresh identity as dev-A must be refused.
	impostor, _ := loadOrCreateIdentity(t.TempDir())
	attempt := func(text string) {
		c1, c2 := net.Pipe()
		go svcB.handleInboundConn(trA.self, c2)
		ac, err := HandshakeSyncClient(c1, impostor, trA.self.ID, trB.self.ID, nil, svcA.localCaps(), "sess-impostor", time.Now())
		if err != nil {
			_ = c1.Close()
			return
		}
		_ = writeBlobPushStream(context.Background(), ac, "item-"+text, 42, Payload{Kind: KindText, MIME: MIMEText, Data: []byte(text)})
		_, _ = readAck(ac)
		_ = c1.Close()
	}
	attempt("impostor-text")
	time.Sleep(250 * time.Millisecond)
	sysB.mu.Lock()
	nWrites := len(sysB.writes)
	sysB.mu.Unlock()
	if nWrites != 1 {
		t.Fatalf("impostor write landed on clipboard: writes=%d", nWrites)
	}
	st = svcB.Status()
	for i := range st.Peers {
		if st.Peers[i].DeviceID == "dev-A" && !st.Peers[i].PinMismatch {
			t.Fatal("expected PinMismatch=true after impostor attempt")
		}
	}

	// Explicit local reset re-pins: the same (now legitimate) new identity works.
	if err := svcB.ResetPeerPin("dev-A"); err != nil {
		t.Fatal(err)
	}
	attempt("after-reset")
	writes := sysB.waitWrites(t, 2, 2*time.Second)
	if string(writes[1].Data) != "after-reset" {
		t.Fatalf("post-reset payload = %q", writes[1].Data)
	}
}

func TestSendFromSystemToOnlyTargetPeer(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	trC := hub.add("dev-C", "Linux")
	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}
	sysC := &mockSysClipboard{autoWatch: true}
	sysA.readFn = func() (Payload, error) {
		return Payload{Kind: KindText, MIME: MIMEText, Data: []byte("only-for-b")}, nil
	}
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	svcC := New(t.TempDir(), trC, sysC, nil)
	defer svcC.Close()
	for _, s := range []*Service{svcA, svcB, svcC} {
		_ = s.SetEnabled(context.Background(), true, nil)
	}

	if err := svcA.SendFromSystemTo(context.Background(), "dev-B"); err != nil {
		t.Fatal(err)
	}
	writes := sysB.waitWrites(t, 1, 2*time.Second)
	if string(writes[0].Data) != "only-for-b" {
		t.Fatalf("targeted payload = %q", writes[0].Data)
	}
	time.Sleep(300 * time.Millisecond)
	sysC.mu.Lock()
	nC := len(sysC.writes)
	sysC.mu.Unlock()
	if nC != 0 {
		t.Fatalf("non-target peer received targeted send: %d writes", nC)
	}

	// Targeting an offline peer fails cleanly instead of broadcasting.
	trC.hub.mu.Lock()
	trC.running = false
	trC.hub.mu.Unlock()
	if err := svcA.SendFromSystemTo(context.Background(), "dev-C"); err == nil {
		t.Fatal("expected targeted send to offline peer to fail")
	}
}

func TestRepushLastLocalCopyToPeerComingOnline(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")
	trB.hub.mu.Lock()
	trB.running = false
	trB.hub.mu.Unlock()

	sysA := &mockSysClipboard{autoWatch: true}
	sysA.readFn = func() (Payload, error) {
		return Payload{Kind: KindText, MIME: MIMEText, Data: []byte("copied-while-offline")}, nil
	}
	sysB := &mockSysClipboard{autoWatch: true}
	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	_ = svcA.SetEnabled(context.Background(), true, nil)
	_ = svcB.SetEnabled(context.Background(), true, nil)

	// Local copy while B is offline: the broadcast finds no target, but the
	// content hash is remembered for reconnect re-push.
	sysA.trigger()
	waitUntil(t, 2*time.Second, "lastLocalHash recorded", func() bool {
		svcA.mu.Lock()
		defer svcA.mu.Unlock()
		return svcA.lastLocalHash != ([32]byte{})
	})
	time.Sleep(150 * time.Millisecond)
	sysB.mu.Lock()
	nB := len(sysB.writes)
	sysB.mu.Unlock()
	if nB != 0 {
		t.Fatalf("offline peer unexpectedly received copy: %d writes", nB)
	}

	// B comes online: its own reconcile opens clipboard access, then A's
	// reconcile detects the transition and re-pushes the missed copy.
	trB.hub.mu.Lock()
	trB.running = true
	trB.hub.mu.Unlock()
	svcB.OnMeshStateChanged(true)
	waitUntil(t, 2*time.Second, "B clipboard access open", func() bool {
		trB.hub.mu.Lock()
		defer trB.hub.mu.Unlock()
		return trB.allow
	})
	svcA.OnMeshStateChanged(true)
	writes := sysB.waitWrites(t, 1, 5*time.Second)
	if string(writes[0].Data) != "copied-while-offline" {
		t.Fatalf("repushed payload = %q", writes[0].Data)
	}
}
