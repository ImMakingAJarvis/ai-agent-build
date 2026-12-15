package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// guardTestStore is a throwaway job store.
func guardTestStore(t *testing.T) *agentjob.Store {
	t.Helper()
	st, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func newGuard(t *testing.T, st *agentjob.Store) (*workersGuard, *[]string) {
	t.Helper()
	var notified []string
	g := &workersGuard{
		store:    func() (*agentjob.Store, error) { return st, nil },
		maxSlots: func(context.Context) int { return 0 },
		notify:   func(msg string) error { notified = append(notified, msg); return nil },
		log:      slog.New(slog.NewTextHandler(testOut{t}, nil)),
	}
	return g, &notified
}

// testOut discards log output but fails the test build if it panics.
type testOut struct{ *testing.T }

func (testOut) Write(p []byte) (int, error) { return len(p), nil }

func TestGuardEnabledDefaultsOn(t *testing.T) {
	st := guardTestStore(t)
	if !guardEnabled(st) {
		t.Fatal("a missing local_workers_guard must mean on (the card's default)")
	}
	for _, tc := range []struct {
		val  string
		want bool
	}{
		{"false", false}, {"off", false}, {"0", false}, {"no", false},
		{"true", true}, {"on", true}, {"1", true}, {"", true},
		{"maybe", true}, // a typo keeps the brake on rather than disabling it
	} {
		if err := st.SetSetting(settingLocalWorkersGuard, tc.val); err != nil {
			t.Fatal(err)
		}
		if got := guardEnabled(st); got != tc.want {
			t.Fatalf("local_workers_guard=%q: enabled = %v, want %v", tc.val, got, tc.want)
		}
	}
}

// TestGuardTickNeverRaises finishes a couple of local rounds, leaves the
// setting alone, and checks the tick changes nothing when there is nothing
// to judge — the guard is a brake, and it only ever lowers.
func TestGuardTickSkipsWithoutParallelRounds(t *testing.T) {
	st := guardTestStore(t)
	if _, err := st.Ingest(agentjob.Spec{ID: "solo-1", Title: "solo", Driver: "local"}); err != nil {
		t.Fatal(err)
	}
	end := time.Now().UTC()
	if err := st.SetStatus("solo-1", agentjob.State{
		Status: agentjob.Done, RanWith: "local",
		StartedAt:  end.Add(-10 * time.Minute).Format(time.RFC3339),
		FinishedAt: end.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLocalWorkers(2, 0); err != nil {
		t.Fatal(err)
	}
	g, notified := newGuard(t, st)
	d, err := g.tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Act {
		t.Fatalf("acted on a lone round: %s", d.Reason)
	}
	n, err := st.LocalWorkers(0)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("local_workers = %d, want it untouched at 2", n)
	}
	if len(*notified) != 0 {
		t.Fatalf("notified %v without acting", *notified)
	}
}

// TestGuardTickDoesNothingAtOneWorker pins the "never raises" rule: at one
// worker the tick is a no-op whatever the numbers look like.
func TestGuardTickDoesNothingAtOneWorker(t *testing.T) {
	st := guardTestStore(t)
	if err := st.SetLocalWorkers(1, 0); err != nil {
		t.Fatal(err)
	}
	g, notified := newGuard(t, st)
	d, err := g.tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Act || d.Skipped != "already 1 worker" {
		t.Fatalf("act=%v skipped=%q", d.Act, d.Skipped)
	}
	if len(*notified) != 0 {
		t.Fatalf("notified %v at one worker", *notified)
	}
}

// TestGuardTickRespectsOff: with the setting off and two workers, the tick
// does not touch the count.
func TestGuardTickRespectsOff(t *testing.T) {
	st := guardTestStore(t)
	if err := st.SetSetting(settingLocalWorkersGuard, "off"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLocalWorkers(3, 0); err != nil {
		t.Fatal(err)
	}
	g, _ := newGuard(t, st)
	d, err := g.tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if d.Skipped != "guard off" {
		t.Fatalf("skipped = %q", d.Skipped)
	}
	n, _ := st.LocalWorkers(0)
	if n != 3 {
		t.Fatalf("local_workers = %d, want 3 (guard off)", n)
	}
}