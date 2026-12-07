package clipboard

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"gopurr/internal/localize"
)

const (
	protocolVersion = 1

	handshakeMaxFrame  = 4096
	dataMaxFrame       = MaxImageBytes + 4096
	StreamChunkBytes   = 256 * 1024
	AutoStageFileBytes = int64(25 << 20)

	msgClipPush  byte = 1
	msgClipAck   byte = 2
	msgRevoke    byte = 3
	msgClipStart byte = 4
	msgClipChunk byte = 5
	msgClipEnd   byte = 6
	msgFileOffer byte = 7
	msgFilePull  byte = 8
	msgFileStart byte = 9
	msgFileChunk byte = 10
	msgFileEnd   byte = 11

	wireKindText  byte = 1
	wireKindImage byte = 2

	ioTimeout            = 15 * time.Second
	dialHandshakeTimeout = 3 * time.Second
)

type helloHeader struct {
	Version   int    `json:"version"`
	Mode      string `json:"mode"` // "sync" | "pair"
	ClientID  string `json:"clientId"`
	Name      string `json:"name,omitempty"`
	EdPub     []byte `json:"edPub,omitempty"`
	EphPub    []byte `json:"ephPub"`
	Nonce     []byte `json:"nonce"`
	Timestamp int64  `json:"timestamp"`
}

type serverHello struct {
	ServerID string `json:"serverId"`
	Name     string `json:"name,omitempty"`
	EdPub    []byte `json:"edPub,omitempty"`
	EphPub   []byte `json:"ephPub"`
	Nonce    []byte `json:"nonce"`
	Sig      []byte `json:"sig,omitempty"`
	Mac      []byte `json:"mac,omitempty"`
}

type clientFinish struct {
	Sig []byte `json:"sig,omitempty"`
	Mac []byte `json:"mac,omitempty"`
}

func writeFrame(conn net.Conn, maxLen int, body []byte) error {
	if len(body) > maxLen {
		return errors.New("frame exceeds maximum size")
	}
	_ = conn.SetWriteDeadline(time.Now().Add(ioTimeout))
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	if _, err := conn.Write(hdr[:]); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err := conn.Write(body)
	return err
}

func readFrame(conn net.Conn, maxLen int) ([]byte, error) {
	_ = conn.SetReadDeadline(time.Now().Add(ioTimeout))
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n < 0 || n > maxLen {
		return nil, errors.New("frame length out of bounds")
	}
	buf := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(conn, buf); err != nil {
			clear(buf)
			return nil, err
		}
	}
	return buf, nil
}

func validatePayloadForWire(p Payload) (kindByte byte, sum [32]byte, err error) {
	switch p.Kind {
	case KindText:
		if len(p.Data) == 0 || len(p.Data) > MaxTextBytes || !utf8.Valid(p.Data) {
			return 0, sum, errors.New("invalid UTF-8 text payload")
		}
		kindByte = wireKindText
	case KindImage:
		if len(p.Data) == 0 || len(p.Data) > MaxImageBytes {
			return 0, sum, errors.New("invalid image payload size")
		}
		kindByte = wireKindImage
	default:
		return 0, sum, errors.New("unsupported payload kind")
	}
	return kindByte, sha256.Sum256(p.Data), nil
}

func wireKindToMeta(b byte) (kind, mime string, maxBytes int, err error) {
	switch b {
	case wireKindText:
		return KindText, MIMEText, MaxTextBytes, nil
	case wireKindImage:
		return KindImage, MIMEImage, MaxImageBytes, nil
	default:
		return "", "", 0, errors.New("unknown payload kind")
	}
}

func encodePush(p Payload) ([]byte, error) {
	kindByte, sum, err := validatePayloadForWire(p)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 1+1+32+4+len(p.Data))
	out[0] = msgClipPush
	out[1] = kindByte
	copy(out[2:34], sum[:])
	binary.BigEndian.PutUint32(out[34:38], uint32(len(p.Data)))
	copy(out[38:], p.Data)
	return out, nil
}

