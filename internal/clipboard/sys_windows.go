//go:build windows

package clipboard

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	cfDIB         = 8
	cfHDROP       = 15

	gmemMoveable = 0x0002

	wmQuit              = 0x0012
	wmClipboardUpdate   = 0x031D
	wmRenderFormat      = 0x0305
	wmRenderAllFormats  = 0x0306
	wmDestroyClipboard  = 0x0307
	wmSetDeferredFile   = 0x8001
	wmClearDeferredFile = 0x8002
	hwndMessage         = ^uintptr(2) // HWND_MESSAGE = (HWND)-3
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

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

	procGlobalAlloc  = kernel32.NewProc("GlobalAlloc")
	procGlobalFree   = kernel32.NewProc("GlobalFree")
	procGlobalLock   = kernel32.NewProc("GlobalLock")
	procGlobalUnlock = kernel32.NewProc("GlobalUnlock")
	procGlobalSize   = kernel32.NewProc("GlobalSize")

	procDragQueryFileW = shell32.NewProc("DragQueryFileW")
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

type windowsClipboard struct {
	mu            sync.Mutex
	lastOwnSeq    uint32
	hasOwnSeq     bool
	hwnd          uintptr
	deferredFetch func(context.Context) (string, error)
	fmtOnce       sync.Once
	fmtExclude    uint32
	fmtHistory    uint32
	fmtPNG        uint32
	fmtDropEffect uint32
}

const dropEffectCopy uint32 = 1

func NewSystemClipboard() SystemClipboard {
	return &windowsClipboard{}
}

func (c *windowsClipboard) SupportsAutoWatch() bool { return true }

func (c *windowsClipboard) initFormats() {
	c.fmtOnce.Do(func() {
		c.fmtExclude = registerFormat("ExcludeClipboardContentFromMonitorProcessing")
		c.fmtHistory = registerFormat("CanIncludeInClipboardHistory")
		c.fmtPNG = registerFormat("PNG")
		c.fmtDropEffect = registerFormat("Preferred DropEffect")
	})
}

func (c *windowsClipboard) setPreferredDropEffectCopy() {
	if c.fmtDropEffect == 0 {
		return
	}
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], dropEffectCopy)
	_ = allocAndSetClipboard(c.fmtDropEffect, buf[:])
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
	for i := 0; i < 5; i++ {
		ok, _, _ := procOpenClipboard.Call(hwnd)
		if ok != 0 {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("OpenClipboard busy")
}

func openClipboardWithRetry() error {
	return openClipboardForOwner(0)
}

func encodeDropFiles(path string) []byte {
	u16 := utf16.Encode([]rune(path))
	// 20-byte DROPFILES header + UTF-16 path + NUL + terminating NUL.
	buf := make([]byte, 20+(len(u16)+2)*2)
	binary.LittleEndian.PutUint32(buf[0:4], 20)
	binary.LittleEndian.PutUint32(buf[16:20], 1) // fWide = TRUE
	for i, v := range u16 {
		buf[20+i*2] = byte(v)
		buf[20+i*2+1] = byte(v >> 8)
	}
	return buf
}

func allocClipboardMem(data []byte) (uintptr, error) {
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(data)))
	if h == 0 {
		return 0, errors.New("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(h)
		return 0, errors.New("GlobalLock failed")
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), len(data)), data)
	_, _, _ = procGlobalUnlock.Call(h)
	return h, nil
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
	if int(sz) > maxLen {
		return nil, errors.New("clipboard data exceeds limit")
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return nil, errors.New("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(h)
	out := make([]byte, int(sz))
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(sz)))
	return out, nil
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

