//go:build darwin && cgo && !ios

package mainloop

import (
	"testing"
	"time"
)

func TestDarwinTerminateCallbackDispatch(t *testing.T) {
	t.Cleanup(func() { SetTerminateHandler(nil) })

	SetTerminateHandler(nil)
	if got := gopurrUIShouldTerminateC(); got != 0 {
		t.Fatalf("expected 0 with nil terminate handler, got %d", got)
	}

	called := make(chan struct{}, 1)
	SetTerminateHandler(func() {
		called <- struct{}{}
	})
	if got := gopurrUIShouldTerminateC(); got != 1 {
		t.Fatalf("expected 1 with registered terminate handler, got %d", got)
	}
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("terminate handler was not invoked asynchronously")
	}
}
