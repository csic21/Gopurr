//go:build windows

package clipboard

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"runtime"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfDIB         = 8
	cfUnicodeText = 13
	cfHDROP       = 15
	cfDIBV5       = 17

	gmemMoveable = 0x0002

	wmClipboardUpdate = 0x031D
	wmAppExec         = 0x8001
	wmAppStop         = 0x8002
	hwndMessage       = ^uintptr(2) // HWND_MESSAGE = (HWND)-3

	dropEffectCopy uint32 = 1

	openClipboardRetries      = 25
	openClipboardBackoff      = 15 * time.Millisecond
	maxUnicodeTextGlobalBytes = (MaxTextBytes+1)*2 + 4096
)

var errClipboardChanged = errors.New("clipboard generation changed during read")

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOpenClipboard             = user32.NewProc("OpenClipboard")
	procCloseClipboard            = user32.NewProc("CloseClipboard")
	procEmptyClipboard            = user32.NewProc("EmptyClipboard")
	procGetClipboardData          = user32.NewProc("GetClipboardData")
	procSetClipboardData          = user32.NewProc("SetClipboardData")
	procIsClipboardFormatAvail    = user32.NewProc("IsClipboardFormatAvailable")
	procRegisterClipboardFormatW  = user32.NewProc("RegisterClipboardFormatW")
	procGetClipboardSeqNumber     = user32.NewProc("GetClipboardSequenceNumber")
	procAddClipboardFormatList    = user32.NewProc("AddClipboardFormatListener")
	procRemoveClipboardFormatList = user32.NewProc("RemoveClipboardFormatListener")
	procCreateWindowExW           = user32.NewProc("CreateWindowExW")
	procDestroyWindow             = user32.NewProc("DestroyWindow")
	procDefWindowProcW            = user32.NewProc("DefWindowProcW")
	procRegisterClassExW          = user32.NewProc("RegisterClassExW")
	procGetMessageW               = user32.NewProc("GetMessageW")
	procTranslateMessage          = user32.NewProc("TranslateMessage")
	procDispatchMessageW          = user32.NewProc("DispatchMessageW")
	procPostMessageW              = user32.NewProc("PostMessageW")
	procPostQuitMessage           = user32.NewProc("PostQuitMessage")

	procGlobalAlloc   = kernel32.NewProc("GlobalAlloc")
	procGlobalFree    = kernel32.NewProc("GlobalFree")
	procGlobalLock    = kernel32.NewProc("GlobalLock")
	procGlobalUnlock  = kernel32.NewProc("GlobalUnlock")
	procGlobalSize    = kernel32.NewProc("GlobalSize")
	procRtlMoveMemory = kernel32.NewProc("RtlMoveMemory")
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type msgW struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

type windowsExecReq struct {
	fn   func(hwnd uintptr) error
	err  error
	done chan struct{}
}

type windowsWatchSession struct {
	clip     *windowsClipboard
	hwnd     uintptr
	notifyCh chan struct{}
	closed   chan struct{}

	execMu      sync.Mutex
	pendingExec *windowsExecReq
}

func (s *windowsWatchSession) setExec(req *windowsExecReq) {
	s.execMu.Lock()
	s.pendingExec = req
	s.execMu.Unlock()
}

func (s *windowsWatchSession) takeExec() *windowsExecReq {
	s.execMu.Lock()
	req := s.pendingExec
	s.pendingExec = nil
	s.execMu.Unlock()
	return req
}

var (
	winClassOnce  sync.Once
	winClassErr   error
	winClassName  *uint16
	winModule     windows.Handle
	winWndProcPtr uintptr

	winSessionsMu sync.Mutex
	winSessions   = map[uintptr]*windowsWatchSession{}
)

func lookupWatchSession(hwnd uintptr) *windowsWatchSession {
	winSessionsMu.Lock()
	sess := winSessions[hwnd]
	winSessionsMu.Unlock()
	return sess
}

func windowsStaticWndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	switch msg {
	case wmClipboardUpdate:
		if sess := lookupWatchSession(hwnd); sess != nil {
			seq := getClipboardSequenceNumber()
			if !sess.clip.isOwnSeq(seq) {
				select {
				case sess.notifyCh <- struct{}{}:
				default:
				}
			}
		}
		return 0
	case wmAppExec:
		if sess := lookupWatchSession(hwnd); sess != nil {
			if req := sess.takeExec(); req != nil {
				req.err = req.fn(hwnd)
				close(req.done)
			}
		}
		return 0
	case wmAppStop:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wparam, lparam)
	return r
}

