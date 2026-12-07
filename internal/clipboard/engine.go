package clipboard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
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
	seq     uint64
}

type localFileOffer struct {
	id          string
	path        string
	name        string
	mime        string
	size        int64
	fingerprint [32]byte
	expiresAt   time.Time
	ownedTemp   bool
	timer       *time.Timer
	active      int
	removed     bool
}

type pendingFileOffer struct {
	meta          PendingIncoming
	offerID       string
	stagedPath    string
	timer         *time.Timer
	seq           uint64
	bgWG          sync.WaitGroup
	materialized  bool
	materializing bool
	saving        bool
}

type Service struct {
	mu           sync.Mutex
	opMu         sync.Mutex
	fetchMu      sync.Mutex
	dir          string
	downloadsDir string
	transport    Transport
	sys          SystemClipboard
	wake         func()
	now          func() time.Time
	logFn        func(string, ...any)
	id           *identity
	enabled      bool
	autoSend     bool
	meshRunning  bool
	peers        []TrustedPeer

	lastAppliedHash [32]byte
	lastAppliedAt   time.Time
	lastActivity    string
	initErr         string

	nextSeq         uint64
	tokenSeq        map[string]uint64
	pending         *pendingBuffer
	pendingTimer    *time.Timer
	localOffers     map[string]*localFileOffer
	pendingFile     *pendingFileOffer
	transferCancel  context.CancelFunc
	autoStageCancel context.CancelFunc
	fileProgress    FileProgress
	pollWake        chan struct{}

	bgWG        sync.WaitGroup
	bgStop      bool
	watchCancel context.CancelFunc
	closed      bool
}

func New(dir string, transport Transport, sys SystemClipboard, wake func()) *Service {
	if sys == nil {
		sys = noopSystem{}
	}
	s := &Service{
		dir:         dir,
		transport:   transport,
		sys:         sys,
		wake:        wake,
		now:         time.Now,
		tokenSeq:    make(map[string]uint64),
		localOffers: make(map[string]*localFileOffer),
		pollWake:    make(chan struct{}),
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

	if dir != "" {
		_ = os.RemoveAll(filepath.Join(dir, "clip-stage"))
		_ = os.RemoveAll(filepath.Join(dir, "clip-offer"))
	}
	if transport != nil {
		transport.SetClipboardCallbacks(s.handleInboundConn, s.onPeerRevoked)
	}
	return s
}

// startBackgroundLocked must be called with s.mu held. It refuses new work once
// Close has begun, so bgWG.Add can never race with the WaitGroup Wait in Close.
func (s *Service) startBackgroundLocked(entry *pendingFileOffer) bool {
	if s.bgStop {
		return false
	}
	s.bgWG.Add(1)
	if entry != nil {
		entry.bgWG.Add(1)
	}
	return true
}

func (s *Service) logf(format string, args ...any) {
	if s.logFn != nil {
		s.logFn(format, args...)
		return
	}
	log.Printf("clipboard: "+format, args...)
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
	var pendingFileCopy *PendingIncoming
	if s.pendingFile != nil && !s.now().After(s.pendingFile.meta.ExpiresAt) {
		cp := s.pendingFile.meta
		cp.Ready = s.pendingFile.materialized || s.pendingFile.stagedPath != ""
		pendingFileCopy = &cp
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
		PendingFile:     pendingFileCopy,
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
		s.clearLocalOfferLocked()
		detached := s.detachPendingFileLocked()
		s.fileProgress = FileProgress{}
		s.lastActivity = ""
		clear(s.lastAppliedHash[:])
		s.lastAppliedAt = time.Time{}
		s.mu.Unlock()
		if detached != nil {
			s.finishDetachPendingFile(detached, true)
		} else if dfc, ok := s.sys.(DeferredFileClipboard); ok {
			dfc.ClearDeferredFile()
		}
	} else {
		s.mu.Unlock()
	}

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
	var detached *detachedPendingFile
	s.mu.Lock()
	if s.pending != nil && (deviceID == "" || s.pending.meta.FromDeviceID == deviceID) {
		s.clearPendingLocked()
	}
	if s.pendingFile != nil && (deviceID == "" || s.pendingFile.meta.FromDeviceID == deviceID) {
		detached = s.detachPendingFileLocked()
	}
	s.mu.Unlock()
	s.finishDetachPendingFile(detached, true)
	s.notify()
}

func (s *Service) syncWatcher() {
	s.mu.Lock()
	cancel := s.syncWatcherLocked()
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) syncWatcherLocked() context.CancelFunc {
	want := s.enabled && s.meshRunning && s.sys.SupportsAutoWatch() && !s.closed
	if want && s.watchCancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.watchCancel = cancel
		go s.sys.Watch(ctx, func() {
			s.mu.Lock()
			autoSend := s.enabled && s.autoSend && !s.closed
			s.mu.Unlock()
			if !autoSend {
				return
			}
			sendCtx, sendCancel := context.WithTimeout(ctx, 60*time.Second)
			defer sendCancel()
			_ = s.SendFromSystem(sendCtx, true)
		})
		return nil
	}
	if !want && s.watchCancel != nil {
		cancel := s.watchCancel
		s.watchCancel = nil
		return cancel
	}
	return nil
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
	if p.Kind == KindFile {
		if fromWatch && s.isEcho(p.SHA256) {
			return nil
		}
		return s.OfferFile(ctx, p.FilePath, p.FileName, p.MIME, false)
	}
	if fromWatch && s.isEcho(p.SHA256) {
		return nil
	}
	return s.SendPayload(ctx, p)
}

