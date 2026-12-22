package clipboard

import (
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

const syncClockSkew = 120 * time.Second

// PeerCaps advertises protocol v2 receiver capabilities during handshake.
type PeerCaps struct {
	AutoWatch          bool  `json:"autoWatch,omitempty"`
	MaxImageBytes      int   `json:"maxImageBytes,omitempty"`
	MaxInlineFileBytes int64 `json:"maxInlineFileBytes,omitempty"`
	MaxFileBytes       int64 `json:"maxFileBytes,omitempty"`
	SupportsMultiFile  bool  `json:"supportsMultiFile,omitempty"`
	SupportsDirs       bool  `json:"supportsDirs,omitempty"`
	// SupportsHTML accepts an HTML flavor alongside plain text.
	SupportsHTML bool `json:"supportsHtml,omitempty"`
	// SupportsOriginalImage accepts JPEG/WebP/GIF in their original encoding
	// instead of only canonical PNG.
	SupportsOriginalImage bool `json:"supportsOriginalImage,omitempty"`
}

func (c PeerCaps) normalized() PeerCaps {
	out := c
	if out.MaxImageBytes <= 0 {
		out.MaxImageBytes = MaxMobileImageBytes
	}
	if out.MaxImageBytes > MaxImageBytes {
		out.MaxImageBytes = MaxImageBytes
	}
	if out.MaxInlineFileBytes < 0 {
		out.MaxInlineFileBytes = 0
	}
	if out.MaxInlineFileBytes > MaxInlineFileBytes {
		out.MaxInlineFileBytes = MaxInlineFileBytes
	}
	if out.MaxFileBytes <= 0 || out.MaxFileBytes > MaxFileBytes {
		out.MaxFileBytes = MaxFileBytes
	}
	return out
}

type AEADConn struct {
	conn          net.Conn
	transcript    [32]byte
	peerCaps      PeerCaps
	peerSessionID string

	writeMu sync.Mutex
	sendKey cipher.AEAD
	sendIV  [4]byte
	sendDir byte
	sendSeq uint64

	readMu  sync.Mutex
	recvKey cipher.AEAD
	recvIV  [4]byte
	recvDir byte
	recvSeq uint64
}

func newAEADConn(conn net.Conn, transcript [32]byte, isClient bool, sharedSecret []byte, peerCaps PeerCaps, peerSessionID string) (*AEADConn, error) {
	derived, err := hkdf.Key(sha256.New, sharedSecret, transcript[:], "gopurr-clip-v2-keys", 72)
	if err != nil {
		return nil, err
	}
	defer clear(derived)

	c2sKey, s2cKey := derived[0:32], derived[32:64]
	c2sIV, s2cIV := derived[64:68], derived[68:72]

	c2s, err := chacha20poly1305.New(c2sKey)
	if err != nil {
		return nil, err
	}
	s2c, err := chacha20poly1305.New(s2cKey)
	if err != nil {
		return nil, err
	}

	ac := &AEADConn{
		conn:          conn,
		transcript:    transcript,
		peerCaps:      peerCaps.normalized(),
		peerSessionID: peerSessionID,
	}
	if isClient {
		ac.sendKey, ac.recvKey = c2s, s2c
		copy(ac.sendIV[:], c2sIV)
		copy(ac.recvIV[:], s2cIV)
		ac.sendDir, ac.recvDir = 0x01, 0x02
	} else {
		ac.sendKey, ac.recvKey = s2c, c2s
		copy(ac.sendIV[:], s2cIV)
		copy(ac.recvIV[:], c2sIV)
		ac.sendDir, ac.recvDir = 0x02, 0x01
	}
	return ac, nil
}

func (c *AEADConn) PeerCaps() PeerCaps {
	if c == nil {
		return PeerCaps{}.normalized()
	}
	return c.peerCaps
}

func (c *AEADConn) PeerSessionID() string {
	if c == nil {
		return ""
	}
	return c.peerSessionID
}

func (c *AEADConn) WritePlain(plaintext []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if len(plaintext) > dataMaxFrame {
		return errors.New("plaintext frame exceeds maximum size")
	}
	c.sendSeq++
	if c.sendSeq == 0 {
		return errors.New("sequence overflow")
	}
	var nonce [12]byte
	copy(nonce[:4], c.sendIV[:])
	binary.BigEndian.PutUint64(nonce[4:], c.sendSeq)

	var aad [41]byte
	copy(aad[:32], c.transcript[:])
	aad[32] = c.sendDir
	binary.BigEndian.PutUint64(aad[33:], c.sendSeq)

	frame := make([]byte, 8, 8+len(plaintext)+c.sendKey.Overhead())
	binary.BigEndian.PutUint64(frame[:8], c.sendSeq)
	sealed := c.sendKey.Seal(frame, nonce[:], plaintext, aad[:])
	defer clear(sealed)
	return writeFrame(c.conn, dataMaxFrame+64, chunkIdleTimeout, sealed)
}

func (c *AEADConn) ReadPlain() ([]byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	frame, err := readFrame(c.conn, dataMaxFrame+64, chunkIdleTimeout)
	if err != nil {
		return nil, err
	}
	if len(frame) < 8+c.recvKey.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	seq := binary.BigEndian.Uint64(frame[:8])
	if seq <= c.recvSeq {
		return nil, errors.New("replayed or out-of-order sequence")
	}
	var nonce [12]byte
	copy(nonce[:4], c.recvIV[:])
	binary.BigEndian.PutUint64(nonce[4:], seq)

	var aad [41]byte
	copy(aad[:32], c.transcript[:])
	aad[32] = c.recvDir
	binary.BigEndian.PutUint64(aad[33:], seq)

	plain, err := c.recvKey.Open(frame[8:8], nonce[:], frame[8:], aad[:])
	if err != nil {
		clear(frame[8:])
		return nil, err
	}
	c.recvSeq = seq
	return plain, nil
}

func (c *AEADConn) Close() error { return c.conn.Close() }

func syncTranscript(clientHelloRaw []byte, serverID string, serverEdPub, serverEphPub, serverNonce, serverCapsRaw []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("gopurr-clip-v2-sync"))
	writeLenPrefixed(h, clientHelloRaw)
	writeLenPrefixed(h, []byte(serverID))
	writeLenPrefixed(h, serverEdPub)
	writeLenPrefixed(h, serverEphPub)
	writeLenPrefixed(h, serverNonce)
	writeLenPrefixed(h, serverCapsRaw)
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func writeLenPrefixed(h interface{ Write([]byte) (int, error) }, b []byte) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(b)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write(b)
}