func ensureWindowClass() error {
	winClassOnce.Do(func() {
		name, err := windows.UTF16PtrFromString("GopurrClipboardMonitor")
		if err != nil {
			winClassErr = err
			return
		}
		var mod windows.Handle
		_ = windows.GetModuleHandleEx(0, nil, &mod)
		winWndProcPtr = windows.NewCallback(windowsStaticWndProc)
		wc := wndClassExW{
			Size:      uint32(unsafe.Sizeof(wndClassExW{})),
			WndProc:   winWndProcPtr,
			Instance:  mod,
			ClassName: name,
		}
		atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 && regErr != windows.ERROR_CLASS_ALREADY_EXISTS {
			winClassErr = regErr
			return
		}
		winClassName = name
		winModule = mod
	})
	return winClassErr
}

func createMessageWindow() (uintptr, error) {
	if err := ensureWindowClass(); err != nil {
		return 0, err
	}
	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(winClassName)),
		uintptr(unsafe.Pointer(winClassName)),
		0,
		0, 0, 0, 0,
		hwndMessage,
		0,
		uintptr(winModule),
		0,
	)
	if hwnd == 0 {
		return 0, err
	}
	return hwnd, nil
}

type windowsClipboard struct {
	mu         sync.Mutex
	lastOwnSeq uint32
	hasOwnSeq  bool
	session    *windowsWatchSession

	execMu sync.Mutex // serializes owner-window write dispatch
	opMu   sync.Mutex // serializes OpenClipboard..CloseClipboard within this instance

	fmtOnce           sync.Once
	fmtExclude        uint32
	fmtHistory        uint32
	fmtCloud          uint32
	fmtPNG            uint32
	fmtImagePNG       uint32
	fmtImageJPEG      uint32
	fmtImageWebP      uint32
	fmtImageGIF       uint32
	fmtDropEffect     uint32
	fmtRTF            uint32
	fmtXMLSpreadsheet uint32
	fmtBiff8          uint32
	fmtHTML           uint32
}

func NewSystemClipboard() SystemClipboard {
	return &windowsClipboard{}
}

// WriteSensitiveText writes concealed plain text to the Windows clipboard so
// clipboard sync, Windows Clipboard History, and Cloud Clipboard skip it.
func WriteSensitiveText(text string) error {
	return (&windowsClipboard{}).writeSensitiveText(text)
}

func (c *windowsClipboard) SupportsAutoWatch() bool { return true }

func (c *windowsClipboard) initFormats() {
	c.fmtOnce.Do(func() {
		c.fmtExclude = registerFormat("ExcludeClipboardContentFromMonitorProcessing")
		c.fmtHistory = registerFormat("CanIncludeInClipboardHistory")
		c.fmtCloud = registerFormat("CanUploadToCloudClipboard")
		c.fmtPNG = registerFormat("PNG")
		c.fmtImagePNG = registerFormat("image/png")
		c.fmtImageJPEG = registerFormat("image/jpeg")
		c.fmtImageWebP = registerFormat("image/webp")
		c.fmtImageGIF = registerFormat("image/gif")
		c.fmtHTML = registerFormat("HTML Format")
		c.fmtDropEffect = registerFormat("Preferred DropEffect")
		c.fmtRTF = registerFormat("Rich Text Format")
		c.fmtXMLSpreadsheet = registerFormat("XML Spreadsheet")
		c.fmtBiff8 = registerFormat("Biff8")
	})
}

func (c *windowsClipboard) isOwnSeq(seq uint32) bool {
	c.mu.Lock()
	own := c.hasOwnSeq && seq == c.lastOwnSeq
	c.mu.Unlock()
	return own
}

func (c *windowsClipboard) recordOwnSeq(seq uint32) {
	c.mu.Lock()
	c.lastOwnSeq = seq
	c.hasOwnSeq = true
	c.mu.Unlock()
}

func getClipboardSequenceNumber() uint32 {
	seq, _, _ := procGetClipboardSeqNumber.Call()
	return uint32(seq)
}

func registerFormat(name string) uint32 {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(p)))
	return uint32(r)
}

func openClipboardForOwner(hwnd uintptr) error {
	for i := 0; i < openClipboardRetries; i++ {
		ok, _, _ := procOpenClipboard.Call(hwnd)
		if ok != 0 {
			return nil
		}
		time.Sleep(openClipboardBackoff)
	}
	return errors.New("OpenClipboard busy")
}