func (s *Service) resolveSendTargets() (*identity, string, []string, error) {
	self, meshPeers, running, blocked := s.transport.ClipboardPeers()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meshRunning = running
	if !s.enabled {
		return nil, "", nil, errors.New(localize.Text("请先开启共享剪贴板"))
	}
	if !running || self.ID == "" {
		return nil, "", nil, errors.New(localize.Text("请先连接内置组网"))
	}
	id, err := s.ensureIdentityLocked()
	if err != nil {
		return nil, "", nil, err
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
	if len(targets) == 0 {
		return nil, "", nil, errors.New(localize.Text("没有可发送的在线组网设备"))
	}
	return id, self.ID, targets, nil
}

// OfferFile registers a local file and broadcasts a lightweight encrypted
// metadata offer to online peers. Actual file bytes are transferred on demand
// only when a peer saves or pastes the file.
func (s *Service) OfferFile(ctx context.Context, path, displayName, mimeType string, ownedTemp bool) error {
	cleanupOwned := func() {
		if ownedTemp && path != "" {
			_ = os.Remove(path)
		}
	}
	info, err := validateLocalFile(path)
	if err != nil {
		cleanupOwned()
		return err
	}
	if displayName == "" {
		displayName = filepath.Base(path)
	}
	safeName := sanitizeFileName(displayName)
	if mimeType == "" {
		mimeType = detectFileMIME(safeName)
	}
	size := info.Size()
	fp := offerFingerprint(path, size, info.ModTime())

	id, selfID, targets, err := s.resolveSendTargets()
	if err != nil {
		cleanupOwned()
		return err
	}

	offerID, err := randomToken()
	if err != nil {
		cleanupOwned()
		return err
	}
	snapshotPath, snapshotOwned, snapshotErr := stageOutgoingFile(path, offerID, mimeType, size)
	if snapshotErr != nil {
		cleanupOwned()
		return snapshotErr
	}
	cleanupSnapshot := func() {
		if snapshotOwned && snapshotPath != "" {
			_ = os.Remove(snapshotPath)
			_ = os.Remove(filepath.Dir(snapshotPath))
		}
	}
	if ownedTemp && snapshotOwned {
		// The caller handed us a disposable clipboard image. The private
		// snapshot now owns the bytes, so remove the original immediately.
		_ = os.Remove(path)
	}
	expiresAt := s.now().Add(FileOfferTTL)
	offer := &localFileOffer{
		id:          offerID,
		path:        snapshotPath,
		name:        safeName,
		mime:        mimeType,
		size:        size,
		fingerprint: fp,
		expiresAt:   expiresAt,
		ownedTemp:   ownedTemp || snapshotOwned,
	}

	s.mu.Lock()
	if !s.enabled {
		s.mu.Unlock()
		cleanupSnapshot()
		cleanupOwned()
		return errors.New(localize.Text("请先开启共享剪贴板"))
	}
	if s.localOffers == nil {
		s.localOffers = make(map[string]*localFileOffer)
	}
	s.pruneLocalOffersLocked()
	s.localOffers[offer.id] = offer
	offer.timer = time.AfterFunc(FileOfferTTL, func() {
		s.mu.Lock()
		if s.localOffers[offer.id] == offer {
			delete(s.localOffers, offer.id)
			offer.removed = true
			if offer.active == 0 {
				s.removeLocalOfferFilesLocked(offer)
			}
		}
		s.mu.Unlock()
	})
	s.mu.Unlock()

	msg := fileOfferMsg{
		OfferID:   offerID,
		FileName:  safeName,
		MIME:      mimeType,
		Size:      size,
		ExpiresAt: expiresAt.UnixMilli(),
	}

	var sent atomic.Int32
	var wg sync.WaitGroup
	for _, targetID := range targets {
		wg.Add(1)
		go func(idTarget string) {
			defer wg.Done()
			if s.pushFileOfferToPeer(ctx, id, selfID, idTarget, msg) == nil {
				sent.Add(1)
			}
		}(targetID)
	}
	wg.Wait()

	if sent.Load() == 0 {
		s.mu.Lock()
		if s.localOffers[offer.id] == offer && offer.active == 0 {
			delete(s.localOffers, offer.id)
			offer.removed = true
			s.removeLocalOfferFilesLocked(offer)
		}
		s.mu.Unlock()
		if offer.removed {
			cleanupOwned()
		}
		return errors.New(localize.Text("没有其他已开启共享剪贴板的在线 Gopurr 设备"))
	}

	s.mu.Lock()
	s.lastActivity = fmt.Sprintf(localize.Text("已共享文件 %s（%s，等待接收端粘贴）"), safeName, formatBytes64(size))
	s.mu.Unlock()
	s.notify()
	return nil
}

func (s *Service) pushFileOfferToPeer(ctx context.Context, id *identity, selfID, targetID string, msg fileOfferMsg) error {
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
	raw, err := encodeFileOffer(msg)
	if err != nil {
		return err
	}
	if err := ac.WritePlain(raw); err != nil {
		return err
	}
	ackRaw, err := ac.ReadPlain()
	if err != nil {
		return err
	}
	defer clear(ackRaw)
	msgType, _, ackOK, _, ackReason, err := decodeMessage(ackRaw)
	if err != nil || msgType != msgClipAck {
		return errors.New(localize.Text("对端剪贴板确认无效"))
	}
	if !ackOK {
		return errors.New(ackReason)
	}
	return nil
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

	id, selfID, targets, err := s.resolveSendTargets()
	if err != nil {
		return err
	}

	var sent atomic.Int32
	var wg sync.WaitGroup
	for _, targetID := range targets {
		wg.Add(1)
		go func(idTarget string) {
			defer wg.Done()
			if s.pushToPeer(ctx, id, selfID, idTarget, p) == nil {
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
	firstRaw, err := ac.ReadPlain()
	if err != nil || len(firstRaw) == 0 {
		return
	}
	switch firstRaw[0] {
	case msgFileOffer:
		s.handleInboundFileOffer(peer, ac, firstRaw)
		return
	case msgFilePull:
		s.handleInboundFilePull(peer, conn, ac, firstRaw)
		return
	}
	push, err := readPushStreamWithFirst(ac, firstRaw)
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
			Size:         int64(len(copyData)),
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
	s.nextSeq++
	buf.seq = s.nextSeq
	s.recordTokenSeqLocked(tok, buf.seq)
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

func (s *Service) handleInboundFileOffer(peer mesh.Device, ac *AEADConn, raw []byte) {
	offer, err := decodeFileOffer(raw)
	clear(raw)
	if err != nil || offer.OfferID == "" || offer.Size <= 0 || offer.Size > MaxFileBytes {
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "invalid_offer"))
		return
	}
	safeName := sanitizeFileName(offer.FileName)
	mimeType := offer.MIME
	if mimeType == "" {
		mimeType = detectFileMIME(safeName)
	}
	tok, err := randomToken()
	if err != nil {
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "internal"))
		return
	}
	expiresAt := s.now().Add(FileOfferTTL)
	if offer.ExpiresAt > 0 {
		remoteExp := time.UnixMilli(offer.ExpiresAt)
		if remoteExp.Before(expiresAt) && remoteExp.After(s.now()) {
			expiresAt = remoteExp
		}
	}

	meta := PendingIncoming{
		Token:        tok,
		FromDeviceID: peer.ID,
		FromDevice:   peer.Name,
		Kind:         KindFile,
		Size:         offer.Size,
		FileName:     safeName,
		MIME:         mimeType,
		ExpiresAt:    expiresAt,
	}
	entry := &pendingFileOffer{
		meta:    meta,
		offerID: offer.OfferID,
	}

	s.mu.Lock()
	_, allowRecv := s.peerPermissionsLocked(peer.ID)
	if !s.enabled || s.closed {
		s.mu.Unlock()
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "disabled"))
		return
	}
	if !allowRecv {
		s.mu.Unlock()
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "receive_denied"))
		return
	}
	detached := s.detachPendingFileLocked()
	s.fileProgress = FileProgress{}
	s.nextSeq++
	entry.seq = s.nextSeq
	s.recordTokenSeqLocked(tok, entry.seq)
	ttl := expiresAt.Sub(s.now())
	if ttl <= 0 {
		ttl = time.Second
	}
	entry.timer = time.AfterFunc(ttl, func() {
		s.DismissPending(tok)
	})
	stageCtx, stageCancel := context.WithCancel(context.Background())
	s.autoStageCancel = stageCancel
	s.pendingFile = entry
	s.lastActivity = fmt.Sprintf(localize.Text("收到来自 %s 的文件 %s（%s，待保存）"), peer.Name, safeName, formatBytes64(offer.Size))
	s.mu.Unlock()

	s.finishDetachPendingFile(detached, false)
	_ = ac.WritePlain(encodeAck(true, [32]byte{}, ""))

	if s.sys.SupportsAutoWatch() {
		// Publish a promise so an early paste cannot leak the previous clipboard
		// contents. Its fulfillment only reads the already-staged path: paste
		// targets such as WeCom resolve the promise synchronously on their UI
		// thread, so network I/O there would beachball the target app.
		if dfc, ok := s.sys.(DeferredFileClipboard); ok {
			if err := dfc.WriteDeferredFile(meta, func(context.Context) (string, error) {
				return s.readyStagedPath(entry)
			}); err != nil {
				s.logf("deferred file clipboard write failed for %q: %v", safeName, err)
			}
		}

		s.mu.Lock()
		shouldStage := !s.closed && s.enabled && s.pendingFile == entry && !entry.saving && stageCtx.Err() == nil
		if shouldStage {
			shouldStage = s.startBackgroundLocked(entry)
		}
		s.mu.Unlock()
		if shouldStage {
			go func() {
				defer entry.bgWG.Done()
				defer s.bgWG.Done()
				p, _, mime, sz, fetchErr := s.FetchPendingFile(stageCtx, tok)
				if fetchErr != nil && stageCtx.Err() == nil {
					// A short mesh/Link transition or a sender-side temp-file
					// replacement can close the stream once. Retry the same
					// offer before surfacing a failure to the user.
					time.Sleep(400 * time.Millisecond)
					p, _, mime, sz, fetchErr = s.FetchPendingFile(stageCtx, tok)
				}
				if fetchErr != nil {
					if stageCtx.Err() == nil {
						s.logf("receive file %q failed: %v", safeName, fetchErr)
						if dfc, ok := s.sys.(DeferredFileClipboard); ok {
							dfc.ClearDeferredFile()
						}
						s.mu.Lock()
						if s.pendingFile == entry {
							s.lastActivity = fmt.Sprintf(localize.Text("接收文件 %s 失败：%s"), safeName, fetchErr.Error())
						}
						s.mu.Unlock()
						s.notify()
					}
					return
				}
				s.materializeStagedFile(stageCtx, entry, p, safeName, mime, sz)
			}()
		} else if dfc, ok := s.sys.(DeferredFileClipboard); ok {
			dfc.ClearDeferredFile()
		}
	}
	s.notify()
}

