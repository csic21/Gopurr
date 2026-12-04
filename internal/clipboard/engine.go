package clipboard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"gopurr/internal/localize"
	"gopurr/internal/mesh"
)

type pendingBuffer struct {
	meta    PendingIncoming
	payload Payload
}

type Service struct {
	mu           sync.Mutex
	opMu         sync.Mutex
	dir          string
	transport    Transport
	sys          SystemClipboard
	wake         func()
	now          func() time.Time
	id           *identity
	enabled     bool
	autoSend    bool
	meshRunning bool
	peers       []TrustedPeer

	lastAppliedHash [32]byte
	lastAppliedAt   time.Time
	lastActivity    string
	initErr         string

	pending      *pendingBuffer
	pendingTimer *time.Timer
	pollWake     chan struct{}

	watchCancel context.CancelFunc
	closed      bool
}

func New(dir string, transport Transport, sys SystemClipboard, wake func()) *Service {
	if sys == nil {
		sys = noopSystem{}
	}
	s := &Service{
		dir:       dir,
		transport: transport,
		sys:       sys,
		wake:      wake,
		now:       time.Now,
		pollWake:  make(chan struct{}),
	}
	cfg, cfgErr := loadConfig(dir)
	if cfgErr != nil {
		s.initErr = cfgErr.Error()
	}
	s.enabled = cfg.Enabled
	s.autoSend = cfg.AutoSend

	peers, trustErr := loadTrust(dir)
	if trustErr != nil {
		if s.initErr == "" {
			s.initErr = trustErr.Error()
		}
		s.enabled = false
	} else {
		s.peers = peers
	}

	if transport != nil {
		transport.SetClipboardCallbacks(s.handleInboundConn, s.onPeerRevoked)
	}
	return s
}

func (s *Service) notify() {
	s.mu.Lock()
	if s.pollWake != nil {
		close(s.pollWake)
		s.pollWake = make(chan struct{})
	}
	wake := s.wake
	s.mu.Unlock()
	if wake != nil {
		wake()
	}
}

func (s *Service) ensureIdentityLocked() (*identity, error) {
	if s.id != nil {
		return s.id, nil
	}
	id, err := loadOrCreateIdentity(s.dir)
	if err != nil {
		return nil, err
	}
	s.id = id
	return id, nil
}

func (s *Service) peerPermissionsLocked(deviceID string) (allowSend, allowReceive bool) {
	for _, p := range s.peers {
		if p.DeviceID == deviceID {
			return p.AllowSend, p.AllowReceive
		}
	}
	return true, true
}

func (s *Service) Status() Status {
	var self mesh.Device
	var meshPeers []mesh.Device
	var running bool
	var blocked []string
	if s.transport != nil {
		self, meshPeers, running, blocked = s.transport.ClipboardPeers()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.meshRunning = running

	peerViews := make([]PeerView, 0, len(meshPeers))
	for _, mp := range meshPeers {
		if mp.ID == "" || mp.ID == self.ID {
			continue
		}
		allowSend, allowRecv := s.peerPermissionsLocked(mp.ID)
		name := mp.Name
		if name == "" {
			name = mp.ID
		}
		peerViews = append(peerViews, PeerView{
			DeviceID:     mp.ID,
			Name:         name,
			Online:       running && mp.Online,
			Blocked:      slices.Contains(blocked, mp.ID),
			AllowSend:    allowSend,
			AllowReceive: allowRecv,
		})
	}
	sort.Slice(peerViews, func(i, j int) bool {
		if peerViews[i].Online != peerViews[j].Online {
			return peerViews[i].Online
		}
		return peerViews[i].Name < peerViews[j].Name
	})

	var selfFP string
	if s.id != nil {
		selfFP = KeyFingerprint(s.id.pub)
	}
	return Status{
		Enabled:         s.enabled,
		AutoSend:        s.autoSend,
		SupportsWatch:   s.sys.SupportsAutoWatch(),
		MeshRunning:     running,
		SelfDeviceID:    self.ID,
		SelfFingerprint: selfFP,
		Peers:           peerViews,
		LastActivity:    s.lastActivity,
		Error:           s.initErr,
	}
}

func (s *Service) OnMeshStateChanged(running bool) {
	s.mu.Lock()
	prev := s.meshRunning
	s.meshRunning = running
	enabled := s.enabled
	s.mu.Unlock()

	if running && enabled && !prev && s.transport != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.transport.SetClipboardAccess(ctx, true)
		cancel()
	}
	s.syncWatcher()
	s.notify()
}

