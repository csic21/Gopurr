package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gopurr/internal/clipboard"
	"gopurr/internal/mesh"
	"gopurr/internal/remote"
)

type testClipTransport struct {
	mu      sync.Mutex
	self    mesh.Device
	peers   []mesh.Device
	running bool
	allow   bool
	onConn  func(mesh.Device, net.Conn)
	dialFn  func(string) (net.Conn, mesh.Device, error)
}

func (t *testClipTransport) SetClipboardCallbacks(onConn func(mesh.Device, net.Conn), _ func(string)) {
	t.mu.Lock()
	t.onConn = onConn
	t.mu.Unlock()
}
func (t *testClipTransport) SetClipboardAccess(_ context.Context, allow bool) error {
	t.mu.Lock()
	t.allow = allow
	t.mu.Unlock()
	return nil
}
func (t *testClipTransport) DialClipboard(_ context.Context, deviceID string) (net.Conn, mesh.Device, error) {
	t.mu.Lock()
	fn := t.dialFn
	t.mu.Unlock()
	if fn != nil {
		return fn(deviceID)
	}
	return nil, mesh.Device{}, context.Canceled
}
func (t *testClipTransport) ClipboardPeers() (mesh.Device, []mesh.Device, bool, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.self, t.peers, t.running, nil
}

type testSysClipboard struct {
	mu    sync.Mutex
	read  clipboard.Payload
	wrote []clipboard.Payload
}

func (s *testSysClipboard) SupportsAutoWatch() bool             { return true }
func (s *testSysClipboard) Watch(context.Context, func())       {}
func (s *testSysClipboard) Read() (clipboard.Payload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.read
	cp.Data = append([]byte(nil), s.read.Data...)
	cp.FilePaths = append([]string(nil), s.read.FilePaths...)
	return cp, nil
}
func (s *testSysClipboard) Write(p clipboard.Payload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := p
	cp.Data = append([]byte(nil), p.Data...)
	cp.FilePaths = append([]string(nil), p.FilePaths...)
	s.wrote = append(s.wrote, cp)
	return nil
}
func (s *testSysClipboard) setRead(p clipboard.Payload) {
	s.mu.Lock()
	s.read = p
	s.mu.Unlock()
}
func (s *testSysClipboard) wroteSnapshot() []clipboard.Payload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]clipboard.Payload, len(s.wrote))
	copy(out, s.wrote)
	return out
}
func (s *testSysClipboard) waitWrites(t *testing.T, want int) []clipboard.Payload {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.wroteSnapshot(); len(got) >= want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	return s.wroteSnapshot()
}

func TestNativeClipboardDispatchAndSnapshot(t *testing.T) {
	nativeDispatchFixture(t)
	trA := &testClipTransport{
		self:    mesh.Device{ID: "dev-A", Name: "Desktop", Online: true},
		peers:   []mesh.Device{{ID: "dev-B", Name: "Phone", Online: true}},
		running: true,
	}
	trB := &testClipTransport{
		self:    mesh.Device{ID: "dev-B", Name: "Phone", Online: true},
		peers:   []mesh.Device{{ID: "dev-A", Name: "Desktop", Online: true}},
		running: true,
	}
	trA.dialFn = func(id string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trB.onConn(trA.self, c2)
		return c1, trB.self, nil
	}
	trB.dialFn = func(id string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trA.onConn(trB.self, c2)
		return c1, trA.self, nil
	}

	sysA := &testSysClipboard{read: clipboard.Payload{Kind: clipboard.KindText, MIME: clipboard.MIMEText, Data: []byte("desktop-secret")}}
	sysB := &testSysClipboard{}
	svcA := clipboard.New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := clipboard.New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()

	a := &App{dir: t.TempDir()}
	a.clipboard = svcA

	st := nativeInvoke(t, a, "desktop.clipboard.status", map[string]any{}).(clipboard.Status)
	if st.Enabled {
		t.Fatal("expected clipboard disabled by default")
	}

	st = nativeInvoke(t, a, "desktop.clipboard.enable", map[string]any{"enabled": true, "autoSend": false}).(clipboard.Status)
	if !st.Enabled || st.AutoSend || len(st.Peers) != 1 || !st.Peers[0].AllowSend {
		t.Fatalf("unexpected status after enable: %+v", st)
	}
	if err := svcB.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	_ = nativeInvoke(t, a, "desktop.clipboard.send", map[string]any{})
	if len(sysB.wrote) != 1 || string(sysB.wrote[0].Data) != "desktop-secret" {
		t.Fatalf("peer B did not receive desktop text: %+v", sysB.wrote)
	}

	snap := nativeInvoke(t, a, "desktop.snapshot", map[string]any{"page": "mesh"}).(map[string]any)
	if snap["clipboard"] == nil {
		t.Fatal("mesh snapshot missing clipboard status")
	}

	_ = nativeInvoke(t, a, "desktop.clipboard.peer.update", map[string]any{"deviceId": "dev-B", "allowSend": false})
	if cur := nativeInvoke(t, a, "desktop.clipboard.status", map[string]any{}).(clipboard.Status); len(cur.Peers) != 1 || cur.Peers[0].AllowSend {
		t.Fatalf("expected peer allowSend=false: %+v", cur.Peers)
	}
}