var errFileNotReady = errors.New("file is still being received")

func (s *Service) readyStagedPath(entry *pendingFileOffer) (string, error) {
	s.mu.Lock()
	if s.closed || s.pendingFile != entry || entry.stagedPath == "" {
		s.mu.Unlock()
		return "", errFileNotReady
	}
	path := entry.stagedPath
	s.mu.Unlock()
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", errFileNotReady
	}
	return path, nil
}

func (s *Service) materializeStagedFile(ctx context.Context, entry *pendingFileOffer, stagePath, safeName, mimeType string, size int64) {
	if ctx.Err() != nil || stagePath == "" {
		return
	}
	st, err := os.Lstat(stagePath)
	if err != nil {
		return
	}
	fp := offerFingerprint(stagePath, st.Size(), st.ModTime())
	if mimeType == "" {
		mimeType = detectFileMIME(stagePath)
	}
	if size <= 0 {
		size = st.Size()
	}

	s.mu.Lock()
	if ctx.Err() != nil || s.closed || !s.enabled || s.pendingFile != entry || entry.saving || entry.materializing || entry.materialized || s.now().After(entry.meta.ExpiresAt) {
		s.mu.Unlock()
		return
	}
	entry.materializing = true
	s.lastAppliedHash = fp
	s.lastAppliedAt = s.now()
	s.mu.Unlock()

	if dfc, ok := s.sys.(DeferredFileClipboard); ok {
		dfc.ClearDeferredFile()
	}
	if writeErr := s.sys.Write(Payload{
		Kind:     KindFile,
		MIME:     mimeType,
		FilePath: stagePath,
		FileName: safeName,
		FileSize: size,
		SHA256:   fp,
	}); writeErr != nil {
		s.logf("write staged file %q to clipboard failed: %v", safeName, writeErr)
		s.mu.Lock()
		if s.pendingFile == entry {
			entry.materializing = false
		}
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	if s.pendingFile == entry {
		entry.materializing = false
		entry.materialized = true
	}
	s.mu.Unlock()
	s.notify()
}

func (s *Service) handleInboundFilePull(peer mesh.Device, conn net.Conn, ac *AEADConn, raw []byte) {
	pull, err := decodeFilePull(raw)
	clear(raw)
	if err != nil || pull.OfferID == "" {
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "invalid_pull"))
		return
	}

	s.mu.Lock()
	enabled := s.enabled
	allowSend, _ := s.peerPermissionsLocked(peer.ID)
	offer := s.localOffers[pull.OfferID]
	var filePath, fileName, mimeType string
	var expired bool
	var tracked bool
	if offer != nil {
		if s.now().After(offer.expiresAt) {
			delete(s.localOffers, offer.id)
			offer.removed = true
			if offer.active == 0 {
				s.removeLocalOfferFilesLocked(offer)
			}
			expired = true
		} else if enabled && allowSend {
			filePath = offer.path
			fileName = offer.name
			mimeType = offer.mime
			offer.active++
			tracked = true
		}
	}
	s.mu.Unlock()

	if !enabled {
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "disabled"))
		return
	}
	if !allowSend {
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "send_denied"))
		return
	}
	if expired || offer == nil || !tracked {
		_ = ac.WritePlain(encodeAck(false, [32]byte{}, "expired"))
		return
	}
	defer func() {
		s.mu.Lock()
		offer.active--
		if offer.removed && offer.active == 0 {
			s.removeLocalOfferFilesLocked(offer)
		}
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-doneCh:
		}
	}()

	sum, size, err := writeFileStream(ctx, ac, pull.OfferID, filePath, fileName, mimeType, MaxFileBytes)
	if err != nil {
		return
	}
	ackRaw, err := ac.ReadPlain()
	if err != nil {
		return
	}
	defer clear(ackRaw)
	msgType, _, ackOK, ackSum, _, ackErr := decodeMessage(ackRaw)
	if ackErr != nil || msgType != msgClipAck || !ackOK || ackSum != sum {
		return
	}
	s.mu.Lock()
	s.lastActivity = fmt.Sprintf(localize.Text("已向 %s 发送文件 %s（%s）"), peer.Name, fileName, formatBytes64(size))
	s.mu.Unlock()
	s.notify()
}

