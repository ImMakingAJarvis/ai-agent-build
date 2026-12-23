package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// planningWorld is a controller with the brain down inside a window and a
// planner marker of the given age (negative = no marker).
func planningWorld(t *testing.T, age time.Duration) (*windowController, *fakeSwap, string) {
	t.Helper()
	hold := filepath.Join(t.TempDir(), "planning-hold")
	t.Setenv("PLANNING_HOLD_FILE", hold)
	if age >= 0 {
		if err := os.WriteFile(hold, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(hold, at, at); err != nil {
			t.Fatal(err)
		}
	}
	swap := &fakeSwap{}
	wc := newTestWindowController(t, swap, &world{}, nil)
	wc.brainUp = func(context.Context) bool { return !swap.open }
	return wc, swap, hold
}

func TestPlanningWindowOpensHoldsAndCloses(t *testing.T) {
	wc, swap, _ := planningWorld(t, 0)
	ctx := context.Background()
	if err := wc.AcquireForPlanning(ctx, "night", 120); err != nil {
		t.Fatal(err)
	}
	if !swap.open || swap.planningMaintain != 150*time.Minute {
		t.Fatalf("open=%v maintain=%v, want open with 150m", swap.open, swap.planningMaintain)
	}
	wc.tick(ctx) // nothing is queued: the capability policy would close it
	if swap.closeCalls != 0 {
		t.Fatal("a live planner's window was closed by the tick")
	}
	if err := wc.ReleaseFromPlanning(ctx, "done"); err != nil || swap.open {
		t.Fatalf("release: err=%v open=%v", err, swap.open)
	}
}

func TestPlanningWindowClosesWhenThePlannerDies(t *testing.T) {
	wc, swap, hold := planningWorld(t, 0)
	ctx := context.Background()
	if err := wc.AcquireForPlanning(ctx, "night", 120); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Minute)
	if err := os.Chtimes(hold, old, old); err != nil {
		t.Fatal(err)
	}
	wc.tick(ctx)
	if swap.open || !strings.Contains(swap.lastClose, "stopped responding") {
		t.Fatalf("open=%v lastClose=%q", swap.open, swap.lastClose)
	}
}

func TestPlanningWindowClosesAtItsLimit(t *testing.T) {
	wc, swap, hold := planningWorld(t, 0)
	ctx := context.Background()
	if err := wc.AcquireForPlanning(ctx, "night", 60); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(61 * time.Minute)
	wc.now = func() time.Time { return later }
	if err := os.Chtimes(hold, later, later); err != nil {
		t.Fatal(err)
	}
	wc.tick(ctx)
	if swap.open || !strings.Contains(swap.lastClose, "time limit") {
		t.Fatalf("open=%v lastClose=%q", swap.open, swap.lastClose)
	}
}

func TestPlanningIsRefused(t *testing.T) {
	ctx := context.Background()
	t.Run("running round", func(t *testing.T) {
		wc, swap, _ := planningWorld(t, 0)
		wc.localRounds = func() []string { return []string{"job-1"} }
		if err := wc.AcquireForPlanning(ctx, "x", 60); err == nil || swap.open {
			t.Fatalf("err=%v open=%v", err, swap.open)
		}
	})
	t.Run("another window", func(t *testing.T) {
		wc, swap, _ := planningWorld(t, 0)
		swap.open, swap.forCaps = true, []string{"game"}
		if err := wc.AcquireForPlanning(ctx, "x", 60); err == nil {
			t.Fatal("planning took a game's window")
		}
		if err := wc.ReleaseFromPlanning(ctx, "x"); err != nil || !swap.open {
			t.Fatalf("planning closed a game's window (err=%v)", err)
		}
	})
	t.Run("stale marker", func(t *testing.T) {
		wc, swap, _ := planningWorld(t, -1)
		if err := wc.AcquireForPlanning(ctx, "x", 60); err == nil || swap.open {
			t.Fatalf("err=%v open=%v", err, swap.open)
		}
	})
}

func TestVoiceAndGameTakeThePlanningWindow(t *testing.T) {
	ctx := context.Background()
	wc, swap, _ := planningWorld(t, 0)
	if err := wc.AcquireForPlanning(ctx, "night", 60); err != nil {
		t.Fatal(err)
	}
	if err := wc.AcquireForVoice(ctx, "call", "nathan", 60); err != nil || !forContainsVoice(swap.forCaps) {
		t.Fatalf("voice: err=%v for=%v", err, swap.forCaps)
	}
	wc, swap, _ = planningWorld(t, 0)
	if err := wc.AcquireForPlanning(ctx, "night", 60); err != nil {
		t.Fatal(err)
	}
	if err := wc.AcquireForGame(ctx, "game", "nathan"); err != nil || !forContainsGame(swap.forCaps) {
		t.Fatalf("game: err=%v for=%v", err, swap.forCaps)
	}
}
