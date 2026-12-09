//go:build darwin && cgo && !ios

package hotkeys

/*
#cgo darwin LDFLAGS: -framework Carbon -framework Foundation
#cgo darwin CFLAGS: -fobjc-arc

#include <stdint.h>

int gopurrHotkeyRegisterSync(uint32_t keycode, uint32_t modifiers, uint32_t id);
int gopurrHotkeyUnregisterSync(uint32_t id);
void gopurrHotkeySimulate(uint32_t id);
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"
)

var (
	exportMu sync.Mutex
	exported *backend
)

//export gopurrHotkeyPressedC
func gopurrHotkeyPressedC(id C.uint32_t) {
	exportMu.Lock()
	b := exported
	exportMu.Unlock()
	if b != nil {
		b.dispatch(uint32(id))
	}
}

func newBackend() *backend {
	b := &backend{byID: map[uint32]*registration{}, byKey: map[string]*registration{}}
	exportMu.Lock()
	exported = b
	exportMu.Unlock()
	return b
}

func (b *backend) Register(key string, fn func()) error {
	keycode, modifiers, err := parseKey(key)
	if err != nil {
		return err
	}
	b.mu.Lock()
	if _, exists := b.byKey[key]; exists {
		b.mu.Unlock()
		return fmt.Errorf("hotkey %s already registered", key)
	}
	b.seq++
	id := b.seq
	b.mu.Unlock()
	if C.gopurrHotkeyRegisterSync(C.uint32_t(keycode), C.uint32_t(modifiers), C.uint32_t(id)) != 1 {
		return errors.New("hotkey is unavailable or already in use")
	}
	reg := &registration{id: id, fn: fn}
	b.mu.Lock()
	b.byID[id] = reg
	b.byKey[key] = reg
	b.mu.Unlock()
	return nil
}

// simulatePress feeds a native hotkey id through the same callback entry the
// Carbon handler uses.
func simulatePress(id uint32) { C.gopurrHotkeySimulate(C.uint32_t(id)) }

func (b *backend) Unregister(key string) {
	b.mu.Lock()
	reg := b.byKey[key]
	if reg != nil {
		delete(b.byKey, key)
		delete(b.byID, reg.id)
	}
	b.mu.Unlock()
	if reg != nil {
		C.gopurrHotkeyUnregisterSync(C.uint32_t(reg.id))
	}
}
