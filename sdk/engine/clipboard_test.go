package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"gopurr/internal/core"
	"gopurr/internal/mesh"
	"gopurr/internal/profile"
)

type sdkClipTransport struct {
	mu      sync.Mutex
	self    mesh.Device
	peers   []mesh.Device
	running bool
	allow   bool
	onConn  func(mesh.Device, net.Conn)
	dialFn  func(string) (net.Conn, mesh.Device, error)
}

func (t *sdkClipTransport) SetClipboardCallbacks(onConn func(mesh.Device, net.Conn), _ func(string)) {
	t.mu.Lock()
	t.onConn = onConn
	t.mu.Unlock()
}
func (t *sdkClipTransport) SetClipboardAccess(_ context.Context, allow bool) error {
	t.mu.Lock()
	t.allow = allow
	t.mu.Unlock()
	return nil
}
func (t *sdkClipTransport) DialClipboard(_ context.Context, deviceID string) (net.Conn, mesh.Device, error) {
	t.mu.Lock()
	fn := t.dialFn
	t.mu.Unlock()
	if fn != nil {
		return fn(deviceID)
	}
	return nil, mesh.Device{}, context.Canceled
}
func (t *sdkClipTransport) ClipboardPeers() (mesh.Device, []mesh.Device, bool, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.self, t.peers, t.running, nil
}