// FetchPendingFile streams an offered file from the sender on demand into a
// local staging path and caches the staged path until saved, dismissed, or expired.
func (s *Service) FetchPendingFile(ctx context.Context, token string) (localPath, fileName, mimeType string, size int64, err error) {
	s.fetchMu.Lock()
	defer s.fetchMu.Unlock()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", "", "", 0, errors.New("clipboard service closed")
	}
	if s.pendingFile != nil && s.now().After(s.pendingFile.meta.ExpiresAt) {
		detached := s.detachPendingFileLocked()
		// Cleanup waits for bgWG workers; running it here would deadlock when the
		// expired fetch is itself the auto-stage worker (or while it is queued on
		// fetchMu). Schedule it so the worker can observe the detach and exit.
		if detached != nil && s.startBackgroundLocked(nil) {
			go func() {
				defer s.bgWG.Done()
				s.finishDetachPendingFile(detached, true)
			}()
		}
		s.mu.Unlock()
		return "", "", "", 0, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	if s.pendingFile == nil || s.pendingFile.meta.Token != token {
		s.mu.Unlock()
		return "", "", "", 0, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	pf := s.pendingFile
	if pf.stagedPath != "" {
		if st, stErr := os.Stat(pf.stagedPath); stErr == nil && st.Mode().IsRegular() && st.Size() == pf.meta.Size {
			s.mu.Unlock()
			return pf.stagedPath, pf.meta.FileName, pf.meta.MIME, pf.meta.Size, nil
		}
		pf.stagedPath = ""
	}
	fromID := pf.meta.FromDeviceID
	fromName := pf.meta.FromDevice
	offerID := pf.offerID
	safeName := pf.meta.FileName
	mimeType = pf.meta.MIME
	expectedSize := pf.meta.Size
	id, err := s.ensureIdentityLocked()
	if err != nil {
		s.mu.Unlock()
		return "", "", "", 0, err
	}
	self, _, running, blocked := s.transport.ClipboardPeers()
	if !s.enabled || !running || self.ID == "" || slices.Contains(blocked, fromID) {
		s.mu.Unlock()
		return "", "", "", 0, errors.New(localize.Text("组网未连接或目标设备已封禁"))
	}
	fetchCtx, cancel := context.WithCancel(ctx)
	s.transferCancel = cancel
	s.fileProgress = FileProgress{
		Token:    token,
		FileName: safeName,
		Total:    expectedSize,
		Active:   true,
	}
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.transferCancel = nil
		if err != nil {
			s.fileProgress = FileProgress{
				Token:    token,
				FileName: safeName,
				Total:    expectedSize,
				Error:    err.Error(),
			}
		}
		s.mu.Unlock()
	}()

	dialCtx, dialCancel := context.WithTimeout(fetchCtx, dialHandshakeTimeout)
	conn, _, err := s.transport.DialClipboard(dialCtx, fromID)
	dialCancel()
	if err != nil {
		return "", "", "", 0, err
	}
	defer conn.Close()

	doneCh := make(chan struct{})
	defer close(doneCh)
	go func() {
		select {
		case <-fetchCtx.Done():
			_ = conn.Close()
		case <-doneCh:
		}
	}()

	ac, err := HandshakeSyncClient(conn, id, self.ID, fromID, nil, s.now())
	if err != nil {
		return "", "", "", 0, err
	}
	pullRaw, err := encodeFilePull(filePullMsg{OfferID: offerID})
	if err != nil {
		return "", "", "", 0, err
	}
	if err := ac.WritePlain(pullRaw); err != nil {
		return "", "", "", 0, err
	}

	baseStage := filepath.Join(os.TempDir(), "gopurr-clip-stage")
	if s.dir != "" {
		baseStage = filepath.Join(s.dir, "clip-stage")
	}
	stagePath := filepath.Join(baseStage, token, safeName)

	start, actualSum, err := readFileStream(fetchCtx, ac, stagePath, MaxFileBytes, func(received, total int64) {
		s.mu.Lock()
		s.fileProgress = FileProgress{
			Token:    token,
			FileName: safeName,
			Received: received,
			Total:    total,
			Active:   true,
		}
		s.mu.Unlock()
	})
	if err != nil {
		_ = os.Remove(filepath.Dir(stagePath))
		return "", "", "", 0, err
	}
	_ = ac.WritePlain(encodeAck(true, actualSum, ""))

	if st, stErr := os.Lstat(stagePath); stErr == nil {
		s.recordEcho(offerFingerprint(stagePath, st.Size(), st.ModTime()))
	}

	s.mu.Lock()
	if s.pendingFile == nil || s.pendingFile.meta.Token != token {
		s.mu.Unlock()
		_ = os.Remove(stagePath)
		_ = os.Remove(filepath.Dir(stagePath))
		return "", "", "", 0, errors.New(localize.Text("文件分享已被取消或过期"))
	}
	s.pendingFile.stagedPath = stagePath
	s.fileProgress = FileProgress{
		Token:    token,
		FileName: safeName,
		Received: start.Size,
		Total:    start.Size,
		Done:     true,
	}
	s.lastActivity = fmt.Sprintf(localize.Text("已获取来自 %s 的文件 %s（%s）"), fromName, safeName, formatBytes64(start.Size))
	s.mu.Unlock()
	s.notify()
	return stagePath, safeName, mimeType, start.Size, nil
}

// SavePendingFileToDownloads fetches (if not yet staged) and moves the offered
// file into ~/Downloads/Gopurr, returning the final saved path.
func (s *Service) SavePendingFileToDownloads(ctx context.Context, token string) (string, string, int64, error) {
	stagePath, fileName, _, size, err := s.FetchPendingFile(ctx, token)
	if err != nil {
		return "", "", 0, err
	}

	s.mu.Lock()
	pf := s.pendingFile
	if s.closed || pf == nil || pf.meta.Token != token {
		s.mu.Unlock()
		return "", "", 0, errors.New(localize.Text("文件分享已被取消或过期"))
	}
	pf.saving = true
	cancelAuto := s.autoStageCancel
	s.autoStageCancel = nil
	dlDir := s.downloadsDir
	s.mu.Unlock()

	if cancelAuto != nil {
		cancelAuto()
	}
	pf.bgWG.Wait()

	s.mu.Lock()
	stillActive := !s.closed && s.pendingFile == pf
	s.mu.Unlock()
	if !stillActive {
		return "", "", 0, errors.New(localize.Text("文件分享已被取消或过期"))
	}

	if dlDir == "" {
		dlDir, err = defaultDownloadsDir()
		if err != nil {
			return "", "", 0, err
		}
	}
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return "", "", 0, err
	}
	dest := uniqueDestPath(dlDir, fileName)
	if err := os.Rename(stagePath, dest); err != nil {
		if copyErr := copyFileStreaming(stagePath, dest); copyErr != nil {
			return "", "", 0, copyErr
		}
		_ = os.Remove(stagePath)
	}
	_ = os.Remove(filepath.Dir(stagePath))

	s.mu.Lock()
	if s.pendingFile == pf {
		s.pendingFile.stagedPath = ""
		s.clearPendingFileLocked()
	}
	s.lastActivity = fmt.Sprintf(localize.Text("已保存文件到下载：%s（%s）"), filepath.Base(dest), formatBytes64(size))
	s.mu.Unlock()
	if dfc, ok := s.sys.(DeferredFileClipboard); ok {
		dfc.ClearDeferredFile()
	}
	if s.sys.SupportsAutoWatch() {
		if st, stErr := os.Lstat(dest); stErr == nil {
			fp := offerFingerprint(dest, st.Size(), st.ModTime())
			s.recordEcho(fp)
			if writeErr := s.sys.Write(Payload{
				Kind:     KindFile,
				MIME:     detectFileMIME(dest),
				FilePath: dest,
				FileName: filepath.Base(dest),
				FileSize: size,
				SHA256:   fp,
			}); writeErr != nil {
				s.logf("write saved file %q to clipboard failed: %v", filepath.Base(dest), writeErr)
			}
		}
	}
	s.notify()
	return dest, filepath.Base(dest), size, nil
}