func (s *Service) SetEnabled(ctx context.Context, enabled bool, autoSend *bool) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("clipboard service closed")
	}
	nextAuto := s.autoSend
	if autoSend != nil {
		nextAuto = *autoSend
	}
	if enabled {
		if _, err := s.ensureIdentityLocked(); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	_, _, running, _ := s.transport.ClipboardPeers()
	s.meshRunning = running
	s.mu.Unlock()

	if enabled && running && s.transport != nil {
		if err := s.transport.SetClipboardAccess(ctx, true); err != nil {
			return err
		}
	}
	if !enabled && s.transport != nil {
		_ = s.transport.SetClipboardAccess(ctx, false)
	}

	if err := saveConfig(s.dir, configDisk{Version: 1, Enabled: enabled, AutoSend: nextAuto}); err != nil {
		if enabled && s.transport != nil {
			_ = s.transport.SetClipboardAccess(context.Background(), false)
		}
		return err
	}

	s.mu.Lock()
	s.enabled = enabled
	s.autoSend = nextAuto
	s.initErr = ""
	if !enabled {
		s.clearPendingLocked()
		s.lastActivity = ""
		clear(s.lastAppliedHash[:])
		s.lastAppliedAt = time.Time{}
	}
	s.mu.Unlock()

	s.syncWatcher()
	s.notify()
	return nil
}

func (s *Service) UpdatePeer(deviceID string, allowSend, allowReceive *bool) error {
	if deviceID == "" {
		return errors.New("deviceId is required")
	}
	s.mu.Lock()
	next := slices.Clone(s.peers)
	idx := slices.IndexFunc(next, func(p TrustedPeer) bool { return p.DeviceID == deviceID })
	if idx < 0 {
		next = append(next, TrustedPeer{
			DeviceID:     deviceID,
			AllowSend:    true,
			AllowReceive: true,
		})
		idx = len(next) - 1
	}
	if allowSend != nil {
		next[idx].AllowSend = *allowSend
	}
	if allowReceive != nil {
		next[idx].AllowReceive = *allowReceive
	}
	if err := saveTrust(s.dir, next); err != nil {
		s.mu.Unlock()
		return err
	}
	s.peers = next
	s.mu.Unlock()
	s.notify()
	return nil
}

func (s *Service) onPeerRevoked(deviceID string) {
	s.mu.Lock()
	if s.pending != nil && (deviceID == "" || s.pending.meta.FromDeviceID == deviceID) {
		s.clearPendingLocked()
	}
	s.mu.Unlock()
	s.notify()
}

func (s *Service) syncWatcher() {
	s.mu.Lock()
	want := s.enabled && s.autoSend && s.meshRunning && s.sys.SupportsAutoWatch() && !s.closed
	if want && s.watchCancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.watchCancel = cancel
		s.mu.Unlock()
		go s.sys.Watch(ctx, func() {
			sendCtx, sendCancel := context.WithTimeout(ctx, 60*time.Second)
			defer sendCancel()
			_ = s.SendFromSystem(sendCtx, true)
		})
		return
	}
	if !want && s.watchCancel != nil {
		cancel := s.watchCancel
		s.watchCancel = nil
		s.mu.Unlock()
		cancel()
		return
	}
	s.mu.Unlock()
}

// SendFromSystem reads the local OS clipboard, enforces sensitivity filters and
// anti-echo fingerprinting, and pushes it to paired peers.
func (s *Service) SendFromSystem(ctx context.Context, fromWatch bool) error {
	s.mu.Lock()
	if !s.enabled {
		s.mu.Unlock()
		return errors.New(localize.Text("请先开启共享剪贴板"))
	}
	s.mu.Unlock()

	p, err := s.sys.Read()
	if err != nil {
		if errors.Is(err, ErrSensitive) {
			s.mu.Lock()
			s.lastActivity = localize.Text("已跳过敏感剪贴板内容")
			s.mu.Unlock()
			s.notify()
			if fromWatch {
				return nil
			}
			return errors.New(localize.Text("检测到敏感剪贴板内容，已跳过发送"))
		}
		if errors.Is(err, ErrEmpty) || errors.Is(err, ErrUnsupported) {
			if fromWatch {
				return nil
			}
			return errors.New(localize.Text("当前剪贴板没有可发送的文本或图片"))
		}
		return err
	}
	defer p.Zero()
	if fromWatch && s.isEcho(p.SHA256) {
		return nil
	}
	return s.SendPayload(ctx, p)
}