func TestEngineClipboardLifecyclePollConsumeAndStopIsolation(t *testing.T) {
	home := t.TempDir()
	store, err := profile.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{
		home:    home,
		store:   store,
		core:    core.New(filepath.Join(home, "mihomo")),
		mode:    "rule",
		vpnFD:   -1,
		delays:  map[string]uint16{},
		closeCh: make(chan struct{}),
	}
	defer func() {
		e.mu.Lock()
		if e.clipboard != nil {
			e.clipboard.Close()
		}
		if e.closeCh != nil {
			select {
			case <-e.closeCh:
			default:
				close(e.closeCh)
			}
		}
		e.mu.Unlock()
	}()

	trEngine := &sdkClipTransport{
		self:    mesh.Device{ID: "dev-phone", Name: "Phone", Online: true},
		peers:   []mesh.Device{{ID: "dev-pc", Name: "PC", Online: true}},
		running: true,
	}
	trPC := &sdkClipTransport{
		self:    mesh.Device{ID: "dev-pc", Name: "PC", Online: true},
		peers:   []mesh.Device{{ID: "dev-phone", Name: "Phone", Online: true}},
		running: true,
	}
	trEngine.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trPC.onConn(trEngine.self, c2)
		return c1, trPC.self, nil
	}
	trPC.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trEngine.onConn(trPC.self, c2)
		return c1, trEngine.self, nil
	}

	e.mu.Lock()
	e.clipboard = clipboard.New(filepath.Join(home, "tailnet"), trEngine, nil, nil)
	e.mu.Unlock()

	svcPC := clipboard.New(t.TempDir(), trPC, nil, nil)
	defer svcPC.Close()
	if err := svcPC.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	raw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.enable","params":{"enabled":true}}`))
	if bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("clipboard.enable failed: %s", raw)
	}

	stRaw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.status"}`))
	if !bytes.Contains(stRaw, []byte(`"dev-pc"`)) {
		t.Fatalf("expected immediate mesh peer in clipboard status: %s", stRaw)
	}

	// Long-poll must NOT be canceled by engine.stop (VPN disconnect).
	pollResCh := make(chan []byte, 1)
	go func() {
		pollResCh <- e.Dispatch(context.Background(), []byte(`{"method":"clipboard.poll","params":{"waitMs":3000}}`))
	}()
	time.Sleep(30 * time.Millisecond)
	_ = e.Dispatch(context.Background(), []byte(`{"method":"engine.stop"}`))

	// Send image from PC -> Engine while polling
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.SetNRGBA(0, 0, color.NRGBA{R: 12, G: 34, B: 56, A: 255})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	if err := svcPC.SendPayload(context.Background(), clipboard.Payload{Kind: clipboard.KindImage, Data: pngBuf.Bytes()}); err != nil {
		t.Fatal(err)
	}

	pollRaw := <-pollResCh
	var pollResp struct {
		Result struct {
			Active  bool                       `json:"active"`
			Pending *clipboard.PendingIncoming `json:"pending"`
		} `json:"result"`
	}
	if err := json.Unmarshal(pollRaw, &pollResp); err != nil || !pollResp.Result.Active || pollResp.Result.Pending == nil || pollResp.Result.Pending.Kind != clipboard.KindImage {
		t.Fatalf("clipboard.poll unexpected: %s %v", pollRaw, err)
	}

	// Invalid peek token must not discard valid pending item
	badPeekReq, _ := json.Marshal(map[string]any{"method": "clipboard.peek", "params": map[string]any{"token": "wrong-token"}})
	if badPeekRaw := e.Dispatch(context.Background(), badPeekReq); !bytes.Contains(badPeekRaw, []byte(`"expired"`)) {
		t.Fatalf("expected expired for mismatched peek token: %s", badPeekRaw)
	}

	// Peek returns payload while retaining token for fallback consume
	peekReq, _ := json.Marshal(map[string]any{"method": "clipboard.peek", "params": map[string]any{"token": pollResp.Result.Pending.Token}})
	peekRaw := e.Dispatch(context.Background(), peekReq)
	var peekResp struct {
		Result struct {
			Kind       string `json:"kind"`
			DataBase64 string `json:"dataBase64"`
		} `json:"result"`
	}
	if err := json.Unmarshal(peekRaw, &peekResp); err != nil || peekResp.Result.Kind != clipboard.KindImage || len(peekResp.Result.DataBase64) == 0 {
		t.Fatalf("clipboard.peek failed: %s %v", peekRaw, err)
	}

	// Consume wipes buffer after first read
	consReq, _ := json.Marshal(map[string]any{"method": "clipboard.consume", "params": map[string]any{"token": pollResp.Result.Pending.Token}})
	consRaw := e.Dispatch(context.Background(), consReq)
	var consResp struct {
		Result struct {
			Kind       string `json:"kind"`
			DataBase64 string `json:"dataBase64"`
		} `json:"result"`
	}
	if err := json.Unmarshal(consRaw, &consResp); err != nil || consResp.Result.Kind != clipboard.KindImage {
		t.Fatalf("clipboard.consume failed: %s %v", consRaw, err)
	}
	decoded, err := base64.StdEncoding.DecodeString(consResp.Result.DataBase64)
	if err != nil || len(decoded) == 0 {
		t.Fatalf("invalid consumed image base64: %v", err)
	}
	consAgain := e.Dispatch(context.Background(), consReq)
	if !bytes.Contains(consAgain, []byte(`"expired"`)) {
		t.Fatalf("expected expired on second consume: %s", consAgain)
	}
	peekAfterConsume := e.Dispatch(context.Background(), peekReq)
	if !bytes.Contains(peekAfterConsume, []byte(`"expired"`)) {
		t.Fatalf("expected expired on peek after consume: %s", peekAfterConsume)
	}
}

