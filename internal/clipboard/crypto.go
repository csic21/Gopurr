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

type AEADConn struct {
	conn       net.Conn
	transcript [32]byte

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

func newAEADConn(conn net.Conn, transcript [32]byte, isClient bool, sharedSecret []byte) (*AEADConn, error) {
	derived, err := hkdf.Key(sha256.New, sharedSecret, transcript[:], "gopurr-clip-v1-keys", 72)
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

	ac := &AEADConn{conn: conn, transcript: transcript}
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

func (c *AEADConn) WritePlain(plaintext []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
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
	return writeFrame(c.conn, dataMaxFrame+64, sealed)
}

func (c *AEADConn) ReadPlain() ([]byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	frame, err := readFrame(c.conn, dataMaxFrame+64)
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

	plain, err := c.recvKey.Open(nil, nonce[:], frame[8:], aad[:])
	if err != nil {
		return nil, err
	}
	c.recvSeq = seq
	return plain, nil
}

func (c *AEADConn) Close() error { return c.conn.Close() }

func syncTranscript(clientHelloRaw []byte, serverID string, serverEdPub, serverEphPub, serverNonce []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte("gopurr-clip-v1-sync"))
	writeLenPrefixed(h, clientHelloRaw)
	writeLenPrefixed(h, []byte(serverID))
	writeLenPrefixed(h, serverEdPub)
	writeLenPrefixed(h, serverEphPub)
	writeLenPrefixed(h, serverNonce)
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

func HandshakeSyncClient(conn net.Conn, id *identity, selfID, expectedPeerID string, expectedPeerPub ed25519.PublicKey, now time.Time) (*AEADConn, error) {
	if id == nil || selfID == "" || expectedPeerID == "" || (len(expectedPeerPub) != 0 && len(expectedPeerPub) != ed25519.PublicKeySize) {
		return nil, errors.New("invalid sync handshake identity")
	}
	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	helloRaw, err := json.Marshal(helloHeader{
		Version:   protocolVersion,
		Mode:      "sync",
		ClientID:  selfID,
		EdPub:     id.pub,
		EphPub:    ephPriv.PublicKey().Bytes(),
		Nonce:     nonce[:],
		Timestamp: now.Unix(),
	})
	if err != nil {
		return nil, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, helloRaw); err != nil {
		return nil, err
	}
	shRaw, err := readFrame(conn, handshakeMaxFrame)
	if err != nil {
		return nil, err
	}
	var sh serverHello
	if err := json.Unmarshal(shRaw, &sh); err != nil {
		return nil, err
	}
	verifyPub := expectedPeerPub
	if len(verifyPub) == 0 {
		verifyPub = sh.EdPub
	}
	if sh.ServerID != expectedPeerID || len(verifyPub) != ed25519.PublicKeySize || len(sh.EphPub) != 32 || len(sh.Nonce) != 16 || len(sh.Sig) != ed25519.SignatureSize {
		return nil, errors.New("unexpected server handshake identity")
	}
	peerEph, err := ecdh.X25519().NewPublicKey(sh.EphPub)
	if err != nil {
		return nil, err
	}
	transcript := syncTranscript(helloRaw, sh.ServerID, sh.EdPub, sh.EphPub, sh.Nonce)
	if !ed25519.Verify(verifyPub, transcript[:], sh.Sig) {
		return nil, errors.New("server signature verification failed")
	}
	clientLabel := append([]byte("gopurr-clip-v1-client"), transcript[:]...)
	sig := ed25519.Sign(id.priv, clientLabel)
	finRaw, err := json.Marshal(clientFinish{Sig: sig})
	if err != nil {
		return nil, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, finRaw); err != nil {
		return nil, err
	}
	ss, err := ephPriv.ECDH(peerEph)
	if err != nil {
		return nil, err
	}
	defer clear(ss)
	return newAEADConn(conn, transcript, true, ss)
}

func HandshakeSyncServer(conn net.Conn, helloRaw []byte, h helloHeader, id *identity, selfID, peerID string, peerPub ed25519.PublicKey, now time.Time) (*AEADConn, error) {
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
	transcript := syncTranscript(helloRaw, selfID, id.pub, ephPriv.PublicKey().Bytes(), nonce[:])
	sig := ed25519.Sign(id.priv, transcript[:])
	shRaw, err := json.Marshal(serverHello{
		ServerID: selfID,
		EdPub:    id.pub,
		EphPub:   ephPriv.PublicKey().Bytes(),
		Nonce:    nonce[:],
		Sig:      sig,
	})
	if err != nil {
		return nil, err
	}
	if err := writeFrame(conn, handshakeMaxFrame, shRaw); err != nil {
		return nil, err
	}
	finRaw, err := readFrame(conn, handshakeMaxFrame)
	if err != nil {
		return nil, err
	}
	var fin clientFinish
	if err := json.Unmarshal(finRaw, &fin); err != nil {
		return nil, err
	}
	clientLabel := append([]byte("gopurr-clip-v1-client"), transcript[:]...)
	if !ed25519.Verify(verifyPub, clientLabel, fin.Sig) {
		return nil, errors.New("client signature verification failed")
	}
	ss, err := ephPriv.ECDH(peerEph)
	if err != nil {
		return nil, err
	}
	defer clear(ss)
	return newAEADConn(conn, transcript, false, ss)
}
