package clock

import (
	"testing"
	"time"
)

func TestDelayAtBoundaries(t *testing.T) {
	at := func(sec, nsec int64) time.Time { return time.Unix(sec, nsec) }
	cases := []struct {
		period time.Duration
		now    time.Time
		want   time.Duration
	}{
		// Exactly on a boundary waits a full period, never zero (a zero
		// wait would spin at the boundary).
		{time.Second, at(100, 0), time.Second},
		{10 * time.Second, at(100, 0), 10 * time.Second},
		// Mid-period waits the remainder.
		{time.Second, at(100, 250_000_000), 750 * time.Millisecond},
		{10 * time.Second, at(97, 0), 3 * time.Second},
		{2 * time.Second, at(101, 500_000_000), 500 * time.Millisecond},
		// Sub-second periods align too (tests drive some loops at 10ms).
		{10 * time.Millisecond, at(100, 3_000_000), 7 * time.Millisecond},
		// Non-positive periods degrade to one second.
		{0, at(100, 250_000_000), 750 * time.Millisecond},
		{-time.Second, at(100, 0), time.Second},
	}
	for _, tc := range cases {
		if got := DelayAt(tc.period, tc.now); got != tc.want {
			t.Fatalf("DelayAt(%v, %v) = %v, want %v", tc.period, tc.now, got, tc.want)
		}
	}
}

func TestDelayStaysWithinPeriod(t *testing.T) {
	for _, period := range []time.Duration{time.Second, 2 * time.Second, 10 * time.Second, time.Minute} {
		for i := 0; i < 50; i++ {
			if d := Delay(period); d <= 0 || d > period {
				t.Fatalf("Delay(%v) = %v, outside (0, period]", period, d)
			}
		}
	}
}