func allocClipboardMem(data []byte) (uintptr, error) {
	if len(data) == 0 {
		return 0, errors.New("empty clipboard allocation")
	}
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(data)))
	if h == 0 {
		return 0, errors.New("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return 0, errors.New("GlobalLock failed")
	}
	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	runtime.KeepAlive(data)
	_, _, _ = procGlobalUnlock.Call(h)
	return h, nil
}

func allocAndSetClipboard(fmtID uint32, data []byte) error {
	h, err := allocClipboardMem(data)
	if err != nil {
		return err
	}
	res, _, _ := procSetClipboardData.Call(uintptr(fmtID), h)
	if res == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return errors.New("SetClipboardData failed")
	}
	return nil
}

func setClipboardDWORD(fmtID uint32, val uint32) error {
	if fmtID == 0 {
		return errors.New("clipboard format unavailable")
	}
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], val)
	return allocAndSetClipboard(fmtID, buf[:])
}

func isFormatAvailable(fmtID uint32) bool {
	if fmtID == 0 {
		return false
	}
	ok, _, _ := procIsClipboardFormatAvail.Call(uintptr(fmtID))
	return ok != 0
}

func readHandleBytes(fmtID uint32, maxLen int) ([]byte, error) {
	h, _, _ := procGetClipboardData.Call(uintptr(fmtID))
	if h == 0 {
		return nil, ErrEmpty
	}
	sz, _, _ := procGlobalSize.Call(h)
	if sz == 0 {
		return nil, ErrEmpty
	}
	if uint64(sz) > uint64(maxLen) {
		return nil, errors.New("clipboard data exceeds limit")
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return nil, errors.New("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(h)
	out := make([]byte, int(sz))
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&out[0])), ptr, sz)
	runtime.KeepAlive(out)
	return out, nil
}

func isDWordZero(fmtID uint32) bool {
	if !isFormatAvailable(fmtID) {
		return false
	}
	raw, err := readHandleBytes(fmtID, 64)
	if err != nil || len(raw) < 4 {
		return false
	}
	return binary.LittleEndian.Uint32(raw[0:4]) == 0
}

func encodeUTF16Text(data []byte) []byte {
	u16 := utf16.Encode([]rune(string(data)))
	u16 = append(u16, 0)
	raw := make([]byte, len(u16)*2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(raw[i*2:i*2+2], v)
	}
	return raw
}

func (c *windowsClipboard) Watch(ctx context.Context, onChange func()) {
	c.initFormats()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hwnd, err := createMessageWindow()
	if err != nil {
		return
	}

	sess := &windowsWatchSession{
		clip:     c,
		hwnd:     hwnd,
		notifyCh: make(chan struct{}, 1),
		closed:   make(chan struct{}),
	}

	winSessionsMu.Lock()
	winSessions[hwnd] = sess
	winSessionsMu.Unlock()

	c.mu.Lock()
	c.session = sess
	c.mu.Unlock()

	var cbWG sync.WaitGroup
	cbWG.Add(1)
	go func() {
		defer cbWG.Done()
		for range sess.notifyCh {
			if ctx.Err() != nil {
				return
			}
			if onChange != nil {
				onChange()
			}
		}
	}()

	defer func() {
		c.mu.Lock()
		if c.session == sess {
			c.session = nil
		}
		c.mu.Unlock()

		winSessionsMu.Lock()
		delete(winSessions, hwnd)
		winSessionsMu.Unlock()

		_, _, _ = procDestroyWindow.Call(hwnd)
		close(sess.closed)
		close(sess.notifyCh)
		cbWG.Wait()
	}()

	ok, _, _ := procAddClipboardFormatList.Call(hwnd)
	if ok == 0 {
		return
	}
	defer procRemoveClipboardFormatList.Call(hwnd)

	loopDone := make(chan struct{})
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		select {
		case <-ctx.Done():
			_, _, _ = procPostMessageW.Call(hwnd, wmAppStop, 0, 0)
		case <-loopDone:
		}
	}()
	defer func() {
		close(loopDone)
		<-stopDone
	}()

	var m msgW
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (c *windowsClipboard) runOnOwnerWindow(fn func(hwnd uintptr) error) error {
	c.execMu.Lock()
	defer c.execMu.Unlock()

	c.mu.Lock()
	sess := c.session
	c.mu.Unlock()

	if sess != nil {
		req := &windowsExecReq{fn: fn, done: make(chan struct{})}
		sess.setExec(req)
		posted, _, _ := procPostMessageW.Call(sess.hwnd, wmAppExec, 0, 0)
		if posted != 0 {
			select {
			case <-req.done:
				return req.err
			case <-sess.closed:
				select {
				case <-req.done:
					return req.err
				default:
				}
			}
		} else {
			if sess.takeExec() == nil {
				// Already picked up by WndProc before PostMessageW failed.
				select {
				case <-req.done:
					return req.err
				case <-sess.closed:
					select {
					case <-req.done:
						return req.err
					default:
					}
				}
			}
		}
	}

	// Watch is not active; create a short-lived HWND_MESSAGE owner window on a
	// locked OS thread so OpenClipboard(hwnd) still has a valid same-thread owner.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd, err := createMessageWindow()
	if err != nil {
		return err
	}
	defer procDestroyWindow.Call(hwnd)
	return fn(hwnd)
}

