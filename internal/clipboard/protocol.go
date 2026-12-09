package clipboard

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"
	"unicode/utf8"

	"gopurr/internal/localize"
)

const (
	protocolVersion = 2

	handshakeMaxFrame = 4096
	pushHeaderMaxLen  = 64 * 1024
	StreamChunkBytes  = 256 * 1024
	dataMaxFrame      = StreamChunkBytes + pushHeaderMaxLen + 1024

	msgItemPush  byte = 1 // [1:type][4:hdrLen][hdrJSON][inlineBytes?]
	msgItemOffer byte = 2 // [1:type][offerJSON]
	msgOfferPull byte = 3 // [1:type][pullJSON]
	msgDataChunk byte = 4 // [1:type][4:entryIdx][8:offset][4:len][payload]
	msgDataEnd   byte = 5 // [1:type][endJSON]
	msgAck       byte = 6 // [1:type][ackJSON]

	dialHandshakeTimeout = 5 * time.Second
	// A peer that refuses or never answers is skipped for this long so the
	// next copy is not held for another full handshake.
	peerDialBackoff  = 30 * time.Second
	chunkIdleTimeout = 30 * time.Second
)

type helloHeader struct {
	Version   int      `json:"version"`
	Mode      string   `json:"mode"` // "sync"
	ClientID  string   `json:"clientId"`
	SessionID string   `json:"sessionId,omitempty"`
	Name      string   `json:"name,omitempty"`
	EdPub     []byte   `json:"edPub,omitempty"`
	EphPub    []byte   `json:"ephPub"`
	Nonce     []byte   `json:"nonce"`
	Timestamp int64    `json:"timestamp"`
	Caps      PeerCaps `json:"caps"`
}

type serverHello struct {
	ServerID  string   `json:"serverId"`
	SessionID string   `json:"sessionId,omitempty"`
	Name      string   `json:"name,omitempty"`
	EdPub     []byte   `json:"edPub,omitempty"`
	EphPub    []byte   `json:"ephPub"`
	Nonce     []byte   `json:"nonce"`
	Caps      PeerCaps `json:"caps"`
	Sig       []byte   `json:"sig,omitempty"`
}

type clientFinish struct {
	Sig []byte `json:"sig,omitempty"`
}

type itemPushHeader struct {
	ItemID      string      `json:"itemId"`
	OriginSeq   uint64      `json:"originSeq"`
	Kind        string      `json:"kind"` // KindText | KindImage | KindFile
	MIME        string      `json:"mime,omitempty"`
	Size        int64       `json:"size"`
	SHA256      string      `json:"sha256,omitempty"` // hex (text/image)
	Inline      bool        `json:"inline,omitempty"` // true => payload follows hdrJSON in same frame
	DisplayName string      `json:"displayName,omitempty"`
	Roots       []string    `json:"roots,omitempty"`
	Entries     []FileEntry `json:"entries,omitempty"`
	// HTMLSize/HTMLSHA256 describe the optional HTML flavor streamed after
	// the main text payload as chunk entry 1 (text only, streamed form).
	HTMLSize   int64  `json:"htmlSize,omitempty"`
	HTMLSHA256 string `json:"htmlSha256,omitempty"`
}

type itemOfferMsg struct {
	OfferID     string      `json:"offerId"`
	ItemID      string      `json:"itemId"`
	OriginSeq   uint64      `json:"originSeq"`
	DisplayName string      `json:"displayName"`
	MIME        string      `json:"mime,omitempty"`
	Roots       []string    `json:"roots"`
	Entries     []FileEntry `json:"entries"`
	TotalSize   int64       `json:"totalSize"`
	TTLMs       int64       `json:"ttlMs"`
}

type offerPullMsg struct {
	OfferID string `json:"offerId"`
}

type dataEndMsg struct {
	ItemID    string         `json:"itemId"`
	SHA256    string         `json:"sha256,omitempty"`
	EntrySums map[int]string `json:"entrySums,omitempty"`
}

