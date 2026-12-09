//go:build darwin && cgo && !ios

package mainloop

/*
#cgo darwin LDFLAGS: -framework AppKit -framework Foundation -framework CoreFoundation
#cgo darwin CFLAGS: -fobjc-arc

#include <stdlib.h>

int gopurrUIInit(void);
void gopurrUIRun(void);
void gopurrUIStop(void);
*/
import "C"

import (
	"runtime"
	"sync"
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