func (c *windowsClipboard) Watch(ctx context.Context, onChange func()) {
	c.initFormats()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	className, err := windows.UTF16PtrFromString("GopurrClipboardMonitor")
	if err != nil {
		return
	}
	var mod windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &mod)

	var hwnd uintptr
	cb := windows.NewCallback(func(cbHwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
		switch msg {
		case wmClipboardUpdate:
			seq, _, _ := procGetClipboardSeqNumber.Call()
			c.mu.Lock()
			own := c.hasOwnSeq && uint32(seq) == c.lastOwnSeq
			c.mu.Unlock()
			if !own {
				onChange()
			}
			return 0
		case wmSetDeferredFile:
			c.mu.Lock()
			hasFetch := c.deferredFetch != nil
			c.mu.Unlock()
			if hasFetch && openClipboardForOwner(cbHwnd) == nil {
				ok, _, _ := procEmptyClipboard.Call()
				if ok != 0 {
					_, _, _ = procSetClipboardData.Call(cfHDROP, 0)
					c.setPreferredDropEffectCopy()
					seq, _, _ := procGetClipboardSeqNumber.Call()
					c.mu.Lock()
					c.lastOwnSeq = uint32(seq)
					c.hasOwnSeq = true
					c.mu.Unlock()
				}
				_, _, _ = procCloseClipboard.Call()
			}
			return 0
		case wmClearDeferredFile, wmRenderAllFormats, wmDestroyClipboard:
			// Never trigger a large download on app exit (WM_RENDERALLFORMATS).
			c.mu.Lock()
			c.deferredFetch = nil
			c.mu.Unlock()
			return 0
		case wmRenderFormat:
			if wparam == cfHDROP {
				c.mu.Lock()
				fetch := c.deferredFetch
				c.mu.Unlock()
				if fetch != nil {
					fCtx, fCancel := context.WithTimeout(ctx, 120*time.Second)
					localPath, fErr := fetch(fCtx)
					fCancel()
					if fErr == nil && localPath != "" {
						dropData := encodeDropFiles(localPath)
						if hMem, allocErr := allocClipboardMem(dropData); allocErr == nil {
							res, _, _ := procSetClipboardData.Call(cfHDROP, hMem)
							if res == 0 {
								_, _, _ = procGlobalFree.Call(hMem)
							} else {
								c.setPreferredDropEffectCopy()
							}
						}
					}
				}
			}
			return 0
		}
		r, _, _ := procDefWindowProcW.Call(cbHwnd, uintptr(msg), wparam, lparam)
		return r
	})

	wc := wndClassExW{
		Size:      uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc:   cb,
		Instance:  mod,
		ClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ = procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0,
		0, 0, 0, 0,
		hwndMessage,
		0,
		uintptr(mod),
		0,
	)
	if hwnd == 0 {
		return
	}
	c.mu.Lock()
	c.hwnd = hwnd
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.hwnd = 0
		c.deferredFetch = nil
		c.mu.Unlock()
		_, _, _ = procDestroyWindow.Call(hwnd)
	}()

	ok, _, _ := procAddClipboardFormatList.Call(hwnd)
	if ok == 0 {
		return
	}
	defer procRemoveClipboardFormatList.Call(hwnd)

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_, _, _ = procPostMessageW.Call(hwnd, wmQuit, 0, 0)
		case <-done:
		}
	}()
	defer close(done)

	var m msgW
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), hwnd, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (c *windowsClipboard) Read() (Payload, error) {
	c.initFormats()
	if err := openClipboardWithRetry(); err != nil {
		return Payload{}, err
	}
	defer procCloseClipboard.Call()

	if isFormatAvailable(c.fmtExclude) {
		return Payload{}, ErrSensitive
	}
	if isFormatAvailable(c.fmtHistory) {
		raw, err := readHandleBytes(c.fmtHistory, 64)
		if err == nil && len(raw) >= 4 {
			v := uint32(raw[0]) | uint32(raw[1])<<8 | uint32(raw[2])<<16 | uint32(raw[3])<<24
			if v == 0 {
				return Payload{}, ErrSensitive
			}
		}
	}

	hasDrop := isFormatAvailable(cfHDROP)
	hasText := isFormatAvailable(cfUnicodeText)

	if hasDrop {
		hDrop, _, _ := procGetClipboardData.Call(cfHDROP)
		if hDrop == 0 {
			return Payload{}, ErrUnsupported
		}
		count, _, _ := procDragQueryFileW.Call(hDrop, uintptr(0xFFFFFFFF), 0, 0)
		if count != 1 {
			return Payload{}, ErrUnsupported
		}
		charLen, _, _ := procDragQueryFileW.Call(hDrop, 0, 0, 0)
		if charLen == 0 || charLen >= 32768 {
			return Payload{}, ErrUnsupported
		}
		buf := make([]uint16, charLen+1)
		readChars, _, _ := procDragQueryFileW.Call(hDrop, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if readChars == 0 {
			return Payload{}, ErrUnsupported
		}
		path := windows.UTF16ToString(buf[:readChars])
		info, valErr := validateLocalFile(path)
		if valErr != nil {
			return Payload{}, valErr
		}
		return Payload{
			Kind:     KindFile,
			MIME:     detectFileMIME(path),
			FilePath: path,
			FileName: sanitizeFileName(filepath.Base(path)),
			FileSize: info.Size(),
			SHA256:   offerFingerprint(path, info.Size(), info.ModTime()),
		}, nil
	}

	if !hasDrop {
		if isFormatAvailable(c.fmtPNG) {
			raw, err := readHandleBytes(c.fmtPNG, MaxImageBytes)
			if err != nil {
				return Payload{}, err
			}
			norm, normErr := NormalizeImage(raw)
			clear(raw)
			if normErr != nil {
				return Payload{}, normErr
			}
			return Payload{
				Kind:   KindImage,
				MIME:   MIMEImage,
				Data:   norm,
				SHA256: sha256.Sum256(norm),
			}, nil
		}
		if isFormatAvailable(cfDIB) && !hasText {
			raw, err := readHandleBytes(cfDIB, 64<<20)
			if err != nil {
				return Payload{}, err
			}
			norm, normErr := DIBToPNG(raw)
			clear(raw)
			if normErr != nil {
				return Payload{}, normErr
			}
			return Payload{
				Kind:   KindImage,
				MIME:   MIMEImage,
				Data:   norm,
				SHA256: sha256.Sum256(norm),
			}, nil
		}
	}

	if hasText {
		raw, err := readHandleBytes(cfUnicodeText, (MaxTextBytes+1)*2)
		if err != nil {
			return Payload{}, err
		}
		defer clear(raw)
		u16 := make([]uint16, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			v := uint16(raw[i]) | uint16(raw[i+1])<<8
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
		return Payload{
			Kind:   KindText,
			MIME:   MIMEText,
			Data:   data,
			SHA256: sha256.Sum256(data),
		}, nil
	}

	return Payload{}, ErrUnsupported
}

func (c *windowsClipboard) Write(p Payload) error {
	c.initFormats()
	if err := openClipboardWithRetry(); err != nil {
		return err
	}
	defer procCloseClipboard.Call()

	ok, _, _ := procEmptyClipboard.Call()
	if ok == 0 {
		return errors.New("EmptyClipboard failed")
	}

	switch p.Kind {
	case KindText:
		u16 := utf16.Encode([]rune(string(p.Data)))
		u16 = append(u16, 0)
		raw := make([]byte, len(u16)*2)
		for i, v := range u16 {
			raw[i*2] = byte(v)
			raw[i*2+1] = byte(v >> 8)
		}
		defer clear(raw)
		if err := allocAndSetClipboard(cfUnicodeText, raw); err != nil {
			return err
		}
	case KindImage:
		if len(p.Data) == 0 {
			return ErrEmpty
		}
		if c.fmtPNG != 0 {
			_ = allocAndSetClipboard(c.fmtPNG, p.Data)
		}
		dib, err := PNGToDIB(p.Data)
		if err != nil {
			return err
		}
		defer clear(dib)
		if err := allocAndSetClipboard(cfDIB, dib); err != nil {
			return err
		}
	case KindFile:
		if p.FilePath == "" {
			return ErrEmpty
		}
		c.mu.Lock()
		c.deferredFetch = nil
		c.mu.Unlock()
		dropData := encodeDropFiles(p.FilePath)
		if err := allocAndSetClipboard(cfHDROP, dropData); err != nil {
			return err
		}
		c.setPreferredDropEffectCopy()
	default:
		return ErrUnsupported
	}

	seq, _, _ := procGetClipboardSeqNumber.Call()
	c.mu.Lock()
	c.lastOwnSeq = uint32(seq)
	c.hasOwnSeq = true
	c.mu.Unlock()
	return nil
}

func (c *windowsClipboard) WriteDeferredFile(_ PendingIncoming, fetch func(context.Context) (string, error)) error {
	c.mu.Lock()
	c.deferredFetch = fetch
	hwnd := c.hwnd
	c.mu.Unlock()
	if hwnd == 0 {
		return nil
	}
	ok, _, _ := procPostMessageW.Call(hwnd, wmSetDeferredFile, 0, 0)
	if ok == 0 {
		return errors.New("PostMessageW failed")
	}
	return nil
}

func (c *windowsClipboard) ClearDeferredFile() {
	c.mu.Lock()
	c.deferredFetch = nil
	hwnd := c.hwnd
	c.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmClearDeferredFile, 0, 0)
	}
}
