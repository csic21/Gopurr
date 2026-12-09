//go:build darwin

package app

import (
	"bytes"
	"fmt"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
)

// GUI processes often have LANG unset or set to C. The menu bar must follow
// the languages in System Settings, including a per-app override.
const cfStringEncodingUTF8 = 0x08000100

type localeAPI struct {
	poolPush       func() uintptr
	poolPop        func(uintptr)
	release        func(uintptr)
	typeID         func(uintptr) uintptr
	stringType     func() uintptr
	arrayType      func() uintptr
	copyPreferred  func() uintptr
	arrayCount     func(uintptr) int64
	arrayGet       func(uintptr, int64) uintptr
	stringLength   func(uintptr) int64
	stringMaxBytes func(int64, uint32) int64
	stringGet      func(uintptr, *byte, int64, uint32) bool

	stringTypeID uintptr
	arrayTypeID  uintptr
}

var loadLocaleAPI = sync.OnceValues(func() (api *localeAPI, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			api = nil
			err = fmt.Errorf("CoreFoundation locale: %v", recovered)
		}
	}()
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	objc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	a := &localeAPI{}
	purego.RegisterLibFunc(&a.poolPush, objc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&a.poolPop, objc, "objc_autoreleasePoolPop")
	for _, binding := range []struct {
		fn   any
		name string
	}{
		{&a.release, "CFRelease"},
		{&a.typeID, "CFGetTypeID"},
		{&a.stringType, "CFStringGetTypeID"},
		{&a.arrayType, "CFArrayGetTypeID"},
		{&a.copyPreferred, "CFLocaleCopyPreferredLanguages"},
		{&a.arrayCount, "CFArrayGetCount"},
		{&a.arrayGet, "CFArrayGetValueAtIndex"},
		{&a.stringLength, "CFStringGetLength"},
		{&a.stringMaxBytes, "CFStringGetMaximumSizeForEncoding"},
		{&a.stringGet, "CFStringGetCString"},
	} {
		purego.RegisterLibFunc(binding.fn, cf, binding.name)
	}
	a.stringTypeID = a.stringType()
	a.arrayTypeID = a.arrayType()
	if a.stringTypeID == 0 || a.arrayTypeID == 0 {
		return nil, fmt.Errorf("CoreFoundation locale: missing type ids")
	}
	return a, nil
})

func systemPreferredLanguages() []string {
	// The autorelease pool below is thread-local, but callers run on
	// arbitrary worker goroutines (for example the mesh status refresh
	// localizing peer labels through localize.Text). Without pinning,
	// the goroutine can migrate between the pool push and its deferred
	// pop, which corrupts the pool and segfaults inside libobjc. Keep
	// the whole CF sequence on one OS thread, as sysproxy's observer does.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	api, err := loadLocaleAPI()
	if err != nil || api == nil {
		return nil
	}
	pool := api.poolPush()
	defer api.poolPop(pool)
	array := api.copyPreferred()
	if array == 0 {
		return nil
	}
	defer api.release(array)
	if api.typeID(array) != api.arrayTypeID {
		return nil
	}
	count := api.arrayCount(array)
	if count <= 0 || count > 32 {
		return nil
	}
	out := make([]string, 0, count)
	for i := int64(0); i < count; i++ {
		if text := api.text(api.arrayGet(array, i)); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func (a *localeAPI) text(value uintptr) string {
	if value == 0 || a.typeID(value) != a.stringTypeID {
		return ""
	}
	length := a.stringLength(value)
	if length <= 0 || length > 128 {
		return ""
	}
	size := a.stringMaxBytes(length, cfStringEncodingUTF8) + 1
	if size < 2 || size > 512 {
		return ""
	}
	buf := make([]byte, size)
	if !a.stringGet(value, &buf[0], size, cfStringEncodingUTF8) {
		return ""
	}
	runtime.KeepAlive(buf)
	if idx := bytes.IndexByte(buf, 0); idx >= 0 {
		return string(buf[:idx])
	}
	return string(buf)
}
