package clipboard

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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

const (
	echoRingCap    = 8
	maxLocalOffers = 8
)

type echoRecord struct {
	hash [32]byte
	at   time.Time
}

type peerSeqState struct {
	sessionID string
	seq       uint64
}

type pendingBuffer struct {
	meta    PendingIncoming
	payload Payload
	seq     uint64
}

type localFileOffer struct {
	id        string
	itemID    string
	originSeq uint64
	manifest  FileManifest
	snapDir   string
	expiresAt time.Time
	timer     *time.Timer
	ctx       context.Context
	cancel    context.CancelFunc
	active    int
	removed   bool
}

type pullFlight struct {
	done     chan struct{}
	roots    []string
	manifest FileManifest
	err      error
}

type activeInboundPush struct {
	peerID string
	cancel context.CancelFunc
}

type pendingFileState struct {
	meta     PendingIncoming
	offerID  string
	itemID   string
	manifest FileManifest
	eventSeq uint64
	seq      uint64
	timer    *time.Timer

	flight        *pullFlight
	pullCancel    context.CancelFunc
	stagedCacheID string
	rootPaths     []string
	ready         bool
}

// Service coordinates cross-device E2EE clipboard and file sharing over the
// built-in mesh transport.
//
// Lock discipline (strict DAG):
//   - accessMu: serializes SetEnabled and meshLoop SetClipboardAccess calls.
//   - applyMu:  serializes OS SystemClipboard.Write calls with epoch verification.
//   - mu:       guards in-memory state ONLY; never held across transport.*,
//     sys.*, network, or filesystem I/O.
type Service struct {
	accessMu sync.Mutex
	applyMu  sync.Mutex
	trustMu  sync.Mutex // serializes trust-list read-modify-write (pinning, peer updates)
	mu       sync.Mutex

	dir          string
	downloadsDir string
	transport    Transport
	sys          SystemClipboard
	wake         func()
	now          func() time.Time
	logFn        func(string, ...any)
	logWriter    *clipLogger

	id           *identity
	cache        *stagingCache
	enabled      bool
	autoSend     bool
	meshRunning  bool
	peers        []TrustedPeer
	lastActivity string
	initErr      string

	sessionID      string
	originSeq      uint64
	clipboardEpoch uint64
	globalPurgeGen uint64
	peerPurgeGen   map[string]uint64
	lastPeerSeq    map[string]peerSeqState
	peerRetryAt    map[string]time.Time
	echoRing       []echoRecord
	// pinMismatch marks peers whose presented identity key differed from the
	// pinned key; they stay refused until ResetPeerPin is called locally.
	pinMismatch map[string]bool
	// deliveredHash is the last content hash successfully delivered to each
	// peer, used to re-push missed content when a peer comes back online.
	deliveredHash map[string][32]byte
	// lastLocalHash is the hash of the most recent local clipboard content
	// observed while enabled (via watch or an explicit send). Reconnect
	// re-push only ever sends content matching this hash, never whatever
	// happens to be on the clipboard before enabling.
	lastLocalHash [32]byte
	// knownOnline tracks the previous reconcile's online peer set so a peer
	// coming online can be detected exactly once per transition.
	knownOnline map[string]bool

	nextSeq              uint64
	tokenSeq             map[string]uint64
	pending              *pendingBuffer
	pendingTimer         *time.Timer
	localOffers          map[string]*localFileOffer
	pendingFile          *pendingFileState
	activeInboundCancels map[uint64]activeInboundPush
	fileProgress         FileProgress
	pollWake             chan struct{}

	outWakeCh  chan struct{}
	outCancel  context.CancelFunc
	meshWakeCh chan struct{}

	meshRetryTimer   *time.Timer
	meshRetryAttempt int

	svcCtx      context.Context
	svcCancel   context.CancelFunc
	watchCancel context.CancelFunc
	wg          sync.WaitGroup
	closed      bool
}

func New(dir string, transport Transport, sys SystemClipboard, wake func()) *Service {
	if sys == nil {
		sys = noopSystem{}
	}
	svcCtx, svcCancel := context.WithCancel(context.Background())
	sessID, _ := randomToken()
	s := &Service{
		dir:                  dir,
		transport:            transport,
		sys:                  sys,
		wake:                 wake,
		now:                  time.Now,
		logWriter:            openClipLogger(dir),
		sessionID:            sessID,
		peerPurgeGen:         make(map[string]uint64),
		lastPeerSeq:          make(map[string]peerSeqState),
		peerRetryAt:          make(map[string]time.Time),
		pinMismatch:          make(map[string]bool),
		deliveredHash:        make(map[string][32]byte),
		knownOnline:          make(map[string]bool),
		tokenSeq:             make(map[string]uint64),
		localOffers:          make(map[string]*localFileOffer),
		activeInboundCancels: make(map[uint64]activeInboundPush),
		pollWake:             make(chan struct{}),
		outWakeCh:            make(chan struct{}, 1),
		meshWakeCh:           make(chan struct{}, 1),
		svcCtx:               svcCtx,
		svcCancel:            svcCancel,
	}
	s.cache = newStagingCache(dir, s.now)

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

	s.mu.Lock()
	s.startTaskLocked(s.meshLoop)
	s.startTaskLocked(s.outboundLoop)
	s.mu.Unlock()

	s.logf("service started: dir=%t watch=%v enabled=%v autoSend=%v initErr=%q", dir != "", sys.SupportsAutoWatch(), s.enabled, s.autoSend, s.initErr)
	return s
}

// startTaskLocked must be called with s.mu held. It refuses to spawn once Close
// has started so wg.Add never races with wg.Wait in Close.
func (s *Service) startTaskLocked(fn func()) bool {
	if s.closed {
		return false
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn()
	}()
	return true
}

func (s *Service) logf(format string, args ...any) {
	if s.logFn != nil {
		s.logFn(format, args...)
		return
	}
	s.logWriter.Logf(s.now, format, args...)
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

var errPinMismatch = errors.New("peer identity key does not match pinned key")

// peerPubLocked returns the pinned Ed25519 public key for a peer, or nil when
// the peer has not been pinned yet. Caller must hold s.mu.
func (s *Service) peerPubLocked(deviceID string) ed25519.PublicKey {
	for _, p := range s.peers {
		if p.DeviceID == deviceID && len(p.PublicKey) == ed25519.PublicKeySize {
			return append(ed25519.PublicKey(nil), p.PublicKey...)
		}
	}
	return nil
}

func (s *Service) expectedPeerPub(deviceID string) ed25519.PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peerPubLocked(deviceID)
}

