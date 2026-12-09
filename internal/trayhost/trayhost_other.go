//go:build !darwin || !cgo || ios

package trayhost

var loopReadyCh = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

func lockMainThread() {}

func waitMainLoop(stopped <-chan struct{}) { <-stopped }

func (h *Host) install() error { return ErrUnsupported }

func (h *Host) showMenu(string) {}

func (h *Host) remove() {}