func TestNativeClipboardImageMultiFileSaveAndControls(t *testing.T) {
	nativeDispatchFixture(t)
	t.Setenv("HOME", t.TempDir())

	trA := &testClipTransport{
		self:    mesh.Device{ID: "dev-A", Name: "Mac", Online: true},
		peers:   []mesh.Device{{ID: "dev-B", Name: "Windows", Online: true}},
		running: true,
	}
	trB := &testClipTransport{
		self:    mesh.Device{ID: "dev-B", Name: "Windows", Online: true},
		peers:   []mesh.Device{{ID: "dev-A", Name: "Mac", Online: true}},
		running: true,
	}
	trA.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trB.onConn(trA.self, c2)
		return c1, trB.self, nil
	}
	trB.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trA.onConn(trB.self, c2)
		return c1, trA.self, nil
	}

	sysA := &testSysClipboard{}
	sysB := &testSysClipboard{}
	svcA := clipboard.New(t.TempDir(), trA, sysA, nil)
	defer svcA.Close()
	svcB := clipboard.New(t.TempDir(), trB, sysB, nil)
	defer svcB.Close()

	appA := &App{dir: t.TempDir()}
	appA.clipboard = svcA
	appA.remoteCfg = remote.Config{Token: "remote-tok-abc"}
	if got := appA.RemoteToken(); got != "remote-tok-abc" {
		t.Fatalf("RemoteToken() = %q, want remote-tok-abc", got)
	}

	appB := &App{dir: t.TempDir()}
	appB.clipboard = svcB

	_ = nativeInvoke(t, appA, "desktop.clipboard.enable", map[string]any{"enabled": true, "autoSend": false})
	_ = nativeInvoke(t, appB, "desktop.clipboard.enable", map[string]any{"enabled": true, "autoSend": false})

	// 1. Alpha PNG image send via desktop.clipboard.send -> receiver gets KindImage bitmap (no FilePaths).
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.SetNRGBA(1, 1, color.NRGBA{R: 20, G: 180, B: 240, A: 128})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	sysA.setRead(clipboard.Payload{Kind: clipboard.KindImage, MIME: clipboard.MIMEImage, Data: pngBuf.Bytes()})
	_ = nativeInvoke(t, appA, "desktop.clipboard.send", map[string]any{})

	writes := sysB.waitWrites(t, 1)
	if len(writes) != 1 || writes[0].Kind != clipboard.KindImage || len(writes[0].Data) == 0 || len(writes[0].Paths()) != 0 {
		t.Fatalf("unexpected image write on desktop B: %+v", writes)
	}

	// 2. Multi-file + directory + 0-byte file eager push via desktop.clipboard.send.
	srcRoot := t.TempDir()
	f1 := filepath.Join(srcRoot, "report.txt")
	f2 := filepath.Join(srcRoot, "empty.txt")
	subDir := filepath.Join(srcRoot, "assets")
	f3 := filepath.Join(subDir, "note.md")
	if err := os.WriteFile(f1, []byte("hello-report"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f3, []byte("# notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	sysA.setRead(clipboard.Payload{
		Kind:      clipboard.KindFile,
		MIME:      clipboard.MIMEFile,
		FilePath:  f1,
		FilePaths: []string{f1, f2, subDir},
	})
	_ = nativeInvoke(t, appA, "desktop.clipboard.send", map[string]any{})

	writes = sysB.waitWrites(t, 2)
	if len(writes) != 2 || writes[1].Kind != clipboard.KindFile || len(writes[1].Paths()) != 3 {
		t.Fatalf("expected 3 materialized root paths on desktop B: %+v", writes)
	}
	stagedFirst := writes[1].Paths()[0]
	if data, err := os.ReadFile(stagedFirst); err != nil || string(data) != "hello-report" {
		t.Fatalf("staged file 1 mismatch: %q %v", data, err)
	}
	if data, err := os.ReadFile(writes[1].Paths()[1]); err != nil || len(data) != 0 {
		t.Fatalf("staged 0-byte file mismatch: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(writes[1].Paths()[2], "note.md")); err != nil || string(data) != "# notes" {
		t.Fatalf("staged nested dir file mismatch: %q %v", data, err)
	}

	stB := nativeInvoke(t, appB, "desktop.clipboard.status", map[string]any{}).(clipboard.Status)
	if stB.PendingFile == nil || !stB.PendingFile.Ready || stB.PendingFile.FileCount != 4 {
		t.Fatalf("expected ready PendingFile with FileCount=4, got %+v", stB.PendingFile)
	}

	// 3. desktop.clipboard.saveFile copies into Downloads/Gopurr without unlinking cached paste path.
	saveRes := nativeInvoke(t, appB, "desktop.clipboard.saveFile", map[string]any{"token": stB.PendingFile.Token}).(map[string]any)
	savedPath, _ := saveRes["savedPath"].(string)
	if savedPath == "" {
		t.Fatalf("missing savedPath in saveFile result: %+v", saveRes)
	}
	if data, err := os.ReadFile(savedPath); err != nil || string(data) != "hello-report" {
		t.Fatalf("saved file mismatch at %q: %q %v", savedPath, data, err)
	}
	if _, err := os.Stat(stagedFirst); err != nil {
		t.Fatalf("saveFile removed cached staged path needed by active pastes: %v", err)
	}
	stBAfterSave := saveRes["status"].(clipboard.Status)
	if stBAfterSave.PendingFile != nil {
		t.Fatalf("expected PendingFile cleared after saveFile, got %+v", stBAfterSave.PendingFile)
	}

	// 4. Verify fileProgress, cancelFile, and dismissFile RPCs.
	_ = nativeInvoke(t, appA, "desktop.clipboard.send", map[string]any{})
	_ = sysB.waitWrites(t, 4)
	stB2 := nativeInvoke(t, appB, "desktop.clipboard.status", map[string]any{}).(clipboard.Status)
	if stB2.PendingFile == nil {
		t.Fatal("expected second PendingFile on desktop B")
	}
	prog := nativeInvoke(t, appB, "desktop.clipboard.fileProgress", map[string]any{}).(clipboard.FileProgress)
	if prog.Active {
		t.Fatalf("expected completed eager transfer not active: %+v", prog)
	}
	cancelRes := nativeInvoke(t, appB, "desktop.clipboard.cancelFile", map[string]any{}).(map[string]any)
	if ok, _ := cancelRes["ok"].(bool); !ok {
		t.Fatalf("unexpected cancelFile response: %+v", cancelRes)
	}
	stBDismissed := nativeInvoke(t, appB, "desktop.clipboard.dismissFile", map[string]any{"token": stB2.PendingFile.Token}).(clipboard.Status)
	if stBDismissed.PendingFile != nil {
		t.Fatalf("expected PendingFile cleared after dismissFile: %+v", stBDismissed.PendingFile)
	}
}