func (c *windowsClipboard) readFormatBytes(fmtID uint32, maxLen int, expectedSeq uint32) ([]byte, error) {
	c.opMu.Lock()
	defer c.opMu.Unlock()
	if err := openClipboardForOwner(0); err != nil {
		return nil, err
	}
	defer procCloseClipboard.Call()
	if expectedSeq != 0 && getClipboardSequenceNumber() != expectedSeq {
		return nil, errClipboardChanged
	}
	return readHandleBytes(fmtID, maxLen)
}

func (c *windowsClipboard) Read() (Payload, error) {
	c.initFormats()

	var (
		startSeq     uint32
		dropRaw      []byte
		hasDrop      bool
		hasText      bool
		hasRichText  bool
		hasPNG       bool
		hasImagePNG  bool
		hasImageJPEG bool
		hasImageWebP bool
		hasImageGIF  bool
		hasHTML      bool
		hasDIBV5     bool
		hasDIB       bool
		metaErr      error
	)

	// Step 1: inspect formats & sensitivity atomically under OpenClipboard.
	func() {
		c.opMu.Lock()
		defer c.opMu.Unlock()
		if err := openClipboardForOwner(0); err != nil {
			metaErr = err
			return
		}
		defer procCloseClipboard.Call()

		startSeq = getClipboardSequenceNumber()
		if isFormatAvailable(c.fmtExclude) || isDWordZero(c.fmtHistory) || isDWordZero(c.fmtCloud) {
			metaErr = ErrSensitive
			return
		}

		hasDrop = isFormatAvailable(cfHDROP)
		hasText = isFormatAvailable(cfUnicodeText)
		hasRichText = isFormatAvailable(c.fmtRTF) || isFormatAvailable(c.fmtXMLSpreadsheet) || isFormatAvailable(c.fmtBiff8)
		hasPNG = isFormatAvailable(c.fmtPNG)
		hasImagePNG = isFormatAvailable(c.fmtImagePNG)
		hasImageJPEG = isFormatAvailable(c.fmtImageJPEG)
		hasImageWebP = isFormatAvailable(c.fmtImageWebP)
		hasImageGIF = isFormatAvailable(c.fmtImageGIF)
		hasHTML = isFormatAvailable(c.fmtHTML)
		hasDIBV5 = isFormatAvailable(cfDIBV5)
		hasDIB = isFormatAvailable(cfDIB)

		if hasDrop {
			if raw, err := readHandleBytes(cfHDROP, 4<<20); err == nil {
				dropRaw = raw
			}
		}
	}()
	if metaErr != nil {
		return Payload{}, metaErr
	}

	hasImage := hasPNG || hasImagePNG || hasImageJPEG || hasImageWebP || hasImageGIF || hasDIBV5 || hasDIB

	// Step 2: CF_HDROP multi-file/directory paths (with WeChat/QQ .pic temp-file fallback).
	if len(dropRaw) > 0 {
		if rawPaths, decErr := DecodeDropFiles(dropRaw); decErr == nil && len(rawPaths) > 0 {
			seen := make(map[string]bool, len(rawPaths))
			paths := make([]string, 0, len(rawPaths))
			for _, p := range rawPaths {
				if seen[p] {
					continue
				}
				seen[p] = true
				paths = append(paths, p)
			}
			if len(paths) > 0 && !(len(paths) == 1 && hasImage && shouldFallbackFileToImage(paths[0])) {
				return Payload{
					Kind:      KindFile,
					MIME:      MIMEFile,
					FilePath:  paths[0],
					FilePaths: paths,
				}, nil
			}
		}
	}

	// Step 3: bitmap images (skip when RTF/Excel rich text accompanies plain text).
	if hasImage && !(hasText && hasRichText) {
		type imgCandidate struct {
			avail bool
			fmtID uint32
			isDIB bool
		}
		// Preference: preserved originals (GIF animation, JPEG/WebP size)
		// before DIB pixel data, which has no original encoding to keep.
		candidates := []imgCandidate{
			{avail: hasImageGIF, fmtID: c.fmtImageGIF, isDIB: false},
			{avail: hasPNG, fmtID: c.fmtPNG, isDIB: false},
			{avail: hasImageJPEG, fmtID: c.fmtImageJPEG, isDIB: false},
			{avail: hasImageWebP, fmtID: c.fmtImageWebP, isDIB: false},
			{avail: hasImagePNG, fmtID: c.fmtImagePNG, isDIB: false},
			{avail: hasDIBV5, fmtID: cfDIBV5, isDIB: true},
			{avail: hasDIB, fmtID: cfDIB, isDIB: true},
		}
		for _, cand := range candidates {
			if !cand.avail || cand.fmtID == 0 {
				continue
			}
			raw, readErr := c.readFormatBytes(cand.fmtID, MaxRawImageBytes, startSeq)
			if errors.Is(readErr, errClipboardChanged) {
				return Payload{}, ErrEmpty
			}
			if readErr != nil || len(raw) == 0 {
				continue
			}
			var (
				norm    []byte
				normErr error
				mime    = MIMEImage
			)
			if cand.isDIB {
				norm, normErr = DIBToPNG(raw)
			} else {
				mime, norm, normErr = prepareImageForWire(raw)
			}
			clear(raw)
			if normErr != nil {
				continue
			}
			return Payload{
				Kind:   KindImage,
				MIME:   mime,
				Data:   norm,
				SHA256: sha256.Sum256(norm),
			}, nil
		}
	}

	// Step 4: plain UTF-16LE text -> UTF-8.
	if hasText {
		raw, textErr := c.readFormatBytes(cfUnicodeText, maxUnicodeTextGlobalBytes, startSeq)
		if errors.Is(textErr, errClipboardChanged) {
			return Payload{}, ErrEmpty
		}
		if textErr != nil {
			return Payload{}, textErr
		}
		defer clear(raw)
		u16 := make([]uint16, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			v := binary.LittleEndian.Uint16(raw[i : i+2])
			if v == 0 {
				break
			}
			u16 = append(u16, v)
		}
		if len(u16) == 0 {
			return Payload{}, ErrEmpty
		}
		text := string(utf16.Decode(u16))
		if len(text) == 0 {
			return Payload{}, ErrEmpty
		}
		if len(text) > MaxTextBytes || !utf8.ValidString(text) {
			return Payload{}, errors.New("clipboard text exceeds 1 MiB limit")
		}
		data := []byte(text)
		payload := Payload{
			Kind:   KindText,
			MIME:   MIMEText,
			Data:   data,
			SHA256: sha256.Sum256(data),
		}
		if hasHTML {
			if htmlRaw, htmlErr := c.readFormatBytes(c.fmtHTML, MaxHTMLBytes+8192, startSeq); htmlErr == nil {
				fragment := extractCFHTMLFragment(htmlRaw)
				clear(htmlRaw)
				if clean := sanitizeHTMLFlavor(fragment); clean != nil {
					payload.HTML = append([]byte(nil), clean...)
				}
			}
		}
		return payload, nil
	}

	return Payload{}, ErrUnsupported
}

