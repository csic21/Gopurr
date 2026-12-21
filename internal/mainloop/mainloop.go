// Package mainloop runs the desktop backend's native main-thread event
// loop. On macOS the loop lives on the backend process's main OS thread and
// services the Carbon global-hotkey registration dispatched to the main
// queue; the menu-bar status item itself is owned by the frontend process
// for the backend's whole lifetime, so this loop never presents UI.
//
// The frontend process is the only tray owner. An earlier design handed
// the status item to an NSApplication running inside the non-bundle Go
// backend binary while the frontend exited in lightweight mode; that
// second, fake application identity made the item intermittently vanish
// and slowed reattach, so the handover was removed (0.6.112).
package mainloop

// LockMainThread pins the calling goroutine to the OS main thread. It must
// be the first thing the backend's main goroutine does on macOS so the
// AppKit run loop can later occupy that thread.
func LockMainThread() { lockMainThread() }

// LoopReady is closed once WaitMainLoop has initialized the native loop and
// is about to run it. Work that must be dispatched to the loop (hotkey
// registration) should wait for it.
func LoopReady() <-chan struct{} { return loopReadyCh }

// WaitMainLoop blocks the main goroutine in the native event loop until
// stopped closes. On platforms without a loop it simply waits on the
// channel.
func WaitMainLoop(stopped <-chan struct{}) { waitMainLoop(stopped) }

// SetTerminateHandler registers a callback invoked asynchronously when the
// platform asks the backend process to terminate (for example macOS logout,
// restart or shutdown). Passing nil clears the handler.
func SetTerminateHandler(fn func()) { setTerminateHandler(fn) }

// CancelTerminate declines an in-flight platform termination request after
// graceful shutdown failed or was canceled (for example when restoring the
// system proxy fails).
func CancelTerminate() { cancelTerminate() }
