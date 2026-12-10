// Package clock computes waits until wall-clock period boundaries. Loops
// throughout the app and the kernel process that all wait for whole
// multiples of their period wake at the same instants (every second
// boundary, every 10s boundary, each minute boundary, ...) instead of at
// whatever phase their goroutine happened to start in, so the OS coalesces
// the wakeups — within a process, and across processes — into one.
package clock

import "time"

// Delay returns the wait until the next boundary that is a multiple of
// period since the Unix epoch. A non-positive period degrades to one
// second. The result is always in (0, period].
func Delay(period time.Duration) time.Duration {
	return DelayAt(period, time.Now())
}

// DelayAt is Delay for a given instant; it exists for tests.
func DelayAt(period time.Duration, now time.Time) time.Duration {
	if period <= 0 {
		period = time.Second
	}
	rem := now.UnixNano() % int64(period)
	if rem < 0 {
		rem += int64(period)
	}
	if rem == 0 {
		return period
	}
	return period - time.Duration(rem)
}