// writePushStream encrypts and sends p over ac. Payloads larger than
// StreamChunkBytes are split into <= 256 KiB authenticated chunks so each
// frame stays responsive and refreshes the per-frame deadline.
func writePushStream(ac *AEADConn, p Payload) error {
	if len(p.Data) <= StreamChunkBytes {
		frame, err := encodePush(p)
		if err != nil {
			return err
		}
		defer clear(frame)
		return ac.WritePlain(frame)
	}
	kindByte, sum, err := validatePayloadForWire(p)
	if err != nil {
		return err
	}
	var start [38]byte
	start[0] = msgClipStart
	start[1] = kindByte
	copy(start[2:34], sum[:])
	binary.BigEndian.PutUint32(start[34:38], uint32(len(p.Data)))
	if err := ac.WritePlain(start[:]); err != nil {
		return err
	}

	chunkBuf := make([]byte, 9+StreamChunkBytes)
	defer clear(chunkBuf)
	for offset := 0; offset < len(p.Data); offset += StreamChunkBytes {
		end := min(offset+StreamChunkBytes, len(p.Data))
		n := end - offset
		chunkBuf[0] = msgClipChunk
		binary.BigEndian.PutUint32(chunkBuf[1:5], uint32(offset))
		binary.BigEndian.PutUint32(chunkBuf[5:9], uint32(n))
		copy(chunkBuf[9:9+n], p.Data[offset:end])
		if err := ac.WritePlain(chunkBuf[:9+n]); err != nil {
			return err
		}
	}

	var endFrame [33]byte
	endFrame[0] = msgClipEnd
	copy(endFrame[1:33], sum[:])
	return ac.WritePlain(endFrame[:])
}

// readPushStream reads either a single-frame msgClipPush or a multi-chunk
// msgClipStart/msgClipChunk/msgClipEnd stream and verifies its SHA-256 digest.
func readPushStream(ac *AEADConn) (Payload, error) {
	raw, err := ac.ReadPlain()
	if err != nil {
		return Payload{}, err
	}
	return readPushStreamWithFirst(ac, raw)
}

func readPushStreamWithFirst(ac *AEADConn, raw []byte) (Payload, error) {
	if len(raw) == 0 {
		return Payload{}, errors.New("empty push frame")
	}
	if raw[0] == msgClipPush {
		defer clear(raw)
		msgType, push, _, _, _, err := decodeMessage(raw)
		if err != nil || msgType != msgClipPush {
			if err == nil {
				err = errors.New("unexpected message type")
			}
			return Payload{}, err
		}
		return push, nil
	}
	if raw[0] != msgClipStart || len(raw) != 38 {
		clear(raw)
		return Payload{}, errors.New("unexpected push stream header")
	}
	kind, mime, maxBytes, err := wireKindToMeta(raw[1])
	if err != nil {
		clear(raw)
		return Payload{}, err
	}
	var expectedSum [32]byte
	copy(expectedSum[:], raw[2:34])
	totalLen := int(binary.BigEndian.Uint32(raw[34:38]))
	clear(raw)
	if totalLen <= 0 || totalLen > maxBytes {
		return Payload{}, errors.New("stream payload length out of bounds")
	}

	data := make([]byte, totalLen)
	received := 0
	for {
		frame, err := ac.ReadPlain()
		if err != nil {
			clear(data)
			return Payload{}, err
		}
		if len(frame) == 0 {
			clear(data)
			return Payload{}, errors.New("empty stream frame")
		}
		switch frame[0] {
		case msgClipChunk:
			if len(frame) < 9 {
				clear(frame)
				clear(data)
				return Payload{}, errors.New("truncated clip chunk")
			}
			offset := int(binary.BigEndian.Uint32(frame[1:5]))
			chunkLen := int(binary.BigEndian.Uint32(frame[5:9]))
			if chunkLen <= 0 || chunkLen > StreamChunkBytes || len(frame) != 9+chunkLen || offset != received || offset+chunkLen > totalLen {
				clear(frame)
				clear(data)
				return Payload{}, errors.New("invalid clip chunk bounds or sequence")
			}
			copy(data[offset:offset+chunkLen], frame[9:])
			received += chunkLen
			clear(frame)
		case msgClipEnd:
			var endSum [32]byte
			validEnd := len(frame) == 33
			if validEnd {
				copy(endSum[:], frame[1:33])
			}
			clear(frame)
			if !validEnd || endSum != expectedSum || received != totalLen {
				clear(data)
				return Payload{}, errors.New("incomplete or mismatched clip stream")
			}
			if kind == KindText && !utf8.Valid(data) {
				clear(data)
				return Payload{}, errors.New("invalid UTF-8 text")
			}
			actualSum := sha256.Sum256(data)
			if actualSum != expectedSum {
				clear(data)
				return Payload{}, errors.New("payload sha256 mismatch")
			}
			return Payload{Kind: kind, MIME: mime, Data: data, SHA256: actualSum}, nil
		default:
			clear(frame)
			clear(data)
			return Payload{}, errors.New("unexpected frame during clip stream")
		}
	}
}

func encodeAck(ok bool, sum [32]byte, reason string) []byte {
	if len(reason) > 256 {
		reason = reason[:256]
	}
	out := make([]byte, 1+1+32+2+len(reason))
	out[0] = msgClipAck
	if ok {
		out[1] = 1
	}
	copy(out[2:34], sum[:])
	binary.BigEndian.PutUint16(out[34:36], uint16(len(reason)))
	copy(out[36:], reason)
	return out
}

func decodeMessage(raw []byte) (msgType byte, push Payload, ackOK bool, ackSum [32]byte, ackReason string, err error) {
	if len(raw) == 0 {
		return 0, Payload{}, false, [32]byte{}, "", errors.New("empty frame")
	}
	msgType = raw[0]
	switch msgType {
	case msgClipPush:
		if len(raw) < 38 {
			return 0, Payload{}, false, [32]byte{}, "", errors.New("truncated clip push")
		}
		var kind, mime string
		switch raw[1] {
		case wireKindText:
			kind, mime = KindText, MIMEText
		case wireKindImage:
			kind, mime = KindImage, MIMEImage
		default:
			return 0, Payload{}, false, [32]byte{}, "", errors.New("unknown payload kind")
		}
		dataLen := int(binary.BigEndian.Uint32(raw[34:38]))
		if dataLen < 0 || len(raw) != 38+dataLen {
			return 0, Payload{}, false, [32]byte{}, "", errors.New("mismatched payload length")
		}
		if kind == KindText && dataLen > MaxTextBytes {
			return 0, Payload{}, false, [32]byte{}, "", errors.New("text exceeds limit")
		}
		if kind == KindImage && (dataLen == 0 || dataLen > MaxImageBytes) {
			return 0, Payload{}, false, [32]byte{}, "", errors.New("image exceeds limit")
		}
		data := make([]byte, dataLen)
		copy(data, raw[38:])
		if kind == KindText && !utf8.Valid(data) {
			clear(data)
			return 0, Payload{}, false, [32]byte{}, "", errors.New("invalid UTF-8 text")
		}
		sum := sha256.Sum256(data)
		var expected [32]byte
		copy(expected[:], raw[2:34])
		if sum != expected {
			clear(data)
			return 0, Payload{}, false, [32]byte{}, "", errors.New("payload sha256 mismatch")
		}
		return msgClipPush, Payload{Kind: kind, MIME: mime, Data: data, SHA256: sum}, false, [32]byte{}, "", nil
	case msgClipAck:
		if len(raw) < 36 {
			return 0, Payload{}, false, [32]byte{}, "", errors.New("truncated ack")
		}
		ackOK = raw[1] == 1
		copy(ackSum[:], raw[2:34])
		rlen := int(binary.BigEndian.Uint16(raw[34:36]))
		if len(raw) != 36+rlen {
			return 0, Payload{}, false, [32]byte{}, "", errors.New("mismatched ack reason")
		}
		ackReason = string(raw[36:])
		return msgClipAck, Payload{}, ackOK, ackSum, ackReason, nil
	case msgRevoke:
		return msgRevoke, Payload{}, false, [32]byte{}, "", nil
	default:
		return 0, Payload{}, false, [32]byte{}, "", errors.New("unknown message type")
	}
}

