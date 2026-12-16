package agentjob

import (
	"strings"
	"sync"
	"testing"
)

// TestAtomicClaim verifies the parallel-queue invariant (card pq-1): two
// concurrent workers that pick and claim never run the same job. The claim
// is atomic under the store's per-job lock — the loser of a race gets
// "claimed, not ready" and picks again, so each job is claimed exactly
// once and every worker ends up with a different job.
func TestAtomicClaim(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	// Add two ready jobs.
	for _, id := range []string{"job-a", "job-b"} {
		if _, err := store.Ingest(Spec{
			ID:     id,
			Title:  "Job " + id,
			Class:  ClassBuild,
			Driver: "sonnet",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Two workers race: each picks, then claims. A claim that loses
	// (another worker took the job first) sends the worker back to the
	// picker, exactly like the cloud lane's loop.
	var wg sync.WaitGroup
	results := make([]string, 2)
	errs := make([]error, 2)

	worker := func(idx int) {
		defer wg.Done()
		for attempt := 0; attempt < 10; attempt++ {
			j, err := store.Next()
			if err != nil {
				errs[idx] = err
				return
			}
			if j == nil {
				errs[idx] = nil // nothing left to run
				return
			}
			_, err = store.Claim(j.ID, "r1", j.RanWith, 0)
			if err == nil {
				results[idx] = j.ID
				return
			}
			if !strings.Contains(err.Error(), "not ready") {
				errs[idx] = err
				return
			}
			// Lost the race: pick again.
		}
		errs[idx] = errTooManyAttempts
	}

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go worker(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d: %v", i, err)
		}
	}

	// Both workers ran (two jobs were queued), on different jobs.
	if results[0] == "" || results[1] == "" {
		t.Fatalf("expected both workers to get a job, got %q and %q", results[0], results[1])
	}
	if results[0] == results[1] {
		t.Fatalf("both workers ran the same job %q (atomic claim failed)", results[0])
	}

	// Each job is claimed exactly once, by one worker.
	for _, id := range []string{"job-a", "job-b"} {
		j, err := store.Get(id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if j.Status != Claimed {
			t.Fatalf("job %s is %s, want claimed", id, j.Status)
		}
	}
}

var errTooManyAttempts = &testError{"worker never got a job"}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }