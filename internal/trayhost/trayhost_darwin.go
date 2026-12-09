//go:build darwin && cgo && !ios

package trayhost

/*
#cgo darwin LDFLAGS: -framework AppKit -framework Foundation -framework CoreFoundation
#cgo darwin CFLAGS: -fobjc-arc

#include <stdlib.h>

int gopurrTrayInstallSync(const char *iconPath);
void gopurrTrayShowMenuAsync(const char *json);
void gopurrTrayRemoveSync(void);
int gopurrUIInit(void);
void gopurrUIRun(void);
void gopurrUIStop(void);
*/
import "C"

import (
	"errors"
	"log"
	"runtime"
	"sync"
	"unsafe"
)

var loopReadyCh = make(chan struct{})
var loopReadyOnce sync.Once

func lockMainThread() { runtime.LockOSThread() }

func waitMainLoop(stopped <-chan struct{}) {
	if C.gopurrUIInit() != 1 {
		loopReadyOnce.Do(func() { close(loopReadyCh) })
		<-stopped
		return
	}
	go func() {
		<-stopped
		C.gopurrUIStop()
	}()
	loopReadyOnce.Do(func() { close(loopReadyCh) })
	C.gopurrUIRun()
}

var (
	actionMu sync.Mutex
	actionFn func(string)
)

//export gopurrTrayActionC
func gopurrTrayActionC(action *C.char, eventType C.uint32_t, modifiers C.uint32_t) {
	// Clicks are rare; recording the raw event classification keeps a
	// misdetected right-click diagnosable from backend.log.
	log.Printf("trayhost: action=%s type=%d modifiers=%d", C.GoString(action), uint32(eventType), uint32(modifiers))
	actionMu.Lock()
	fn := actionFn
	actionMu.Unlock()
	if fn != nil {
		fn(C.GoString(action))
	}
}

func (h *Host) install() error {
	actionMu.Lock()
	actionFn = h.onAction
	actionMu.Unlock()
	cPath := C.CString(h.iconPath)
	defer C.free(unsafe.Pointer(cPath))
	if C.gopurrTrayInstallSync(cPath) != 1 {
		actionMu.Lock()
		actionFn = nil
		actionMu.Unlock()
		return errors.New("failed to install backend status item")
	}
	return nil
}

func (h *Host) showMenu(itemsJSON string) {
	cJSON := C.CString(itemsJSON)
	defer C.free(unsafe.Pointer(cJSON))
	C.gopurrTrayShowMenuAsync(cJSON)
}

func (h *Host) remove() {
	C.gopurrTrayRemoveSync()
	actionMu.Lock()
	actionFn = nil
	actionMu.Unlock()
}