func (s *Service) FileTransferProgress() FileProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fileProgress
}

func (s *Service) CancelFileTransfer() {
	s.mu.Lock()
	cancel := s.transferCancel
	s.transferCancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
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
		if s.pendingFile != nil && s.now().After(s.pendingFile.meta.ExpiresAt) {
			expired := s.detachPendingFileLocked()
			s.mu.Unlock()
			s.finishDetachPendingFile(expired, true)
			continue
		}
		minSeq := s.tokenSeq[afterToken]
		var best PendingIncoming
		var bestSeq uint64
		if s.pending != nil && s.pending.meta.Token != afterToken && s.pending.seq > minSeq {
			best = s.pending.meta
			bestSeq = s.pending.seq
		}
		if s.pendingFile != nil && s.pendingFile.meta.Token != afterToken && s.pendingFile.seq > minSeq && s.pendingFile.seq >= bestSeq {
			best = s.pendingFile.meta
			bestSeq = s.pendingFile.seq
		}
		if bestSeq > 0 {
			s.mu.Unlock()
			return best, true, true, nil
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
	var detached *detachedPendingFile
	s.mu.Lock()
	if s.pending != nil && (token == "" || s.pending.meta.Token == token) {
		s.clearPendingLocked()
	}
	if s.pendingFile != nil && (token == "" || s.pendingFile.meta.Token == token) {
		s.fileProgress = FileProgress{}
		detached = s.detachPendingFileLocked()
	}
	s.mu.Unlock()
	s.finishDetachPendingFile(detached, true)
	s.notify()
}

func (s *Service) recordTokenSeqLocked(token string, seq uint64) {
	if s.tokenSeq == nil {
		s.tokenSeq = make(map[string]uint64)
	}
	s.tokenSeq[token] = seq
	if len(s.tokenSeq) > 16 && seq > 16 {
		cutoff := seq - 16
		for k, v := range s.tokenSeq {
			if v < cutoff {
				delete(s.tokenSeq, k)
			}
		}
	}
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

func (s *Service) clearLocalOfferLocked() {
	for id, offer := range s.localOffers {
		if offer.timer != nil {
			offer.timer.Stop()
			offer.timer = nil
		}
		delete(s.localOffers, id)
		offer.removed = true
		if offer.active == 0 {
			s.removeLocalOfferFilesLocked(offer)
		}
	}
}

func (s *Service) removeLocalOfferFilesLocked(offer *localFileOffer) {
	if offer == nil || offer.path == "" {
		return
	}
	if offer.ownedTemp {
		_ = os.Remove(offer.path)
		_ = os.Remove(filepath.Dir(offer.path))
	}
	offer.path = ""
}

func (s *Service) pruneLocalOffersLocked() {
	const maxLocalOffers = 4
	for len(s.localOffers) >= maxLocalOffers {
		var oldest *localFileOffer
		for _, offer := range s.localOffers {
			if offer.active > 0 {
				continue
			}
			if oldest == nil || offer.expiresAt.Before(oldest.expiresAt) {
				oldest = offer
			}
		}
		if oldest == nil {
			return
		}
		if oldest.timer != nil {
			oldest.timer.Stop()
			oldest.timer = nil
		}
		delete(s.localOffers, oldest.id)
		oldest.removed = true
		s.removeLocalOfferFilesLocked(oldest)
	}
}

func stageOutgoingFile(path, offerID, mimeType string, size int64) (string, bool, error) {
	// Clipboard images are handed to us as short-lived app temp files. Snapshot
	// only those small files so a later copy cannot invalidate the transfer.
	if size > 32<<20 || (mimeType != "image/png" && mimeType != "image/jpeg" && mimeType != "image/tiff") {
		return path, false, nil
	}
	info, err := validateLocalFile(path)
	if err != nil {
		return "", false, err
	}
	dir, err := os.MkdirTemp("", "gopurr-clip-offer-"+offerID+"-")
	if err != nil {
		return "", false, err
	}
	dest := filepath.Join(dir, sanitizeFileName(filepath.Base(path)))
	if err := copyFileStreaming(path, dest); err != nil {
		_ = os.RemoveAll(dir)
		return "", false, err
	}
	st, err := os.Stat(dest)
	if err != nil || st.Size() != info.Size() {
		_ = os.RemoveAll(dir)
		return "", false, errors.New("file changed while preparing clipboard offer")
	}
	return dest, true, nil
}

type detachedPendingFile struct {
	pf             *pendingFileOffer
	cancelTransfer context.CancelFunc
	cancelAuto     context.CancelFunc
}

func (s *Service) detachPendingFileLocked() *detachedPendingFile {
	pf := s.pendingFile
	if pf != nil {
		if pf.timer != nil {
			pf.timer.Stop()
			pf.timer = nil
		}
		s.pendingFile = nil
	}
	cancelTransfer := s.transferCancel
	s.transferCancel = nil
	cancelAuto := s.autoStageCancel
	s.autoStageCancel = nil
	if pf == nil && cancelTransfer == nil && cancelAuto == nil {
		return nil
	}
	return &detachedPendingFile{
		pf:             pf,
		cancelTransfer: cancelTransfer,
		cancelAuto:     cancelAuto,
	}
}

func (s *Service) finishDetachPendingFile(d *detachedPendingFile, clearDeferred bool) {
	if d == nil {
		return
	}
	if d.cancelAuto != nil {
		d.cancelAuto()
	}
	if d.cancelTransfer != nil {
		d.cancelTransfer()
	}
	if d.pf != nil {
		d.pf.bgWG.Wait()
	}
	if d.cancelTransfer != nil {
		s.fetchMu.Lock()
		s.fetchMu.Unlock()
	}
	if d.pf != nil && d.pf.stagedPath != "" {
		_ = os.Remove(d.pf.stagedPath)
		_ = os.Remove(filepath.Dir(d.pf.stagedPath))
		d.pf.stagedPath = ""
	}
	if clearDeferred {
		if dfc, ok := s.sys.(DeferredFileClipboard); ok {
			dfc.ClearDeferredFile()
		}
	}
}

func (s *Service) clearPendingFileLocked() {
	if s.pendingFile != nil {
		if s.pendingFile.timer != nil {
			s.pendingFile.timer.Stop()
			s.pendingFile.timer = nil
		}
		if s.pendingFile.stagedPath != "" {
			_ = os.Remove(s.pendingFile.stagedPath)
			_ = os.Remove(filepath.Dir(s.pendingFile.stagedPath))
		}
		s.pendingFile = nil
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
	s.bgStop = true
	cancel := s.watchCancel
	s.watchCancel = nil
	detached := s.detachPendingFileLocked()
	s.clearPendingLocked()
	s.clearLocalOfferLocked()
	s.fileProgress = FileProgress{}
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
	s.finishDetachPendingFile(detached, true)
	s.bgWG.Wait()
	if detached == nil {
		if dfc, ok := s.sys.(DeferredFileClipboard); ok {
			dfc.ClearDeferredFile()
		}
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

func (noopSystem) SupportsAutoWatch() bool       { return false }
func (noopSystem) Watch(context.Context, func()) {}
func (noopSystem) Read() (Payload, error)        { return Payload{}, ErrUnsupported }
func (noopSystem) Write(Payload) error           { return ErrUnsupported }
