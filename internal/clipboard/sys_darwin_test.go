//go:build darwin && !ios

package clipboard

import (
	"context"
	"syscall"
	"testing"
	"time"
)

func processCPU() time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0
	}
	return time.Duration(usage.Utime.Nano()) + time.Duration(usage.Stime.Nano())
}

func TestDarwinWatchSleeps(t *testing.T) {
	sys := NewSystemClipboard()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sys.Watch(ctx, func() {})
	}()

	time.Sleep(400 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("Watch returned before cancel")
	default:
	}

	start := processCPU()
	time.Sleep(600 * time.Millisecond)
	used := processCPU() - start

	select {
	case <-done:
		t.Fatal("Watch returned before cancel")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Watch did not return after cancel")
	}
	if used > 200*time.Millisecond {
		t.Fatalf("clipboard watch used %s of CPU during 600ms", used)
	}
}
