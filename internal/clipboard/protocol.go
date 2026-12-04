package clipboard

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
	"unicode/utf8"
)

const (
	protocolVersion = 1

	handshakeMaxFrame = 4096
	dataMaxFrame      = MaxImageBytes + 4096

	msgClipPush byte = 1
	msgClipAck  byte = 2
	msgRevoke   byte = 3

	wireKindText  byte = 1
	wireKindImage byte = 2

	ioTimeout = 10 * time.Second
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

func encodePush(p Payload) ([]byte, error) {
	var kindByte byte
	switch p.Kind {
	case KindText:
		if len(p.Data) > MaxTextBytes || !utf8.Valid(p.Data) {
			return nil, errors.New("invalid UTF-8 text payload")
		}
		kindByte = wireKindText
	case KindImage:
		if len(p.Data) == 0 || len(p.Data) > MaxImageBytes {
			return nil, errors.New("invalid image payload size")
		}
		kindByte = wireKindImage
	default:
		return nil, errors.New("unsupported payload kind")
	}
	sum := sha256.Sum256(p.Data)
	out := make([]byte, 1+1+32+4+len(p.Data))
	out[0] = msgClipPush
	out[1] = kindByte
	copy(out[2:34], sum[:])
	binary.BigEndian.PutUint32(out[34:38], uint32(len(p.Data)))
	copy(out[38:], p.Data)
	return out, nil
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
