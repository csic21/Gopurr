// Package hotkeys implements shortcuts.Backend with operating-system global
// hotkeys. The macOS implementation registers Carbon hotkeys on the backend
// process's main event loop (see internal/mainloop), so bindings keep working
// while the window is closed or released in lightweight mode. Other platforms
// return errors and the caller leaves bindings unregistered.
package hotkeys

import (
	"errors"
	"strconv"
	"strings"
	"sync"

	"gopurr/internal/shortcuts"
)

var errUnsupported = errors.New("global hotkeys are unsupported on this platform")

// carbonModifiers maps normalized modifier names to Carbon modifier bits.
var carbonModifiers = map[string]uint32{
	"Super": 256,  // cmdKey
	"Shift": 512,  // shiftKey
	"Alt":   2048, // optionKey
	"Ctrl":  4096, // controlKey
}

// carbonKeycodes maps the final key names accepted by shortcuts.Normalize to
// Carbon virtual key codes.
var carbonKeycodes = map[string]uint32{
	"A": 0, "B": 11, "C": 8, "D": 2, "E": 14, "F": 3, "G": 5, "H": 4,
	"I": 34, "J": 38, "K": 40, "L": 37, "M": 46, "N": 45, "O": 31,
	"P": 35, "Q": 12, "R": 15, "S": 1, "T": 17, "U": 32, "V": 9,
	"W": 13, "X": 7, "Y": 16, "Z": 6,
	"0": 29, "1": 18, "2": 19, "3": 20, "4": 21, "5": 23, "6": 22,
	"7": 26, "8": 28, "9": 25,
	"Space": 49,
	"F1":    122, "F2": 120, "F3": 99, "F4": 118, "F5": 96, "F6": 97,
	"F7": 98, "F8": 100, "F9": 101, "F10": 109, "F11": 103, "F12": 111,
}

type registration struct {
	id uint32
	fn func()
}

type backend struct {
	mu    sync.Mutex
	seq   uint32
	byID  map[uint32]*registration
	byKey map[string]*registration
}

// New returns the platform global-hotkey backend.
func New() shortcuts.Backend { return newBackend() }

// parseKey converts a normalized binding such as "Super+Shift+P" to a Carbon
// key code and modifier mask.
func parseKey(key string) (keycode, modifiers uint32, err error) {
	parts := strings.Split(key, "+")
	if len(parts) < 2 {
		return 0, 0, errors.New("hotkey needs a modifier and a key")
	}
	for _, part := range parts[:len(parts)-1] {
		bits, ok := carbonModifiers[strings.TrimSpace(part)]
		if !ok {
			return 0, 0, errors.New("unknown hotkey modifier: " + part)
		}
		modifiers |= bits
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	code, ok := carbonKeycodes[last]
	if !ok {
		if n, convErr := strconv.Atoi(last); convErr == nil && n >= 1 && n <= 12 {
			code, ok = carbonKeycodes["F"+strconv.Itoa(n)]
		}
	}
	if !ok {
		return 0, 0, errors.New("unknown hotkey key: " + last)
	}
	return code, modifiers, nil
}

// dispatch invokes the callback registered for a native hotkey id.
func (b *backend) dispatch(id uint32) {
	b.mu.Lock()
	reg := b.byID[id]
	b.mu.Unlock()
	if reg != nil && reg.fn != nil {
		reg.fn()
	}
}
