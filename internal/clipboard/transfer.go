package clipboard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gopurr/internal/localize"
	"gopurr/internal/mesh"
)

var pngMagic = [8]byte{137, 80, 78, 71, 13, 10, 26, 10}

// validateReceivedPNG validates an inbound PNG buffer without re-encoding,
// duplicating its bytes, or allocating a full decoded pixel buffer: magic
// header + DecodeConfig dimension/pixel bomb guard + full chunk CRC-32 check.
func validateReceivedPNG(raw []byte, maxBytes int) error {
	if len(raw) < len(pngMagic) || len(raw) > maxBytes {
		return errors.New("invalid image payload size")
	}
	if !bytes.Equal(raw[:8], pngMagic[:]) {
		return errors.New("invalid PNG signature")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid PNG header")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageDim || cfg.Height > MaxImageDim ||
		int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return errors.New("image dimensions exceed safe bounds")
	}
	if err := validatePNGStructure(raw); err != nil {
		return errors.New("corrupt PNG pixel stream")
	}
	return nil
}

// bindConnCancel closes conn immediately whenever ctx is canceled, ensuring
// blocked socket reads/writes unwind promptly on Close, disable, or superseding.
func bindConnCancel(ctx context.Context, conn net.Conn) func() {
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	return func() { stop() }
}

func (s *Service) localCaps() PeerCaps {
	if s.sys.SupportsAutoWatch() {
		return PeerCaps{
			AutoWatch:             true,
			MaxImageBytes:         MaxImageBytes,
			MaxInlineFileBytes:    MaxInlineFileBytes,
			MaxFileBytes:          MaxFileBytes,
			SupportsMultiFile:     true,
			SupportsDirs:          true,
			SupportsHTML:          true,
			SupportsOriginalImage: true,
		}
	}
	return PeerCaps{
		AutoWatch:          false,
		MaxImageBytes:      MaxMobileImageBytes,
		MaxInlineFileBytes: 0,
		MaxFileBytes:       MaxFileBytes,
		SupportsMultiFile:  true,
		SupportsDirs:       true,
		// Mobile stays on the plain-text / canonical-PNG path: the Android
		// clipboard bridge has no HTML flavor and its image provider is PNG.
		SupportsHTML:          false,
		SupportsOriginalImage: false,
	}
}

// A peer that just refused or timed out stays quiet until peerDialBackoff.
// A newer copy cancels the parent context and must not start this cooldown.
type peerCoolingDown struct{}

func (peerCoolingDown) Error() string {
	return localize.Text("对端暂时无法接收剪贴板")
}

var errPeerCoolingDown error = peerCoolingDown{}

func (s *Service) peerDialReady(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.peerRetryAt[id]
	return !ok || !s.now().Before(until)
}

func (s *Service) notePeerDial(id string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerRetryAt == nil {
		s.peerRetryAt = map[string]time.Time{}
	}
	if ok {
		delete(s.peerRetryAt, id)
		return
	}
	s.peerRetryAt[id] = s.now().Add(peerDialBackoff)
}

func (s *Service) dialClipboardPeer(ctx context.Context, targetID string) (net.Conn, mesh.Device, error) {
	if !s.peerDialReady(targetID) {
		return nil, mesh.Device{}, errPeerCoolingDown
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialHandshakeTimeout)
	conn, dev, err := s.transport.DialClipboard(dialCtx, targetID)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			s.notePeerDial(targetID, false)
		}
		return nil, mesh.Device{}, err
	}
	s.notePeerDial(targetID, true)
	return conn, dev, nil
}

// handshakeClient runs the sync handshake against a peer, enforcing the
// pinned identity key when one exists and pinning the presented key on
// first contact (TOFU). A pin mismatch is recorded for the UI and refused.
func (s *Service) handshakeClient(conn net.Conn, id *identity, selfID, targetID string) (*AEADConn, error) {
	expected := s.expectedPeerPub(targetID)
	ac, presented, err := HandshakeSyncClientWithPeerPub(conn, id, selfID, targetID, expected, s.localCaps(), s.sessionID, s.now())
	if err != nil {
		if len(expected) != 0 && len(presented) != 0 {
			s.notePinMismatch(targetID, presented)
		}
		return nil, err
	}
	if len(expected) == 0 {
		if rerr := s.rememberPeerPub(targetID, presented); rerr != nil {
			s.logf("pin peer=%s failed: %v", targetID, rerr)
			if errors.Is(rerr, errPinMismatch) {
				s.notePinMismatch(targetID, presented)
			}
			_ = conn.Close()
			return nil, rerr
		}
	} else {
		s.clearPinMismatch(targetID)
	}
	return ac, nil
}

