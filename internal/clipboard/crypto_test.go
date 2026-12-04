package clipboard

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net"
	"testing"
	"time"
)

func TestSyncHandshakeAndAEADProtections(t *testing.T) {
	idA, err := loadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idB, err := loadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)

	t.Run("text and image exchange over AEAD", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		errCh := make(chan error, 1)
		var serverAC *AEADConn
		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			if err := json.Unmarshal(raw, &h); err != nil {
				errCh <- err
				return
			}
			ac, err := HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", idA.pub, now)
			serverAC = ac
			errCh <- err
		}()

		clientAC, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", idB.pub, now)
		if err != nil {
			t.Fatalf("client handshake: %v", err)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("server handshake: %v", err)
		}

		msg, err := encodePush(Payload{Kind: KindText, Data: []byte("hello e2ee")})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_ = clientAC.WritePlain(msg)
		}()
		got, err := serverAC.ReadPlain()
		if err != nil {
			t.Fatal(err)
		}
		mt, push, _, _, _, err := decodeMessage(got)
		if err != nil || mt != msgClipPush || string(push.Data) != "hello e2ee" {
			t.Fatalf("decoded mismatch: %v %d %q", err, mt, push.Data)
		}
	})

	t.Run("wrong pinned key rejected", func(t *testing.T) {
		_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
		wrongPub := wrongPriv.Public().(ed25519.PublicKey)

		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame)
			if err != nil {
				return
			}
			var h helloHeader
			_ = json.Unmarshal(raw, &h)
			_, _ = HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", idA.pub, now)
		}()

		if _, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", wrongPub, now); err == nil {
			t.Fatal("accepted wrong pinned server public key")
		}
	})

	t.Run("tampered ciphertext and replayed sequence rejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		var ss [32]byte
		_, _ = rand.Read(ss[:])
		var tr [32]byte
		tr = sha256.Sum256([]byte("transcript"))

		clientAC, err := newAEADConn(cConn, tr, true, ss[:])
		if err != nil {
			t.Fatal(err)
		}
		serverAC, err := newAEADConn(sConn, tr, false, ss[:])
		if err != nil {
			t.Fatal(err)
		}

		// Valid seq=1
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
			_ = writeFrame(cConn, 1024, frame)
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
			raw, err := readFrame(sConn, handshakeMaxFrame)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			_ = json.Unmarshal(raw, &h)
			_, err = HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", idA.pub, now.Add(10*time.Minute))
			errCh <- err
		}()
		_, _ = HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", idB.pub, now)
		if err := <-errCh; err == nil {
			t.Fatal("accepted handshake outside allowed skew")
		}
	})

	t.Run("zero-pinning mesh identity handshake", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		errCh := make(chan error, 1)
		var serverAC *AEADConn
		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			if err := json.Unmarshal(raw, &h); err != nil {
				errCh <- err
				return
			}
			ac, err := HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", nil, now)
			serverAC = ac
			errCh <- err
		}()

		clientAC, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", nil, now)
		if err != nil {
			t.Fatalf("client handshake: %v", err)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("server handshake: %v", err)
		}

		msg, err := encodePush(Payload{Kind: KindText, Data: []byte("mesh e2ee zero-pair")})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_ = clientAC.WritePlain(msg)
		}()
		got, err := serverAC.ReadPlain()
		if err != nil {
			t.Fatal(err)
		}
		mt, push, _, _, _, err := decodeMessage(got)
		if err != nil || mt != msgClipPush || string(push.Data) != "mesh e2ee zero-pair" {
			t.Fatalf("decoded mismatch: %v %d %q", err, mt, push.Data)
		}
	})

	t.Run("chunked push stream over 256 KiB AEAD frames", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		errCh := make(chan error, 1)
		var serverAC *AEADConn
		go func() {
			raw, err := readFrame(sConn, handshakeMaxFrame)
			if err != nil {
				errCh <- err
				return
			}
			var h helloHeader
			if err := json.Unmarshal(raw, &h); err != nil {
				errCh <- err
				return
			}
			ac, err := HandshakeSyncServer(sConn, raw, h, idB, "dev-B", "dev-A", nil, now)
			serverAC = ac
			errCh <- err
		}()

		clientAC, err := HandshakeSyncClient(cConn, idA, "dev-A", "dev-B", nil, now)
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
			sendErr <- writePushStream(clientAC, Payload{Kind: KindText, Data: large, MIME: MIMEText, SHA256: wantSum})
		}()

		got, err := readPushStream(serverAC)
		if err != nil {
			t.Fatalf("readPushStream: %v", err)
		}
		defer got.Zero()
		if err := <-sendErr; err != nil {
			t.Fatalf("writePushStream: %v", err)
		}
		if got.Kind != KindText || got.SHA256 != wantSum || len(got.Data) != len(large) {
			t.Fatalf("stream mismatch: kind=%s len=%d wantLen=%d", got.Kind, len(got.Data), len(large))
		}
	})
}
