//go:build darwin

package sysproxy

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/ebitengine/purego"
	"gopurr/internal/localize"
)

const (
	cfUTF8                 = 0x08000100
	scStatusNoStoreSession = 2001
	scStatusNoStoreServer  = 2002
)

type protocolCFKeys struct {
	enable uintptr
	proxy  uintptr
	port   uintptr
}

type proxyObserverKeys struct {
	storeName           uintptr
	globalIPv4          uintptr
	globalIPv6          uintptr
	primaryService      uintptr
	userDefinedName     uintptr
	proxies             uintptr
	setupServicePattern uintptr
	protocols           [3]protocolCFKeys
	pacEnable           uintptr
	pacURL              uintptr
	autoDiscovery       uintptr
	exceptionsList      uintptr
}

// Read the selected network service's saved settings, including disabled
// protocols. Effective global proxies alone lose the values needed by recovery.
// No preferences are written and no native callbacks outlive this call.
type proxyObserver struct {
	poolPush          func() uintptr
	poolPop           func(uintptr)
	release           func(uintptr)
	typeID            func(uintptr) uintptr
	stringType        func() uintptr
	numberType        func() uintptr
	booleanType       func() uintptr
	dictionaryType    func() uintptr
	arrayType         func() uintptr
	stringCreate      func(uintptr, string, uint32) uintptr
	stringLength      func(uintptr) int64
	stringMaxBytes    func(int64, uint32) int64
	stringGet         func(uintptr, *byte, int64, uint32) bool
	dictionaryGet     func(uintptr, uintptr) uintptr
	numberGet         func(uintptr, int32, *int64) bool
	booleanGet        func(uintptr) bool
	arrayCount        func(uintptr) int64
	arrayGet          func(uintptr, int64) uintptr
	storeCreate       func(uintptr, uintptr, uintptr, uintptr) uintptr
	storeCopy         func(uintptr, uintptr) uintptr
	storeCopyKeyList  func(uintptr, uintptr) uintptr
	scError           func() int32
	preferencesCreate func(uintptr, uintptr, uintptr) uintptr
	serviceCopy       func(uintptr, uintptr) uintptr
	serviceName       func(uintptr) uintptr
	protocolCopy      func(uintptr, uintptr) uintptr
	protocolConfig    func(uintptr) uintptr

	stringTypeID     uintptr
	numberTypeID     uintptr
	booleanTypeID    uintptr
	dictionaryTypeID uintptr
	arrayTypeID      uintptr
	keys             proxyObserverKeys

	mu    sync.Mutex
	store uintptr
}

var loadProxyObserver = sync.OnceValues(func() (api *proxyObserver, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			api = nil
			err = fmt.Errorf("SystemConfiguration: %v", recovered)
		}
	}()
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	sc, err := purego.Dlopen("/System/Library/Frameworks/SystemConfiguration.framework/SystemConfiguration", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	objc, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	a := &proxyObserver{}
	purego.RegisterLibFunc(&a.poolPush, objc, "objc_autoreleasePoolPush")
	purego.RegisterLibFunc(&a.poolPop, objc, "objc_autoreleasePoolPop")
	for _, binding := range []struct {
		fn   any
		name string
	}{
		{&a.release, "CFRelease"}, {&a.typeID, "CFGetTypeID"},
		{&a.stringType, "CFStringGetTypeID"}, {&a.numberType, "CFNumberGetTypeID"},
		{&a.booleanType, "CFBooleanGetTypeID"}, {&a.dictionaryType, "CFDictionaryGetTypeID"}, {&a.arrayType, "CFArrayGetTypeID"},
		{&a.stringCreate, "CFStringCreateWithCString"}, {&a.stringLength, "CFStringGetLength"},
		{&a.stringMaxBytes, "CFStringGetMaximumSizeForEncoding"}, {&a.stringGet, "CFStringGetCString"},
		{&a.dictionaryGet, "CFDictionaryGetValue"}, {&a.numberGet, "CFNumberGetValue"}, {&a.booleanGet, "CFBooleanGetValue"},
		{&a.arrayCount, "CFArrayGetCount"}, {&a.arrayGet, "CFArrayGetValueAtIndex"},
	} {
		purego.RegisterLibFunc(binding.fn, cf, binding.name)
	}
	for _, binding := range []struct {
		fn   any
		name string
	}{
		{&a.storeCreate, "SCDynamicStoreCreate"}, {&a.storeCopy, "SCDynamicStoreCopyValue"},
		{&a.storeCopyKeyList, "SCDynamicStoreCopyKeyList"}, {&a.scError, "SCError"},
		{&a.preferencesCreate, "SCPreferencesCreate"}, {&a.serviceCopy, "SCNetworkServiceCopy"},
		{&a.serviceName, "SCNetworkServiceGetName"}, {&a.protocolCopy, "SCNetworkServiceCopyProtocol"},
		{&a.protocolConfig, "SCNetworkProtocolGetConfiguration"},
	} {
		purego.RegisterLibFunc(binding.fn, sc, binding.name)
	}
	a.stringTypeID = a.stringType()
	a.numberTypeID = a.numberType()
	a.booleanTypeID = a.booleanType()
	a.dictionaryTypeID = a.dictionaryType()
	a.arrayTypeID = a.arrayType()
	if err := a.initKeys(); err != nil {
		return nil, err
	}
	return a, nil
})