type ackMsg struct {
	OK     bool   `json:"ok"`
	ItemID string `json:"itemId,omitempty"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

func writeFrame(conn net.Conn, maxLen int, timeout time.Duration, body []byte) error {
	if len(body) > maxLen {
		return errors.New("frame exceeds maximum size")
	}
	if timeout > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(timeout))
	}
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

func readFrame(conn net.Conn, maxLen int, timeout time.Duration) ([]byte, error) {
	if timeout > 0 {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
	}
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

func encodeItemPushFrame(hdr itemPushHeader, inline []byte) ([]byte, error) {
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return nil, err
	}
	if len(hdrJSON) > pushHeaderMaxLen {
		return nil, errors.New("push header exceeds limit")
	}
	if len(inline) > StreamChunkBytes {
		return nil, errors.New("inline payload exceeds chunk size")
	}
	out := make([]byte, 5+len(hdrJSON)+len(inline))
	out[0] = msgItemPush
	binary.BigEndian.PutUint32(out[1:5], uint32(len(hdrJSON)))
	copy(out[5:5+len(hdrJSON)], hdrJSON)
	if len(inline) > 0 {
		copy(out[5+len(hdrJSON):], inline)
	}
	return out, nil
}

func decodeItemPushFrame(raw []byte) (itemPushHeader, []byte, error) {
	if len(raw) < 6 || raw[0] != msgItemPush {
		return itemPushHeader{}, nil, errors.New("invalid item push frame")
	}
	hdrLen := int(binary.BigEndian.Uint32(raw[1:5]))
	if hdrLen <= 0 || hdrLen > pushHeaderMaxLen || len(raw) < 5+hdrLen {
		return itemPushHeader{}, nil, errors.New("invalid item push header length")
	}
	var hdr itemPushHeader
	if err := json.Unmarshal(raw[5:5+hdrLen], &hdr); err != nil {
		return itemPushHeader{}, nil, err
	}
	var inline []byte
	tail := raw[5+hdrLen:]
	if hdr.Inline {
		if len(tail) > StreamChunkBytes {
			return itemPushHeader{}, nil, errors.New("inline payload exceeds limit")
		}
		inline = append([]byte(nil), tail...)
	} else if len(tail) != 0 {
		return itemPushHeader{}, nil, errors.New("unexpected trailing bytes on streamed push header")
	}
	return hdr, inline, nil
}

func writeAck(ac *AEADConn, ok bool, itemID, reason, errText string) error {
	if len(errText) > 256 {
		errText = errText[:256]
	}
	raw, err := encodeTypedJSON(msgAck, ackMsg{
		OK:     ok,
		ItemID: itemID,
		Reason: reason,
		Error:  errText,
	})
	if err != nil {
		return err
	}
	return ac.WritePlain(raw)
}

func readAck(ac *AEADConn) (ackMsg, error) {
	raw, err := ac.ReadPlain()
	if err != nil {
		return ackMsg{}, err
	}
	defer clear(raw)
	var ack ackMsg
	if err := decodeTypedJSON(raw, msgAck, &ack); err != nil {
		return ackMsg{}, err
	}
	return ack, nil
}

func localizedAckError(ack ackMsg) error {
	switch ack.Reason {
	case "disabled":
		return errors.New(localize.Text("对方未开启共享剪贴板"))
	case "receive_denied":
		return errors.New(localize.Text("对方已关闭接收本机剪贴板"))
	case "send_denied":
		return errors.New(localize.Text("对方已关闭共享此文件"))
	case "expired", "not_found":
		return errors.New(localize.Text("文件分享已过期或已更换"))
	case "size_exceeded":
		return errors.New(localize.Text("内容超过对端大小上限"))
	case "invalid_image":
		return errors.New(localize.Text("剪贴板图片无效"))
	default:
		if ack.Error != "" {
			return errors.New(ack.Error)
		}
		return errors.New(localize.Text("对方拒绝接收剪贴板"))
	}
}

// writeBlobPushStream sends a text or image item over ac. Payloads <= 256 KiB
// fit in a single msgItemPush frame; larger payloads stream as 256 KiB
// msgDataChunk frames terminated by msgDataEnd.
func writeBlobPushStream(ctx context.Context, ac *AEADConn, itemID string, originSeq uint64, p Payload) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch p.Kind {
	case KindText:
		if len(p.Data) == 0 || len(p.Data) > MaxTextBytes || !utf8.Valid(p.Data) {
			return errors.New("invalid UTF-8 text payload")
		}
	case KindImage:
		if len(p.Data) == 0 || len(p.Data) > MaxImageBytes {
			return errors.New("invalid image payload size")
		}
		if p.MIME == "" {
			p.MIME = MIMEImage
		}
		if !isPreservedImageMIME(p.MIME) {
			return errors.New("unsupported image MIME")
		}
	default:
		return errors.New("unsupported blob payload kind")
	}
	sum := sha256.Sum256(p.Data)
	sumHex := hex.EncodeToString(sum[:])

	// The HTML flavor only travels when both sides negotiated it; otherwise
	// the payload degrades to plain text exactly as before.
	includeHTML := p.Kind == KindText && ac.PeerCaps().SupportsHTML && sanitizeHTMLFlavor(p.HTML) != nil

	hdr := itemPushHeader{
		ItemID:    itemID,
		OriginSeq: originSeq,
		Kind:      p.Kind,
		MIME:      p.MIME,
		Size:      int64(len(p.Data)),
		SHA256:    sumHex,
	}
	if includeHTML {
		htmlSum := sha256.Sum256(p.HTML)
		hdr.HTMLSize = int64(len(p.HTML))
		hdr.HTMLSHA256 = hex.EncodeToString(htmlSum[:])
	}
	if len(p.Data) <= StreamChunkBytes && !includeHTML {
		hdr.Inline = true
		frame, err := encodeItemPushFrame(hdr, p.Data)
		if err != nil {
			return err
		}
		defer clear(frame)
		return ac.WritePlain(frame)
	}

	hdrFrame, err := encodeItemPushFrame(hdr, nil)
	if err != nil {
		return err
	}
	if err := ac.WritePlain(hdrFrame); err != nil {
		return err
	}

	chunkBuf := make([]byte, 17+StreamChunkBytes)
	defer clear(chunkBuf)
	for offset := 0; offset < len(p.Data); offset += StreamChunkBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := min(offset+StreamChunkBytes, len(p.Data))
		n := end - offset
		chunkBuf[0] = msgDataChunk
		binary.BigEndian.PutUint32(chunkBuf[1:5], 0)
		binary.BigEndian.PutUint64(chunkBuf[5:13], uint64(offset))
		binary.BigEndian.PutUint32(chunkBuf[13:17], uint32(n))
		copy(chunkBuf[17:17+n], p.Data[offset:end])
		if err := ac.WritePlain(chunkBuf[:17+n]); err != nil {
			return err
		}
	}

	if includeHTML {
		for offset := 0; offset < len(p.HTML); offset += StreamChunkBytes {
			if err := ctx.Err(); err != nil {
				return err
			}
			end := min(offset+StreamChunkBytes, len(p.HTML))
			n := end - offset
			chunkBuf[0] = msgDataChunk
			binary.BigEndian.PutUint32(chunkBuf[1:5], 1)
			binary.BigEndian.PutUint64(chunkBuf[5:13], uint64(offset))
			binary.BigEndian.PutUint32(chunkBuf[13:17], uint32(n))
			copy(chunkBuf[17:17+n], p.HTML[offset:end])
			if err := ac.WritePlain(chunkBuf[:17+n]); err != nil {
				return err
			}
		}
	}

	endRaw, err := encodeTypedJSON(msgDataEnd, dataEndMsg{
		ItemID: itemID,
		SHA256: sumHex,
	})
	if err != nil {
		return err
	}
	return ac.WritePlain(endRaw)
}

func readBlobPushStream(ctx context.Context, ac *AEADConn, hdr itemPushHeader, inline []byte, maxBytes int) (Payload, error) {
	if hdr.Size <= 0 || hdr.Size > int64(maxBytes) {
		return Payload{}, errors.New("payload size out of bounds")
	}
	var expectedSum [32]byte
	decSum, err := hex.DecodeString(hdr.SHA256)
	if err != nil || len(decSum) != 32 {
		return Payload{}, errors.New("invalid payload sha256 header")
	}
	copy(expectedSum[:], decSum)

	mimeType := hdr.MIME
	if hdr.Kind == KindText {
		mimeType = MIMEText
	} else if hdr.Kind == KindImage {
		if mimeType == "" {
			mimeType = MIMEImage
		} else if !isPreservedImageMIME(mimeType) {
			return Payload{}, errors.New("unsupported image MIME")
		}
	} else {
		return Payload{}, errors.New("unexpected blob kind")
	}

	// Optional HTML flavor: text only, streamed (never inline), size-capped
	// and digest-checked like the main payload.
	var expectedHTMLSum [32]byte
	var htmlBuf []byte
	var htmlReceived int64
	if hdr.HTMLSize > 0 {
		if hdr.Kind != KindText || hdr.HTMLSize > MaxHTMLBytes || hdr.Inline {
			return Payload{}, errors.New("invalid HTML flavor header")
		}
		decHTMLSum, err := hex.DecodeString(hdr.HTMLSHA256)
		if err != nil || len(decHTMLSum) != 32 {
			return Payload{}, errors.New("invalid HTML sha256 header")
		}
		copy(expectedHTMLSum[:], decHTMLSum)
		htmlBuf = make([]byte, int(hdr.HTMLSize))
	} else if hdr.HTMLSHA256 != "" {
		return Payload{}, errors.New("invalid HTML flavor header")
	}

	var data []byte
	if hdr.Inline {
		if int64(len(inline)) != hdr.Size {
			clear(inline)
			return Payload{}, errors.New("inline payload length mismatch")
		}
		data = inline
	} else {
		data = make([]byte, int(hdr.Size))
		var received int64
		for {
			if err := ctx.Err(); err != nil {
				clear(data)
				clear(htmlBuf)
				return Payload{}, err
			}
			frame, err := ac.ReadPlain()
			if err != nil {
				clear(data)
				clear(htmlBuf)
				return Payload{}, err
			}
			if len(frame) == 0 {
				clear(data)
				clear(htmlBuf)
				return Payload{}, errors.New("empty stream frame")
			}
			switch frame[0] {
			case msgDataChunk:
				if len(frame) < 17 {
					clear(frame)
					clear(data)
					clear(htmlBuf)
					return Payload{}, errors.New("truncated data chunk")
				}
				entryIdx := binary.BigEndian.Uint32(frame[1:5])
				offset := binary.BigEndian.Uint64(frame[5:13])
				chunkLen := int(binary.BigEndian.Uint32(frame[13:17]))
				if entryIdx == 1 {
					if htmlBuf == nil || chunkLen <= 0 || chunkLen > StreamChunkBytes ||
						len(frame) != 17+chunkLen || int64(offset) != htmlReceived || htmlReceived+int64(chunkLen) > hdr.HTMLSize {
						clear(frame)
						clear(data)
						clear(htmlBuf)
						return Payload{}, errors.New("invalid HTML chunk bounds or sequence")
					}
					copy(htmlBuf[htmlReceived:htmlReceived+int64(chunkLen)], frame[17:])
					htmlReceived += int64(chunkLen)
					clear(frame)
					break
				}
				if entryIdx != 0 || chunkLen <= 0 || chunkLen > StreamChunkBytes ||
					len(frame) != 17+chunkLen || int64(offset) != received || received+int64(chunkLen) > hdr.Size {
					clear(frame)
					clear(data)
					clear(htmlBuf)
					return Payload{}, errors.New("invalid blob chunk bounds or sequence")
				}
				copy(data[received:received+int64(chunkLen)], frame[17:])
				received += int64(chunkLen)
				clear(frame)
			case msgDataEnd:
				var end dataEndMsg
				decErr := decodeTypedJSON(frame, msgDataEnd, &end)
				clear(frame)
				if decErr != nil || end.ItemID != hdr.ItemID || end.SHA256 != hdr.SHA256 || received != hdr.Size || htmlReceived != hdr.HTMLSize {
					clear(data)
					clear(htmlBuf)
					return Payload{}, errors.New("incomplete or mismatched blob stream")
				}
				goto verify
			default:
				clear(frame)
				clear(data)
				clear(htmlBuf)
				return Payload{}, errors.New("unexpected frame during blob stream")
			}
		}
	}

verify:
	if hdr.Kind == KindText && !utf8.Valid(data) {
		clear(data)
		clear(htmlBuf)
		return Payload{}, errors.New("invalid UTF-8 text")
	}
	actual := sha256.Sum256(data)
	if actual != expectedSum {
		clear(data)
		clear(htmlBuf)
		return Payload{}, errors.New("payload sha256 mismatch")
	}
	if hdr.HTMLSize > 0 && sha256.Sum256(htmlBuf) != expectedHTMLSum {
		clear(data)
		clear(htmlBuf)
		return Payload{}, errors.New("HTML sha256 mismatch")
	}
	cleanHTML := sanitizeHTMLFlavor(htmlBuf)
	if cleanHTML == nil && htmlBuf != nil {
		clear(htmlBuf)
	}
	return Payload{
		Kind:   hdr.Kind,
		MIME:   mimeType,
		Data:   data,
		HTML:   cleanHTML,
		SHA256: actual,
	}, nil
}

// writeFilePushStream streams all regular files in manifest m over ac as
// msgItemPush -> msgDataChunk* -> msgDataEnd with per-entry SHA-256 digests.
// Used identically by both Tier-1 eager file push and Tier-2 offer pull.
func writeFilePushStream(ctx context.Context, ac *AEADConn, itemID string, originSeq uint64, m FileManifest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(m.Entries) == 0 || len(m.Entries) != len(m.Sources) {
		return errors.New("invalid file manifest")
	}

	// Pre-validate and pre-open every regular source file before emitting the
	// header so missing/unreadable (e.g. macOS TCC EPERM) files fail cleanly on
	// the sender instead of creating and aborting an empty staging directory on
	// the receiver.
	for i, e := range m.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.IsDir {
			continue
		}
		srcPath := m.Sources[i]
		info, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("source entry is no longer a regular file")
		}
		if info.Size() != e.Size {
			return errors.New("file size changed during transfer")
		}
		f, err := os.Open(srcPath)
		if err != nil {
			return err
		}
		_ = f.Close()
	}

	hdr := itemPushHeader{
		ItemID:      itemID,
		OriginSeq:   originSeq,
		Kind:        KindFile,
		MIME:        m.MIME,
		Size:        m.TotalSize,
		DisplayName: m.DisplayName,
		Roots:       m.Roots,
		Entries:     m.Entries,
	}
	hdrFrame, err := encodeItemPushFrame(hdr, nil)
	if err != nil {
		return err
	}
	if err := ac.WritePlain(hdrFrame); err != nil {
		return err
	}

	entrySums := make(map[int]string, len(m.Entries))
	chunkBuf := make([]byte, 17+StreamChunkBytes)
	defer clear(chunkBuf)

	emptyHash := sha256.Sum256(nil)
	emptyHex := hex.EncodeToString(emptyHash[:])

	for i, e := range m.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.IsDir {
			continue
		}
		srcPath := m.Sources[i]
		info, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("source entry is no longer a regular file")
		}
		if info.Size() != e.Size {
			return errors.New("file size changed during transfer")
		}
		if e.Size == 0 {
			entrySums[i] = emptyHex
			continue
		}
		f, err := os.Open(srcPath)
		if err != nil {
			return err
		}
		hasher := sha256.New()
		var offset int64
		for offset < e.Size {
			if err := ctx.Err(); err != nil {
				_ = f.Close()
				return err
			}
			want := min(int64(StreamChunkBytes), e.Size-offset)
			n, readErr := io.ReadFull(f, chunkBuf[17:17+want])
			if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
				_ = f.Close()
				return readErr
			}
			if n == 0 {
				break
			}
			chunkBuf[0] = msgDataChunk
			binary.BigEndian.PutUint32(chunkBuf[1:5], uint32(i))
			binary.BigEndian.PutUint64(chunkBuf[5:13], uint64(offset))
			binary.BigEndian.PutUint32(chunkBuf[13:17], uint32(n))
			_, _ = hasher.Write(chunkBuf[17 : 17+n])
			if err := ac.WritePlain(chunkBuf[:17+n]); err != nil {
				_ = f.Close()
				return err
			}
			offset += int64(n)
		}
		_ = f.Close()
		if offset != e.Size {
			return errors.New("file truncated during transfer")
		}
		entrySums[i] = hex.EncodeToString(hasher.Sum(nil))
	}

	endRaw, err := encodeTypedJSON(msgDataEnd, dataEndMsg{
		ItemID:    itemID,
		EntrySums: entrySums,
	})
	if err != nil {
		return err
	}
	return ac.WritePlain(endRaw)
}

// readFilePushStream validates the incoming file manifest, streams each entry
// atomically into stageDir via StagingCache, verifies per-entry SHA-256 digests,
// and returns the validated manifest plus materialized top-level root paths.
func readFilePushStream(
	ctx context.Context,
	ac *AEADConn,
	hdr itemPushHeader,
	cache *stagingCache,
	stageDir string,
	maxBytes int64,
	onProgress func(received, total int64),
) (FileManifest, []string, error) {
	manifest, err := validateRemoteManifest(hdr.Roots, hdr.Entries, hdr.Size, maxBytes)
	if err != nil {
		return FileManifest{}, nil, err
	}
	if hdr.MIME != "" && len(manifest.Entries) == 1 && !manifest.Entries[0].IsDir {
		manifest.MIME = hdr.MIME
	}

	actualSums := make(map[int]string, len(manifest.Entries))
	var totalReceived int64
	emptyHash := sha256.Sum256(nil)
	emptyHex := hex.EncodeToString(emptyHash[:])

	for i, e := range manifest.Entries {
		if err := ctx.Err(); err != nil {
			return FileManifest{}, nil, err
		}
		if e.IsDir {
			if _, err := cache.EnsureDir(stageDir, e.RelPath); err != nil {
				return FileManifest{}, nil, err
			}
			continue
		}
		if e.Size == 0 {
			if _, err := cache.WriteAtomicFile(stageDir, e.RelPath, func(io.Writer) error {
				return nil
			}); err != nil {
				return FileManifest{}, nil, err
			}
			actualSums[i] = emptyHex
			continue
		}

		hasher := sha256.New()
		_, err := cache.WriteAtomicFile(stageDir, e.RelPath, func(w io.Writer) error {
			var received int64
			for received < e.Size {
				if err := ctx.Err(); err != nil {
					return err
				}
				frame, readErr := ac.ReadPlain()
				if readErr != nil {
					return readErr
				}
				if len(frame) < 17 || frame[0] != msgDataChunk {
					clear(frame)
					return errors.New("expected file data chunk")
				}
				entryIdx := int(binary.BigEndian.Uint32(frame[1:5]))
				offset := binary.BigEndian.Uint64(frame[5:13])
				chunkLen := int(binary.BigEndian.Uint32(frame[13:17]))
				if entryIdx != i || chunkLen <= 0 || chunkLen > StreamChunkBytes ||
					len(frame) != 17+chunkLen || int64(offset) != received || received+int64(chunkLen) > e.Size {
					clear(frame)
					return errors.New("invalid file chunk bounds or sequence")
				}
				payload := frame[17:]
				if _, wErr := w.Write(payload); wErr != nil {
					clear(frame)
					return wErr
				}
				_, _ = hasher.Write(payload)
				received += int64(chunkLen)
				totalReceived += int64(chunkLen)
				clear(frame)
				if onProgress != nil {
					onProgress(totalReceived, manifest.TotalSize)
				}
			}
			return nil
		})
		if err != nil {
			return FileManifest{}, nil, err
		}
		actualSums[i] = hex.EncodeToString(hasher.Sum(nil))
	}

	endRaw, err := ac.ReadPlain()
	if err != nil {
		return FileManifest{}, nil, err
	}
	var end dataEndMsg
	decErr := decodeTypedJSON(endRaw, msgDataEnd, &end)
	clear(endRaw)
	if decErr != nil {
		return FileManifest{}, nil, decErr
	}
	if end.ItemID != hdr.ItemID || len(end.EntrySums) != len(actualSums) {
		return FileManifest{}, nil, errors.New("incomplete file stream end frame")
	}
	for i, gotHex := range actualSums {
		wantHex, ok := end.EntrySums[i]
		if !ok || wantHex != gotHex {
			return FileManifest{}, nil, errors.New("file sha256 mismatch")
		}
		if b, err := hex.DecodeString(gotHex); err == nil && len(b) == 32 {
			copy(manifest.Entries[i].SHA256[:], b)
		}
	}

	rootPaths := make([]string, len(manifest.Roots))
	for i, r := range manifest.Roots {
		rp, err := safeJoinContained(stageDir, r)
		if err != nil {
			return FileManifest{}, nil, err
		}
		rootPaths[i] = rp
	}
	return manifest, rootPaths, nil
}
