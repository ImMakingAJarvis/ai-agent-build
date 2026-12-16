package agentjob

import (
	"strings"
	"testing"
)

// TestRoundLockExcludesAJobWhoseStatusWasReset is the 2026-12-13 regression.
//
// Three cloud workers ran one job at once because the only thing keeping them
// apart was the job's status field, and something put the job back to ready
// while its round was live. Claim then saw "ready" and handed the job to a
// second worker. The round lock is the fix: it lives on the kernel, not in a
// status field, so a reset cannot let a second round in.
func TestRoundLockExcludesAJobWhoseStatusWasReset(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.Ingest(Spec{ID: "job-a", Title: "Job a", Class: ClassBuild, Driver: "opus"}); err != nil {
		t.Fatal(err)
	}

	// Worker 1 claims and holds the round for the life of its round. The
	// lock must stay reachable for the whole test: os.File's GC finalizer
	// closes the fd, and a collected RoundLock drops the flock — worker 2
	// would then take the "lock" (pgq-14's db-mode claim timing exposed
	// this; the test always meant to hold it, per the comment).
	_, rl1, err := store.ClaimHeld("job-a", "cloud-1", "opus", 1)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	defer rl1.Release()
	if !store.RoundLocked("job-a") {
		t.Fatal("job-a is not reported as locked while worker 1 holds it")
	}

	// The failure that caused the incident: the job goes back to the queue
	// while worker 1 is still running it.
	st, err := store.Get("job-a")
	if err != nil {
		t.Fatal(err)
	}
	st.Status = Ready
	st.PID = 0
	if err := store.SetStatus("job-a", st.State); err != nil {
		t.Fatal(err)
	}

	// Worker 2 must be refused even though the job reads as ready.
	if _, rl, err := store.ClaimHeld("job-a", "cloud-2", "opus", 2); err == nil {
		rl.Release()
		t.Fatal("worker 2 claimed job-a while worker 1's round is still live")
	} else if got := err.Error(); !strings.Contains(got, "in flight in another round") {
		t.Fatalf("worker 2 got the wrong error: %v", err)
	}

}

// TestRoundLockReleasedMakesJobClaimableAgain checks the other half: a round
// that ends normally must not wedge its job.
func TestRoundLockReleasedMakesJobClaimableAgain(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.Ingest(Spec{ID: "job-b", Title: "Job b", Class: ClassBuild, Driver: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	_, rl, err := store.ClaimHeld("job-b", "cloud-1", "sonnet", 1)
	if err != nil {
		t.Fatal(err)
	}
	if store.RoundLocked("job-b") != true {
		t.Fatal("job-b should be locked while held")
	}
	rl.Release()
	if store.RoundLocked("job-b") {
		t.Fatal("job-b still locked after Release")
	}
	// Release is idempotent and nil-safe.
	rl.Release()
	var nilLock *RoundLock
	nilLock.Release()

	// The round lock must not wedge the job: once the round is over and the
	// job is back in the queue, the next round claims it.
	fin, err := store.Get("job-b")
	if err != nil {
		t.Fatal(err)
	}
	fin.Status = Ready
	if err := store.SetStatus("job-b", fin.State); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Claim("job-b", "cloud-2", "sonnet", 2); err != nil {
		t.Fatalf("job-b should be claimable after the round lock is released: %v", err)
	}
}