func (a *proxyObserver) initKeys() error {
	var created []uintptr
	makeKey := func(dst *uintptr, s string) bool {
		ref := a.stringCreate(0, s, cfUTF8)
		if ref == 0 {
			return false
		}
		*dst = ref
		created = append(created, ref)
		return true
	}
	ok := makeKey(&a.keys.storeName, "Gopurr proxy observation") &&
		makeKey(&a.keys.globalIPv4, "State:/Network/Global/IPv4") &&
		makeKey(&a.keys.globalIPv6, "State:/Network/Global/IPv6") &&
		makeKey(&a.keys.primaryService, "PrimaryService") &&
		makeKey(&a.keys.userDefinedName, "UserDefinedName") &&
		makeKey(&a.keys.proxies, "Proxies") &&
		makeKey(&a.keys.setupServicePattern, "Setup:/Network/Service/[^/]+$") &&
		makeKey(&a.keys.pacEnable, "ProxyAutoConfigEnable") &&
		makeKey(&a.keys.pacURL, "ProxyAutoConfigURLString") &&
		makeKey(&a.keys.autoDiscovery, "ProxyAutoDiscoveryEnable") &&
		makeKey(&a.keys.exceptionsList, "ExceptionsList")
	for i, prefix := range [...]string{"HTTP", "HTTPS", "SOCKS"} {
		ok = ok &&
			makeKey(&a.keys.protocols[i].enable, prefix+"Enable") &&
			makeKey(&a.keys.protocols[i].proxy, prefix+"Proxy") &&
			makeKey(&a.keys.protocols[i].port, prefix+"Port")
	}
	if !ok {
		for _, ref := range created {
			a.release(ref)
		}
		a.keys = proxyObserverKeys{}
		return fmt.Errorf("CoreFoundation: failed to allocate constant string keys")
	}
	return nil
}

func (a *proxyObserver) ensureStore() uintptr {
	if a.store == 0 {
		a.store = a.storeCreate(0, a.keys.storeName, 0, 0)
	}
	return a.store
}

func (a *proxyObserver) resetStore() {
	if a.store != 0 {
		a.release(a.store)
		a.store = 0
	}
}

func (a *proxyObserver) shouldRetryStoreError() bool {
	code := a.scError()
	return code == scStatusNoStoreSession || code == scStatusNoStoreServer
}

func (a *proxyObserver) copyStoreValue(key uintptr) uintptr {
	store := a.ensureStore()
	if store == 0 {
		return 0
	}
	val := a.storeCopy(store, key)
	if val == 0 && a.shouldRetryStoreError() {
		a.resetStore()
		if store = a.ensureStore(); store != 0 {
			val = a.storeCopy(store, key)
		}
	}
	return val
}