func (s *Service) pushBlobToPeer(ctx context.Context, id *identity, selfID, targetID, itemID string, originSeq uint64, p Payload, normalizeImage func() (Payload, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	conn, _, err := s.dialClipboardPeer(ctx, targetID)
	if err != nil {
		return err
	}
	defer conn.Close()
	unbind := bindConnCancel(ctx, conn)
	defer unbind()

	ac, err := s.handshakeClient(conn, id, selfID, targetID)
	if err != nil {
		return err
	}
	// Pick the wire encoding per peer: peers that negotiated original-image
	// support receive the prepared payload as-is; everyone else receives
	// canonical PNG transcoded once per fanout (or locally if no cache given).
	wire := p
	if p.Kind == KindImage {
		if !(ac.PeerCaps().SupportsOriginalImage && isPreservedImageMIME(p.MIME)) {
			if normalizeImage != nil {
				wire, err = normalizeImage()
				if err != nil {
					return err
				}
			} else if p.MIME != MIMEImage {
				norm, err := NormalizeImage(p.Data)
				if err != nil {
					return err
				}
				defer clear(norm)
				wire.Data = norm
				wire.MIME = MIMEImage
				wire.SHA256 = sha256.Sum256(norm)
			}
		}
		if len(wire.Data) > ac.PeerCaps().MaxImageBytes {
			return errors.New(localize.Text("剪贴板图片超过对端接收上限"))
		}
	}
	if err := writeBlobPushStream(ctx, ac, itemID, originSeq, wire); err != nil {
		return err
	}
	ack, err := readAck(ac)
	if err != nil {
		return err
	}
	if !ack.OK {
		return localizedAckError(ack)
	}
	return nil
}

func (s *Service) sendManifestToPeer(
	ctx context.Context,
	id *identity,
	selfID, targetID, itemID string,
	originSeq uint64,
	manifest FileManifest,
	ensureOffer func() (itemOfferMsg, error),
) (usedOffer bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	conn, _, err := s.dialClipboardPeer(ctx, targetID)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	unbind := bindConnCancel(ctx, conn)
	defer unbind()

	ac, err := s.handshakeClient(conn, id, selfID, targetID)
	if err != nil {
		return false, err
	}
	peerCaps := ac.PeerCaps()
	if manifest.TotalSize > peerCaps.MaxFileBytes {
		return false, errors.New(localize.Text("文件超过对端大小上限"))
	}
	hasMulti := len(manifest.Roots) > 1
	hasDir := slices.ContainsFunc(manifest.Entries, func(e FileEntry) bool { return e.IsDir })
	canInline := peerCaps.MaxInlineFileBytes > 0 &&
		manifest.TotalSize <= peerCaps.MaxInlineFileBytes &&
		(!hasMulti || peerCaps.SupportsMultiFile) &&
		(!hasDir || peerCaps.SupportsDirs)

	if canInline {
		if err := writeFilePushStream(ctx, ac, itemID, originSeq, manifest); err != nil {
			return false, err
		}
		ack, err := readAck(ac)
		if err != nil {
			return false, err
		}
		if !ack.OK {
			return false, localizedAckError(ack)
		}
		return false, nil
	}

	offerMsg, err := ensureOffer()
	if err != nil {
		return false, err
	}
	raw, err := encodeTypedJSON(msgItemOffer, offerMsg)
	if err != nil {
		return true, err
	}
	if err := ac.WritePlain(raw); err != nil {
		return true, err
	}
	ack, err := readAck(ac)
	if err != nil {
		return true, err
	}
	if !ack.OK {
		return true, localizedAckError(ack)
	}
	return true, nil
}

func (s *Service) handleInboundConn(peer mesh.Device, conn net.Conn) {
	defer conn.Close()
	if s.transport == nil || peer.ID == "" {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	svcCtx := s.svcCtx
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	connCtx, connCancel := context.WithCancel(svcCtx)
	defer connCancel()
	unbind := bindConnCancel(connCtx, conn)
	defer unbind()

	helloRaw, err := readFrame(conn, handshakeMaxFrame, dialHandshakeTimeout)
	if err != nil {
		s.logf("inbound peer=%s hello read failed: %v", peer.ID, err)
		return
	}
	var h helloHeader
	if err := json.Unmarshal(helloRaw, &h); err != nil {
		s.logf("inbound peer=%s invalid hello JSON: %v", peer.ID, err)
		return
	}
	if h.Version != protocolVersion || h.Mode != "sync" {
		s.logf("inbound peer=%s protocol mismatch: got version=%d mode=%q want version=%d", peer.ID, h.Version, h.Mode, protocolVersion)
		return
	}

	self, _, running, blocked := s.transport.ClipboardPeers()
	if !running || self.ID == "" || slices.Contains(blocked, peer.ID) {
		s.logf("inbound peer=%s rejected: running=%v self=%t blocked=%v", peer.ID, running, self.ID != "", slices.Contains(blocked, peer.ID))
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	enabled := s.enabled
	id := s.id
	if enabled && id == nil {
		id, err = s.ensureIdentityLocked()
	}
	s.mu.Unlock()
	if err != nil || id == nil {
		s.logf("inbound peer=%s identity unavailable (enabled=%v): %v", peer.ID, enabled, err)
		return
	}

	expectedPub := s.expectedPeerPub(peer.ID)
	ac, err := HandshakeSyncServer(conn, helloRaw, h, id, self.ID, peer.ID, expectedPub, s.localCaps(), s.sessionID, s.now())
	if err != nil {
		if len(expectedPub) != 0 {
			s.notePinMismatch(peer.ID, h.EdPub)
		}
		s.logf("inbound peer=%s handshake failed: %v", peer.ID, err)
		return
	}
	if len(expectedPub) == 0 {
		if rerr := s.rememberPeerPub(peer.ID, h.EdPub); rerr != nil {
			s.logf("pin inbound peer=%s failed: %v", peer.ID, rerr)
			if errors.Is(rerr, errPinMismatch) {
				s.notePinMismatch(peer.ID, h.EdPub)
			}
			return
		}
	} else {
		s.clearPinMismatch(peer.ID)
	}
	firstRaw, err := ac.ReadPlain()
	if err != nil || len(firstRaw) == 0 {
		s.logf("inbound peer=%s first frame read failed: %v", peer.ID, err)
		return
	}

	switch firstRaw[0] {
	case msgItemPush:
		s.handleInboundItemPush(connCtx, peer, ac, firstRaw)
	case msgItemOffer:
		s.handleInboundItemOffer(peer, ac, firstRaw)
	case msgOfferPull:
		s.handleInboundOfferPull(connCtx, peer, ac, firstRaw)
	default:
		clear(firstRaw)
		_ = writeAck(ac, false, "", "unknown_msg", "unsupported message type")
	}
}

func (s *Service) handleInboundItemPush(ctx context.Context, peer mesh.Device, ac *AEADConn, firstRaw []byte) {
	hdr, inline, err := decodeItemPushFrame(firstRaw)
	clear(firstRaw)
	if err != nil || hdr.ItemID == "" {
		clear(inline)
		s.logf("inbound push peer=%s malformed header: %v", peer.ID, err)
		_ = writeAck(ac, false, "", "invalid_push", "invalid push header")
		return
	}

	s.mu.Lock()
	closed := s.closed
	enabled := s.enabled
	_, allowRecv := s.peerPermissionsLocked(peer.ID)
	if closed || !enabled {
		s.mu.Unlock()
		clear(inline)
		s.logf("inbound push peer=%s item=%s rejected: disabled (closed=%v enabled=%v)", peer.ID, hdr.ItemID, closed, enabled)
		_ = writeAck(ac, false, hdr.ItemID, "disabled", "")
		return
	}
	if !allowRecv {
		s.mu.Unlock()
		clear(inline)
		s.logf("inbound push peer=%s item=%s rejected: receive_denied", peer.ID, hdr.ItemID)
		_ = writeAck(ac, false, hdr.ItemID, "receive_denied", "")
		return
	}
	if !s.acceptPeerOriginSeqLocked(peer.ID, ac.PeerSessionID(), hdr.OriginSeq) {
		s.mu.Unlock()
		clear(inline)
		s.logf("inbound push peer=%s item=%s dropped: stale seq=%d", peer.ID, hdr.ItemID, hdr.OriginSeq)
		_ = writeAck(ac, true, hdr.ItemID, "stale", "")
		return
	}
	s.clipboardEpoch++
	eventSeq := s.clipboardEpoch
	s.cancelActivePullLocked()
	s.mu.Unlock()

	if hdr.Kind == KindFile {
		clear(inline)
		s.handleInboundFilePush(ctx, peer, ac, hdr, eventSeq)
		return
	}

	caps := s.localCaps()
	maxBytes := MaxTextBytes
	if hdr.Kind == KindImage {
		maxBytes = caps.MaxImageBytes
	} else if hdr.Kind != KindText {
		clear(inline)
		s.logf("inbound push peer=%s item=%s unsupported kind=%q", peer.ID, hdr.ItemID, hdr.Kind)
		_ = writeAck(ac, false, hdr.ItemID, "invalid_push", "unsupported kind")
		return
	}
	if hdr.Size <= 0 || hdr.Size > int64(maxBytes) {
		clear(inline)
		s.logf("inbound push peer=%s item=%s kind=%s size=%d exceeds max=%d", peer.ID, hdr.ItemID, hdr.Kind, hdr.Size, maxBytes)
		_ = writeAck(ac, false, hdr.ItemID, "size_exceeded", "")
		return
	}

	push, err := readBlobPushStream(ctx, ac, hdr, inline, maxBytes)
	if err != nil {
		s.logf("inbound push peer=%s item=%s kind=%s stream failed: %v", peer.ID, hdr.ItemID, hdr.Kind, err)
		_ = writeAck(ac, false, hdr.ItemID, "stream_failed", err.Error())
		return
	}
	defer push.Zero()

	if push.Kind == KindImage {
		if err := validateReceivedImage(push.Data, push.MIME, maxBytes); err != nil {
			s.logf("inbound image peer=%s item=%s invalid PNG: %v", peer.ID, hdr.ItemID, err)
			_ = writeAck(ac, false, hdr.ItemID, "invalid_image", err.Error())
			return
		}
	}

	s.mu.Lock()
	stillOK := !s.closed && s.enabled
	_, allowRecv = s.peerPermissionsLocked(peer.ID)
	s.mu.Unlock()
	if !stillOK {
		s.logf("inbound push peer=%s item=%s discarded: service disabled", peer.ID, hdr.ItemID)
		_ = writeAck(ac, false, hdr.ItemID, "disabled", "")
		return
	}
	if !allowRecv {
		s.logf("inbound push peer=%s item=%s discarded: receive_denied", peer.ID, hdr.ItemID)
		_ = writeAck(ac, false, hdr.ItemID, "receive_denied", "")
		return
	}

	if s.sys.SupportsAutoWatch() {
		applied, writeErr := s.applyDesktopPayload(eventSeq, push, push.SHA256)
		s.logf("inbound %s peer=%s item=%s bytes=%d applied=%v err=%v", push.Kind, peer.ID, hdr.ItemID, len(push.Data), applied, writeErr)
		if writeErr != nil {
			_ = writeAck(ac, false, hdr.ItemID, "write_failed", writeErr.Error())
			return
		}
		if applied {
			s.mu.Lock()
			if push.Kind == KindImage {
				s.lastActivity = fmt.Sprintf(localize.Text("已接收来自 %s 的图片（%s）"), peer.Name, formatBytes(len(push.Data)))
			} else {
				s.lastActivity = fmt.Sprintf(localize.Text("已接收来自 %s 的文本（%s）"), peer.Name, formatBytes(len(push.Data)))
			}
			s.mu.Unlock()
			s.notify()
		}
		_ = writeAck(ac, true, hdr.ItemID, "", "")
		return
	}

	// Mobile: hold single ephemeral RAM buffer for explicit user copy/consume.
	tok, err := randomToken()
	if err != nil {
		_ = writeAck(ac, false, hdr.ItemID, "internal", "")
		return
	}
	buf := &pendingBuffer{
		meta: PendingIncoming{
			Token:        tok,
			FromDeviceID: peer.ID,
			FromDevice:   peer.Name,
			Kind:         push.Kind,
			Size:         int64(len(push.Data)),
			ExpiresAt:    s.now().Add(PendingTTL),
		},
		payload: Payload{
			Kind:   push.Kind,
			MIME:   push.MIME,
			Data:   push.Data,
			HTML:   push.HTML,
			SHA256: push.SHA256,
		},
	}
	// Ownership of Data/HTML moved into buf.payload; prevent deferred push.Zero() from wiping it.
	push.Data = nil
	push.HTML = nil

	s.mu.Lock()
	if s.closed || !s.enabled {
		s.mu.Unlock()
		buf.payload.Zero()
		_ = writeAck(ac, false, hdr.ItemID, "disabled", "")
		return
	}
	if eventSeq == s.clipboardEpoch {
		s.clearPendingLocked()
		s.nextSeq++
		buf.seq = s.nextSeq
		s.recordTokenSeqLocked(tok, buf.seq)
		s.pending = buf
		s.pendingTimer = time.AfterFunc(PendingTTL, func() {
			s.DismissPending(tok)
		})
		if push.Kind == KindImage {
			s.lastActivity = fmt.Sprintf(localize.Text("收到来自 %s 的图片（%s，待复制）"), peer.Name, formatBytes(len(buf.payload.Data)))
		} else {
			s.lastActivity = fmt.Sprintf(localize.Text("收到来自 %s 的文本（%s，待复制）"), peer.Name, formatBytes(len(buf.payload.Data)))
		}
	} else {
		buf.payload.Zero()
	}
	s.mu.Unlock()

	_ = writeAck(ac, true, hdr.ItemID, "", "")
	s.notify()
}

func (s *Service) handleInboundFilePush(ctx context.Context, peer mesh.Device, ac *AEADConn, hdr itemPushHeader, eventSeq uint64) {
	caps := s.localCaps()
	if caps.MaxInlineFileBytes <= 0 {
		s.logf("inbound file push peer=%s item=%s rejected: offer_required", peer.ID, hdr.ItemID)
		_ = writeAck(ac, false, hdr.ItemID, "offer_required", "")
		return
	}
	preManifest, err := validateRemoteManifest(hdr.Roots, hdr.Entries, hdr.Size, caps.MaxInlineFileBytes)
	if err != nil {
		s.logf("inbound file push peer=%s item=%s invalid manifest: %v", peer.ID, hdr.ItemID, err)
		_ = writeAck(ac, false, hdr.ItemID, "invalid_manifest", err.Error())
		return
	}
	tok, err := randomToken()
	if err != nil {
		s.logf("inbound file push peer=%s item=%s randomToken failed: %v", peer.ID, hdr.ItemID, err)
		_ = writeAck(ac, false, hdr.ItemID, "internal", "")
		return
	}
	stageDir, err := s.cache.BeginRecv(hdr.ItemID)
	if err != nil {
		s.logf("inbound file push peer=%s item=%s BeginRecv failed: %v", peer.ID, hdr.ItemID, err)
		_ = writeAck(ac, false, hdr.ItemID, "internal", err.Error())
		return
	}

	displayName := preManifest.DisplayName
	s.logf("inbound file push start peer=%s item=%s name=%q count=%d bytes=%d", peer.ID, hdr.ItemID, displayName, preManifest.FileCount, hdr.Size)
	pushCtx, pushCancel := context.WithCancel(ctx)
	defer pushCancel()
	unbindPush := bindConnCancel(pushCtx, ac.conn)
	defer unbindPush()

	s.mu.Lock()
	if s.closed || !s.enabled || eventSeq != s.clipboardEpoch {
		closedNow, enabledNow, epochMatch := s.closed, s.enabled, eventSeq == s.clipboardEpoch
		s.mu.Unlock()
		s.cache.AbortRecv(stageDir)
		s.logf("inbound file push peer=%s item=%s aborted pre-stream: closed=%v enabled=%v epochMatch=%v", peer.ID, hdr.ItemID, closedNow, enabledNow, epochMatch)
		_ = writeAck(ac, true, hdr.ItemID, "stale", "")
		return
	}
	startPurgeGen := s.purgeGenForPeerLocked(peer.ID)
	s.activeInboundCancels[eventSeq] = activeInboundPush{peerID: peer.ID, cancel: pushCancel}
	s.fileProgress = FileProgress{
		Token:    tok,
		FileName: displayName,
		Total:    hdr.Size,
		Active:   true,
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.activeInboundCancels, eventSeq)
		s.mu.Unlock()
	}()

	manifest, rootPaths, err := readFilePushStream(pushCtx, ac, hdr, s.cache, stageDir, caps.MaxInlineFileBytes, func(received, total int64) {
		if pushCtx.Err() != nil {
			return
		}
		s.mu.Lock()
		if _, active := s.activeInboundCancels[eventSeq]; active && s.clipboardEpoch == eventSeq {
			s.fileProgress = FileProgress{
				Token:    tok,
				FileName: displayName,
				Received: received,
				Total:    total,
				Active:   true,
			}
		}
		s.mu.Unlock()
	})
	if err != nil {
		s.cache.AbortRecv(stageDir)
		if pushCtx.Err() != nil {
			err = pushCtx.Err()
		}
		s.logf("inbound file push peer=%s item=%s name=%q stream failed: %v", peer.ID, hdr.ItemID, displayName, err)
		notifyErr := false
		s.mu.Lock()
		if s.clipboardEpoch == eventSeq && !errors.Is(err, context.Canceled) {
			s.fileProgress = FileProgress{
				Token:    tok,
				FileName: displayName,
				Total:    hdr.Size,
				Error:    err.Error(),
			}
			s.lastActivity = fmt.Sprintf(localize.Text("接收文件 %s 失败：%s"), displayName, err.Error())
			notifyErr = true
		} else if s.clipboardEpoch == eventSeq {
			s.fileProgress.Active = false
		}
		s.mu.Unlock()
		if notifyErr {
			s.notify()
		}
		_ = writeAck(ac, false, hdr.ItemID, "stream_failed", err.Error())
		return
	}

	s.mu.Lock()
	closedNow, enabledNow := s.closed, s.enabled
	purgeMatch := s.purgeGenForPeerLocked(peer.ID) == startPurgeGen
	stillOK := !closedNow && enabledNow && purgeMatch
	_, allowRecv := s.peerPermissionsLocked(peer.ID)
	superseded := eventSeq != s.clipboardEpoch
	s.mu.Unlock()
	if !stillOK || !allowRecv {
		s.cache.AbortRecv(stageDir)
		s.logf("inbound file push peer=%s item=%s discarded post-stream: closed=%v enabled=%v allowRecv=%v purgeMatch=%v", peer.ID, hdr.ItemID, closedNow, enabledNow, allowRecv, purgeMatch)
		reason := "disabled"
		if !closedNow && enabledNow && !allowRecv {
			reason = "receive_denied"
		}
		_ = writeAck(ac, false, hdr.ItemID, reason, "")
		return
	}
	if superseded {
		s.cache.AbortRecv(stageDir)
		s.logf("inbound file push peer=%s item=%s discarded post-stream: epoch superseded", peer.ID, hdr.ItemID)
		_ = writeAck(ac, true, hdr.ItemID, "stale", "")
		return
	}

	// Build echo fingerprints from the materialized paths before committing.
	// A single raster image file is pasted as PNG/TIFF, same as a screenshot,
	// so chat windows and Chrome can paste it. The original file stays staged.
	filePayload, echoHashes := stagedClipboardPayload(manifest, rootPaths)
	defer filePayload.Zero()
	activity := fmt.Sprintf(localize.Text("已接收来自 %s 的文件 %s（%s）"), peer.Name, manifest.DisplayName, formatBytes64(manifest.TotalSize))
	if filePayload.Kind == KindImage {
		activity = fmt.Sprintf(localize.Text("已接收来自 %s 的图片（%s）"), peer.Name, formatBytes(len(filePayload.Data)))
	}

	if _, err := s.cache.CommitRecv(hdr.ItemID, peer.ID, stageDir, rootPaths, manifest.TotalSize); err != nil {
		s.cache.AbortRecv(stageDir)
		s.logf("inbound file push peer=%s item=%s CommitRecv failed: %v", peer.ID, hdr.ItemID, err)
		_ = writeAck(ac, false, hdr.ItemID, "internal", err.Error())
		return
	}

	s.mu.Lock()
	_, allowRecv = s.peerPermissionsLocked(peer.ID)
	closedNow, enabledNow = s.closed, s.enabled
	purgeMatch = s.purgeGenForPeerLocked(peer.ID) == startPurgeGen
	epochMatch := eventSeq == s.clipboardEpoch
	superseded = closedNow || !enabledNow || !allowRecv || !purgeMatch || !epochMatch
	if !superseded {
		s.clearPendingFileSlotLocked(false)
		s.nextSeq++
		seq := s.nextSeq
		s.recordTokenSeqLocked(tok, seq)
		pf := &pendingFileState{
			meta: PendingIncoming{
				Token:        tok,
				FromDeviceID: peer.ID,
				FromDevice:   peer.Name,
				Kind:         KindFile,
				Size:         manifest.TotalSize,
				FileName:     manifest.DisplayName,
				FileCount:    manifest.FileCount,
				MIME:         manifest.MIME,
				ExpiresAt:    s.now().Add(CacheTTL),
				Ready:        true,
			},
			itemID:        hdr.ItemID,
			manifest:      manifest,
			eventSeq:      eventSeq,
			seq:           seq,
			stagedCacheID: hdr.ItemID,
			rootPaths:     append([]string(nil), rootPaths...),
			ready:         true,
		}
		pf.timer = time.AfterFunc(CacheTTL, func() {
			s.expirePendingFile(tok)
		})
		s.pendingFile = pf
		s.fileProgress = FileProgress{
			Token:    tok,
			FileName: manifest.DisplayName,
			Received: manifest.TotalSize,
			Total:    manifest.TotalSize,
			Done:     true,
		}
		s.lastActivity = activity
	}
	s.mu.Unlock()

	if superseded {
		s.cache.Remove(hdr.ItemID)
		s.logf("inbound file push peer=%s item=%s discarded post-commit: closed=%v enabled=%v allowRecv=%v purgeMatch=%v epochMatch=%v", peer.ID, hdr.ItemID, closedNow, enabledNow, allowRecv, purgeMatch, epochMatch)
		_ = writeAck(ac, true, hdr.ItemID, "stale", "")
		return
	}

	_ = writeAck(ac, true, hdr.ItemID, "", "")

	if s.sys.SupportsAutoWatch() {
		applied, writeErr := s.applyDesktopPayload(eventSeq, filePayload, echoHashes...)
		s.logf("inbound file push peer=%s item=%s name=%q count=%d bytes=%d kind=%s applied=%v err=%v", peer.ID, hdr.ItemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize, filePayload.Kind, applied, writeErr)
	} else {
		s.logf("inbound file push peer=%s item=%s name=%q count=%d bytes=%d ready=true", peer.ID, hdr.ItemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize)
	}
	s.notify()
}

func (s *Service) handleInboundItemOffer(peer mesh.Device, ac *AEADConn, raw []byte) {
	var offer itemOfferMsg
	err := decodeTypedJSON(raw, msgItemOffer, &offer)
	clear(raw)
	if err != nil || offer.OfferID == "" || offer.ItemID == "" {
		s.logf("inbound offer peer=%s malformed: %v", peer.ID, err)
		_ = writeAck(ac, false, "", "invalid_offer", "malformed offer")
		return
	}

	s.mu.Lock()
	closed := s.closed
	enabled := s.enabled
	_, allowRecv := s.peerPermissionsLocked(peer.ID)
	s.mu.Unlock()
	if closed || !enabled {
		s.logf("inbound offer peer=%s offer=%s item=%s rejected: disabled (closed=%v enabled=%v)", peer.ID, offer.OfferID, offer.ItemID, closed, enabled)
		_ = writeAck(ac, false, offer.ItemID, "disabled", "")
		return
	}
	if !allowRecv {
		s.logf("inbound offer peer=%s offer=%s item=%s rejected: receive_denied", peer.ID, offer.OfferID, offer.ItemID)
		_ = writeAck(ac, false, offer.ItemID, "receive_denied", "")
		return
	}

	manifest, err := validateRemoteManifest(offer.Roots, offer.Entries, offer.TotalSize, MaxFileBytes)
	if err != nil {
		s.logf("inbound offer peer=%s offer=%s item=%s invalid manifest: %v", peer.ID, offer.OfferID, offer.ItemID, err)
		_ = writeAck(ac, false, offer.ItemID, "invalid_offer", err.Error())
		return
	}
	if offer.MIME != "" && len(manifest.Entries) == 1 && !manifest.Entries[0].IsDir {
		manifest.MIME = offer.MIME
	}

	tok, err := randomToken()
	if err != nil {
		_ = writeAck(ac, false, offer.ItemID, "internal", "")
		return
	}
	ttl := FileOfferTTL
	if offer.TTLMs > 0 {
		remoteTTL := time.Duration(offer.TTLMs) * time.Millisecond
		if remoteTTL < ttl {
			ttl = remoteTTL
		}
		if ttl < time.Second {
			ttl = time.Second
		}
	}
	expiresAt := s.now().Add(ttl)

	s.mu.Lock()
	if s.closed || !s.enabled {
		s.mu.Unlock()
		_ = writeAck(ac, false, offer.ItemID, "disabled", "")
		return
	}
	if _, allowRecv = s.peerPermissionsLocked(peer.ID); !allowRecv {
		s.mu.Unlock()
		_ = writeAck(ac, false, offer.ItemID, "receive_denied", "")
		return
	}
	if !s.acceptPeerOriginSeqLocked(peer.ID, ac.PeerSessionID(), offer.OriginSeq) {
		s.mu.Unlock()
		s.logf("inbound offer peer=%s offer=%s item=%s dropped: stale seq=%d", peer.ID, offer.OfferID, offer.ItemID, offer.OriginSeq)
		_ = writeAck(ac, true, offer.ItemID, "stale", "")
		return
	}
	s.clipboardEpoch++
	eventSeq := s.clipboardEpoch
	// Cancel any previous in-flight pull WITHOUT removing already-cached files
	// from StagingCache so in-progress uploads in chat/browser apps stay intact.
	s.clearPendingFileSlotLocked(false)
	s.nextSeq++
	seq := s.nextSeq
	s.recordTokenSeqLocked(tok, seq)
	pf := &pendingFileState{
		meta: PendingIncoming{
			Token:        tok,
			FromDeviceID: peer.ID,
			FromDevice:   peer.Name,
			Kind:         KindFile,
			Size:         manifest.TotalSize,
			FileName:     manifest.DisplayName,
			FileCount:    manifest.FileCount,
			MIME:         manifest.MIME,
			ExpiresAt:    expiresAt,
		},
		offerID:  offer.OfferID,
		itemID:   offer.ItemID,
		manifest: manifest,
		eventSeq: eventSeq,
		seq:      seq,
	}
	pf.timer = time.AfterFunc(ttl, func() {
		s.expirePendingFile(tok)
	})
	s.pendingFile = pf
	s.fileProgress = FileProgress{}
	s.lastActivity = fmt.Sprintf(localize.Text("收到来自 %s 的文件 %s（%s，待保存）"), peer.Name, manifest.DisplayName, formatBytes64(manifest.TotalSize))

	autoPull := s.sys.SupportsAutoWatch() && manifest.TotalSize <= MaxAutoPullBytes
	if autoPull {
		s.startTaskLocked(func() {
			s.autoPullPendingFile(pf)
		})
	}
	s.mu.Unlock()

	_ = writeAck(ac, true, offer.ItemID, "", "")
	s.logf("inbound offer peer=%s offer=%s item=%s name=%q count=%d bytes=%d autoPull=%v", peer.ID, offer.OfferID, offer.ItemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize, autoPull)
	s.notify()
}

func (s *Service) handleInboundOfferPull(ctx context.Context, peer mesh.Device, ac *AEADConn, raw []byte) {
	var pull offerPullMsg
	err := decodeTypedJSON(raw, msgOfferPull, &pull)
	clear(raw)
	if err != nil || pull.OfferID == "" {
		s.logf("inbound pull peer=%s malformed: %v", peer.ID, err)
		_ = writeAck(ac, false, "", "invalid_pull", "")
		return
	}

	s.mu.Lock()
	closed := s.closed
	enabled := s.enabled
	allowSend, _ := s.peerPermissionsLocked(peer.ID)
	offer := s.localOffers[pull.OfferID]
	var manifest FileManifest
	var itemID string
	var originSeq uint64
	var offerCtx context.Context
	var expired bool
	var tracked bool
	var expiredSnapDir string
	if offer != nil {
		if s.now().After(offer.expiresAt) {
			delete(s.localOffers, offer.id)
			offer.removed = true
			if offer.active == 0 {
				expiredSnapDir = s.removeLocalOfferLocked(offer)
			}
			expired = true
		} else if !closed && enabled && allowSend {
			manifest = offer.manifest
			itemID = offer.itemID
			originSeq = offer.originSeq
			offerCtx = offer.ctx
			offer.active++
			tracked = true
		}
	}
	s.mu.Unlock()

	if expiredSnapDir != "" {
		s.cache.RemoveSendSnapshot(expiredSnapDir)
	}

	if closed || !enabled {
		s.logf("inbound pull peer=%s offer=%s rejected: disabled", peer.ID, pull.OfferID)
		_ = writeAck(ac, false, "", "disabled", "")
		return
	}
	if !allowSend {
		s.logf("inbound pull peer=%s offer=%s rejected: send_denied", peer.ID, pull.OfferID)
		_ = writeAck(ac, false, "", "send_denied", "")
		return
	}
	if expired || offer == nil || !tracked {
		s.logf("inbound pull peer=%s offer=%s rejected: expired=%v found=%v", peer.ID, pull.OfferID, expired, offer != nil)
		_ = writeAck(ac, false, "", "expired", "")
		return
	}
	defer func() {
		var snapDir string
		s.mu.Lock()
		offer.active--
		if offer.removed && offer.active == 0 {
			snapDir = offer.snapDir
			offer.snapDir = ""
		}
		s.mu.Unlock()
		if snapDir != "" {
			s.cache.RemoveSendSnapshot(snapDir)
		}
	}()

	pullCtx, pullCancel := context.WithCancel(ctx)
	defer pullCancel()
	if offerCtx != nil {
		stop := context.AfterFunc(offerCtx, pullCancel)
		defer stop()
	}
	unbind := bindConnCancel(pullCtx, ac.conn)
	defer unbind()

	if err := writeFilePushStream(pullCtx, ac, itemID, originSeq, manifest); err != nil {
		s.logf("inbound pull peer=%s offer=%s item=%s write stream failed: %v", peer.ID, pull.OfferID, itemID, err)
		return
	}
	ack, err := readAck(ac)
	if err != nil || !ack.OK {
		s.logf("inbound pull peer=%s offer=%s item=%s ack failed (ok=%v reason=%s): %v", peer.ID, pull.OfferID, itemID, ack.OK, ack.Reason, err)
		return
	}
	s.logf("inbound pull served peer=%s offer=%s item=%s name=%q count=%d bytes=%d", peer.ID, pull.OfferID, itemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize)
	s.mu.Lock()
	s.lastActivity = fmt.Sprintf(localize.Text("已向 %s 发送文件 %s（%s）"), peer.Name, manifest.DisplayName, formatBytes64(manifest.TotalSize))
	s.mu.Unlock()
	s.notify()
}

// autoPullPendingFile fetches a Tier-2 desktop file offer (<= MaxAutoPullBytes)
// off-thread WITHOUT modifying the OS clipboard during transfer. Once verified
// and committed to StagingCache, it atomically applies to the OS clipboard ONLY
// if clipboardEpoch still matches pf.eventSeq. Zero blind retries on failure or
// cancellation.
func (s *Service) autoPullPendingFile(pf *pendingFileState) {
	rootPaths, manifest, err := s.ensurePendingFileStaged(s.svcCtx, pf, false)
	if err != nil {
		s.mu.Lock()
		if s.pendingFile == pf && !s.closed && !errors.Is(err, context.Canceled) {
			s.logf("receive file %q failed: %v", pf.meta.FileName, err)
			s.lastActivity = fmt.Sprintf(localize.Text("接收文件 %s 失败：%s"), pf.meta.FileName, err.Error())
		}
		s.mu.Unlock()
		s.notify()
		return
	}

	filePayload, echoHashes := stagedClipboardPayload(manifest, rootPaths)
	defer filePayload.Zero()
	applied, writeErr := s.applyDesktopPayload(pf.eventSeq, filePayload, echoHashes...)
	if writeErr != nil {
		s.logf("write staged file %q to clipboard failed: %v", manifest.DisplayName, writeErr)
		return
	}
	if applied {
		s.logf("auto-pull applied item=%s name=%q count=%d bytes=%d kind=%s", pf.itemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize, filePayload.Kind)
		s.mu.Lock()
		if s.pendingFile == pf {
			if filePayload.Kind == KindImage {
				s.lastActivity = fmt.Sprintf(localize.Text("已接收来自 %s 的图片（%s）"), pf.meta.FromDevice, formatBytes(len(filePayload.Data)))
			} else {
				s.lastActivity = fmt.Sprintf(localize.Text("已获取来自 %s 的文件 %s（%s）"), pf.meta.FromDevice, manifest.DisplayName, formatBytes64(manifest.TotalSize))
			}
		}
		s.mu.Unlock()
	} else {
		s.logf("auto-pull skipped apply (superseded) item=%s name=%q", pf.itemID, manifest.DisplayName)
	}
	s.notify()
}

// ensurePendingFileStaged performs single-flight pull of pf into StagingCache.
// If another goroutine is already pulling pf, waiters share that flight's exact
// outcome (including errors or CancelFileTransfer) without starting a retry.
func (s *Service) ensurePendingFileStaged(ctx context.Context, pf *pendingFileState, callerOwnsCancel bool) ([]string, FileManifest, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, FileManifest{}, errors.New("clipboard service closed")
	}
	if s.pendingFile != pf {
		s.mu.Unlock()
		return nil, FileManifest{}, errors.New(localize.Text("文件分享已被取消或过期"))
	}
	if !pf.ready && s.now().After(pf.meta.ExpiresAt) {
		s.clearPendingFileSlotLocked(false)
		s.mu.Unlock()
		s.notify()
		return nil, FileManifest{}, errors.New(localize.Text("文件分享已过期或已清除"))
	}
	if pf.ready && pf.stagedCacheID != "" {
		if roots, _, release, ok := s.cache.Pin(pf.stagedCacheID); ok {
			release()
			m := pf.manifest
			s.mu.Unlock()
			return roots, m, nil
		}
		pf.ready = false
		pf.stagedCacheID = ""
		pf.rootPaths = nil
	}
	if pf.flight != nil {
		fl := pf.flight
		s.mu.Unlock()
		select {
		case <-fl.done:
			if fl.err != nil {
				return nil, FileManifest{}, fl.err
			}
			return append([]string(nil), fl.roots...), fl.manifest, nil
		case <-ctx.Done():
			return nil, FileManifest{}, ctx.Err()
		}
	}

	// Claim single-flight pull leadership for pf.
	id, err := s.ensureIdentityLocked()
	if err != nil {
		s.mu.Unlock()
		return nil, FileManifest{}, err
	}
	enabled := s.enabled
	fromID := pf.meta.FromDeviceID
	fromName := pf.meta.FromDevice
	token := pf.meta.Token
	offerID := pf.offerID
	itemID := pf.itemID
	displayName := pf.meta.FileName
	expectedSize := pf.meta.Size
	startPurgeGen := s.purgeGenForPeerLocked(fromID)

	if !enabled {
		s.mu.Unlock()
		return nil, FileManifest{}, errors.New(localize.Text("请先开启共享剪贴板"))
	}

	var pullCtx context.Context
	var pullCancel context.CancelFunc
	if callerOwnsCancel {
		pullCtx, pullCancel = context.WithCancel(ctx)
		stopSvc := context.AfterFunc(s.svcCtx, pullCancel)
		origCancel := pullCancel
		pullCancel = func() {
			stopSvc()
			origCancel()
		}
	} else {
		pullCtx, pullCancel = context.WithCancel(s.svcCtx)
	}

	fl := &pullFlight{done: make(chan struct{})}
	pf.flight = fl
	pf.pullCancel = pullCancel
	s.fileProgress = FileProgress{
		Token:    token,
		FileName: displayName,
		Total:    expectedSize,
		Active:   true,
	}
	s.mu.Unlock()

	roots, manifest, pullErr := s.executeFilePull(pullCtx, id, fromID, token, offerID, itemID, displayName, expectedSize)
	pullCancel()

	var orphanCacheID string
	s.mu.Lock()
	pf.flight = nil
	pf.pullCancel = nil
	_, allowRecv := s.peerPermissionsLocked(fromID)
	if pullErr == nil {
		if s.pendingFile == pf && !s.closed && s.enabled && allowRecv && s.purgeGenForPeerLocked(fromID) == startPurgeGen {
			pf.stagedCacheID = itemID
			pf.rootPaths = append([]string(nil), roots...)
			pf.manifest = manifest
			pf.meta.Ready = true
			pf.meta.Size = manifest.TotalSize
			pf.meta.FileCount = manifest.FileCount
			pf.ready = true
			s.fileProgress = FileProgress{
				Token:    token,
				FileName: manifest.DisplayName,
				Received: manifest.TotalSize,
				Total:    manifest.TotalSize,
				Done:     true,
			}
			s.lastActivity = fmt.Sprintf(localize.Text("已获取来自 %s 的文件 %s（%s）"), fromName, manifest.DisplayName, formatBytes64(manifest.TotalSize))
			fl.roots = append([]string(nil), roots...)
			fl.manifest = manifest
		} else {
			orphanCacheID = itemID
			pullErr = errors.New(localize.Text("文件分享已被取消或过期"))
			fl.err = pullErr
		}
	} else {
		fl.err = pullErr
		if s.pendingFile == pf {
			if errors.Is(pullErr, context.Canceled) {
				s.fileProgress.Active = false
			} else {
				s.fileProgress = FileProgress{
					Token:    token,
					FileName: displayName,
					Total:    expectedSize,
					Error:    pullErr.Error(),
				}
			}
		}
	}
	close(fl.done)
	s.mu.Unlock()

	if orphanCacheID != "" {
		s.cache.Remove(orphanCacheID)
	}
	if pullErr != nil {
		return nil, FileManifest{}, pullErr
	}
	return roots, manifest, nil
}

func (s *Service) executeFilePull(
	ctx context.Context,
	id *identity,
	fromID, token, offerID, itemID, displayName string,
	expectedSize int64,
) ([]string, FileManifest, error) {
	if s.transport == nil {
		return nil, FileManifest{}, errors.New(localize.Text("组网未连接或目标设备已封禁"))
	}
	self, _, running, blocked := s.transport.ClipboardPeers()
	if !running || self.ID == "" || slices.Contains(blocked, fromID) {
		s.logf("file pull aborted peer=%s offer=%s: running=%v self=%t blocked=%v", fromID, offerID, running, self.ID != "", slices.Contains(blocked, fromID))
		return nil, FileManifest{}, errors.New(localize.Text("组网未连接或目标设备已封禁"))
	}

	s.logf("file pull start peer=%s offer=%s item=%s name=%q bytes=%d", fromID, offerID, itemID, displayName, expectedSize)
	conn, _, err := s.dialClipboardPeer(ctx, fromID)
	if err != nil {
		s.logf("file pull dial failed peer=%s offer=%s: %v", fromID, offerID, err)
		return nil, FileManifest{}, err
	}
	defer conn.Close()
	unbind := bindConnCancel(ctx, conn)
	defer unbind()

	ac, err := s.handshakeClient(conn, id, self.ID, fromID)
	if err != nil {
		if ctx.Err() != nil {
			s.logf("file pull handshake canceled peer=%s offer=%s: %v", fromID, offerID, ctx.Err())
			return nil, FileManifest{}, ctx.Err()
		}
		s.logf("file pull handshake failed peer=%s offer=%s: %v", fromID, offerID, err)
		return nil, FileManifest{}, err
	}
	pullRaw, err := encodeTypedJSON(msgOfferPull, offerPullMsg{OfferID: offerID})
	if err != nil {
		return nil, FileManifest{}, err
	}
	if err := ac.WritePlain(pullRaw); err != nil {
		if ctx.Err() != nil {
			return nil, FileManifest{}, ctx.Err()
		}
		s.logf("file pull request write failed peer=%s offer=%s: %v", fromID, offerID, err)
		return nil, FileManifest{}, err
	}

	first, err := ac.ReadPlain()
	if err != nil {
		if ctx.Err() != nil {
			return nil, FileManifest{}, ctx.Err()
		}
		s.logf("file pull response read failed peer=%s offer=%s: %v", fromID, offerID, err)
		return nil, FileManifest{}, err
	}
	if len(first) == 0 {
		return nil, FileManifest{}, errors.New("empty file pull response")
	}
	if first[0] == msgAck {
		var ack ackMsg
		decErr := decodeTypedJSON(first, msgAck, &ack)
		clear(first)
		if decErr != nil {
			return nil, FileManifest{}, decErr
		}
		ackErr := localizedAckError(ack)
		s.logf("file pull rejected peer=%s offer=%s reason=%s err=%v", fromID, offerID, ack.Reason, ackErr)
		return nil, FileManifest{}, ackErr
	}
	hdr, inline, err := decodeItemPushFrame(first)
	clear(first)
	clear(inline)
	if err != nil || hdr.Kind != KindFile {
		s.logf("file pull unexpected header peer=%s offer=%s err=%v", fromID, offerID, err)
		return nil, FileManifest{}, errors.New("unexpected file pull header")
	}

	stageDir, err := s.cache.BeginRecv(itemID)
	if err != nil {
		s.logf("file pull BeginRecv failed peer=%s item=%s: %v", fromID, itemID, err)
		return nil, FileManifest{}, err
	}
	manifest, rootPaths, err := readFilePushStream(ctx, ac, hdr, s.cache, stageDir, MaxFileBytes, func(received, total int64) {
		s.mu.Lock()
		if s.fileProgress.Token == token {
			s.fileProgress = FileProgress{
				Token:    token,
				FileName: displayName,
				Received: received,
				Total:    total,
				Active:   true,
			}
		}
		s.mu.Unlock()
	})
	if err != nil {
		s.cache.AbortRecv(stageDir)
		if ctx.Err() != nil {
			s.logf("file pull stream canceled peer=%s offer=%s item=%s: %v", fromID, offerID, itemID, ctx.Err())
			return nil, FileManifest{}, ctx.Err()
		}
		s.logf("file pull stream failed peer=%s offer=%s item=%s: %v", fromID, offerID, itemID, err)
		return nil, FileManifest{}, err
	}

	if _, err := s.cache.CommitRecv(itemID, fromID, stageDir, rootPaths, manifest.TotalSize); err != nil {
		s.cache.AbortRecv(stageDir)
		s.logf("file pull CommitRecv failed peer=%s item=%s: %v", fromID, itemID, err)
		return nil, FileManifest{}, err
	}
	_ = writeAck(ac, true, itemID, "", "")
	s.logf("file pull complete peer=%s offer=%s item=%s name=%q count=%d bytes=%d", fromID, offerID, itemID, manifest.DisplayName, manifest.FileCount, manifest.TotalSize)
	return rootPaths, manifest, nil
}

// applyDesktopPayload serializes OS clipboard writes and guarantees a stale
// transfer can NEVER overwrite a newer local copy or remote item.
func (s *Service) applyDesktopPayload(eventSeq uint64, p Payload, echoHashes ...[32]byte) (bool, error) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()

	s.mu.Lock()
	if s.closed || !s.enabled || eventSeq != s.clipboardEpoch {
		s.mu.Unlock()
		return false, nil
	}
	for _, h := range echoHashes {
		s.recordEchoLocked(h)
	}
	s.mu.Unlock()

	if err := s.sys.Write(p); err != nil {
		return false, err
	}
	return true, nil
}