// SendPayload encrypts and sends an explicit text or image payload to all
// online paired peers with AllowSend enabled. Zeroes caller-copied buffers.
func (s *Service) SendPayload(ctx context.Context, p Payload) error {
	defer p.Zero()
	if p.Kind == KindText {
		if len(p.Data) == 0 {
			return errors.New(localize.Text("剪贴板内容为空"))
		}
		if len(p.Data) > MaxTextBytes || !utf8.Valid(p.Data) {
			return errors.New(localize.Text("剪贴板文本无效或超过 1 MiB 上限"))
		}
		p.MIME = MIMEText
		p.SHA256 = sha256.Sum256(p.Data)
	} else if p.Kind == KindImage {
		norm, err := NormalizeImage(p.Data)
		if err != nil {
			return err
		}
		p.Data = norm
		p.MIME = MIMEImage
		p.SHA256 = sha256.Sum256(p.Data)
	} else {
		return errors.New(localize.Text("不支持的剪贴板内容类型"))
	}

	self, meshPeers, running, blocked := s.transport.ClipboardPeers()
	s.mu.Lock()
	s.meshRunning = running
	if !s.enabled {
		s.mu.Unlock()
		return errors.New(localize.Text("请先开启共享剪贴板"))
	}
	if !running || self.ID == "" {
		s.mu.Unlock()
		return errors.New(localize.Text("请先连接内置组网"))
	}
	id, err := s.ensureIdentityLocked()
	if err != nil {
		s.mu.Unlock()
		return err
	}
	var targets []string
	for _, mp := range meshPeers {
		if mp.ID == "" || mp.ID == self.ID || !mp.Online || slices.Contains(blocked, mp.ID) {
			continue
		}
		allowSend, _ := s.peerPermissionsLocked(mp.ID)
		if allowSend {
			targets = append(targets, mp.ID)
		}
	}
	s.mu.Unlock()

	if len(targets) == 0 {
		return errors.New(localize.Text("没有可发送的在线组网设备"))
	}

	var sent atomic.Int32
	var wg sync.WaitGroup
	for _, targetID := range targets {
		wg.Add(1)
		go func(idTarget string) {
			defer wg.Done()
			if s.pushToPeer(ctx, id, self.ID, idTarget, p) == nil {
				sent.Add(1)
			}
		}(targetID)
	}
	wg.Wait()

	sentCount := int(sent.Load())
	if sentCount == 0 {
		return errors.New(localize.Text("没有其他已开启共享剪贴板的在线 Gopurr 设备"))
	}
	s.mu.Lock()
	if p.Kind == KindImage {
		s.lastActivity = fmt.Sprintf(localize.Text("已向 %d 台设备发送图片（%s）"), sentCount, formatBytes(len(p.Data)))
	} else {
		s.lastActivity = fmt.Sprintf(localize.Text("已向 %d 台设备发送文本（%s）"), sentCount, formatBytes(len(p.Data)))
	}
	s.mu.Unlock()
	s.notify()
	return nil
}

func (s *Service) pushToPeer(ctx context.Context, id *identity, selfID, targetID string, p Payload) error {
	dialCtx, cancel := context.WithTimeout(ctx, dialHandshakeTimeout)
	conn, _, err := s.transport.DialClipboard(dialCtx, targetID)
	cancel()
	if err != nil {
		return err
	}
	defer conn.Close()

	ac, err := HandshakeSyncClient(conn, id, selfID, targetID, nil, s.now())
	if err != nil {
		return err
	}
	if err := writePushStream(ac, p); err != nil {
		return err
	}
	ackRaw, err := ac.ReadPlain()
	if err != nil {
		return err
	}
	defer clear(ackRaw)
	msgType, _, ackOK, ackSum, ackReason, err := decodeMessage(ackRaw)
	if err != nil || msgType != msgClipAck || ackSum != p.SHA256 {
		return errors.New(localize.Text("对端剪贴板确认无效"))
	}
	if !ackOK {
		switch ackReason {
		case "disabled":
			return errors.New(localize.Text("对方未开启共享剪贴板"))
		case "receive_denied":
			return errors.New(localize.Text("对方已关闭接收本机剪贴板"))
		default:
			return errors.New(localize.Text("对方拒绝接收剪贴板"))
		}
	}
	return nil
}

