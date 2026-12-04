package clipboard

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"sync"
	"time"

	"gopurr/internal/localize"
	"gopurr/internal/mesh"
)

type pairReadyMsg struct {
	Ready bool `json:"ready"`
}

type pairConfirmMsg struct {
	Confirm bool   `json:"confirm"`
	Sig     []byte `json:"sig,omitempty"`
}

type activePairing struct {
	mu           sync.Mutex
	writeMu      sync.Mutex
	role         string // "host" | "joiner"
	state        string // "waiting" | "confirming"
	code         string
	sas          string
	peerID       string
	peerName     string
	peerEdPub    ed25519.PublicKey
	transcript   [32]byte
	ourSig       []byte
	conn         net.Conn
	expiresAt    time.Time
	localConfirm bool
	localSent    bool
	peerConfirm  bool
	finalized    bool
	closed       bool
	cancelTimer  *time.Timer
	onDone       func()
}

func generatePairCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func pairingTranscript(hostID, joinerID string, hostEdPub, joinerEdPub, hostEphPub, joinerEphPub, hostNonce, joinerNonce []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("gopurr-pair-v1"))
	writeLenPrefixed(h, []byte(hostID))
	writeLenPrefixed(h, []byte(joinerID))
	writeLenPrefixed(h, hostEdPub)
	writeLenPrefixed(h, joinerEdPub)
	writeLenPrefixed(h, hostEphPub)
	writeLenPrefixed(h, joinerEphPub)
	writeLenPrefixed(h, hostNonce)
	writeLenPrefixed(h, joinerNonce)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func pairingMAC(ss []byte, transcript [32]byte, code, label string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, ss, transcript[:], "gopurr-pair-mac-v1:"+code, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(label))
	return mac.Sum(nil), nil
}

func pairingSAS(ss []byte, transcript [32]byte) (string, error) {
	b, err := hkdf.Key(sha256.New, ss, transcript[:], "gopurr-pair-sas-v1", 4)
	if err != nil {
		return "", err
	}
	v := binary.BigEndian.Uint32(b) % 1_000_000
	return fmt.Sprintf("%06d", v), nil
}

func pairingConfirmMessage(transcript [32]byte) []byte {
	out := make([]byte, 0, len("gopurr-pair-confirm-v1")+len(transcript))
	out = append(out, "gopurr-pair-confirm-v1"...)
	out = append(out, transcript[:]...)
	return out
}

func validPairCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := 0; i < 6; i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func (p *activePairing) view(lockedTill time.Time) *PairingView {
	if p == nil {
		if !lockedTill.IsZero() && time.Now().Before(lockedTill) {
			return &PairingView{LockedTill: lockedTill}
		}
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	v := &PairingView{
		Role:       p.role,
		State:      p.state,
		Code:       p.code,
		SAS:        p.sas,
		PeerID:     p.peerID,
		PeerName:   p.peerName,
		ExpiresAt:  p.expiresAt,
		LockedTill: lockedTill,
	}
	return v
}

func (p *activePairing) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if p.cancelTimer != nil {
		p.cancelTimer.Stop()
	}
	conn := p.conn
	p.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (s *Service) StartPairing() (PairingView, error) {
	s.mu.Lock()
	if !s.enabled {
		s.mu.Unlock()
		return PairingView{}, errors.New(localize.Text("请先开启共享剪贴板"))
	}
	self, _, running, _ := s.transport.ClipboardPeers()
	if !running || self.ID == "" {
		s.mu.Unlock()
		return PairingView{}, errors.New(localize.Text("请先连接内置组网"))
	}
	now := s.now()
	if !s.pairLockTill.IsZero() && now.Before(s.pairLockTill) {
		s.mu.Unlock()
		return PairingView{}, errors.New(localize.Text("配对失败次数过多，请稍后再试"))
	}
	if _, err := s.ensureIdentityLocked(); err != nil {
		s.mu.Unlock()
		return PairingView{}, err
	}
	if s.pairing != nil {
		s.pairing.close()
		s.pairing = nil
	}
	code, err := generatePairCode()
	if err != nil {
		s.mu.Unlock()
		return PairingView{}, err
	}
	exp := now.Add(PairingCodeTTL)
	p := &activePairing{
		role:      "host",
		state:     "waiting",
		code:      code,
		expiresAt: exp,
	}
	p.cancelTimer = time.AfterFunc(PairingCodeTTL, func() {
		s.expirePairing(p)
	})
	s.pairing = p
	view := *p.view(time.Time{})
	s.mu.Unlock()
	s.notify()
	return view, nil
}

func (s *Service) JoinPairing(ctx context.Context, deviceID, code string) (PairingView, error) {
	if !validPairCode(code) {
		return PairingView{}, errors.New(localize.Text("请输入 6 位数字配对码"))
	}
	s.mu.Lock()
	if !s.enabled {
		s.mu.Unlock()
		return PairingView{}, errors.New(localize.Text("请先开启共享剪贴板"))
	}
	self, _, running, _ := s.transport.ClipboardPeers()
	if !running || self.ID == "" {
		s.mu.Unlock()
		return PairingView{}, errors.New(localize.Text("请先连接内置组网"))
	}
	id, err := s.ensureIdentityLocked()
	if err != nil {
		s.mu.Unlock()
		return PairingView{}, err
	}
	if s.pairing != nil {
		s.pairing.close()
		s.pairing = nil
	}
	s.mu.Unlock()

	conn, peer, err := s.transport.DialClipboard(ctx, deviceID)
	if err != nil {
		return PairingView{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = conn.Close()
		}
	}()

	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return PairingView{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return PairingView{}, err
	}
	helloRaw, err := json.Marshal(helloHeader{
		Version:   protocolVersion,
		Mode:      "pair",
		ClientID:  self.ID,
		Name:      self.Name,
		EdPub:     id.pub,
		EphPub:    ephPriv.PublicKey().Bytes(),
		Nonce:     nonce[:],
		Timestamp: s.now().Unix(),
	})
	if err != nil {
		return PairingView{}, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, helloRaw); err != nil {
		return PairingView{}, err
	}
	shRaw, err := readFrame(conn, handshakeMaxFrame)
	if err != nil {
		return PairingView{}, err
	}
	var sh serverHello
	if err := json.Unmarshal(shRaw, &sh); err != nil {
		return PairingView{}, err
	}
	if sh.ServerID != deviceID || len(sh.EdPub) != ed25519.PublicKeySize || len(sh.EphPub) != 32 || len(sh.Nonce) != 16 {
		return PairingView{}, errors.New(localize.Text("对端设备配对信息无效"))
	}
	hostEph, err := ecdh.X25519().NewPublicKey(sh.EphPub)
	if err != nil {
		return PairingView{}, err
	}
	ss, err := ephPriv.ECDH(hostEph)
	if err != nil {
		return PairingView{}, err
	}
	defer clear(ss)

	transcript := pairingTranscript(sh.ServerID, self.ID, sh.EdPub, id.pub, sh.EphPub, ephPriv.PublicKey().Bytes(), sh.Nonce, nonce[:])
	hostMAC, err := pairingMAC(ss, transcript, code, "host")
	if err != nil {
		return PairingView{}, err
	}
	if !hmac.Equal(sh.Mac, hostMAC) {
		return PairingView{}, errors.New(localize.Text("配对码不匹配或对方未处于等待配对状态"))
	}
	joinerMAC, err := pairingMAC(ss, transcript, code, "joiner")
	if err != nil {
		return PairingView{}, err
	}
	finRaw, err := json.Marshal(clientFinish{Mac: joinerMAC})
	if err != nil {
		return PairingView{}, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, finRaw); err != nil {
		return PairingView{}, err
	}
	readyRaw, err := readFrame(conn, handshakeMaxFrame)
	if err != nil {
		return PairingView{}, errors.New(localize.Text("配对已过期或已取消"))
	}
	var ready pairReadyMsg
	if json.Unmarshal(readyRaw, &ready) != nil || !ready.Ready {
		return PairingView{}, errors.New(localize.Text("对端设备配对信息无效"))
	}
	sas, err := pairingSAS(ss, transcript)
	if err != nil {
		return PairingView{}, err
	}
	peerName := peer.Name
	if peerName == "" {
		peerName = sh.Name
	}
	if peerName == "" {
		peerName = peer.ID
	}
	exp := s.now().Add(PairingCodeTTL)
	p := &activePairing{
		role:       "joiner",
		state:      "confirming",
		sas:        sas,
		peerID:     peer.ID,
		peerName:   peerName,
		peerEdPub:  append([]byte(nil), sh.EdPub...),
		transcript: transcript,
		ourSig:     ed25519.Sign(id.priv, pairingConfirmMessage(transcript)),
		conn:       conn,
		expiresAt:  exp,
	}
	p.cancelTimer = time.AfterFunc(PairingCodeTTL, func() {
		s.expirePairing(p)
	})

	s.mu.Lock()
	if !s.enabled {
		s.mu.Unlock()
		return PairingView{}, errors.New(localize.Text("共享剪贴板已关闭"))
	}
	if s.pairing != nil {
		s.pairing.close()
	}
	s.pairing = p
	s.mu.Unlock()

	cleanup = false
	go s.watchPairingConfirm(p)
	s.notify()
	return *p.view(time.Time{}), nil
}

func (s *Service) handlePairInbound(conn net.Conn, peer mesh.Device, h helloHeader) {
	if h.Version != protocolVersion || h.ClientID != peer.ID || len(h.EdPub) != ed25519.PublicKeySize || len(h.EphPub) != 32 || len(h.Nonce) != 16 {
		_ = conn.Close()
		return
	}
	joinerEph, err := ecdh.X25519().NewPublicKey(h.EphPub)
	if err != nil {
		_ = conn.Close()
		return
	}

	s.mu.Lock()
	now := s.now()
	if !s.enabled || (!s.pairLockTill.IsZero() && now.Before(s.pairLockTill)) {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	p := s.pairing
	if p == nil {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	p.mu.Lock()
	waiting := p.role == "host" && p.state == "waiting" && !p.closed && now.Before(p.expiresAt)
	code := p.code
	p.mu.Unlock()
	if !waiting {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	self, _, running, _ := s.transport.ClipboardPeers()
	if !running || self.ID == "" {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	id, err := s.ensureIdentityLocked()
	s.mu.Unlock()
	if err != nil {
		_ = conn.Close()
		return
	}

	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		_ = conn.Close()
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		_ = conn.Close()
		return
	}
	ss, err := ephPriv.ECDH(joinerEph)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer clear(ss)

	transcript := pairingTranscript(self.ID, peer.ID, id.pub, h.EdPub, ephPriv.PublicKey().Bytes(), h.EphPub, nonce[:], h.Nonce)
	hostMAC, err := pairingMAC(ss, transcript, code, "host")
	if err != nil {
		_ = conn.Close()
		return
	}
	shRaw, err := json.Marshal(serverHello{
		ServerID: self.ID,
		Name:     self.Name,
		EdPub:    id.pub,
		EphPub:   ephPriv.PublicKey().Bytes(),
		Nonce:    nonce[:],
		Mac:      hostMAC,
	})
	if err != nil {
		_ = conn.Close()
		return
	}
	if err := writeFrame(conn, handshakeMaxFrame, shRaw); err != nil {
		_ = conn.Close()
		return
	}
	finRaw, err := readFrame(conn, handshakeMaxFrame)
	if err != nil {
		_ = conn.Close()
		s.recordPairingFailure(p)
		return
	}
	var fin clientFinish
	if err := json.Unmarshal(finRaw, &fin); err != nil {
		_ = conn.Close()
		s.recordPairingFailure(p)
		return
	}
	expectedMAC, err := pairingMAC(ss, transcript, code, "joiner")
	if err != nil {
		_ = conn.Close()
		return
	}
	if !hmac.Equal(fin.Mac, expectedMAC) {
		_ = conn.Close()
		s.recordPairingFailure(p)
		return
	}
	sas, err := pairingSAS(ss, transcript)
	if err != nil {
		_ = conn.Close()
		return
	}
	peerName := peer.Name
	if peerName == "" {
		peerName = h.Name
	}
	if peerName == "" {
		peerName = peer.ID
	}

	p.writeMu.Lock()
	s.mu.Lock()
	if !s.enabled || s.pairing != p {
		s.mu.Unlock()
		p.writeMu.Unlock()
		_ = conn.Close()
		return
	}
	p.mu.Lock()
	if p.closed || p.state != "waiting" || s.now().After(p.expiresAt) {
		p.mu.Unlock()
		s.mu.Unlock()
		p.writeMu.Unlock()
		_ = conn.Close()
		return
	}
	p.state = "confirming"
	p.code = ""
	p.sas = sas
	p.peerID = peer.ID
	p.peerName = peerName
	p.peerEdPub = append([]byte(nil), h.EdPub...)
	p.transcript = transcript
	p.ourSig = ed25519.Sign(id.priv, pairingConfirmMessage(transcript))
	p.conn = conn
	p.mu.Unlock()
	s.pairFailures = 0
	s.mu.Unlock()

	readyRaw, err := json.Marshal(pairReadyMsg{Ready: true})
	if err != nil {
		p.writeMu.Unlock()
		s.failPairing(p)
		return
	}
	if err := writeFrame(conn, handshakeMaxFrame, readyRaw); err != nil {
		p.writeMu.Unlock()
		s.failPairing(p)
		return
	}
	p.writeMu.Unlock()

	s.notify()
	s.watchPairingConfirm(p)
}

func (s *Service) recordPairingFailure(p *activePairing) {
	s.mu.Lock()
	s.pairFailures++
	var lockedOut bool
	var toClose *activePairing
	if s.pairFailures >= PairingMaxFailures {
		s.pairLockTill = s.now().Add(PairingLockout)
		s.pairFailures = 0
		lockedOut = true
		if s.pairing == p {
			toClose = s.pairing
			s.pairing = nil
		}
	}
	s.mu.Unlock()
	if toClose != nil {
		toClose.close()
	}
	if lockedOut {
		s.notify()
	}
}

func (s *Service) expirePairing(p *activePairing) {
	s.mu.Lock()
	if s.pairing == p {
		s.pairing = nil
	}
	s.mu.Unlock()
	p.close()
	s.notify()
}

func (s *Service) watchPairingConfirm(p *activePairing) {
	p.mu.Lock()
	conn := p.conn
	exp := p.expiresAt
	peerEdPub := p.peerEdPub
	transcript := p.transcript
	p.mu.Unlock()
	if conn == nil {
		return
	}
	_ = conn.SetReadDeadline(exp)
	var hdr [4]byte
	if _, err := readFullWithDeadline(conn, hdr[:]); err != nil {
		s.failPairing(p)
		return
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n <= 0 || n > handshakeMaxFrame {
		s.failPairing(p)
		return
	}
	body := make([]byte, n)
	if _, err := readFullWithDeadline(conn, body); err != nil {
		s.failPairing(p)
		return
	}
	var msg pairConfirmMsg
	if json.Unmarshal(body, &msg) != nil || !msg.Confirm {
		s.failPairing(p)
		return
	}
	if !ed25519.Verify(peerEdPub, pairingConfirmMessage(transcript), msg.Sig) {
		s.failPairing(p)
		return
	}

	p.mu.Lock()
	p.peerConfirm = true
	shouldFinalize := p.localSent && !p.finalized
	if shouldFinalize {
		p.finalized = true
	}
	p.mu.Unlock()
	if shouldFinalize {
		s.finalizePairing(p)
	} else {
		s.notify()
	}
}

func readFullWithDeadline(conn net.Conn, buf []byte) (int, error) {
	read := 0
	for read < len(buf) {
		n, err := conn.Read(buf[read:])
		read += n
		if err != nil {
			return read, err
		}
	}
	return read, nil
}

func (s *Service) failPairing(p *activePairing) {
	s.mu.Lock()
	if s.pairing == p {
		s.pairing = nil
	}
	s.mu.Unlock()
	p.close()
	s.notify()
}

func (s *Service) ConfirmPairing() error {
	s.mu.Lock()
	p := s.pairing
	s.mu.Unlock()
	if p == nil {
		return errors.New(localize.Text("当前没有待确认的配对"))
	}
	p.mu.Lock()
	if p.finalized {
		p.mu.Unlock()
		return nil
	}
	if p.closed || p.state != "confirming" || p.conn == nil || s.now().After(p.expiresAt) {
		p.mu.Unlock()
		s.failPairing(p)
		return errors.New(localize.Text("配对已过期或已取消"))
	}
	if p.localConfirm {
		p.mu.Unlock()
		return nil
	}
	p.localConfirm = true
	conn := p.conn
	sig := p.ourSig
	p.mu.Unlock()

	raw, err := json.Marshal(pairConfirmMsg{Confirm: true, Sig: sig})
	if err != nil {
		s.failPairing(p)
		return err
	}
	p.writeMu.Lock()
	err = writeFrame(conn, handshakeMaxFrame, raw)
	p.writeMu.Unlock()
	if err != nil {
		s.failPairing(p)
		return errors.New(localize.Text("发送配对确认失败，连接已断开"))
	}

	p.mu.Lock()
	p.localSent = true
	shouldFinalize := p.peerConfirm && !p.finalized
	if shouldFinalize {
		p.finalized = true
	}
	p.mu.Unlock()
	if shouldFinalize {
		return s.finalizePairing(p)
	}
	s.notify()
	return nil
}

func (s *Service) CancelPairing() {
	s.mu.Lock()
	p := s.pairing
	s.pairing = nil
	s.mu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	conn := p.conn
	p.mu.Unlock()
	if conn != nil {
		raw, _ := json.Marshal(pairConfirmMsg{Confirm: false})
		p.writeMu.Lock()
		_ = writeFrame(conn, handshakeMaxFrame, raw)
		p.writeMu.Unlock()
	}
	p.close()
	s.notify()
}

func (s *Service) finalizePairing(p *activePairing) error {
	p.mu.Lock()
	peer := TrustedPeer{
		DeviceID:     p.peerID,
		Name:         p.peerName,
		PublicKey:    append([]byte(nil), p.peerEdPub...),
		AllowSend:    true,
		AllowReceive: true,
		PairedAt:     s.now(),
	}
	p.mu.Unlock()

	s.mu.Lock()
	if s.pairing == p {
		s.pairing = nil
	}
	next := make([]TrustedPeer, 0, len(s.peers)+1)
	replaced := false
	for _, existing := range s.peers {
		if existing.DeviceID == peer.DeviceID {
			next = append(next, peer)
			replaced = true
		} else {
			next = append(next, existing)
		}
	}
	if !replaced {
		next = append(next, peer)
	}
	err := saveTrust(s.dir, next)
	if err == nil {
		s.peers = next
		s.lastActivity = fmt.Sprintf(localize.Text("已配对设备：%s"), peer.Name)
	}
	s.mu.Unlock()

	p.close()
	s.notify()
	return err
}
