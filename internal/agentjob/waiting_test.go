package agentjob

import (
	"testing"
	"time"
)

// TestListReadyLoopOrderAndLimit checks the card ELR-125 contract: the
// ready DriverLoop jobs come back in NextLoop order (priority, then
// creation, then id) and the list stops at limit.
func TestListReadyLoopOrderAndLimit(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	mustIngest := func(id, title string, pr int) {
		t.Helper()
		if _, err := s.Ingest(Spec{ID: id, Title: title, Driver: DriverLoop, Class: "build", Priority: pr}); err != nil {
			t.Fatalf("Ingest %s: %v", id, err)
		}
	}
	// Creation order deliberately differs from priority order.
	mustIngest("low", "low", 10)
	mustIngest("high", "high", 90)
	mustIngest("mid", "mid", 50)
	mustIngest("mid-b", "mid-b", 50) // same priority as mid: created after, so after
	// Not a loop driver: the picker never runs it.
	if _, err := s.Ingest(Spec{ID: "api", Title: "api", Driver: "api", Priority: 100}); err != nil {
		t.Fatalf("Ingest api: %v", err)
	}
	// Ready but parked behind an unfinished dependency.
	mustIngest("blocker", "blocker", 999)
	if _, err := s.Ingest(Spec{ID: "dep", Title: "dep", Driver: DriverLoop, DependsOn: []string{"blocker"}, Priority: 95}); err != nil {
		t.Fatalf("Ingest dep: %v", err)
	}

	got := s.ListReadyLoop(10)
	want := []string{"blocker", "high", "mid", "mid-b", "low"}
	if len(got) != len(want) {
		t.Fatalf("len = %d (%v), want %d (%v)", len(got), jobIDs(got), len(want), want)
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("order = %v, want %v", jobIDs(got), want)
		}
	}
	// The limit cuts the list, it does not change the order.
	two := s.ListReadyLoop(2)
	if len(two) != 2 || two[0].ID != "blocker" || two[1].ID != "high" {
		t.Fatalf("limit 2 = %v, want [blocker high]", jobIDs(two))
	}
	if got := s.ListReadyLoop(0); got != nil {
		t.Fatalf("limit 0 = %v, want nil", jobIDs(got))
	}
	// NextLoop must agree with the first element.
	first, err := s.NextLoop()
	if err != nil {
		t.Fatalf("NextLoop: %v", err)
	}
	if first.ID != got[0].ID {
		t.Fatalf("NextLoop = %s, ListReadyLoop[0] = %s", first.ID, got[0].ID)
	}
}

// TestWaitingJobsListsWaitingOnly checks WaitingJobs (card ELR-125): the
// waiting jobs only, in List() order, with the wait fields on State.
func TestWaitingJobsListsWaitingOnly(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, id := range []string{"w1", "w2", "r1"} {
		if _, err := s.Ingest(Spec{ID: id, Title: id, Driver: DriverLoop}); err != nil {
			t.Fatalf("Ingest %s: %v", id, err)
		}
	}
	since := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for i, reason := range []string{WaitOperation, WaitModel} {
		id := []string{"w1", "w2"}[i]
		st, err := s.Get(id)
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		st.Status = Waiting
		st.WaitReason = reason
		st.WaitingSince = since
		st.Snapshot = &SnapshotRef{File: "snap-" + id + ".md", Tokens: 1234, Bytes: 5678, Tier: "full"}
		if err := s.SetStatus(id, st.State); err != nil {
			t.Fatalf("SetStatus %s: %v", id, err)
		}
	}
	got := s.WaitingJobs()
	if len(got) != 2 {
		t.Fatalf("len = %d (%v), want 2", len(got), jobIDs(got))
	}
	if got[0].ID != "w1" || got[1].ID != "w2" {
		t.Fatalf("order = %v, want [w1 w2]", jobIDs(got))
	}
	if got[0].WaitReason != WaitOperation || got[0].WaitingSince != since {
		t.Fatalf("w1 state = %+v, want reason operation since %s", got[0].State, since)
	}
	if got[1].Snapshot == nil || got[1].Snapshot.File != "snap-w2.md" || got[1].Snapshot.Tokens != 1234 {
		t.Fatalf("w2 snapshot = %+v, want snap-w2.md 1234", got[1].Snapshot)
	}
}
