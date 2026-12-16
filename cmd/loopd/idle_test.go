package main

import (
	"testing"
	"time"
)

// TestIdleSleepIsBounded: the scheduler's sleep after a step that ran
// nothing stays small however long jobs have sat ready. The measure is a
// running total, so sleeping it doubled every wait: 100, 200, 400, 800,
// 1600 seconds (2026-12-16).
func TestIdleSleepIsBounded(t *testing.T) {
	for _, c := range []struct{ idle, want time.Duration }{
		{0, pollFloor},
		{time.Second, time.Second},
		{27 * time.Minute, pollCeil},
	} {
		if got := idleSleep(c.idle); got != c.want {
			t.Errorf("idleSleep(%s) = %s, want %s", c.idle, got, c.want)
		}
	}
	if pollCeil > 30*time.Second {
		t.Errorf("pollCeil = %s, longer than the claim poll", pollCeil)
	}
}
