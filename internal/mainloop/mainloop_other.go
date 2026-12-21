//go:build !darwin || !cgo || ios

package mainloop

var loopReadyCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

func lockMainThread() {}

func waitMainLoop(stopped <-chan struct{}) { <-stopped }

func setTerminateHandler(func()) {}

func cancelTerminate() {}