func TestEngineClipboardLazyFileOfferPollAndFetch(t *testing.T) {
	home := t.TempDir()
	store, err := profile.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{
		home:    home,
		store:   store,
		core:    core.New(filepath.Join(home, "mihomo")),
		mode:    "rule",
		vpnFD:   -1,
		delays:  map[string]uint16{},
		closeCh: make(chan struct{}),
	}
	defer func() {
		e.mu.Lock()
		if e.clipboard != nil {
			e.clipboard.Close()
		}
		if e.closeCh != nil {
			select {
			case <-e.closeCh:
			default:
				close(e.closeCh)
			}
		}
		e.mu.Unlock()
	}()

	trEngine := &sdkClipTransport{
		self:    mesh.Device{ID: "dev-phone", Name: "Phone", Online: true},
		peers:   []mesh.Device{{ID: "dev-pc", Name: "PC", Online: true}},
		running: true,
	}
	trPC := &sdkClipTransport{
		self:    mesh.Device{ID: "dev-pc", Name: "PC", Online: true},
		peers:   []mesh.Device{{ID: "dev-phone", Name: "Phone", Online: true}},
		running: true,
	}
	trEngine.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trPC.onConn(trEngine.self, c2)
		return c1, trPC.self, nil
	}
	trPC.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trEngine.onConn(trPC.self, c2)
		return c1, trEngine.self, nil
	}

	e.mu.Lock()
	e.clipboard = clipboard.New(filepath.Join(home, "tailnet"), trEngine, nil, nil)
	e.mu.Unlock()
	svcPC := clipboard.New(t.TempDir(), trPC, nil, nil)
	defer svcPC.Close()
	if err := svcPC.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if raw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.enable","params":{"enabled":true}}`)); bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("clipboard.enable failed: %s", raw)
	}

	// PC offers a 320 KiB file -> Android poll receives metadata offer only.
	srcPath := filepath.Join(t.TempDir(), "bundle.zip")
	srcData := bytes.Repeat([]byte("ZIPDATA!"), 40*1024)
	if err := os.WriteFile(srcPath, srcData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svcPC.OfferFile(context.Background(), srcPath, "bundle.zip", "application/zip", false); err != nil {
		t.Fatal(err)
	}

	pollRaw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.poll","params":{"waitMs":1000}}`))
	var pollResp struct {
		Result struct {
			Active  bool                       `json:"active"`
			Pending *clipboard.PendingIncoming `json:"pending"`
		} `json:"result"`
	}
	if err := json.Unmarshal(pollRaw, &pollResp); err != nil || pollResp.Result.Pending == nil || pollResp.Result.Pending.Kind != clipboard.KindFile || pollResp.Result.Pending.FileName != "bundle.zip" {
		t.Fatalf("expected file offer in poll, got %s (%v)", pollRaw, err)
	}

	// Android fetches file on demand -> staged path contains exact bytes.
	fetchReq, _ := json.Marshal(map[string]any{"method": "clipboard.fetchFile", "params": map[string]any{"token": pollResp.Result.Pending.Token}})
	fetchRaw := e.Dispatch(context.Background(), fetchReq)
	var fetchResp struct {
		Result struct {
			Path     string `json:"path"`
			FileName string `json:"fileName"`
			Size     int64  `json:"size"`
		} `json:"result"`
	}
	if err := json.Unmarshal(fetchRaw, &fetchResp); err != nil || fetchResp.Result.Path == "" || fetchResp.Result.Size != int64(len(srcData)) {
		t.Fatalf("clipboard.fetchFile failed: %s (%v)", fetchRaw, err)
	}
	got, err := os.ReadFile(fetchResp.Result.Path)
	if err != nil || !bytes.Equal(got, srcData) {
		t.Fatalf("fetched file mismatch (%v)", err)
	}
}

type sdkDesktopSysClipboard struct {
	mu    sync.Mutex
	wrote []clipboard.Payload
}

func (s *sdkDesktopSysClipboard) SupportsAutoWatch() bool       { return true }
func (s *sdkDesktopSysClipboard) Watch(context.Context, func()) {}
func (s *sdkDesktopSysClipboard) Read() (clipboard.Payload, error) {
	return clipboard.Payload{}, clipboard.ErrEmpty
}
func (s *sdkDesktopSysClipboard) Write(p clipboard.Payload) error {
	s.mu.Lock()
	cp := p
	cp.Data = append([]byte(nil), p.Data...)
	cp.FilePaths = append([]string(nil), p.FilePaths...)
	s.wrote = append(s.wrote, cp)
	s.mu.Unlock()
	return nil
}
func (s *sdkDesktopSysClipboard) snapshot() []clipboard.Payload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]clipboard.Payload, len(s.wrote))
	copy(out, s.wrote)
	return out
}
func (s *sdkDesktopSysClipboard) waitWrites(t *testing.T, want int) []clipboard.Payload {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := s.snapshot(); len(got) >= want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	return s.snapshot()
}

type sdkWakeMeshBackend struct {
	sdkClipTransport
	status mesh.Status
}

func (b *sdkWakeMeshBackend) Read(context.Context) (mesh.Status, error) { return b.status, nil }
func (b *sdkWakeMeshBackend) Connect(context.Context) (string, error)   { return "", nil }
func (b *sdkWakeMeshBackend) SetIncoming(context.Context, bool) error   { return nil }
func (b *sdkWakeMeshBackend) Disconnect(context.Context) error          { return nil }
func (b *sdkWakeMeshBackend) Accesses(context.Context) (mesh.Observation, error) {
	return mesh.Observation{}, nil
}

