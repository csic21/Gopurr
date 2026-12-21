//go:build darwin && cgo && !ios

package mainloop

/*
#cgo darwin LDFLAGS: -framework AppKit -framework Foundation -framework CoreFoundation
#cgo darwin CFLAGS: -fobjc-arc

#include <stdlib.h>

int gopurrUIInit(void);
void gopurrUIRun(void);
void gopurrUIStop(void);
void gopurrUICancelTerminate(void);
*/
import "C"

import (
	"runtime"
	"sync"
)

var (
	loopReadyCh   = make(chan struct{})
	loopReadyOnce sync.Once

	terminateMu      sync.Mutex
	terminateHandler func()
)

func lockMainThread() { runtime.LockOSThread() }

func setTerminateHandler(fn func()) {
	terminateMu.Lock()
	terminateHandler = fn
	terminateMu.Unlock()
}

func cancelTerminate() {
	C.gopurrUICancelTerminate()
}

//export gopurrUIShouldTerminateC
func gopurrUIShouldTerminateC() C.int {
	terminateMu.Lock()
	fn := terminateHandler
	terminateMu.Unlock()
	if fn == nil {
		return 0
	}
	go fn()
	return 1
}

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