func (a *proxyObserver) copyStoreKeyList(pattern uintptr) uintptr {
	store := a.ensureStore()
	if store == 0 {
		return 0
	}
	list := a.storeCopyKeyList(store, pattern)
	if list == 0 && a.shouldRetryStoreError() {
		a.resetStore()
		if store = a.ensureStore(); store != 0 {
			list = a.storeCopyKeyList(store, pattern)
		}
	}
	return list
}

func (a *proxyObserver) getCached(dict, key uintptr) uintptr {
	if dict == 0 || key == 0 || a.typeID(dict) != a.dictionaryTypeID {
		return 0
	}
	return a.dictionaryGet(dict, key)
}

func (a *proxyObserver) text(value uintptr) string {
	if value == 0 || a.typeID(value) != a.stringTypeID {
		return ""
	}
	size := a.stringMaxBytes(a.stringLength(value), cfUTF8) + 1
	if size < 1 || size > 1<<20 {
		return ""
	}
	var stackBuf [256]byte
	var buf []byte
	if size <= int64(len(stackBuf)) {
		buf = stackBuf[:size]
	} else {
		buf = make([]byte, size)
	}
	if !a.stringGet(value, &buf[0], size, cfUTF8) {
		return ""
	}
	if idx := bytes.IndexByte(buf, 0); idx >= 0 {
		return string(buf[:idx])
	}
	return string(buf)
}

func (a *proxyObserver) number(value uintptr) int64 {
	if value == 0 {
		return 0
	}
	switch a.typeID(value) {
	case a.booleanTypeID:
		if a.booleanGet(value) {
			return 1
		}
	case a.numberTypeID:
		var n int64
		if a.numberGet(value, 4, &n) {
			return n
		}
	}
	return 0
}

func (a *proxyObserver) primaryServiceID() string {
	for _, key := range [2]uintptr{a.keys.globalIPv4, a.keys.globalIPv6} {
		value := a.copyStoreValue(key)
		if value == 0 {
			continue
		}
		id := a.text(a.getCached(value, a.keys.primaryService))
		a.release(value)
		if id != "" {
			return id
		}
	}
	return ""
}

func (a *proxyObserver) serviceStateByID(serviceID string) (State, bool) {
	svcKey := a.stringCreate(0, "Setup:/Network/Service/"+serviceID, cfUTF8)
	if svcKey == 0 {
		return State{}, false
	}
	svcDict := a.copyStoreValue(svcKey)
	a.release(svcKey)
	if svcDict == 0 {
		return State{}, false
	}
	name := a.text(a.getCached(svcDict, a.keys.userDefinedName))
	a.release(svcDict)
	if name == "" {
		return State{}, false
	}
	proxiesKey := a.stringCreate(0, "Setup:/Network/Service/"+serviceID+"/Proxies", cfUTF8)
	var proxiesDict uintptr
	if proxiesKey != 0 {
		proxiesDict = a.copyStoreValue(proxiesKey)
		a.release(proxiesKey)
	}
	st := a.decodeProxies(State{Supported: true, Service: name}, proxiesDict)
	if proxiesDict != 0 {
		a.release(proxiesDict)
	}
	return st, true
}

func (a *proxyObserver) current() (State, error) {
	// SystemConfiguration creates autoreleased Objective-C objects internally,
	// even though its public API uses Core Foundation ownership. The health
	// watchdog runs off the AppKit thread, with no event-loop pool to drain them.
	// A pool is thread-local, so keep this goroutine on its thread until it drains.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := a.poolPush()
	defer a.poolPop(pool)

	a.mu.Lock()
	defer a.mu.Unlock()

	st := State{Supported: true}
	if a.ensureStore() == 0 {
		return st, fmt.Errorf("SystemConfiguration: cannot open dynamic store")
	}
	serviceID := a.primaryServiceID()
	if serviceID == "" {
		return st, fmt.Errorf("%s", localize.Text("找不到默认网卡"))
	}
	if fastState, ok := a.serviceStateByID(serviceID); ok {
		return fastState, nil
	}
	cfServiceID := a.stringCreate(0, serviceID, cfUTF8)
	if cfServiceID == 0 {
		return st, fmt.Errorf("SystemConfiguration: active network service unavailable")
	}
	defer a.release(cfServiceID)
	prefs := a.preferencesCreate(0, a.keys.storeName, 0)
	if prefs == 0 {
		return st, fmt.Errorf("SystemConfiguration: cannot read network preferences")
	}
	defer a.release(prefs)
	service := a.serviceCopy(prefs, cfServiceID)
	if service == 0 {
		return st, fmt.Errorf("SystemConfiguration: active network service unavailable")
	}
	defer a.release(service)
	st.Service = a.text(a.serviceName(service))
	if st.Service == "" {
		return st, fmt.Errorf("SystemConfiguration: network service has no name")
	}
	protocol := a.protocolCopy(service, a.keys.proxies)
	if protocol == 0 {
		return st, fmt.Errorf("SystemConfiguration: proxy settings unavailable")
	}
	defer a.release(protocol)
	config := a.protocolConfig(protocol)
	return a.decodeProxies(st, config), nil
}