func TestEngineClipboardMultiFileOfferImageSendAndMeshWake(t *testing.T) {
	home := t.TempDir()
	store, err := profile.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	trEngine := &sdkWakeMeshBackend{
		sdkClipTransport: sdkClipTransport{
			self:    mesh.Device{ID: "dev-phone", Name: "Phone", Online: true},
			peers:   []mesh.Device{{ID: "dev-pc", Name: "PC", Online: true}},
			running: false,
		},
		status: mesh.Status{Installed: true, Official: true, Running: true, State: "Running", ShieldsKnown: true, ShieldsUp: true},
	}
	trPC := &sdkClipTransport{
		self:    mesh.Device{ID: "dev-pc", Name: "PC", Online: true},
		peers:   []mesh.Device{{ID: "dev-phone", Name: "Phone", Online: true}},
		running: true,
	}
	trEngine.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trPC.onConn(trEngine.self, c2)
		return c1, trPC.self, nil
	}
	trPC.dialFn = func(string) (net.Conn, mesh.Device, error) {
		c1, c2 := net.Pipe()
		go trEngine.onConn(trPC.self, c2)
		return c1, trEngine.self, nil
	}

	e := &Engine{
		home:        home,
		store:       store,
		core:        core.New(filepath.Join(home, "mihomo")),
		mode:        "rule",
		vpnFD:       -1,
		delays:      map[string]uint16{},
		closeCh:     make(chan struct{}),
		meshBackend: trEngine,
	}
	e.mu.Lock()
	ctrl := e.ensureMeshLocked()
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		if e.clipboard != nil {
			e.clipboard.Close()
		}
		if e.closeCh != nil {
			select {
			case <-e.closeCh:
			default:
				close(e.closeCh)
			}
		}
		e.mu.Unlock()
		if ctrl != nil {
			_ = ctrl.Shutdown()
		}
	}()

	sysPC := &sdkDesktopSysClipboard{}
	svcPC := clipboard.New(t.TempDir(), trPC, sysPC, nil)
	defer svcPC.Close()
	if err := svcPC.SetEnabled(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}

	// Enable clipboard while mesh is stopped, then transition mesh running and fire onMeshUpdate
	// multiple times to verify serialized non-blocking OnMeshStateChanged activates transport access.
	if raw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.enable","params":{"enabled":true}}`)); bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("clipboard.enable failed: %s", raw)
	}
	trEngine.mu.Lock()
	trEngine.running = true
	trEngine.mu.Unlock()
	for range 5 {
		e.onMeshUpdate()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		trEngine.mu.Lock()
		allowed := trEngine.allow
		trEngine.mu.Unlock()
		if allowed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	trEngine.mu.Lock()
	allowed := trEngine.allow
	trEngine.mu.Unlock()
	if !allowed {
		t.Fatal("onMeshUpdate did not activate clipboard transport access")
	}

	// 1. Mobile sends text + alpha PNG via clipboard.send -> Desktop receives both.
	if raw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.send","params":{"kind":"text","text":"from-phone"}}`)); bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("clipboard.send text failed: %s", raw)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 3, 3))
	img.SetNRGBA(0, 0, color.NRGBA{R: 100, G: 200, B: 50, A: 180})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	imgReq, _ := json.Marshal(map[string]any{
		"method": "clipboard.send",
		"params": map[string]any{"kind": "image", "dataBase64": base64.StdEncoding.EncodeToString(pngBuf.Bytes())},
	})
	if raw := e.Dispatch(context.Background(), imgReq); bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("clipboard.send image failed: %s", raw)
	}

	// 2. Mobile offers owned temp file via clipboard.offerFile -> Desktop receives via Tier-1 eager push
	// and mobile temp file is deleted.
	tmpFile := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(tmpFile, []byte("phone-file-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	offerReq, _ := json.Marshal(map[string]any{
		"method": "clipboard.offerFile",
		"params": map[string]any{"path": tmpFile, "fileName": "photo.bin", "mime": "application/octet-stream"},
	})
	if raw := e.Dispatch(context.Background(), offerReq); bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("clipboard.offerFile failed: %s", raw)
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatalf("expected owned temp file to be removed, stat err=%v", err)
	}
	pcWrites := sysPC.waitWrites(t, 3)
	if len(pcWrites) != 3 || pcWrites[0].Kind != clipboard.KindText || string(pcWrites[0].Data) != "from-phone" ||
		pcWrites[1].Kind != clipboard.KindImage || len(pcWrites[1].Data) == 0 ||
		pcWrites[2].Kind != clipboard.KindFile || len(pcWrites[2].Paths()) != 1 {
		t.Fatalf("unexpected desktop writes: %+v", pcWrites)
	}
	if got, err := os.ReadFile(pcWrites[2].Paths()[0]); err != nil || string(got) != "phone-file-payload" {
		t.Fatalf("desktop received file mismatch: %q %v", got, err)
	}

	// 3. Desktop shares multi-file + 0-byte + nested dir -> Mobile polls FileCount=3, fetches, checks progress, cancels, dismisses.
	multiDir := t.TempDir()
	mf1 := filepath.Join(multiDir, "a.txt")
	mf2 := filepath.Join(multiDir, "zero.txt")
	sub := filepath.Join(multiDir, "docs")
	mf3 := filepath.Join(sub, "readme.txt")
	if err := os.WriteFile(mf1, []byte("alpha-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mf2, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mf3, []byte("readme"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svcPC.OfferFiles(context.Background(), []string{mf1, mf2, sub}, false); err != nil {
		t.Fatalf("OfferFiles failed: %v", err)
	}

	pollRaw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.poll","params":{"waitMs":1000}}`))
	var pollResp struct {
		Result struct {
			Active  bool                       `json:"active"`
			Pending *clipboard.PendingIncoming `json:"pending"`
		} `json:"result"`
	}
	if err := json.Unmarshal(pollRaw, &pollResp); err != nil || !pollResp.Result.Active ||
		pollResp.Result.Pending == nil || pollResp.Result.Pending.Kind != clipboard.KindFile ||
		pollResp.Result.Pending.FileCount != 4 {
		t.Fatalf("expected multi-file offer with FileCount=4, got %s (%v)", pollRaw, err)
	}

	fetchReq, _ := json.Marshal(map[string]any{"method": "clipboard.fetchFile", "params": map[string]any{"token": pollResp.Result.Pending.Token}})
	fetchRaw := e.Dispatch(context.Background(), fetchReq)
	var fetchResp struct {
		Result struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		} `json:"result"`
	}
	if err := json.Unmarshal(fetchRaw, &fetchResp); err != nil || fetchResp.Result.Path == "" || fetchResp.Result.Size != int64(len("alpha-data")+len("readme")) {
		t.Fatalf("clipboard.fetchFile multi-file failed: %s (%v)", fetchRaw, err)
	}
	if data, err := os.ReadFile(fetchResp.Result.Path); err != nil || string(data) != "alpha-data" {
		t.Fatalf("fetched first file mismatch: %q %v", data, err)
	}

	progRaw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.fileProgress"}`))
	if !bytes.Contains(progRaw, []byte(`"done":true`)) {
		t.Fatalf("expected done fileProgress, got %s", progRaw)
	}
	if raw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.cancelFile"}`)); !bytes.Contains(raw, []byte(`"ok":true`)) {
		t.Fatalf("clipboard.cancelFile failed: %s", raw)
	}
	dismissReq, _ := json.Marshal(map[string]any{"method": "clipboard.dismiss", "params": map[string]any{"token": pollResp.Result.Pending.Token}})
	if raw := e.Dispatch(context.Background(), dismissReq); !bytes.Contains(raw, []byte(`"ok":true`)) {
		t.Fatalf("clipboard.dismiss failed: %s", raw)
	}
	if raw := e.Dispatch(context.Background(), []byte(`{"method":"clipboard.peer.update","params":{"deviceId":"dev-pc","allowSend":false,"allowReceive":true}}`)); bytes.Contains(raw, []byte(`"error"`)) || !bytes.Contains(raw, []byte(`"allowSend":false`)) {
		t.Fatalf("clipboard.peer.update failed: %s", raw)
	}
}
