package main

import (
	"context"
	"testing"
	"time"
)

func event(action string, merged bool, base string) PullRequestEvent {
	var e PullRequestEvent
	e.Action = action
	e.PullRequest.Merged = merged
	e.PullRequest.Base.Ref = base
	return e
}

func TestShouldRefresh(t *testing.T) {
	cases := []struct {
		name string
		ev   PullRequestEvent
		want bool
	}{
		{"merged into main", event("closed", true, "main"), true},
		{"merged into another branch", event("closed", true, "phase-1-x"), false},
		{"closed unmerged", event("closed", false, "main"), false},
		{"opened", event("opened", true, "main"), false},
		{"synchronize", event("synchronize", false, "main"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shouldRefresh(c.ev); got != c.want {
				t.Fatalf("shouldRefresh(%s) = %v, want %v", c.name, got, c.want)
			}
		})
	}
}

// A cancelled context must end sleepCtx immediately rather than blocking the
// reconnect backoff: that is what keeps `systemctl stop` prompt while the
// broker is down.
func TestSleepCtxStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if ok := sleepCtx(ctx, time.Hour); ok {
		t.Fatal("sleepCtx returned true after cancel")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("sleepCtx blocked for %v instead of returning on cancel", elapsed)
	}
}

func TestSleepCtxWaitsOutItsDuration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !sleepCtx(ctx, 10*time.Millisecond) {
		t.Fatal("sleepCtx returned false before its duration elapsed")
	}
}