// rememberPeerPub pins a peer's identity key on first successful handshake
// (TOFU) and rejects any later key that differs from the pinned one.
func (s *Service) rememberPeerPub(deviceID string, pub []byte) error {
	if deviceID == "" || len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid peer identity key")
	}
	s.trustMu.Lock()
	defer s.trustMu.Unlock()

	s.mu.Lock()
	idx := slices.IndexFunc(s.peers, func(p TrustedPeer) bool { return p.DeviceID == deviceID })
	if idx >= 0 && len(s.peers[idx].PublicKey) == ed25519.PublicKeySize {
		if string(s.peers[idx].PublicKey) == string(pub) {
			delete(s.pinMismatch, deviceID)
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		return errPinMismatch
	}
	next := slices.Clone(s.peers)
	if idx >= 0 {
		next[idx].PublicKey = append([]byte(nil), pub...)
		if next[idx].PairedAt.IsZero() {
			next[idx].PairedAt = s.now()
		}
	} else {
		next = append(next, TrustedPeer{
			DeviceID:     deviceID,
			PublicKey:    append([]byte(nil), pub...),
			AllowSend:    true,
			AllowReceive: true,
			PairedAt:     s.now(),
		})
	}
	s.mu.Unlock()

	if err := saveTrust(s.dir, next); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// trustMu serializes writers, so s.peers can only have changed through a
	// path that also holds trustMu; re-check defensively before assigning.
	cur := slices.IndexFunc(s.peers, func(p TrustedPeer) bool { return p.DeviceID == deviceID })
	if cur >= 0 && len(s.peers[cur].PublicKey) == ed25519.PublicKeySize && string(s.peers[cur].PublicKey) != string(pub) {
		return errPinMismatch
	}
	s.peers = next
	if s.pinMismatch == nil {
		s.pinMismatch = map[string]bool{}
	}
	delete(s.pinMismatch, deviceID)
	return nil
}

func (s *Service) notePinMismatch(deviceID string, presented []byte) {
	if deviceID == "" || len(presented) != ed25519.PublicKeySize {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pinned := s.peerPubLocked(deviceID)
	if pinned != nil && string(pinned) != string(presented) {
		if s.pinMismatch == nil {
			s.pinMismatch = map[string]bool{}
		}
		s.pinMismatch[deviceID] = true
	}
}

func (s *Service) clearPinMismatch(deviceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pinMismatch, deviceID)
}

// ResetPeerPin clears a peer's pinned identity key (e.g. after that device
// was reinstalled and generated a new identity). The next successful
// handshake pins the new key. Direction preferences are preserved.
func (s *Service) ResetPeerPin(deviceID string) error {
	if deviceID == "" {
		return errors.New("deviceId is required")
	}
	s.trustMu.Lock()
	defer s.trustMu.Unlock()

	s.mu.Lock()
	next := slices.Clone(s.peers)
	idx := slices.IndexFunc(next, func(p TrustedPeer) bool { return p.DeviceID == deviceID })
	if idx >= 0 {
		next[idx].PublicKey = nil
		next[idx].PairedAt = time.Time{}
	}
	s.mu.Unlock()

	if err := saveTrust(s.dir, next); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers = next
	delete(s.pinMismatch, deviceID)
	if s.deliveredHash != nil {
		delete(s.deliveredHash, deviceID)
	}
	return nil
}

func (s *Service) noteDelivered(peerID string, h [32]byte) {
	if peerID == "" || h == ([32]byte{}) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deliveredHash == nil {
		s.deliveredHash = map[string][32]byte{}
	}
	s.deliveredHash[peerID] = h
}

func (s *Service) noteLocalHash(h [32]byte) {
	if h == ([32]byte{}) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastLocalHash = h
}

func (s *Service) deliveredHashFor(peerID string) [32]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deliveredHash[peerID]
}

func (s *Service) nextOriginSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.originSeq++
	return s.originSeq
}