func (c *windowsClipboard) Write(p Payload) error {
	c.initFormats()

	var (
		textRaw  []byte
		htmlRaw  []byte
		dibV5Raw []byte
		dibRaw   []byte
		dropRaw  []byte
		err      error
	)

	// Pre-encode payloads before acquiring the OS clipboard lock.
	switch p.Kind {
	case KindText:
		textRaw = encodeUTF16Text(p.Data)
		defer clear(textRaw)
		if sanitizeHTMLFlavor(p.HTML) != nil {
			htmlRaw = buildCFHTML(p.HTML)
			defer clear(htmlRaw)
		}
	case KindImage:
		if len(p.Data) == 0 {
			return ErrEmpty
		}
		dibV5Raw, err = PNGToDIBV5(p.Data)
		if err != nil {
			return err
		}
		defer clear(dibV5Raw)
		dibRaw, err = PNGToDIB(p.Data)
		if err != nil {
			return err
		}
		defer clear(dibRaw)
	case KindFile:
		paths := p.Paths()
		if len(paths) == 0 {
			return ErrEmpty
		}
		dropRaw, err = EncodeDropFiles(paths)
		if err != nil {
			return err
		}
	default:
		return ErrUnsupported
	}

	return c.runOnOwnerWindow(func(hwnd uintptr) error {
		c.opMu.Lock()
		defer c.opMu.Unlock()
		if err := openClipboardForOwner(hwnd); err != nil {
			return err
		}
		defer procCloseClipboard.Call()

		ok, _, _ := procEmptyClipboard.Call()
		if ok == 0 {
			return errors.New("EmptyClipboard failed")
		}

		switch p.Kind {
		case KindText:
			if err := allocAndSetClipboard(cfUnicodeText, textRaw); err != nil {
				return err
			}
			if htmlRaw != nil && c.fmtHTML != 0 {
				_ = allocAndSetClipboard(c.fmtHTML, htmlRaw)
			}
		case KindImage:
			// Flavors: preserved original encoding ("image/jpeg" /
			// "image/webp" / "image/gif", or legacy "PNG" + "image/png" for
			// PNG payloads) -> CF_DIBV5 -> white-composited CF_DIB.
			switch p.MIME {
			case MIMEJPEG:
				if c.fmtImageJPEG != 0 {
					_ = allocAndSetClipboard(c.fmtImageJPEG, p.Data)
				}
			case MIMEWebP:
				if c.fmtImageWebP != 0 {
					_ = allocAndSetClipboard(c.fmtImageWebP, p.Data)
				}
			case MIMEGIF:
				if c.fmtImageGIF != 0 {
					_ = allocAndSetClipboard(c.fmtImageGIF, p.Data)
				}
			default:
				if c.fmtPNG != 0 {
					_ = allocAndSetClipboard(c.fmtPNG, p.Data)
				}
				if c.fmtImagePNG != 0 {
					_ = allocAndSetClipboard(c.fmtImagePNG, p.Data)
				}
			}
			if err := allocAndSetClipboard(cfDIBV5, dibV5Raw); err != nil {
				return err
			}
			if err := allocAndSetClipboard(cfDIB, dibRaw); err != nil {
				return err
			}
		case KindFile:
			if err := allocAndSetClipboard(cfHDROP, dropRaw); err != nil {
				return err
			}
			if c.fmtDropEffect != 0 {
				_ = setClipboardDWORD(c.fmtDropEffect, dropEffectCopy)
			}
		}

		c.recordOwnSeq(getClipboardSequenceNumber())
		return nil
	})
}

