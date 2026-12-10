package app

import (
	"context"
	"time"

	"gopurr/internal/clock"
)

// waitAlignedTick blocks until the next period boundary (see
// internal/clock) or ctx is done, reporting false when ctx ended the wait.
// A loop body that overruns a boundary simply waits for the following one;
// missed ticks are never caught up in a burst.
func waitAlignedTick(ctx context.Context, period time.Duration) bool {
	timer := time.NewTimer(clock.Delay(period))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
