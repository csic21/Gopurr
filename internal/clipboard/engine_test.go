package clipboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"sync"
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
	hub     *fakeMeshHub
	self    mesh.Device
	running bool
	allow   bool
	blocked map[string]bool
	onConn  func(mesh.Device, net.Conn)
	onRev   func(string)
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

func (t *fakeMeshTransport) SetClipboardAccess(_ context.Context, allow bool) error {
	t.hub.mu.Lock()
	defer t.hub.mu.Unlock()
	if allow && !t.running {
		return errors.New("mesh stopped")
	}
	t.allow = allow
	return nil
}

func (t *fakeMeshTransport) DialClipboard(_ context.Context, deviceID string) (net.Conn, mesh.Device, error) {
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
	t.hub.mu.Unlock()

	c1, c2 := net.Pipe()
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

type mockSysClipboard struct {
	mu               sync.Mutex
	autoWatch        bool
	watchStarted     bool
	readFn           func() (Payload, error)
	writes           []Payload
	onChange         func()
	deferredMeta     *PendingIncoming
	deferredFetch    func(context.Context) (string, error)
	writeDeferredErr error
	clearedCount     int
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
	if m.readFn != nil {
		return m.readFn()
	}
	return Payload{}, ErrEmpty
}
func (m *mockSysClipboard) Write(p Payload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := Payload{
		Kind:     p.Kind,
		MIME:     p.MIME,
		Data:     append([]byte(nil), p.Data...),
		SHA256:   p.SHA256,
		FilePath: p.FilePath,
		FileName: p.FileName,
		FileSize: p.FileSize,
	}
	m.writes = append(m.writes, cp)
	return nil
}

func (m *mockSysClipboard) WriteDeferredFile(meta PendingIncoming, fetch func(context.Context) (string, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writeDeferredErr != nil {
		return m.writeDeferredErr
	}
	cp := meta
	m.deferredMeta = &cp
	m.deferredFetch = fetch
	return nil
}

func (m *mockSysClipboard) ClearDeferredFile() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deferredMeta = nil
	m.deferredFetch = nil
	m.clearedCount++
}

func TestDefaultsOffCorruptConfigFailsClosedAndBackupExcludesClipboardFiles(t *testing.T) {
	dir := t.TempDir()
	svc := New(dir, newFakeMeshHub().add("dev-A", "Mac"), noopSystem{}, nil)
	defer svc.Close()
	if svc.Status().Enabled {
		t.Fatal("fresh install should default clipboard sharing to disabled")
	}

	// Corrupt config must fail closed to disabled
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	svc2 := New(dir, newFakeMeshHub().add("dev-A", "Mac"), noopSystem{}, nil)
	defer svc2.Close()
	if svc2.Status().Enabled || svc2.Status().Error == "" {
		t.Fatalf("corrupt config did not fail closed: %+v", svc2.Status())
	}

	// Verify backup validation rejects clipboard identity/trust/config paths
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

func TestMutualOptInTextImageSyncAntiEchoSensitiveAndZeroRetention(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "MacBook")
	trB := hub.add("dev-B", "Windows")
	trC := hub.add("dev-C", "Android")

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}

	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()
	svcC := New(t.TempDir(), trC, noopSystem{}, nil)
	defer svcC.Close()
	_ = hub.add("dev-D", "NonGopurrTailnetNode") // present on tailnet, not running Gopurr clipboard

	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcC.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	// Peer list appears immediately on enable with default two-way permissions (zero pairing).
	if stA := svcA.Status(); len(stA.Peers) != 3 || !stA.Peers[0].AllowSend || !stA.Peers[0].AllowReceive {
		t.Fatalf("expected immediate mesh peer list with default allow: %+v", stA.Peers)
	}

	// 1. Both text and image sync A -> B (desktop) & A -> C (mobile pending pull),
	// while non-Gopurr tailnet node dev-D failing dial does not block delivery.
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("sync-text-v1")}); err != nil {
		t.Fatalf("SendPayload text: %v", err)
	}
	if len(sysB.writes) != 1 || string(sysB.writes[0].Data) != "sync-text-v1" {
		t.Fatalf("desktop B did not receive text: %+v", sysB.writes)
	}

	// Android C must have a single pending item and wipe it upon ConsumePending
	meta, active, has, err := svcC.PollIncoming(context.Background(), "", 0)
	if err != nil || !active || !has || meta.Kind != KindText || meta.FromDeviceID != "dev-A" {
		t.Fatalf("mobile C poll unexpected: meta=%+v active=%v has=%v err=%v", meta, active, has, err)
	}
	consumed, ok := svcC.ConsumePending(meta.Token)
	if !ok || string(consumed.Data) != "sync-text-v1" {
		t.Fatalf("mobile C consume unexpected: ok=%v data=%q", ok, consumed.Data)
	}
	if _, ok := svcC.ConsumePending(meta.Token); ok {
		t.Fatal("pending item retained after consume")
	}

	// Image sync A -> B
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, sampleImage(8, 8)); err != nil {
		t.Fatal(err)
	}
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindImage, Data: pngBuf.Bytes()}); err != nil {
		t.Fatalf("SendPayload image: %v", err)
	}
	if len(sysB.writes) != 2 || sysB.writes[1].Kind != KindImage {
		t.Fatalf("desktop B did not receive image: %+v", sysB.writes)
	}

	// 2. Anti-echo: triggering watch on B with same SHA-256 as last applied must NOT echo back to A
	sysB.readFn = func() (Payload, error) {
		return Payload{Kind: KindImage, MIME: MIMEImage, Data: append([]byte(nil), pngBuf.Bytes()...), SHA256: sha256.Sum256(pngBuf.Bytes())}, nil
	}
	sysB.trigger()
	time.Sleep(50 * time.Millisecond)
	if len(sysA.writes) != 0 {
		t.Fatalf("anti-echo failed, wrote back to A: %+v", sysA.writes)
	}

	// 3. Sensitive content must be skipped without sending
	sysA.readFn = func() (Payload, error) { return Payload{}, ErrSensitive }
	if err := svcA.SendFromSystem(context.Background(), false); err == nil {
		t.Fatal("expected error on manual send of sensitive clipboard")
	}
	if len(sysB.writes) != 2 {
		t.Fatal("sensitive content leaked to B")
	}

	// 4. Receiver disabled -> sending must NOT succeed to disabled receiver
	if err := svcB.SetEnabled(context.Background(), false, nil); err != nil {
		t.Fatal(err)
	}
	_ = svcC.SetEnabled(context.Background(), false, nil)
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("blocked-by-off")}); err == nil {
		t.Fatal("succeeded sending to disabled peer B")
	}
	if len(sysB.writes) != 2 {
		t.Fatal("disabled peer B wrote clipboard")
	}

	// 5. Re-enable B but turn AllowReceive=false -> rejected without pairing
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	f := false
	if err := svcB.UpdatePeer("dev-A", nil, &f); err != nil {
		t.Fatal(err)
	}
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("receive-denied")}); err == nil {
		t.Fatal("succeeded when receiver disallowed receiving from sender")
	}

	// Verify AllowSend=false on A skips B even when B has sharing on
	if err := svcA.UpdatePeer("dev-B", &f, nil); err != nil {
		t.Fatal(err)
	}
	tTrue := true
	_ = svcB.UpdatePeer("dev-A", nil, &tTrue)
	if err := svcA.SendPayload(context.Background(), Payload{Kind: KindText, Data: []byte("send-denied")}); err == nil {
		t.Fatal("succeeded when sender disallowed sending to target")
	}

	// 6. Verify ZERO history retained on disk or in status
	if svcA.Status().LastActivity == "" {
		t.Fatal("expected ephemeral lastActivity")
	}
	if err := svcA.SetEnabled(context.Background(), false, nil); err != nil {
		t.Fatal(err)
	}
	if svcA.Status().LastActivity != "" {
		t.Fatal("lastActivity not cleared on disable")
	}
}

