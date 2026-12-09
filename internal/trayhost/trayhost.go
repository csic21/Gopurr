// Package trayhost lets the desktop backend own the menu-bar status item
// while no frontend window process exists (lightweight mode). On macOS the
// status item and its event loop run on the backend process's main OS thread;
// other platforms report ErrUnsupported and the caller keeps the previous
// frontend-owned tray behavior.
package trayhost

import "errors"

var ErrUnsupported = errors.New("backend tray is unsupported on this platform")

// Host is a backend-owned status item. The zero value is not usable; obtain
// one from Start.
type Host struct {
	iconPath string
	onAction func(string)
}

// LockMainThread pins the calling goroutine to the OS main thread. It must be
// the first thing the backend's main goroutine does on macOS so the AppKit
// run loop can later occupy that thread.
func LockMainThread() { lockMainThread() }

// LoopReady is closed once WaitMainLoop has initialized the native loop and
// is about to run it. Work that must be dispatched to the loop (tray
// installation, hotkey registration) should wait for it.
func LoopReady() <-chan struct{} { return loopReadyCh }

// WaitMainLoop blocks the main goroutine in the native event loop until
// stopped closes. On platforms without a loop it simply waits on the channel.
func WaitMainLoop(stopped <-chan struct{}) { waitMainLoop(stopped) }

// Start installs the status item with the given template icon. onAction
// receives "show", "menu", or a tray menu command identifier.
func Start(iconPath string, onAction func(string)) (*Host, error) {
	h := &Host{iconPath: iconPath, onAction: onAction}
	if err := h.install(); err != nil {
		return nil, err
	}
	return h, nil
}

// ShowMenu presents a menu built from the JSON tray item list produced by the
// desktop model (NativeTrayItem entries).
func (h *Host) ShowMenu(itemsJSON string) {
	if h != nil {
		h.showMenu(itemsJSON)
	}
}

// Stop removes the status item. It is safe to call more than once.
func (h *Host) Stop() {
	if h != nil {
		h.remove()
	}
}