func (s *Service) handleInboundConn(peer mesh.Device, conn net.Conn) {
	defer conn.Close()
	helloRaw, err := readFrame(conn, handshakeMaxFrame)
	if err != nil {
		return
	}
	var h helloHeader
	if json.Unmarshal(helloRaw, &h) != nil || h.Mode != "sync" {
		return
	}

	self, _, running, blocked := s.transport.ClipboardPeers()
	s.mu.Lock()
	enabled := s.enabled
	_, allowRecv := s.peerPermissionsLocked(peer.ID)
	var id *identity
	if enabled && running && self.ID != "" && peer.ID != "" && !slices.Contains(blocked, peer.ID) {
		id, err = s.ensureIdentityLocked()
	}
	s.mu.Unlock()
	if !enabled || !running || self.ID == "" || peer.ID == "" || id == nil || err != nil || slices.Contains(blocked, peer.ID) || !allowRecv {
		return
	}

	ac, err := HandshakeSyncServer(conn, helloRaw, h, id, self.ID, peer.ID, nil, s.now())
	if err != nil {
		return
	}
	push, err := readPushStream(ac)
	if err != nil {
		return
	}
	defer push.Zero()

	// Re-check enabled and per-peer Receive permission right before applying.
	s.mu.Lock()
	stillEnabled := s.enabled
	_, allowRecv = s.peerPermissionsLocked(peer.ID)
	s.mu.Unlock()

	if !stillEnabled {
		_ = ac.WritePlain(encodeAck(false, push.SHA256, "disabled"))
		return
	}
	if !allowRecv {
		_ = ac.WritePlain(encodeAck(false, push.SHA256, "receive_denied"))
		return
	}

	if push.Kind == KindImage {
		norm, normErr := NormalizeImage(push.Data)
		if normErr != nil {
			_ = ac.WritePlain(encodeAck(false, push.SHA256, "invalid_image"))
			return
		}
		clear(push.Data)
		push.Data = norm
	}

	if s.sys.SupportsAutoWatch() {
		// Desktop: write directly to OS clipboard with echo fingerprint recorded.
		s.recordEcho(push.SHA256)
		if err := s.sys.Write(push); err != nil {
			_ = ac.WritePlain(encodeAck(false, push.SHA256, "write_failed"))
			return
		}
		s.mu.Lock()
		if push.Kind == KindImage {
			s.lastActivity = fmt.Sprintf(localize.Text("已接收来自 %s 的图片（%s）"), peer.Name, formatBytes(len(push.Data)))
		} else {
			s.lastActivity = fmt.Sprintf(localize.Text("已接收来自 %s 的文本（%s）"), peer.Name, formatBytes(len(push.Data)))
		}
		s.mu.Unlock()
		_ = ac.WritePlain(encodeAck(true, push.SHA256, ""))
		s.notify()
		return
	}

	// Mobile (Android): hold single ephemeral RAM buffer with 60s expiry for privacy notification.
	tok, err := randomToken()
	if err != nil {
		_ = ac.WritePlain(encodeAck(false, push.SHA256, "internal"))
		return
	}
	copyData := make([]byte, len(push.Data))
	copy(copyData, push.Data)
	buf := &pendingBuffer{
		meta: PendingIncoming{
			Token:        tok,
			FromDeviceID: peer.ID,
			FromDevice:   peer.Name,
			Kind:         push.Kind,
			Size:         len(copyData),
			ExpiresAt:    s.now().Add(PendingTTL),
		},
		payload: Payload{
			Kind:   push.Kind,
			MIME:   push.MIME,
			Data:   copyData,
			SHA256: push.SHA256,
		},
	}
	s.mu.Lock()
	if !s.enabled {
		s.mu.Unlock()
		buf.payload.Zero()
		_ = ac.WritePlain(encodeAck(false, push.SHA256, "disabled"))
		return
	}
	s.clearPendingLocked()
	s.pending = buf
	s.pendingTimer = time.AfterFunc(PendingTTL, func() {
		s.DismissPending(tok)
	})
	if push.Kind == KindImage {
		s.lastActivity = fmt.Sprintf(localize.Text("收到来自 %s 的图片（%s，待复制）"), peer.Name, formatBytes(len(copyData)))
	} else {
		s.lastActivity = fmt.Sprintf(localize.Text("收到来自 %s 的文本（%s，待复制）"), peer.Name, formatBytes(len(copyData)))
	}
	s.mu.Unlock()

	_ = ac.WritePlain(encodeAck(true, push.SHA256, ""))
	s.notify()
}