// acceptPeerOriginSeqLocked enforces monotonic ordering within a peer's running
// session while resetting cleanly if the peer restarted with a new sessionID.
func (s *Service) acceptPeerOriginSeqLocked(peerID, peerSessionID string, seq uint64) bool {
	if seq == 0 {
		return true
	}
	prev, ok := s.lastPeerSeq[peerID]
	if ok && prev.sessionID == peerSessionID && seq < prev.seq {
		return false
	}
	if !ok || prev.sessionID != peerSessionID || seq > prev.seq {
		s.lastPeerSeq[peerID] = peerSeqState{sessionID: peerSessionID, seq: seq}
	}
	return true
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
			Fingerprint:  KeyFingerprint(s.peerPubLocked(mp.ID)),
			PinMismatch:  s.pinMismatch[mp.ID],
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
	if s.pendingFile != nil && (s.pendingFile.ready || !s.now().After(s.pendingFile.meta.ExpiresAt)) {
		cp := s.pendingFile.meta
		cp.Ready = s.pendingFile.ready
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

// OnMeshStateChanged schedules serialized reconciliation of mesh running state,
// clipboard transport access, and OS clipboard watching. Safe to call
// concurrently from multiple goroutines or after a reconnect where running
// transitioned back to true without an intermediate false callback.
func (s *Service) OnMeshStateChanged(_ bool) {
	select {
	case s.meshWakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) meshLoop() {
	for {
		select {
		case <-s.svcCtx.Done():
			return
		case <-s.meshWakeCh:
			s.reconcileMeshState()
		}
	}
}

func (s *Service) stopMeshRetryLocked(reset bool) {
	if s.meshRetryTimer != nil {
		s.meshRetryTimer.Stop()
		s.meshRetryTimer = nil
	}
	if reset {
		s.meshRetryAttempt = 0
	}
}

func (s *Service) reconcileMeshState() {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()

	var self mesh.Device
	var meshPeers []mesh.Device
	var blocked []string
	var running bool
	if s.transport != nil {
		self, meshPeers, running, blocked = s.transport.ClipboardPeers()
	}
	s.mu.Lock()
	if s.closed {
		s.stopMeshRetryLocked(true)
		s.mu.Unlock()
		return
	}
	s.meshRunning = running
	enabled := s.enabled
	if enabled && s.id == nil {
		_, _ = s.ensureIdentityLocked()
	}
	if !enabled || !running {
		s.stopMeshRetryLocked(true)
	}
	if !running {
		s.knownOnline = map[string]bool{}
	}
	s.mu.Unlock()

	if enabled && running && s.transport != nil {
		ctx, cancel := context.WithTimeout(s.svcCtx, 5*time.Second)
		err := s.transport.SetClipboardAccess(ctx, true)
		cancel()
		if err != nil {
			s.logf("mesh reconcile: running=%v enabled=%v accessErr=%v", running, enabled, err)
			var (
				attempt   int
				scheduled bool
			)
			s.mu.Lock()
			if !s.closed && s.enabled && s.meshRunning && s.meshRetryAttempt < 3 {
				attempt = s.meshRetryAttempt
				delay := time.Second << attempt
				s.meshRetryAttempt = attempt + 1
				if s.meshRetryTimer != nil {
					s.meshRetryTimer.Stop()
				}
				s.meshRetryTimer = time.AfterFunc(delay, func() {
					if s.svcCtx.Err() == nil {
						s.OnMeshStateChanged(true)
					}
				})
				scheduled = true
			}
			s.mu.Unlock()
			if scheduled {
				s.logf("mesh reconcile: scheduled retry attempt=%d", attempt+1)
			}
		} else {
			s.logf("mesh reconcile: running=%v enabled=%v access=ok", running, enabled)
			s.mu.Lock()
			s.stopMeshRetryLocked(true)
			s.mu.Unlock()
			// A peer that just came online may have missed the last local
			// copy; schedule a targeted re-push of that content only.
			newly := s.updateKnownOnlineLocked(self, meshPeers, blocked)
			if len(newly) > 0 {
				s.mu.Lock()
				autoSend := s.autoSend
				s.mu.Unlock()
				if autoSend {
					s.mu.Lock()
					s.startTaskLocked(func() { s.repushCurrentToPeers(newly) })
					s.mu.Unlock()
				}
			}
		}
	} else {
		s.logf("mesh reconcile: running=%v enabled=%v", running, enabled)
		if running {
			// Track transitions even while disabled so enabling later does
			// not replay stale "newly online" events.
			s.updateKnownOnlineLocked(self, meshPeers, blocked)
		}
	}
	s.syncWatcher()
	s.notify()
}

// updateKnownOnlineLocked reconciles s.knownOnline with the current peer set
// and returns peers that transitioned to online since the last reconcile and
// are eligible to receive from us. Caller must NOT hold s.mu.
func (s *Service) updateKnownOnlineLocked(self mesh.Device, peers []mesh.Device, blocked []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.knownOnline == nil {
		s.knownOnline = map[string]bool{}
	}
	current := make(map[string]bool, len(peers))
	var newly []string
	for _, mp := range peers {
		if mp.ID == "" || mp.ID == self.ID || !mp.Online {
			continue
		}
		current[mp.ID] = true
		if slices.Contains(blocked, mp.ID) {
			continue
		}
		allowSend, _ := s.peerPermissionsLocked(mp.ID)
		if allowSend && !s.knownOnline[mp.ID] {
			newly = append(newly, mp.ID)
		}
	}
	s.knownOnline = current
	return newly
}

// repushCurrentToPeers re-sends the most recent locally observed clipboard
// content (lastLocalHash) to peers that just came online and have not yet
// received that exact content. It never sends clipboard content that was
// merely sitting on the clipboard before sharing was enabled.
func (s *Service) repushCurrentToPeers(targets []string) {
	if len(targets) == 0 || !s.sys.SupportsAutoWatch() {
		return
	}
	s.mu.Lock()
	if s.closed || !s.enabled || !s.autoSend {
		s.mu.Unlock()
		return
	}
	hash := s.lastLocalHash
	s.mu.Unlock()
	if hash == ([32]byte{}) {
		return
	}
	ctx, cancel := context.WithTimeout(s.svcCtx, 30*time.Second)
	defer cancel()
	for _, target := range targets {
		if s.deliveredHashFor(target) == hash {
			continue
		}
		if err := s.sendFromSystem(ctx, true, target, hash); err != nil {
			s.logf("repush to peer=%s failed: %v", target, err)
		}
	}
}

func (s *Service) SetEnabled(ctx context.Context, enabled bool, autoSend *bool) error {
	s.accessMu.Lock()
	defer s.accessMu.Unlock()

	opCtx, opCancel := context.WithCancel(ctx)
	defer opCancel()
	stopSvc := context.AfterFunc(s.svcCtx, opCancel)
	defer stopSvc()

	var running bool
	if s.transport != nil {
		_, _, running, _ = s.transport.ClipboardPeers()
	}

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
	s.meshRunning = running
	s.mu.Unlock()

	if enabled && running && s.transport != nil {
		if err := s.transport.SetClipboardAccess(opCtx, true); err != nil {
			s.logf("SetEnabled(%v, autoSend=%v) access error: %v", enabled, nextAuto, err)
			return err
		}
	}
	if !enabled && s.transport != nil {
		_ = s.transport.SetClipboardAccess(opCtx, false)
	}

	if err := saveConfig(s.dir, configDisk{Version: 1, Enabled: enabled, AutoSend: nextAuto}); err != nil {
		s.logf("SetEnabled(%v, autoSend=%v) saveConfig error: %v", enabled, nextAuto, err)
		if enabled && s.transport != nil {
			_ = s.transport.SetClipboardAccess(context.Background(), false)
		}
		return err
	}

	var snapsToRemove []string
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		if enabled && s.transport != nil {
			_ = s.transport.SetClipboardAccess(context.Background(), false)
		}
		return errors.New("clipboard service closed")
	}
	s.stopMeshRetryLocked(true)
	s.enabled = enabled
	s.autoSend = nextAuto
	s.initErr = ""
	if !enabled {
		s.globalPurgeGen++
		s.cancelOutboundLocked()
		s.cancelActivePullLocked()
		s.clearPendingLocked()
		snapsToRemove = s.clearLocalOffersLocked()
		s.clearPendingFileSlotLocked(false)
		s.fileProgress = FileProgress{}
		s.lastActivity = ""
		s.echoRing = nil
		s.deliveredHash = map[string][32]byte{}
		s.lastLocalHash = [32]byte{}
		s.knownOnline = map[string]bool{}
	}
	s.mu.Unlock()

	if !enabled {
		for _, d := range snapsToRemove {
			s.cache.RemoveSendSnapshot(d)
		}
		s.cache.PurgePeer("")
	}

	s.logf("SetEnabled(%v, autoSend=%v) running=%v", enabled, nextAuto, running)
	s.syncWatcher()
	s.notify()
	return nil
}

func (s *Service) UpdatePeer(deviceID string, allowSend, allowReceive *bool) error {
	if deviceID == "" {
		return errors.New("deviceId is required")
	}
	s.trustMu.Lock()
	defer s.trustMu.Unlock()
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
	allowS, allowR := next[idx].AllowSend, next[idx].AllowReceive
	s.mu.Unlock()
	s.logf("UpdatePeer device=%s allowSend=%v allowReceive=%v", deviceID, allowS, allowR)
	s.notify()
	return nil
}

func (s *Service) purgeGenForPeerLocked(peerID string) uint64 {
	return s.globalPurgeGen + s.peerPurgeGen[peerID]
}

func (s *Service) onPeerRevoked(deviceID string) {
	s.mu.Lock()
	if deviceID == "" {
		s.globalPurgeGen++
		s.cancelActivePullLocked()
	} else {
		s.peerPurgeGen[deviceID]++
		for seq, ap := range s.activeInboundCancels {
			if ap.peerID == deviceID {
				delete(s.activeInboundCancels, seq)
				if ap.cancel != nil {
					ap.cancel()
				}
			}
		}
	}
	if s.pending != nil && (deviceID == "" || s.pending.meta.FromDeviceID == deviceID) {
		s.clearPendingLocked()
	}
	if s.pendingFile != nil && (deviceID == "" || s.pendingFile.meta.FromDeviceID == deviceID) {
		s.fileProgress = FileProgress{}
		s.clearPendingFileSlotLocked(false)
	}
	if deviceID == "" {
		s.deliveredHash = map[string][32]byte{}
		s.knownOnline = map[string]bool{}
	} else {
		delete(s.deliveredHash, deviceID)
		delete(s.knownOnline, deviceID)
	}
	s.mu.Unlock()

	s.cache.PurgePeer(deviceID)
	s.logf("peer revoked: device=%s", deviceID)
	s.notify()
}

func (s *Service) syncWatcher() {
	s.mu.Lock()
	want := s.enabled && s.meshRunning && s.sys.SupportsAutoWatch() && !s.closed
	var cancel context.CancelFunc
	if want && s.watchCancel == nil {
		ctx, c := context.WithCancel(s.svcCtx)
		s.watchCancel = c
		s.startTaskLocked(func() {
			s.sys.Watch(ctx, s.onLocalClipboardChanged)
		})
	} else if !want && s.watchCancel != nil {
		cancel = s.watchCancel
		s.watchCancel = nil
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// onLocalClipboardChanged is invoked by the OS Watch loop. It MUST return
// immediately without performing any network or disk I/O.
func (s *Service) onLocalClipboardChanged() {
	s.mu.Lock()
	if s.closed || !s.enabled {
		s.mu.Unlock()
		return
	}
	activePull := (s.pendingFile != nil && s.pendingFile.flight != nil) || len(s.activeInboundCancels) > 0
	shouldWake := s.autoSend || activePull
	if s.autoSend {
		s.cancelOutboundLocked()
	}
	s.mu.Unlock()
	if !shouldWake {
		return
	}
	select {
	case s.outWakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) outboundLoop() {
	for {
		select {
		case <-s.svcCtx.Done():
			return
		case <-s.outWakeCh:
			s.mu.Lock()
			if s.closed || !s.enabled {
				s.mu.Unlock()
				continue
			}
			autoSend := s.autoSend
			activePull := (s.pendingFile != nil && s.pendingFile.flight != nil) || len(s.activeInboundCancels) > 0
			if !autoSend && !activePull {
				s.mu.Unlock()
				continue
			}
			sendCtx, sendCancel := context.WithCancel(s.svcCtx)
			if autoSend {
				s.outCancel = sendCancel
			}
			s.mu.Unlock()

			if autoSend {
				if err := s.SendFromSystem(sendCtx, true); err != nil && !errors.Is(err, context.Canceled) {
					s.logf("auto-send failed: %v", err)
				}
			} else {
				s.checkLocalCopySupersedeOnly()
			}

			sendCancel()
			s.mu.Lock()
			if autoSend {
				s.outCancel = nil
			}
			s.mu.Unlock()
		}
	}
}

func (s *Service) checkLocalCopySupersedeOnly() {
	p, err := s.sys.Read()
	if err != nil {
		if errors.Is(err, ErrSensitive) {
			s.markLocalCopySupersede()
		}
		return
	}
	defer p.Zero()
	if p.Kind == KindFile {
		paths := p.Paths()
		for _, fp := range paths {
			if s.cache.IsReceivedPath(fp) {
				return
			}
		}
		if p.SHA256 != ([32]byte{}) && s.isEcho(p.SHA256) {
			return
		}
		if m, valErr := ValidateLocalFiles(paths); valErr == nil && s.isEcho(m.Fingerprint) {
			return
		}
		s.markLocalCopySupersede()
		return
	}
	sum := p.SHA256
	if sum == ([32]byte{}) && len(p.Data) > 0 {
		sum = sha256.Sum256(p.Data)
	}
	if s.isEcho(sum) {
		return
	}
	s.markLocalCopySupersede()
}

func (s *Service) cancelOutboundLocked() {
	if s.outCancel != nil {
		s.outCancel()
		s.outCancel = nil
	}
}

// SendFromSystem reads the local OS clipboard, enforces sensitivity filters,
// received-cache path echo guards, and 2-layer echo suppression, then sends
// text, images, or files/directories to eligible online peers.
func (s *Service) SendFromSystem(ctx context.Context, fromWatch bool) error {
	return s.sendFromSystem(ctx, fromWatch, "", [32]byte{})
}

// SendFromSystemTo is SendFromSystem targeted at a single online peer.
func (s *Service) SendFromSystemTo(ctx context.Context, deviceID string) error {
	return s.sendFromSystem(ctx, false, deviceID, [32]byte{})
}

// sendFromSystem implements SendFromSystem. When repushHash is non-zero the
// send is a reconnect re-push: content whose hash differs from repushHash, or
// that the target already received, is skipped silently.
func (s *Service) sendFromSystem(ctx context.Context, fromWatch bool, target string, repushHash [32]byte) error {
	s.mu.Lock()
	if s.closed || !s.enabled {
		s.mu.Unlock()
		return errors.New(localize.Text("请先开启共享剪贴板"))
	}
	s.mu.Unlock()

	p, err := s.sys.Read()
	if err != nil {
		if errors.Is(err, ErrSensitive) {
			s.markLocalCopySupersede()
			s.logf("local read skipped: sensitive content (fromWatch=%v)", fromWatch)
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
			return errors.New(localize.Text("当前剪贴板没有可发送的文本、图片或文件"))
		}
		s.logf("local read failed (fromWatch=%v): %v", fromWatch, err)
		return err
	}
	defer p.Zero()

	if p.Kind == KindFile {
		paths := p.Paths()
		if len(paths) == 0 {
			if fromWatch {
				return nil
			}
			return errors.New(localize.Text("文件路径无效"))
		}
		// Layer-1 echo suppression: auto-watch NEVER re-broadcasts staged files
		// residing inside our own received cache directory.
		if fromWatch {
			for _, fp := range paths {
				if s.cache.IsReceivedPath(fp) {
					return nil
				}
			}
			if p.SHA256 != ([32]byte{}) && s.isEcho(p.SHA256) {
				return nil
			}
		}
		manifest, valErr := ValidateLocalFiles(paths)
		if valErr != nil {
			s.logf("local file validation failed (paths=%d fromWatch=%v): %v", len(paths), fromWatch, valErr)
			if fromWatch {
				s.mu.Lock()
				s.lastActivity = fmt.Sprintf(localize.Text("跳过文件同步：%s"), valErr.Error())
				s.mu.Unlock()
				s.notify()
				return nil
			}
			return valErr
		}
		if fromWatch && s.isEcho(manifest.Fingerprint) {
			return nil
		}
		// A Finder/Explorer "copy image file" only puts a path on the clipboard.
		// Screenshots already travel as bitmaps and paste straight into chat
		// windows; promote a single decodable raster file onto that same path.
		// Animated GIFs stay files so their frames are preserved.
		if img, ok, readErr := imagePayloadFromManifest(manifest); readErr != nil {
			friendly := friendlyFileReadError(readErr)
			s.logf("local image file unreadable name=%q fromWatch=%v: %v", manifest.DisplayName, fromWatch, readErr)
			s.mu.Lock()
			s.lastActivity = fmt.Sprintf(localize.Text("跳过文件同步：%s"), friendly.Error())
			s.mu.Unlock()
			s.notify()
			if fromWatch {
				return nil
			}
			return friendly
		} else if ok {
			s.logf("local read: kind=file name=%q promoted to image bytes=%d fromWatch=%v", manifest.DisplayName, len(img.Data), fromWatch)
			s.noteLocalHash(img.SHA256)
			if repushHash != ([32]byte{}) && (repushHash != img.SHA256 || s.deliveredHashFor(target) == img.SHA256) {
				return nil
			}
			s.markLocalCopySupersede()
			return s.sendPayload(ctx, img, target)
		}
		s.logf("local read: kind=file name=%q count=%d bytes=%d fromWatch=%v", manifest.DisplayName, manifest.FileCount, manifest.TotalSize, fromWatch)
		s.noteLocalHash(manifest.Fingerprint)
		if repushHash != ([32]byte{}) && (repushHash != manifest.Fingerprint || s.deliveredHashFor(target) == manifest.Fingerprint) {
			return nil
		}
		// A genuine local copy supersedes any in-flight remote pull so the old
		// download cannot clobber the user's new clipboard item.
		s.markLocalCopySupersede()
		return s.sendManifestTarget(ctx, manifest, false, nil, target)
	}

	sum := p.SHA256
	if sum == ([32]byte{}) && len(p.Data) > 0 {
		sum = sha256.Sum256(p.Data)
		p.SHA256 = sum
	}
	if fromWatch && s.isEcho(sum) {
		return nil
	}
	s.logf("local read: kind=%s bytes=%d fromWatch=%v", p.Kind, len(p.Data), fromWatch)
	s.noteLocalHash(sum)
	if repushHash != ([32]byte{}) && (repushHash != sum || s.deliveredHashFor(target) == sum) {
		return nil
	}
	s.markLocalCopySupersede()
	return s.sendPayload(ctx, p, target)
}

func (s *Service) markLocalCopySupersede() {
	s.mu.Lock()
	s.clipboardEpoch++
	s.cancelActivePullLocked()
	s.mu.Unlock()
}

// resolveSendTargets returns the online peers eligible to receive from us.
// A non-empty target restricts the result to that single peer.
func (s *Service) resolveSendTargets(target string) (*identity, string, []string, error) {
	if s.transport == nil {
		return nil, "", nil, errors.New(localize.Text("请先连接内置组网"))
	}
	self, meshPeers, running, blocked := s.transport.ClipboardPeers()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meshRunning = running
	if s.closed || !s.enabled {
		return nil, "", nil, errors.New(localize.Text("请先开启共享剪贴板"))
	}
	if !running || self.ID == "" {
		return nil, "", nil, errors.New(localize.Text("请先连接内置组网"))
	}
	id, err := s.ensureIdentityLocked()
	if err != nil {
		return nil, "", nil, err
	}
	if target != "" {
		for _, mp := range meshPeers {
			if mp.ID != target {
				continue
			}
			if !mp.Online || slices.Contains(blocked, mp.ID) {
				return nil, "", nil, errors.New(localize.Text("目标设备离线或不可用"))
			}
			allowSend, _ := s.peerPermissionsLocked(mp.ID)
			if !allowSend {
				return nil, "", nil, errors.New(localize.Text("已设置为不向该设备发送"))
			}
			return id, self.ID, []string{target}, nil
		}
		return nil, "", nil, errors.New(localize.Text("在组网设备中未找到目标设备"))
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

// OfferFile registers and shares a single local file (using Tier-1 inline push
// for desktop peers <= 25 MiB and Tier-2 offer+pull for mobile or >25 MiB).
func (s *Service) OfferFile(ctx context.Context, path, displayName, mimeType string, ownedTemp bool) error {
	return s.offerFile(ctx, path, displayName, mimeType, ownedTemp, "")
}

// OfferFileTo is OfferFile targeted at a single online peer.
func (s *Service) OfferFileTo(ctx context.Context, path, displayName, mimeType string, ownedTemp bool, deviceID string) error {
	return s.offerFile(ctx, path, displayName, mimeType, ownedTemp, deviceID)
}

func (s *Service) offerFile(ctx context.Context, path, displayName, mimeType string, ownedTemp bool, target string) error {
	cleanupOwned := func() {
		if ownedTemp && path != "" {
			_ = os.Remove(path)
		}
	}
	manifest, err := ValidateLocalFiles([]string{path})
	if err != nil {
		cleanupOwned()
		return err
	}
	if len(manifest.Entries) == 1 && !manifest.Entries[0].IsDir {
		if displayName != "" {
			safe := sanitizeFileName(displayName)
			manifest.Roots[0] = safe
			manifest.Entries[0].RelPath = safe
			manifest.DisplayName = safe
		}
		if mimeType != "" {
			manifest.MIME = mimeType
		} else {
			manifest.MIME = detectFileMIME(manifest.DisplayName)
		}
	}
	return s.sendManifestTarget(ctx, manifest, ownedTemp, cleanupOwned, target)
}

// OfferFiles validates and shares 1..N local files and/or directories.
func (s *Service) OfferFiles(ctx context.Context, paths []string, ownedTemp bool) error {
	return s.offerFiles(ctx, paths, ownedTemp, "")
}

// OfferFilesTo is OfferFiles targeted at a single online peer.
func (s *Service) OfferFilesTo(ctx context.Context, paths []string, ownedTemp bool, deviceID string) error {
	return s.offerFiles(ctx, paths, ownedTemp, deviceID)
}

func (s *Service) offerFiles(ctx context.Context, paths []string, ownedTemp bool, target string) error {
	cleanupOwned := func() {
		if ownedTemp {
			for _, p := range paths {
				if p != "" {
					_ = os.RemoveAll(p)
				}
			}
		}
	}
	manifest, err := ValidateLocalFiles(paths)
	if err != nil {
		cleanupOwned()
		return err
	}
	return s.sendManifestTarget(ctx, manifest, ownedTemp, cleanupOwned, target)
}

func (s *Service) sendManifest(ctx context.Context, manifest FileManifest, ownedTemp bool, cleanupOwned func()) error {
	return s.sendManifestTarget(ctx, manifest, ownedTemp, cleanupOwned, "")
}

func (s *Service) sendManifestTarget(ctx context.Context, manifest FileManifest, ownedTemp bool, cleanupOwned func(), target string) error {
	id, selfID, targets, err := s.resolveSendTargets(target)
	if err != nil {
		if cleanupOwned != nil {
			cleanupOwned()
		}
		return err
	}
	itemID, err := randomToken()
	if err != nil {
		if cleanupOwned != nil {
			cleanupOwned()
		}
		return err
	}
	offerID, err := randomToken()
	if err != nil {
		if cleanupOwned != nil {
			cleanupOwned()
		}
		return err
	}
	originSeq := s.nextOriginSeq()

	// If caller handed us disposable temp file(s), snapshot them immediately
	// into <dir>/clip-cache/send/<offerID>/ and delete the caller's original.
	var preSnapDir string
	if ownedTemp {
		snapDir, snapSources, snapErr := s.cache.SnapshotSendManifest(offerID, manifest)
		if snapErr != nil {
			if cleanupOwned != nil {
				cleanupOwned()
			}
			return snapErr
		}
		preSnapDir = snapDir
		manifest.Sources = snapSources
		if cleanupOwned != nil {
			cleanupOwned()
		}
	}

	var offerOnce sync.Once
	var offerErr error
	var registeredOffer *localFileOffer
	var offerMsg itemOfferMsg

	ensureOffer := func() (itemOfferMsg, error) {
		offerOnce.Do(func() {
			offerManifest := manifest
			snapDir := preSnapDir
			// Snapshot small non-temp files into clip-cache/send so short-lived
			// app temp files (e.g. screenshot/chat caches) survive newer copies.
			if snapDir == "" && offerManifest.TotalSize <= MaxInlineFileBytes {
				sd, srcs, snapErr := s.cache.SnapshotSendManifest(offerID, offerManifest)
				if snapErr != nil {
					offerErr = snapErr
					return
				}
				snapDir = sd
				offerManifest.Sources = srcs
			}

			expiresAt := s.now().Add(FileOfferTTL)
			offerCtx, offerCancel := context.WithCancel(s.svcCtx)
			o := &localFileOffer{
				id:        offerID,
				itemID:    itemID,
				originSeq: originSeq,
				manifest:  offerManifest,
				snapDir:   snapDir,
				expiresAt: expiresAt,
				ctx:       offerCtx,
				cancel:    offerCancel,
			}

			var evictedSnaps []string
			s.mu.Lock()
			if s.closed || !s.enabled {
				s.mu.Unlock()
				offerCancel()
				if snapDir != "" && snapDir != preSnapDir {
					s.cache.RemoveSendSnapshot(snapDir)
				}
				offerErr = errors.New(localize.Text("请先开启共享剪贴板"))
				return
			}
			evictedSnaps = s.pruneLocalOffersLocked()
			s.localOffers[o.id] = o
			o.timer = time.AfterFunc(FileOfferTTL, func() {
				var rmDir string
				s.mu.Lock()
				if s.localOffers[o.id] == o {
					delete(s.localOffers, o.id)
					o.removed = true
					if o.active == 0 {
						rmDir = s.removeLocalOfferLocked(o)
					}
				}
				s.mu.Unlock()
				if rmDir != "" {
					s.cache.RemoveSendSnapshot(rmDir)
				}
			})
			registeredOffer = o
			s.mu.Unlock()

			for _, d := range evictedSnaps {
				s.cache.RemoveSendSnapshot(d)
			}

			offerMsg = itemOfferMsg{
				OfferID:     offerID,
				ItemID:      itemID,
				OriginSeq:   originSeq,
				DisplayName: offerManifest.DisplayName,
				MIME:        offerManifest.MIME,
				Roots:       offerManifest.Roots,
				Entries:     offerManifest.Entries,
				TotalSize:   offerManifest.TotalSize,
				TTLMs:       FileOfferTTL.Milliseconds(),
			}
		})
		return offerMsg, offerErr
	}

	var offeredCount atomic.Int32
	sentCount, firstErr := fanoutPeers(targets, func(targetID string) error {
		usedOffer, sendErr := s.sendManifestToPeer(ctx, id, selfID, targetID, itemID, originSeq, manifest, ensureOffer)
		if sendErr == nil && usedOffer {
			offeredCount.Add(1)
		}
		if sendErr == nil {
			s.noteDelivered(targetID, manifest.Fingerprint)
		}
		if !errors.Is(sendErr, errPeerCoolingDown) {
			s.logf("send file peer=%s item=%s name=%q count=%d bytes=%d offer=%v err=%v", targetID, itemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize, usedOffer, sendErr)
		}
		return sendErr
	})

	// Clean up preSnapDir if no peer needed a Tier-2 offer (all took Tier-1
	// inline push or all failed).
	if preSnapDir != "" && registeredOffer == nil {
		s.cache.RemoveSendSnapshot(preSnapDir)
	}
	if sentCount == 0 {
		if registeredOffer != nil {
			var rmDir string
			s.mu.Lock()
			if s.localOffers[registeredOffer.id] == registeredOffer {
				delete(s.localOffers, registeredOffer.id)
				registeredOffer.removed = true
				if registeredOffer.active == 0 {
					rmDir = s.removeLocalOfferLocked(registeredOffer)
				}
			}
			s.mu.Unlock()
			if rmDir != "" {
				s.cache.RemoveSendSnapshot(rmDir)
			}
		}
		if firstErr != nil {
			shown := friendlyFileReadError(firstErr)
			s.mu.Lock()
			s.lastActivity = fmt.Sprintf(localize.Text("发送剪贴板失败：%s"), shown.Error())
			s.mu.Unlock()
			s.notify()
			return shown
		}
		return errors.New(localize.Text("没有其他已开启共享剪贴板的在线 Gopurr 设备"))
	}

	s.mu.Lock()
	if offeredCount.Load() > 0 && int(offeredCount.Load()) == sentCount {
		s.lastActivity = fmt.Sprintf(localize.Text("已共享文件 %s（%s，等待接收端粘贴）"), manifest.DisplayName, formatBytes64(manifest.TotalSize))
	} else {
		s.lastActivity = fmt.Sprintf(localize.Text("已向 %d 台设备发送文件 %s（%s）"), sentCount, manifest.DisplayName, formatBytes64(manifest.TotalSize))
	}
	s.mu.Unlock()
	s.notify()
	return nil
}

// SendPayload encrypts and pushes a text or image payload directly to all
// online eligible peers. Zeroes caller-copied buffers on return.
func (s *Service) SendPayload(ctx context.Context, p Payload) error {
	return s.sendPayload(ctx, p, "")
}

// SendPayloadTo is SendPayload targeted at a single online peer.
func (s *Service) SendPayloadTo(ctx context.Context, p Payload, deviceID string) error {
	return s.sendPayload(ctx, p, deviceID)
}

func (s *Service) sendPayload(ctx context.Context, p Payload, target string) error {
	defer p.Zero()
	switch p.Kind {
	case KindText:
		if len(p.Data) == 0 {
			return errors.New(localize.Text("剪贴板内容为空"))
		}
		if len(p.Data) > MaxTextBytes || !utf8.Valid(p.Data) {
			return errors.New(localize.Text("剪贴板文本无效或超过 1 MiB 上限"))
		}
		p.MIME = MIMEText
		p.SHA256 = sha256.Sum256(p.Data)
		// An unusable HTML flavor is dropped, never blocking the text.
		if sanitizeHTMLFlavor(p.HTML) == nil && len(p.HTML) > 0 {
			clear(p.HTML)
			p.HTML = nil
		}
	case KindImage:
		mime, data, err := prepareImageForWire(p.Data)
		if err != nil {
			return err
		}
		clear(p.Data)
		p.Data = data
		p.MIME = mime
		p.SHA256 = sha256.Sum256(p.Data)
	default:
		return errors.New(localize.Text("不支持的剪贴板内容类型"))
	}

	id, selfID, targets, err := s.resolveSendTargets(target)
	if err != nil {
		return err
	}
	itemID, err := randomToken()
	if err != nil {
		return err
	}
	originSeq := s.nextOriginSeq()

	var (
		normOnce    sync.Once
		normPayload Payload
		normErr     error
		normBuf     []byte
	)
	var normalizeImage func() (Payload, error)
	if p.Kind == KindImage {
		normalizeImage = func() (Payload, error) {
			if p.MIME == MIMEImage {
				return p, nil
			}
			normOnce.Do(func() {
				norm, err := NormalizeImage(p.Data)
				if err != nil {
					normErr = err
					return
				}
				normBuf = norm
				normPayload = Payload{
					Kind:   p.Kind,
					MIME:   MIMEImage,
					Data:   norm,
					SHA256: sha256.Sum256(norm),
				}
			})
			return normPayload, normErr
		}
		defer func() { clear(normBuf) }()
	}

	sentCount, firstErr := fanoutPeers(targets, func(targetID string) error {
		sendErr := s.pushBlobToPeer(ctx, id, selfID, targetID, itemID, originSeq, p, normalizeImage)
		if sendErr == nil {
			s.noteDelivered(targetID, p.SHA256)
		}
		if !errors.Is(sendErr, errPeerCoolingDown) {
			s.logf("send %s peer=%s item=%s bytes=%d err=%v", p.Kind, targetID, itemID, len(p.Data), sendErr)
		}
		return sendErr
	})
	if sentCount == 0 {
		if firstErr != nil {
			shown := friendlyFileReadError(firstErr)
			s.mu.Lock()
			s.lastActivity = fmt.Sprintf(localize.Text("发送剪贴板失败：%s"), shown.Error())
			s.mu.Unlock()
			s.notify()
			return shown
		}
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

// FetchPendingFile ensures an offered file is staged inside StagingCache and
// returns its primary local path and metadata.
func (s *Service) FetchPendingFile(ctx context.Context, token string) (localPath, fileName, mimeType string, size int64, err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", "", "", 0, errors.New("clipboard service closed")
	}
	pf := s.pendingFile
	if pf == nil || pf.meta.Token != token {
		s.mu.Unlock()
		return "", "", "", 0, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	s.mu.Unlock()

	roots, manifest, err := s.ensurePendingFileStaged(ctx, pf, true)
	if err != nil {
		return "", "", "", 0, err
	}
	if len(roots) == 0 {
		return "", "", "", 0, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	return roots[0], manifest.DisplayName, manifest.MIME, manifest.TotalSize, nil
}

// SavePendingFileToDownloads ensures the pending file/dir item is staged,
// hardlinks or copies it into ~/Downloads/Gopurr (NEVER removing or renaming
// the cached copy out from under active pastes/uploads), and updates the
// desktop clipboard.
func (s *Service) SavePendingFileToDownloads(ctx context.Context, token string) (string, string, int64, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", "", 0, errors.New("clipboard service closed")
	}
	pf := s.pendingFile
	if pf == nil || pf.meta.Token != token {
		s.mu.Unlock()
		return "", "", 0, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	dlDir := s.downloadsDir
	s.mu.Unlock()

	_, manifest, err := s.ensurePendingFileStaged(ctx, pf, true)
	if err != nil {
		return "", "", 0, err
	}

	s.mu.Lock()
	if s.closed || s.pendingFile != pf {
		s.mu.Unlock()
		return "", "", 0, errors.New(localize.Text("文件分享已被取消或过期"))
	}
	cacheID := pf.stagedCacheID
	s.mu.Unlock()

	roots, totalSize, release, ok := s.cache.Pin(cacheID)
	if !ok || len(roots) == 0 {
		return "", "", 0, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	defer release()

	if dlDir == "" {
		dlDir, err = defaultDownloadsDir()
		if err != nil {
			return "", "", 0, err
		}
	}
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return "", "", 0, err
	}

	savedPaths := make([]string, 0, len(roots))
	for _, src := range roots {
		dest := uniqueDestPath(dlDir, filepath.Base(src))
		if copyErr := copyTreeToDest(src, dest); copyErr != nil {
			for _, created := range savedPaths {
				_ = os.RemoveAll(created)
			}
			return "", "", 0, copyErr
		}
		savedPaths = append(savedPaths, dest)
	}

	savedName := filepath.Base(savedPaths[0])
	if len(savedPaths) > 1 {
		savedName = formatManifestDisplayName(manifest.Roots)
	}

	s.mu.Lock()
	if s.pendingFile == pf {
		s.clearPendingFileSlotLocked(false)
	}
	s.clipboardEpoch++
	saveEpoch := s.clipboardEpoch
	s.lastActivity = fmt.Sprintf(localize.Text("已保存文件到下载：%s（%s）"), savedName, formatBytes64(totalSize))
	s.mu.Unlock()

	if s.sys.SupportsAutoWatch() {
		savedManifest, mErr := ValidateLocalFiles(savedPaths)
		if mErr == nil {
			savedPayload, echoHashes := buildStagedFilePayload(savedManifest, savedPaths)
			if _, writeErr := s.applyDesktopPayload(saveEpoch, savedPayload, echoHashes...); writeErr != nil {
				s.logf("write saved file %q to clipboard failed: %v", savedName, writeErr)
			}
		}
	}

	s.notify()
	return savedPaths[0], savedName, totalSize, nil
}

func (s *Service) FileTransferProgress() FileProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fileProgress
}

func (s *Service) CancelFileTransfer() {
	s.mu.Lock()
	s.stopMeshRetryLocked(true)
	s.cancelActivePullLocked()
	s.fileProgress.Active = false
	s.mu.Unlock()
	s.logf("file transfer canceled by user")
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
		if s.pendingFile != nil && !s.pendingFile.ready && s.now().After(s.pendingFile.meta.ExpiresAt) {
			s.clearPendingFileSlotLocked(false)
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
			best.Ready = s.pendingFile.ready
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
	if consume {
		out := s.pending.payload
		s.pending.payload.Data = nil
		s.pending.payload.HTML = nil
		s.clearPendingLocked()
		return out, true
	}
	out := Payload{
		Kind:   s.pending.payload.Kind,
		MIME:   s.pending.payload.MIME,
		Data:   append([]byte(nil), s.pending.payload.Data...),
		HTML:   append([]byte(nil), s.pending.payload.HTML...),
		SHA256: s.pending.payload.SHA256,
	}
	return out, true
}

func (s *Service) DismissPending(token string) {
	var removeCacheID string
	s.mu.Lock()
	if s.pending != nil && (token == "" || s.pending.meta.Token == token) {
		s.clearPendingLocked()
	}
	if s.pendingFile != nil && (token == "" || s.pendingFile.meta.Token == token) {
		s.fileProgress = FileProgress{}
		removeCacheID = s.clearPendingFileSlotLocked(true)
	}
	s.mu.Unlock()
	if removeCacheID != "" {
		s.cache.Remove(removeCacheID)
	}
	s.notify()
}

func (s *Service) expirePendingFile(token string) {
	s.mu.Lock()
	changed := false
	if s.pendingFile != nil && s.pendingFile.meta.Token == token {
		s.clearPendingFileSlotLocked(false)
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.notify()
	}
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

func (s *Service) cancelActivePullLocked() {
	if s.pendingFile != nil && s.pendingFile.pullCancel != nil {
		s.pendingFile.pullCancel()
	}
	for seq, ap := range s.activeInboundCancels {
		delete(s.activeInboundCancels, seq)
		if ap.cancel != nil {
			ap.cancel()
		}
	}
}

// clearPendingFileSlotLocked detaches s.pendingFile, stops its timer, and
// cancels any active pull. When removeFromCache is true (explicit Dismiss), it
// returns the staged cache item ID for immediate removal outside s.mu.
func (s *Service) clearPendingFileSlotLocked(removeFromCache bool) string {
	pf := s.pendingFile
	if pf == nil {
		return ""
	}
	if pf.timer != nil {
		pf.timer.Stop()
		pf.timer = nil
	}
	if pf.pullCancel != nil {
		pf.pullCancel()
	}
	var cacheID string
	if removeFromCache && pf.stagedCacheID != "" {
		cacheID = pf.stagedCacheID
	}
	s.pendingFile = nil
	return cacheID
}

func (s *Service) clearLocalOffersLocked() []string {
	var dirs []string
	for id, offer := range s.localOffers {
		delete(s.localOffers, id)
		offer.removed = true
		if offer.timer != nil {
			offer.timer.Stop()
			offer.timer = nil
		}
		if offer.cancel != nil {
			offer.cancel()
		}
		if offer.active == 0 {
			if d := s.removeLocalOfferLocked(offer); d != "" {
				dirs = append(dirs, d)
			}
		}
	}
	return dirs
}

func (s *Service) removeLocalOfferLocked(offer *localFileOffer) string {
	if offer == nil {
		return ""
	}
	if offer.timer != nil {
		offer.timer.Stop()
		offer.timer = nil
	}
	if offer.cancel != nil {
		offer.cancel()
	}
	d := offer.snapDir
	offer.snapDir = ""
	return d
}

func (s *Service) pruneLocalOffersLocked() []string {
	var dirs []string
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
			break
		}
		delete(s.localOffers, oldest.id)
		oldest.removed = true
		if d := s.removeLocalOfferLocked(oldest); d != "" {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

func (s *Service) recordEchoLocked(sum [32]byte) {
	if sum == ([32]byte{}) {
		return
	}
	now := s.now()
	kept := s.echoRing[:0]
	for _, rec := range s.echoRing {
		if now.Sub(rec.at) <= AntiEchoWindow && rec.hash != sum {
			kept = append(kept, rec)
		}
	}
	kept = append(kept, echoRecord{hash: sum, at: now})
	if len(kept) > echoRingCap {
		kept = kept[len(kept)-echoRingCap:]
	}
	s.echoRing = kept
}

func (s *Service) isEcho(sum [32]byte) bool {
	if sum == ([32]byte{}) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, rec := range s.echoRing {
		if now.Sub(rec.at) <= AntiEchoWindow && rec.hash == sum {
			return true
		}
	}
	return false
}

func (s *Service) Close() {
	var watchCancel context.CancelFunc
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.globalPurgeGen++
	s.stopMeshRetryLocked(true)
	watchCancel = s.watchCancel
	s.watchCancel = nil
	s.cancelOutboundLocked()
	s.cancelActivePullLocked()
	s.clearPendingLocked()
	s.clearPendingFileSlotLocked(false)
	s.clearLocalOffersLocked()
	s.fileProgress = FileProgress{}
	s.lastActivity = ""
	s.echoRing = nil
	if s.pollWake != nil {
		close(s.pollWake)
		s.pollWake = nil
	}
	s.mu.Unlock()

	if watchCancel != nil {
		watchCancel()
	}
	s.svcCancel()
	s.wg.Wait()
	s.cache.Close()

	s.accessMu.Lock()
	if s.transport != nil {
		_ = s.transport.SetClipboardAccess(context.Background(), false)
	}
	s.accessMu.Unlock()
	s.logWriter.Close()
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
