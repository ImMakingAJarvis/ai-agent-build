// LoopStarved is the starvation failover for loop.Step's coexistence
// gates: a driver-loop job ready longer than the threshold is claimed
// even while a local job runs or outranks the loop's queue.
package agentjob

import (
	"testing"
	"time"
)

func TestLoopStarved(t *testing.T) {
	old := time.Now().UTC().Add(-2 * time.Hour)
	// Only an old local job: the failover is about the loop's queue.
	s := outrankStore(t,
		Spec{ID: "local", Title: "local", Driver: DriverLocal, Class: ClassFix, CreatedAt: old},
	)
	if s.LoopStarved(15 * time.Minute) {
		t.Fatal("an old local job must not starve the loop runtime")
	}
	// An old ready loop job: starved at 15m, not at 3h.
	s = outrankStore(t,
		Spec{ID: "old-loop", Title: "old-loop", Driver: DriverLoop, Class: ClassBuild, CreatedAt: old},
	)
	if !s.LoopStarved(15 * time.Minute) {
		t.Fatal("a loop job ready for 2h must starve at a 15m threshold")
	}
	if s.LoopStarved(3 * time.Hour) {
		t.Fatal("a 2h-old loop job must not starve at a 3h threshold")
	}
	if s.LoopStarved(0) {
		t.Fatal("a non-positive threshold disables the failover")
	}
	// A fresh loop job only: not starved.
	s = outrankStore(t,
		Spec{ID: "fresh-loop", Title: "fresh-loop", Driver: DriverLoop, Class: ClassBuild},
	)
	if s.LoopStarved(15 * time.Minute) {
		t.Fatal("a fresh loop job must not starve")
	}
}

func TestLoopStarvedIgnoresSettledAndBlocked(t *testing.T) {
	old := time.Now().UTC().Add(-2 * time.Hour)
	s := outrankStore(t,
		// Dependencies not done: not claimable, not a starvation signal.
		Spec{ID: "dep", Title: "dep", Driver: DriverLoop, Class: ClassBuild, CreatedAt: old, DependsOn: []string{"gone"}},
		Spec{ID: "parked", Title: "parked", Driver: DriverLoop, Class: ClassBuild, CreatedAt: old},
	)
	if err := s.SetStatus("parked", State{Status: Parked}); err != nil {
		t.Fatalf("set parked: %v", err)
	}
	if s.LoopStarved(15 * time.Minute) {
		t.Fatal("a parked job, or one whose dep is not done, must not count")
	}
}