func (c *windowsClipboard) writeSensitiveText(text string) error {
	c.initFormats()
	if c.fmtExclude == 0 || c.fmtHistory == 0 || c.fmtCloud == 0 {
		return errors.New("Windows sensitive clipboard formats unavailable")
	}
	textRaw := encodeUTF16Text([]byte(text))
	defer clear(textRaw)

	return c.runOnOwnerWindow(func(hwnd uintptr) error {
		c.opMu.Lock()
		defer c.opMu.Unlock()
		if err := openClipboardForOwner(hwnd); err != nil {
			return err
		}
		defer procCloseClipboard.Call()

		ok, _, _ := procEmptyClipboard.Call()
		if ok == 0 {
			return errors.New("EmptyClipboard failed")
		}
		// Set all sensitivity markers before writing plaintext; wipe clipboard
		// on any failure so unguarded secret text is never left behind.
		if err := setClipboardDWORD(c.fmtExclude, 1); err != nil {
			_, _, _ = procEmptyClipboard.Call()
			c.recordOwnSeq(getClipboardSequenceNumber())
			return err
		}
		if err := setClipboardDWORD(c.fmtHistory, 0); err != nil {
			_, _, _ = procEmptyClipboard.Call()
			c.recordOwnSeq(getClipboardSequenceNumber())
			return err
		}
		if err := setClipboardDWORD(c.fmtCloud, 0); err != nil {
			_, _, _ = procEmptyClipboard.Call()
			c.recordOwnSeq(getClipboardSequenceNumber())
			return err
		}
		if err := allocAndSetClipboard(cfUnicodeText, textRaw); err != nil {
			_, _, _ = procEmptyClipboard.Call()
			c.recordOwnSeq(getClipboardSequenceNumber())
			return err
		}

		c.recordOwnSeq(getClipboardSequenceNumber())
		return nil
	})
}