func HandshakeSyncClient(conn net.Conn, id *identity, selfID, expectedPeerID string, expectedPeerPub ed25519.PublicKey, localCaps PeerCaps, sessionID string, now time.Time) (*AEADConn, error) {
	ac, _, err := HandshakeSyncClientWithPeerPub(conn, id, selfID, expectedPeerID, expectedPeerPub, localCaps, sessionID, now)
	return ac, err
}

// HandshakeSyncClientWithPeerPub is HandshakeSyncClient plus the presented
// peer public key (returned even on verification failure, so callers can
// record a pin mismatch). The returned key is a copy.
func HandshakeSyncClientWithPeerPub(conn net.Conn, id *identity, selfID, expectedPeerID string, expectedPeerPub ed25519.PublicKey, localCaps PeerCaps, sessionID string, now time.Time) (*AEADConn, ed25519.PublicKey, error) {
	if id == nil || selfID == "" || expectedPeerID == "" || (len(expectedPeerPub) != 0 && len(expectedPeerPub) != ed25519.PublicKeySize) {
		return nil, nil, errors.New("invalid sync handshake identity")
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, nil, err
	}
	helloRaw, err := json.Marshal(helloHeader{
		Version:   protocolVersion,
		Mode:      "sync",
		ClientID:  selfID,
		SessionID: sessionID,
		EdPub:     id.pub,
		EphPub:    ephPriv.PublicKey().Bytes(),
		Nonce:     nonce[:],
		Timestamp: now.Unix(),
		Caps:      localCaps,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, dialHandshakeTimeout, helloRaw); err != nil {
		return nil, nil, err
	}
	shRaw, err := readFrame(conn, handshakeMaxFrame, dialHandshakeTimeout)
	if err != nil {
		return nil, nil, err
	}
	var sh serverHello
	if err := json.Unmarshal(shRaw, &sh); err != nil {
		return nil, nil, err
	}
	presented := append(ed25519.PublicKey(nil), sh.EdPub...)
	verifyPub := expectedPeerPub
	if len(verifyPub) == 0 {
		verifyPub = sh.EdPub
	}
	if sh.ServerID != expectedPeerID || len(verifyPub) != ed25519.PublicKeySize || len(sh.EphPub) != 32 || len(sh.Nonce) != 16 || len(sh.Sig) != ed25519.SignatureSize {
		return nil, presented, errors.New("unexpected server handshake identity")
	}
	peerEph, err := ecdh.X25519().NewPublicKey(sh.EphPub)
	if err != nil {
		return nil, presented, err
	}
	serverCapsRaw, err := json.Marshal(sh.Caps)
	if err != nil {
		return nil, presented, err
	}
	transcript := syncTranscript(helloRaw, sh.ServerID, sh.EdPub, sh.EphPub, sh.Nonce, serverCapsRaw)
	if !ed25519.Verify(verifyPub, transcript[:], sh.Sig) {
		return nil, presented, errors.New("server signature verification failed")
	}
	clientLabel := append([]byte("gopurr-clip-v2-client"), transcript[:]...)
	sig := ed25519.Sign(id.priv, clientLabel)
	finRaw, err := json.Marshal(clientFinish{Sig: sig})
	if err != nil {
		return nil, presented, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, dialHandshakeTimeout, finRaw); err != nil {
		return nil, presented, err
	}
	ss, err := ephPriv.ECDH(peerEph)
	if err != nil {
		return nil, presented, err
	}
	defer clear(ss)
	ac, err := newAEADConn(conn, transcript, true, ss, sh.Caps, sh.SessionID)
	return ac, presented, err
}

func HandshakeSyncServer(conn net.Conn, helloRaw []byte, h helloHeader, id *identity, selfID, peerID string, peerPub ed25519.PublicKey, localCaps PeerCaps, sessionID string, now time.Time) (*AEADConn, error) {
	if h.Version != protocolVersion || h.Mode != "sync" || h.ClientID != peerID {
		return nil, errors.New("invalid client hello")
	}
	verifyPub := peerPub
	if len(verifyPub) == 0 {
		verifyPub = h.EdPub
	}
	if len(h.EphPub) != 32 || len(h.Nonce) != 16 || len(verifyPub) != ed25519.PublicKeySize {
		return nil, errors.New("invalid client key material")
	}
	skew := now.Sub(time.Unix(h.Timestamp, 0))
	if skew < -syncClockSkew || skew > syncClockSkew {
		return nil, errors.New("handshake timestamp outside allowed skew")
	}
	peerEph, err := ecdh.X25519().NewPublicKey(h.EphPub)
	if err != nil {
		return nil, err
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	serverCapsRaw, err := json.Marshal(localCaps)
	if err != nil {
		return nil, err
	}
	transcript := syncTranscript(helloRaw, selfID, id.pub, ephPriv.PublicKey().Bytes(), nonce[:], serverCapsRaw)
	sig := ed25519.Sign(id.priv, transcript[:])
	shRaw, err := json.Marshal(serverHello{
		ServerID:  selfID,
		SessionID: sessionID,
		EdPub:     id.pub,
		EphPub:    ephPriv.PublicKey().Bytes(),
		Nonce:     nonce[:],
		Caps:      localCaps,
		Sig:       sig,
	})
	if err != nil {
		return nil, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, dialHandshakeTimeout, shRaw); err != nil {
		return nil, err
	}
	finRaw, err := readFrame(conn, handshakeMaxFrame, dialHandshakeTimeout)
	if err != nil {
		return nil, err
	}
	var fin clientFinish
	if err := json.Unmarshal(finRaw, &fin); err != nil {
		return nil, err
	}
	clientLabel := append([]byte("gopurr-clip-v2-client"), transcript[:]...)
	if !ed25519.Verify(verifyPub, clientLabel, fin.Sig) {
		return nil, errors.New("client signature verification failed")
	}
	ss, err := ephPriv.ECDH(peerEph)
	if err != nil {
		return nil, err
	}
	defer clear(ss)
	return newAEADConn(conn, transcript, false, ss, h.Caps, h.SessionID)
}