func TestSanitizeFileNameAndValidation(t *testing.T) {
	if got := sanitizeFileName(`..\..\evil:name?.pdf`); got != "evil_name_.pdf" {
		t.Fatalf("unexpected sanitized name: %q", got)
	}
	if got := sanitizeFileName("   "); got != "file" {
		t.Fatalf("expected fallback name 'file', got %q", got)
	}
	dir := t.TempDir()
	if _, err := validateLocalFile(dir); err == nil {
		t.Fatal("expected directory to be rejected")
	}
	emptyPath := filepath.Join(dir, "empty.bin")
	_ = os.WriteFile(emptyPath, nil, 0o600)
	if _, err := validateLocalFile(emptyPath); err == nil {
		t.Fatal("expected empty file to be rejected")
	}
}

func TestLazyFileOfferAndOnDemandPull(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	// Prepare a 600 KiB multi-chunk file (> 256 KiB StreamChunkBytes).
	srcDir := t.TempDir()
	srcPath := filepath.Join(srcDir, "report.bin")
	srcData := bytes.Repeat([]byte("GOPURR-LAZY-FILE-0123456789ABCDEF"), (600*1024)/33)
	if err := os.WriteFile(srcPath, srcData, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		t.Fatal(err)
	}

	sysA := &mockSysClipboard{
		autoWatch: true,
		readFn: func() (Payload, error) {
			return Payload{
				Kind:     KindFile,
				MIME:     "application/octet-stream",
				FilePath: srcPath,
				FileName: "report.bin",
				FileSize: info.Size(),
				SHA256:   offerFingerprint(srcPath, info.Size(), info.ModTime()),
			}, nil
		},
	}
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

	// Trigger file copy on A -> sends only metadata offer, NOT file bytes.
	sysA.trigger()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sysB.mu.Lock()
		hasOffer := len(sysB.writes) > 0
		sysB.mu.Unlock()
		if hasOffer {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sysB.mu.Lock()
	meta := sysB.deferredMeta
	writesCopy := append([]Payload(nil), sysB.writes...)
	sysB.mu.Unlock()
	if meta != nil {
		t.Fatalf("desktop file paste must not publish a deferred promise, got %+v", meta)
	}
	if len(writesCopy) != 1 || writesCopy[0].Kind != KindFile || writesCopy[0].FileName != "report.bin" || writesCopy[0].FileSize != info.Size() {
		t.Fatalf("expected one real file clipboard write on B, got %+v", writesCopy)
	}
	stB := svcB.Status()
	if stB.PendingFile == nil || stB.PendingFile.Token == "" {
		t.Fatalf("expected PendingFile in Status, got %+v", stB.PendingFile)
	}
	stagedPath := writesCopy[0].FilePath
	gotBytes, err := os.ReadFile(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(gotBytes) != sha256.Sum256(srcData) {
		t.Fatal("fetched file sha256 mismatch")
	}

	if writesCopy[0].FilePath != stagedPath {
		t.Fatalf("expected materialized KindFile write for %q, got %+v", stagedPath, writesCopy)
	}

	// Second fetch hits local staged cache even if sender clears localOffer.
	svcA.mu.Lock()
	svcA.clearLocalOfferLocked()
	svcA.mu.Unlock()
	cachedPath, _, _, _, err := svcB.FetchPendingFile(context.Background(), stB.PendingFile.Token)
	if err != nil || cachedPath != stagedPath {
		t.Fatalf("expected cached staged path %s, got %s (%v)", stagedPath, cachedPath, err)
	}

	// Dismissing cleans up staged file and clears deferred clipboard state.
	svcB.DismissPending(stB.PendingFile.Token)
	if _, err := os.Stat(stagedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected staged file to be removed on dismiss")
	}
	if svcB.Status().PendingFile != nil {
		t.Fatal("expected PendingFile cleared after dismiss")
	}
}

func TestAutoStageSmallFileSaveToDownloadsAndReceiveOnlyWatch(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	srcDir := t.TempDir()
	fileName := "测试 报告 (1).pdf"
	srcPath := filepath.Join(srcDir, fileName)
	srcData := bytes.Repeat([]byte("%PDF-1.4-GOPURR-SMALL-FILE\n"), 2048)
	if err := os.WriteFile(srcPath, srcData, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(srcPath)
	if err != nil {
		t.Fatal(err)
	}

	sysA := &mockSysClipboard{
		autoWatch: true,
		readFn: func() (Payload, error) {
			return Payload{
				Kind:     KindFile,
				MIME:     "application/pdf",
				FilePath: srcPath,
				FileName: fileName,
				FileSize: info.Size(),
				SHA256:   offerFingerprint(srcPath, info.Size(), info.ModTime()),
			}, nil
		},
	}
	sysB := &mockSysClipboard{autoWatch: true}

	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := New(t.TempDir(), trB, sysB, nil)
	dlDir := t.TempDir()
	svcB.downloadsDir = dlDir
	defer svcB.Close()

	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	autoFalse := false
	if err := svcB.SetEnabled(context.Background(), true, &autoFalse); err != nil {
		t.Fatal(err)
	}

	// Receive-only desktop (autoSend == false) must still start Watch(),
	// while gating automatic send inside Watch onChange.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sysB.mu.Lock()
		started := sysB.watchStarted
		sysB.mu.Unlock()
		if started {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sysB.mu.Lock()
	if !sysB.watchStarted || sysB.onChange == nil {
		sysB.mu.Unlock()
		t.Fatal("expected Watch to run when enabled with autoSend=false")
	}
	sysB.mu.Unlock()

	sysB.readFn = func() (Payload, error) {
		return Payload{Kind: KindText, MIME: MIMEText, Data: []byte("do-not-auto-send"), SHA256: sha256.Sum256([]byte("do-not-auto-send"))}, nil
	}
	sysB.trigger()
	time.Sleep(40 * time.Millisecond)
	sysA.mu.Lock()
	aWrites := len(sysA.writes)
	sysA.mu.Unlock()
	if aWrites != 0 {
		t.Fatalf("expected autoSend=false not to send on Watch trigger, got %d writes on A", aWrites)
	}

	// Trigger small file offer from A -> B auto-stages without requiring paste.
	sysA.trigger()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sysB.mu.Lock()
		nWrites := len(sysB.writes)
		sysB.mu.Unlock()
		if nWrites >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sysB.mu.Lock()
	var stagedWrite Payload
	if len(sysB.writes) > 0 {
		stagedWrite = sysB.writes[0]
	}
	cleared := sysB.clearedCount
	sysB.mu.Unlock()
	if stagedWrite.Kind != KindFile || stagedWrite.FilePath == "" || stagedWrite.FileName != fileName {
		t.Fatalf("expected auto-staged KindFile write on B, got %+v", stagedWrite)
	}
	if cleared == 0 {
		t.Fatal("expected ClearDeferredFile to be called after auto-staging")
	}
	gotBytes, err := os.ReadFile(stagedWrite.FilePath)
	if err != nil || sha256.Sum256(gotBytes) != sha256.Sum256(srcData) {
		t.Fatalf("auto-staged file mismatch: err=%v", err)
	}
	stB := svcB.Status()
	if stB.PendingFile == nil || stB.PendingFile.FileName != fileName {
		t.Fatalf("expected PendingFile to remain intact for Save to Downloads, got %+v", stB.PendingFile)
	}

	// Anti-echo: Watch seeing the auto-staged file must not re-offer back to A.
	stagedStat, err := os.Lstat(stagedWrite.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	sysB.readFn = func() (Payload, error) {
		return Payload{
			Kind:     KindFile,
			MIME:     "application/pdf",
			FilePath: stagedWrite.FilePath,
			FileName: fileName,
			FileSize: stagedStat.Size(),
			SHA256:   offerFingerprint(stagedWrite.FilePath, stagedStat.Size(), stagedStat.ModTime()),
		}, nil
	}
	sysB.trigger()
	time.Sleep(40 * time.Millisecond)
	if svcA.Status().PendingFile != nil {
		t.Fatal("anti-echo failed for auto-staged file")
	}

	// SavePendingFileToDownloads moves staged file and updates desktop clipboard to dest.
	savedPath, savedName, savedSize, err := svcB.SavePendingFileToDownloads(context.Background(), stB.PendingFile.Token)
	if err != nil {
		t.Fatalf("SavePendingFileToDownloads: %v", err)
	}
	if filepath.Dir(savedPath) != dlDir || savedName != fileName || savedSize != info.Size() {
		t.Fatalf("unexpected saved file metadata: path=%q name=%q size=%d", savedPath, savedName, savedSize)
	}
	if _, err := os.Stat(stagedWrite.FilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected staged file to be moved away after SavePendingFileToDownloads")
	}
	if svcB.Status().PendingFile != nil {
		t.Fatal("expected PendingFile cleared after SavePendingFileToDownloads")
	}
	sysB.mu.Lock()
	var savedWrite Payload
	if len(sysB.writes) >= 2 {
		savedWrite = sysB.writes[1]
	}
	sysB.mu.Unlock()
	if savedWrite.Kind != KindFile || savedWrite.FilePath != savedPath || savedWrite.FileName != savedName {
		t.Fatalf("expected desktop clipboard write for saved Downloads file, got %+v", savedWrite)
	}
}

func TestAutoStageFileLifecycle(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	srcPath := filepath.Join(t.TempDir(), "large-fallback.bin")
	srcData := bytes.Repeat([]byte("FALLBACK-"), 1024)
	if err := os.WriteFile(srcPath, srcData, 0o600); err != nil {
		t.Fatal(err)
	}

	sysA := &mockSysClipboard{autoWatch: true}
	sysB := &mockSysClipboard{autoWatch: true}

	svcA := New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcBDir := t.TempDir()
	svcB := New(svcBDir, trB, sysB, nil)
	defer svcB.Close()

	if err := svcA.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	if err := svcA.OfferFile(context.Background(), srcPath, "large-fallback.bin", "application/octet-stream", false); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sysB.mu.Lock()
		nWrites := len(sysB.writes)
		sysB.mu.Unlock()
		if nWrites > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sysB.mu.Lock()
	nWrites := len(sysB.writes)
	sysB.mu.Unlock()
	if nWrites != 1 || sysB.writes[0].Kind != KindFile {
		t.Fatalf("expected one real file write on receipt, got %+v", sysB.writes)
	}

	// Offer replacement + SetEnabled(false) + Close must cleanly cancel/wait with zero staged files left.
	if err := svcA.OfferFile(context.Background(), srcPath, "replace-1.bin", "application/octet-stream", false); err != nil {
		t.Fatal(err)
	}
	if err := svcA.OfferFile(context.Background(), srcPath, "replace-2.bin", "application/octet-stream", false); err != nil {
		t.Fatal(err)
	}
	if err := svcB.SetEnabled(context.Background(), false, nil); err != nil {
		t.Fatal(err)
	}
	svcB.Close()

	stageDir := filepath.Join(svcBDir, "clip-stage")
	if entries, err := os.ReadDir(stageDir); err == nil && len(entries) != 0 {
		t.Fatalf("expected clip-stage cleaned after disable/close, found %v", entries)
	}
}

func TestFetchPendingFileExpiryFromAutoStageWorkerDoesNotDeadlock(t *testing.T) {
	svc := New(t.TempDir(), nil, &mockSysClipboard{autoWatch: true}, nil)
	entry := &pendingFileOffer{
		meta: PendingIncoming{
			Token:     "expired-token",
			Kind:      KindFile,
			FileName:  "expired.bin",
			Size:      1024,
			ExpiresAt: time.Now().Add(-time.Second),
		},
		offerID: "offer-expired",
	}
	svc.mu.Lock()
	svc.pendingFile = entry
	svc.mu.Unlock()

	// Model the auto-stage worker: it owns entry.bgWG and then hits the expiry
	// branch in FetchPendingFile. Cleanup must not wait for that worker inline.
	done := make(chan error, 1)
	svc.bgWG.Add(1)
	entry.bgWG.Add(1)
	go func() {
		defer svc.bgWG.Done()
		defer entry.bgWG.Done()
		_, _, _, _, err := svc.FetchPendingFile(context.Background(), entry.meta.Token)
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected expired file fetch to fail")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("FetchPendingFile deadlocked on expired auto-stage cleanup")
	}
	svc.Close()
}

func TestClipboardImageSnapshotSurvivesNewerCopy(t *testing.T) {
	hub := newFakeMeshHub()
	trA := hub.add("dev-A", "Mac")
	trB := hub.add("dev-B", "Win")

	dir := t.TempDir()
	first := filepath.Join(dir, "ecd67d8bcd5e90a3328cf52b53a66ab4.png")
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, sampleImage(24, 24)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, pngBytes.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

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

	if err := svcA.OfferFile(context.Background(), first, filepath.Base(first), MIMEImage, false); err != nil {
		t.Fatal(err)
	}
	svcA.mu.Lock()
	var offer *localFileOffer
	for _, candidate := range svcA.localOffers {
		offer = candidate
		break
	}
	svcA.mu.Unlock()
	if offer == nil || offer.path == first {
		t.Fatal("expected a private snapshot for the clipboard image")
	}
	snapshot := offer.path

	// A newer clipboard copy must not remove a snapshot that is still needed.
	second := filepath.Join(dir, "newer.png")
	if err := os.WriteFile(second, pngBytes.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svcA.OfferFile(context.Background(), second, filepath.Base(second), MIMEImage, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("older image snapshot was removed: %v", err)
	}
}

func TestLocalOfferSnapshotSurvivesPruneWhileActive(t *testing.T) {
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "image.png")
	if err := os.WriteFile(snapshot, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := New(t.TempDir(), newFakeMeshHub().add("dev-A", "Mac"), noopSystem{}, nil)
	defer svc.Close()

	svc.mu.Lock()
	offer := &localFileOffer{
		id:        "offer-active",
		path:      snapshot,
		expiresAt: time.Now().Add(time.Minute),
		ownedTemp: true,
		active:    1,
	}
	svc.localOffers[offer.id] = offer
	svc.pruneLocalOffersLocked()
	svc.mu.Unlock()

	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("active snapshot was pruned: %v", err)
	}
	svc.mu.Lock()
	offer.active--
	if offer.active == 0 {
		svc.removeLocalOfferFilesLocked(offer)
	}
	svc.mu.Unlock()
	if _, err := os.Stat(snapshot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released snapshot still exists: %v", err)
	}
}
