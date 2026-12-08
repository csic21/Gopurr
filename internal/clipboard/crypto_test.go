package clipboard

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestSyncHandshakeV2CapabilitiesAndAEADProtections(t *testing.T) {
	idA, err := loadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idB, err := loadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	desktopCaps := PeerCaps{
		AutoWatch:          true,
		MaxImageBytes:      MaxImageBytes,
		MaxInlineFileBytes: MaxInlineFileBytes,
		MaxFileBytes:       MaxFileBytes,
		SupportsMultiFile:  true,
		SupportsDirs:       true,
	}
	mobileCaps := PeerCaps{
		AutoWatch:          false,
		MaxImageBytes:      MaxMobileImageBytes,
		MaxInlineFileBytes: 0,
		MaxFileBytes:       MaxFileBytes,
		SupportsMultiFile:  true,
		SupportsDirs:       true,
	}

	t.Run("inline text and peer capabilities exchanged over AEAD v2", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		errCh := make(chan error, 1)
		var serverAC *AEADConn
		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame, dialHandshakeTimeout)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			if err := json.Unmarshal(raw, &h); err != nil {
				errCh <- err
				return
			}
			ac, err := HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", idA.pub, mobileCaps, "sess-B", now)
			serverAC = ac
			errCh <- err
		}()

		clientAC, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", idB.pub, desktopCaps, "sess-A", now)
		if err != nil {
			t.Fatalf("client handshake: %v", err)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("server handshake: %v", err)
		}
		if clientAC.PeerCaps().MaxInlineFileBytes != 0 || clientAC.PeerCaps().MaxImageBytes != MaxMobileImageBytes || clientAC.PeerSessionID() != "sess-B" {
			t.Fatalf("unexpected server caps seen by client: %+v sess=%q", clientAC.PeerCaps(), clientAC.PeerSessionID())
		}
		if !serverAC.PeerCaps().AutoWatch || serverAC.PeerCaps().MaxInlineFileBytes != MaxInlineFileBytes || serverAC.PeerSessionID() != "sess-A" {
			t.Fatalf("unexpected client caps seen by server: %+v sess=%q", serverAC.PeerCaps(), serverAC.PeerSessionID())
		}

		go func() {
			_ = writeBlobPushStream(context.Background(), clientAC, "item-1", 1, Payload{
				Kind: KindText,
				MIME: MIMEText,
				Data: []byte("hello e2ee v2"),
			})
		}()
		raw, err := serverAC.ReadPlain()
		if err != nil {
			t.Fatal(err)
		}
		hdr, inline, err := decodeItemPushFrame(raw)
		if err != nil || !hdr.Inline || hdr.ItemID != "item-1" || hdr.OriginSeq != 1 {
			t.Fatalf("unexpected push header: %+v err=%v", hdr, err)
		}
		got, err := readBlobPushStream(context.Background(), serverAC, hdr, inline, MaxTextBytes)
		if err != nil || string(got.Data) != "hello e2ee v2" {
			t.Fatalf("decoded mismatch: err=%v data=%q", err, got.Data)
		}
	})

	t.Run("wrong pinned key rejected", func(t *testing.T) {
		_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
		wrongPub := wrongPriv.Public().(ed25519.PublicKey)

		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame, dialHandshakeTimeout)
			if err != nil {
				return
			}
			var h helloHeader
			_ = json.Unmarshal(raw, &h)
			_, _ = HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", idA.pub, desktopCaps, "sess-B", now)
		}()

		if _, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", wrongPub, desktopCaps, "sess-A", now); err == nil {
			t.Fatal("accepted wrong pinned server public key")
		}
	})

	t.Run("protocol v1 hello rejected cleanly", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		oldHello, _ := json.Marshal(helloHeader{
			Version:   1,
			Mode:      "sync",
			ClientID:  "dev-A",
			EdPub:     idA.pub,
			EphPub:    make([]byte, 32),
			Nonce:     make([]byte, 16),
			Timestamp: now.Unix(),
		})
		var h helloHeader
		_ = json.Unmarshal(oldHello, &h)
		if _, err := HandshakeSyncServer(sConn, oldHello, h, idB, "dev-B", "dev-A", nil, desktopCaps, "sess-B", now); err == nil {
			t.Fatal("expected v1 hello to be rejected by v2 server")
		}
	})

	t.Run("tampered ciphertext and replayed sequence rejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		var ss [32]byte
		_, _ = rand.Read(ss[:])
		tr := sha256.Sum256([]byte("transcript-v2"))

		clientAC, err := newAEADConn(cConn, tr, true, ss[:], desktopCaps, "sB")
		if err != nil {
			t.Fatal(err)
		}
		serverAC, err := newAEADConn(sConn, tr, false, ss[:], desktopCaps, "sA")
		if err != nil {
			t.Fatal(err)
		}

		go func() { _ = clientAC.WritePlain([]byte("one")) }()
		if got, err := serverAC.ReadPlain(); err != nil || string(got) != "one" {
			t.Fatalf("valid frame failed: %v %q", err, got)
		}

		// Replay seq=1 by resetting client's sendSeq
		clientAC.sendSeq = 0
		go func() { _ = clientAC.WritePlain([]byte("replay")) }()
		if _, err := serverAC.ReadPlain(); err == nil {
			t.Fatal("accepted replayed sequence")
		}

		// Tamper ciphertext
		clientAC.sendSeq = 5
		go func() {
			frame := make([]byte, 40)
			frame[7] = 6
			_ = writeFrame(cConn, 1024, dialHandshakeTimeout, frame)
		}()
		if _, err := serverAC.ReadPlain(); err == nil {
			t.Fatal("accepted tampered ciphertext")
		}
	})

	t.Run("expired handshake timestamp rejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		errCh := make(chan error, 1)
		go func() {
			defer sConn.Close()
			raw, err := readFrame(sConn, handshakeMaxFrame, dialHandshakeTimeout)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			_ = json.Unmarshal(raw, &h)
			_, err = HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", idA.pub, desktopCaps, "sess-B", now.Add(10*time.Minute))
			errCh <- err
		}()
		_, _ = HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", idB.pub, desktopCaps, "sess-A", now)
		if err := <-errCh; err == nil {
			t.Fatal("accepted handshake outside allowed skew")
		}
	})

	t.Run("chunked blob push stream over 256 KiB AEAD frames", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		errCh := make(chan error, 1)
		var serverAC *AEADConn
		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame, dialHandshakeTimeout)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			if err := json.Unmarshal(raw, &h); err != nil {
				errCh <- err
				return
			}
			ac, err := HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", nil, desktopCaps, "sess-B", now)
			serverAC = ac
			errCh <- err
		}()

		clientAC, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", nil, desktopCaps, "sess-A", now)
		if err != nil {
			t.Fatalf("client handshake: %v", err)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("server handshake: %v", err)
		}

		large := make([]byte, 640*1024+123)
		for i := range large {
			large[i] = byte('a' + (i % 26))
		}
		wantSum := sha256.Sum256(large)
		sendErr := make(chan error, 1)
		go func() {
			sendErr <- writeBlobPushStream(context.Background(), clientAC, "item-large", 7, Payload{
				Kind:   KindText,
				Data:   large,
				MIME:   MIMEText,
				SHA256: wantSum,
			})
		}()

		first, err := serverAC.ReadPlain()
		if err != nil {
			t.Fatalf("read push header: %v", err)
		}
		hdr, inline, err := decodeItemPushFrame(first)
		if err != nil || hdr.Inline || hdr.OriginSeq != 7 {
			t.Fatalf("unexpected chunked header: %+v err=%v", hdr, err)
		}
		got, err := readBlobPushStream(context.Background(), serverAC, hdr, inline, MaxTextBytes)
		if err != nil {
			t.Fatalf("readBlobPushStream: %v", err)
		}
		defer got.Zero()
		if err := <-sendErr; err != nil {
			t.Fatalf("writeBlobPushStream: %v", err)
		}
		if got.Kind != KindText || got.SHA256 != wantSum || len(got.Data) != len(large) {
			t.Fatalf("stream mismatch: kind=%s len=%d wantLen=%d", got.Kind, len(got.Data), len(large))
		}
	})
}
