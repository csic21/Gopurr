//go:build darwin && cgo && !ios

package hotkeys

import "testing"

func TestBackendRegisterAndDispatch(t *testing.T) {
	b, ok := New().(*backend)
	if !ok {
		t.Fatal("New() did not return the darwin backend")
	}
	called := make(chan struct{}, 1)
	if err := b.Register("Ctrl+Alt+P", func() { called <- struct{}{} }); err != nil {
		// A bare test process may have no usable Carbon event target; the
		// dispatch path below is still covered by TestDispatch on all
		// platforms, and live registration is exercised by the backend.
		t.Skipf("registration unavailable in test environment: %v", err)
	}
	reg := b.byKey["Ctrl+Alt+P"]
	if reg == nil {
		t.Fatal("registration not recorded")
	}
	defer b.Unregister("Ctrl+Alt+P")
	simulatePress(reg.id)
	select {
	case <-called:
	default:
		t.Fatal("simulated press did not dispatch to the callback")
	}
}
