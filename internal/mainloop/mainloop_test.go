package mainloop

import "testing"

func TestTerminateHandlerControlsAreSafeWithoutLoop(t *testing.T) {
	SetTerminateHandler(func() {})
	CancelTerminate()
	SetTerminateHandler(nil)
}