func (s *Service) PollIncoming(ctx context.Context, afterToken string, wait time.Duration) (PendingIncoming, bool, bool, error) {
	deadline := s.now().Add(wait)
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return PendingIncoming{}, false, false, errors.New("clipboard service closed")
		}
		enabled := s.enabled
		if !enabled {
			s.mu.Unlock()
			return PendingIncoming{}, false, false, nil
		}
		if s.pending != nil && s.now().After(s.pending.meta.ExpiresAt) {
			s.clearPendingLocked()
		}
		if s.pending != nil && s.pending.meta.Token != afterToken {
			meta := s.pending.meta
			s.mu.Unlock()
			return meta, true, true, nil
		}
		ch := s.pollWake
		s.mu.Unlock()

		rem := deadline.Sub(s.now())
		if wait <= 0 || rem <= 0 {
			return PendingIncoming{}, enabled, false, nil
		}
		timer := time.NewTimer(rem)
		select {
		case <-ctx.Done():
			timer.Stop()
			return PendingIncoming{}, enabled, false, ctx.Err()
		case <-ch:
			timer.Stop()
		case <-timer.C:
			return PendingIncoming{}, enabled, false, nil
		}
	}
}

func (s *Service) PeekPending(token string) (Payload, bool) {
	return s.readPending(token, false)
}

func (s *Service) ConsumePending(token string) (Payload, bool) {
	return s.readPending(token, true)
}

func (s *Service) readPending(token string, consume bool) (Payload, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending != nil && s.now().After(s.pending.meta.ExpiresAt) {
		s.clearPendingLocked()
		return Payload{}, false
	}
	if s.pending == nil || s.pending.meta.Token != token {
		return Payload{}, false
	}
	out := Payload{
		Kind:   s.pending.payload.Kind,
		MIME:   s.pending.payload.MIME,
		Data:   append([]byte(nil), s.pending.payload.Data...),
		SHA256: s.pending.payload.SHA256,
	}
	if consume {
		s.clearPendingLocked()
	}
	return out, true
}

func (s *Service) DismissPending(token string) {
	s.mu.Lock()
	if s.pending != nil && (token == "" || s.pending.meta.Token == token) {
		s.clearPendingLocked()
	}
	s.mu.Unlock()
	s.notify()
}

func (s *Service) clearPendingLocked() {
	if s.pendingTimer != nil {
		s.pendingTimer.Stop()
		s.pendingTimer = nil
	}
	if s.pending != nil {
		s.pending.payload.Zero()
		s.pending = nil
	}
}

func (s *Service) recordEcho(sum [32]byte) {
	s.mu.Lock()
	s.lastAppliedHash = sum
	s.lastAppliedAt = s.now()
	s.mu.Unlock()
}

func (s *Service) isEcho(sum [32]byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastAppliedAt.IsZero() {
		return false
	}
	if s.now().Sub(s.lastAppliedAt) > AntiEchoWindow {
		return false
	}
	return s.lastAppliedHash == sum
}

func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.watchCancel
	s.watchCancel = nil
	s.clearPendingLocked()
	s.lastActivity = ""
	clear(s.lastAppliedHash[:])
	if s.pollWake != nil {
		close(s.pollWake)
		s.pollWake = nil
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if s.transport != nil {
		_ = s.transport.SetClipboardAccess(context.Background(), false)
	}
}

func randomToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func formatBytes(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

type noopSystem struct{}

func (noopSystem) SupportsAutoWatch() bool             { return false }
func (noopSystem) Watch(context.Context, func())       {}
func (noopSystem) Read() (Payload, error)              { return Payload{}, ErrUnsupported }
func (noopSystem) Write(Payload) error                 { return ErrUnsupported }