// stagedClipboardPayload prefers a screenshot-style image paste for a single
// decodable raster file. Animated GIFs and every other file stay KindFile.
func stagedClipboardPayload(manifest FileManifest, rootPaths []string) (Payload, [][32]byte) {
	filePayload, echoes := buildStagedFilePayload(manifest, rootPaths)
	if len(rootPaths) != 1 || manifest.FileCount != 1 || len(manifest.Entries) != 1 || manifest.Entries[0].IsDir {
		return filePayload, echoes
	}
	img, ok, err := imagePayloadFromFile(rootPaths[0])
	if err != nil || !ok {
		return filePayload, echoes
	}
	echoes = append(echoes, img.SHA256)
	return img, echoes
}

func buildStagedFilePayload(manifest FileManifest, rootPaths []string) (Payload, [][32]byte) {
	var echoHashes [][32]byte
	var primaryHash [32]byte
	if m, err := ValidateLocalFiles(rootPaths); err == nil {
		primaryHash = m.Fingerprint
		echoHashes = append(echoHashes, m.Fingerprint)
	}
	if len(rootPaths) == 1 {
		if st, err := os.Lstat(rootPaths[0]); err == nil && st.Mode().IsRegular() {
			fp := offerFingerprint(rootPaths[0], st.Size(), st.ModTime())
			echoHashes = append(echoHashes, fp)
			if primaryHash == ([32]byte{}) {
				primaryHash = fp
			}
		}
	}
	var primaryPath string
	if len(rootPaths) > 0 {
		primaryPath = rootPaths[0]
	}
	return Payload{
		Kind:      KindFile,
		MIME:      manifest.MIME,
		FilePath:  primaryPath,
		FilePaths: append([]string(nil), rootPaths...),
		FileName:  manifest.DisplayName,
		FileSize:  manifest.TotalSize,
		SHA256:    primaryHash,
	}, echoHashes
}

func fanoutPeers(targets []string, fn func(targetID string) error) (int, error) {
	var sent atomic.Int32
	var errMu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	for _, targetID := range targets {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if err := fn(id); err != nil {
				if !errors.Is(err, context.Canceled) {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
				}
				return
			}
			sent.Add(1)
		}(targetID)
	}
	wg.Wait()
	return int(sent.Load()), firstErr
}