func (a *proxyObserver) stateForService(serviceName string) (State, bool) {
	if serviceName == "" {
		return State{}, false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := a.poolPush()
	defer a.poolPop(pool)

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.ensureStore() == 0 {
		return State{}, false
	}
	if primaryID := a.primaryServiceID(); primaryID != "" {
		if st, ok := a.serviceStateByID(primaryID); ok && st.Service == serviceName {
			return st, true
		}
	}
	keys := a.copyStoreKeyList(a.keys.setupServicePattern)
	if keys == 0 {
		return State{}, false
	}
	defer a.release(keys)
	if a.typeID(keys) != a.arrayTypeID {
		return State{}, false
	}
	for i, n := int64(0), a.arrayCount(keys); i < n; i++ {
		svcKey := a.arrayGet(keys, i)
		svcDict := a.copyStoreValue(svcKey)
		if svcDict == 0 {
			continue
		}
		name := a.text(a.getCached(svcDict, a.keys.userDefinedName))
		a.release(svcDict)
		if name != serviceName {
			continue
		}
		svcKeyStr := a.text(svcKey)
		proxiesKey := a.stringCreate(0, svcKeyStr+"/Proxies", cfUTF8)
		var proxiesDict uintptr
		if proxiesKey != 0 {
			proxiesDict = a.copyStoreValue(proxiesKey)
			a.release(proxiesKey)
		}
		st := a.decodeProxies(State{Supported: true, Service: name}, proxiesDict)
		if proxiesDict != 0 {
			a.release(proxiesDict)
		}
		return st, true
	}
	return State{}, false
}

func stateForService(serviceName string) (State, bool) {
	if serviceName == "" {
		return State{}, false
	}
	observer, err := loadProxyObserver()
	if err != nil {
		return State{}, false
	}
	return observer.stateForService(serviceName)
}

func (a *proxyObserver) decodeProxies(st State, config uintptr) State {
	st.ProtocolsKnown = true
	for i, k := range a.keys.protocols {
		st.Protocols[i] = Endpoint{
			Enabled: a.number(a.getCached(config, k.enable)) != 0,
			Server:  a.text(a.getCached(config, k.proxy)),
			Port:    int(a.number(a.getCached(config, k.port))),
		}
	}
	st.Enabled, st.Server, st.Port = st.Protocols[0].Enabled, st.Protocols[0].Server, st.Protocols[0].Port
	st.PACEnabled = a.number(a.getCached(config, a.keys.pacEnable)) != 0
	st.PAC = a.text(a.getCached(config, a.keys.pacURL))
	st.AutoDiscovery = a.number(a.getCached(config, a.keys.autoDiscovery)) != 0
	exceptions := a.getCached(config, a.keys.exceptionsList)
	if exceptions != 0 && a.typeID(exceptions) == a.arrayTypeID {
		n := a.arrayCount(exceptions)
		if n > 0 {
			domains := make([]string, 0, n)
			for i := int64(0); i < n; i++ {
				domains = append(domains, a.text(a.arrayGet(exceptions, i)))
			}
			st.Bypass = strings.Join(domains, "\n")
		}
	}
	return st
}
