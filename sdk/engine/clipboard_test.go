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