type fileOfferMsg struct {
	OfferID   string `json:"offerId"`
	FileName  string `json:"fileName"`
	MIME      string `json:"mime"`
	Size      int64  `json:"size"`
	ExpiresAt int64  `json:"expiresAt"`
}

type filePullMsg struct {
	OfferID string `json:"offerId"`
}

type fileStartMsg struct {
	OfferID  string `json:"offerId"`
	FileName string `json:"fileName"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
}

func encodeTypedJSON(msgType byte, v any) ([]byte, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 1+len(body))
	out[0] = msgType
	copy(out[1:], body)
	return out, nil
}

func decodeTypedJSON(raw []byte, expected byte, dst any) error {
	if len(raw) < 2 || raw[0] != expected {
		return errors.New("unexpected control frame")
	}
	return json.Unmarshal(raw[1:], dst)
}

func encodeFileOffer(m fileOfferMsg) ([]byte, error) { return encodeTypedJSON(msgFileOffer, m) }
func decodeFileOffer(raw []byte) (fileOfferMsg, error) {
	var m fileOfferMsg
	err := decodeTypedJSON(raw, msgFileOffer, &m)
	return m, err
}

func encodeFilePull(m filePullMsg) ([]byte, error) { return encodeTypedJSON(msgFilePull, m) }
func decodeFilePull(raw []byte) (filePullMsg, error) {
	var m filePullMsg
	err := decodeTypedJSON(raw, msgFilePull, &m)
	return m, err
}

func encodeFileStart(m fileStartMsg) ([]byte, error) { return encodeTypedJSON(msgFileStart, m) }
func decodeFileStart(raw []byte) (fileStartMsg, error) {
	var m fileStartMsg
	err := decodeTypedJSON(raw, msgFileStart, &m)
	return m, err
}

func writeFileStream(ctx context.Context, ac *AEADConn, offerID, filePath, fileName, mime string, maxBytes int64) ([32]byte, int64, error) {
	var zero [32]byte
	info, err := validateLocalFile(filePath)
	if err != nil {
		return zero, 0, err
	}
	size := info.Size()
	if size <= 0 || size > maxBytes {
		return zero, 0, errors.New("file size out of bounds")
	}
	f, err := os.Open(filePath)
	if err != nil {
		return zero, 0, err
	}
	defer f.Close()

	startRaw, err := encodeFileStart(fileStartMsg{
		OfferID:  offerID,
		FileName: fileName,
		MIME:     mime,
		Size:     size,
	})
	if err != nil {
		return zero, 0, err
	}
	if err := ac.WritePlain(startRaw); err != nil {
		return zero, 0, err
	}

	hasher := sha256.New()
	chunkBuf := make([]byte, 13+StreamChunkBytes)
	defer clear(chunkBuf)
	var offset int64
	for offset < size {
		if err := ctx.Err(); err != nil {
			return zero, 0, err
		}
		n, readErr := io.ReadFull(f, chunkBuf[13:])
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return zero, 0, readErr
		}
		if n == 0 {
			break
		}
		if offset+int64(n) > size {
			return zero, 0, errors.New("file grew during transfer")
		}
		chunkBuf[0] = msgFileChunk
		binary.BigEndian.PutUint64(chunkBuf[1:9], uint64(offset))
		binary.BigEndian.PutUint32(chunkBuf[9:13], uint32(n))
		_, _ = hasher.Write(chunkBuf[13 : 13+n])
		if err := ac.WritePlain(chunkBuf[:13+n]); err != nil {
			return zero, 0, err
		}
		offset += int64(n)
	}
	if offset != size {
		return zero, 0, errors.New("file truncated during transfer")
	}

	var sum [32]byte
	copy(sum[:], hasher.Sum(nil))
	var endFrame [33]byte
	endFrame[0] = msgFileEnd
	copy(endFrame[1:33], sum[:])
	if err := ac.WritePlain(endFrame[:]); err != nil {
		return zero, 0, err
	}
	return sum, size, nil
}

func readFileStream(ctx context.Context, ac *AEADConn, destPath string, maxBytes int64, onProgress func(received, total int64)) (fileStartMsg, [32]byte, error) {
	var zero [32]byte
	first, err := ac.ReadPlain()
	if err != nil {
		return fileStartMsg{}, zero, err
	}
	if len(first) == 0 {
		return fileStartMsg{}, zero, errors.New("empty file stream header")
	}
	if first[0] == msgClipAck {
		_, _, _, _, reason, ackErr := decodeMessage(first)
		clear(first)
		if ackErr != nil {
			return fileStartMsg{}, zero, ackErr
		}
		switch reason {
		case "disabled":
			return fileStartMsg{}, zero, errors.New(localize.Text("对方未开启共享剪贴板"))
		case "send_denied", "receive_denied":
			return fileStartMsg{}, zero, errors.New(localize.Text("对方已关闭共享此文件"))
		case "expired", "not_found":
			return fileStartMsg{}, zero, errors.New(localize.Text("文件分享已过期或已更换"))
		case "size_exceeded":
			return fileStartMsg{}, zero, errors.New(localize.Text("文件超过 500 MiB 上限"))
		default:
			return fileStartMsg{}, zero, errors.New(localize.Text("对方拒绝发送文件"))
		}
	}
	start, err := decodeFileStart(first)
	clear(first)
	if err != nil {
		return fileStartMsg{}, zero, err
	}
	if start.Size <= 0 || start.Size > maxBytes {
		return fileStartMsg{}, zero, errors.New(localize.Text("文件大小超出限制"))
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return fileStartMsg{}, zero, err
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fileStartMsg{}, zero, err
	}
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(destPath)
		}
	}()

	hasher := sha256.New()
	var received int64
	for {
		if err := ctx.Err(); err != nil {
			return fileStartMsg{}, zero, err
		}
		frame, err := ac.ReadPlain()
		if err != nil {
			return fileStartMsg{}, zero, err
		}
		if len(frame) == 0 {
			return fileStartMsg{}, zero, errors.New("empty file frame")
		}
		switch frame[0] {
		case msgFileChunk:
			if len(frame) < 13 {
				clear(frame)
				return fileStartMsg{}, zero, errors.New("truncated file chunk")
			}
			offset := binary.BigEndian.Uint64(frame[1:9])
			chunkLen := int(binary.BigEndian.Uint32(frame[9:13]))
			if chunkLen <= 0 || chunkLen > StreamChunkBytes || len(frame) != 13+chunkLen ||
				int64(offset) != received || received+int64(chunkLen) > start.Size {
				clear(frame)
				return fileStartMsg{}, zero, errors.New("invalid file chunk bounds or sequence")
			}
			if _, wErr := f.Write(frame[13:]); wErr != nil {
				clear(frame)
				return fileStartMsg{}, zero, wErr
			}
			_, _ = hasher.Write(frame[13:])
			received += int64(chunkLen)
			clear(frame)
			if onProgress != nil {
				onProgress(received, start.Size)
			}
		case msgFileEnd:
			var endSum [32]byte
			validEnd := len(frame) == 33
			if validEnd {
				copy(endSum[:], frame[1:33])
			}
			clear(frame)
			if !validEnd || received != start.Size {
				return fileStartMsg{}, zero, errors.New("incomplete file stream")
			}
			var actualSum [32]byte
			copy(actualSum[:], hasher.Sum(nil))
			if actualSum != endSum {
				return fileStartMsg{}, zero, errors.New("file sha256 mismatch")
			}
			if err := f.Close(); err != nil {
				return fileStartMsg{}, zero, err
			}
			cleanup = false
			return start, actualSum, nil
		default:
			clear(frame)
			return fileStartMsg{}, zero, errors.New("unexpected frame during file stream")
		}
	}
}
