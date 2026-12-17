package agentjob

import (
	"errors"
	"testing"
)

func TestIdleLoopClaimHoldsNoLane(t *testing.T) {
	idle := Job{State: State{Status: Claimed, RanWith: DriverLoop}}
	ticking := Job{State: State{Status: Running, RanWith: DriverLoop}}
	local := Job{State: State{Status: Claimed, RanWith: "local"}}
	if holdsBrain(idle) {
		t.Error("a claimed loop job is waiting; it must not count")
	}
	if !holdsBrain(ticking) || !holdsBrain(local) {
		t.Error("working jobs must count")
	}
}

func TestResolve(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "j1", Driver: DriverLoop})
	if _, err := s.ClaimLoop("j1", "r1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve("j1", ResolvePark, Ready); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale status: got %v, want ErrChanged", err)
	}
	for _, step := range []struct{ action, from, want string }{
		{ResolvePark, Claimed, Parked},
		{ResolveRequeue, Parked, Ready},
		{ResolveCancel, Ready, Skipped},
	} {
		if err := s.Resolve("j1", step.action, step.from); err != nil {
			t.Fatalf("%s: %v", step.action, err)
		}
		j, err := s.Get("j1")
		if err != nil || j.Status != step.want {
			t.Fatalf("%s: status %q (%v), want %q", step.action, j.Status, err, step.want)
		}
	}
	if err := s.Resolve("j1", ResolveRequeue, Skipped); err == nil {
		t.Fatal("a finished job must not be resolvable")
	}
}

func TestKillReviveAndInvestigate(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "j1", Title: "one"})
	if err := s.Resolve("j1", ResolveCancel, Ready); err != nil {
		t.Fatal(err)
	}
	if err := s.Resolve("j1", ResolveRevive, Skipped); err != nil {
		t.Fatal(err)
	}
	if j, _ := s.Get("j1"); j.Status != Ready {
		t.Fatalf("revived job is %q", j.Status)
	}
	if err := s.Resolve("j1", ResolveRevive, Ready); err == nil {
		t.Fatal("revived a job that was not dead")
	}
	helper, err := s.Investigate("j1")
	if err != nil {
		t.Fatal(err)
	}
	if h, err := s.Get(helper); err != nil || h.Status != Ready {
		t.Fatalf("helper: %q %v", h.Status, err)
	}
	if _, err := s.Investigate("j1"); err == nil {
		t.Fatal("second investigation of the same job")
	}
	if _, err := s.Investigate(helper); err == nil {
		t.Fatal("investigated an investigation")
	}
}
