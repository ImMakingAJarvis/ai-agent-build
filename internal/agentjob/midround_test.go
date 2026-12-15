package agentjob

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// runUntilGo starts job "a" on a round that keeps running until the test
// creates the returned go-file, waits until the job is running, and
// returns a channel with the round's result.
func runUntilGo(t *testing.T, s *Store) (string, <-chan Job) {
	t.Helper()
	goFile := filepath.Join(t.TempDir(), "go")
	r := runner(t, s, `while [ ! -f `+goFile+` ]; do sleep 0.05; done`)
	done := make(chan Job, 1)
	go func() {
		j, _ := r.Run(context.Background(), "a", "r1", "local", "")
		done <- j
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got, _ := s.Get("a"); got.Status == Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job never reached running")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return goFile, done
}

// resetToReady is the 2026-12-13 failure: something puts a live round's
// job back in the queue.
func resetToReady(t *testing.T, s *Store, mutate func(*State)) {
	t.Helper()
	got, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	st := got.State
	st.Status = Ready
	if mutate != nil {
		mutate(&st)
	}
	if err := s.SetStatus("a", st); err != nil {
		t.Fatal(err)
	}
}

// TestMidRoundResetIsSettledNotRerun is the second half of the 2026-12-13
// incident: when worker 1's 18-minute opus round ended, its job read ready
// (reset mid-round), the finish took that for a !restart, left it queued,
// and worker 1 ran it again. A reset without this round's restart signal
// must settle the round's real outcome — and while the round is live, a
// second round must not be able to start on the job at all.
func TestMidRoundResetIsSettledNotRerun(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do a"})
	goFile, done := runUntilGo(t, s)

	resetToReady(t, s, nil)

	// The job reads ready, but its round is live: a second round is refused.
	r2 := runner(t, s, `exit 0`)
	if _, err := r2.Run(context.Background(), "a", "r2", "local", ""); err == nil {
		t.Fatal("a second round started on a job whose round is still live")
	}

	_ = os.WriteFile(goFile, nil, 0o644)
	j := <-done
	if j.Status != Done {
		t.Fatalf("round ended: want done, got %s (a mid-round reset was taken for a restart)", j.Status)
	}
	if got, _ := s.Get("a"); got.Status != Done {
		t.Fatalf("stored: want done, got %s — the job would run again", got.Status)
	}
}

// TestSelfRequeueKeepsJobReady: the round handing its own job to another
// driver (brain-guard-hook.sh) is honoured.
func TestSelfRequeueKeepsJobReady(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do a"})
	goFile, done := runUntilGo(t, s)

	if err := s.MarkSelfRequeue("a"); err != nil {
		t.Fatal(err)
	}
	resetToReady(t, s, nil)
	_ = os.WriteFile(goFile, nil, 0o644)
	if j := <-done; j.Status != Ready {
		t.Fatalf("self-requeued round: want ready, got %s", j.Status)
	}
	// The marker is consumed with the round.
	if s.takeSelfRequeue("a") {
		t.Fatal("self-requeue marker outlived its round")
	}
}

// TestYieldWokenBeforeFinishStaysReady: a round that yielded and was woken
// (results in) before the runner settled it resumes — it is not done.
func TestYieldWokenBeforeFinishStaysReady(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do a"})
	goFile, done := runUntilGo(t, s)

	// Yield stamps WaitingSince during the round; RFC3339 has second
	// precision, so step past the round's StartedAt second.
	time.Sleep(1100 * time.Millisecond)
	resetToReady(t, s, func(st *State) {
		st.WaitingSince = time.Now().UTC().Format(time.RFC3339)
	})
	_ = os.WriteFile(goFile, nil, 0o644)
	if j := <-done; j.Status != Ready {
		t.Fatalf("woken yield: want ready, got %s", j.Status)
	}
}

// runUntilGoCounted is runUntilGo with an OnEnd hook on the round's runner:
// it returns the go-file, the done channel and a counter of OnEnd calls.
func runUntilGoCounted(t *testing.T, s *Store) (string, <-chan Job, *int) {
	t.Helper()
	goFile := filepath.Join(t.TempDir(), "go")
	r := runner(t, s, `while [ ! -f `+goFile+` ]; do sleep 0.05; done`)
	n := new(int)
	r.OnEnd = func(Job, string) { *n++ }
	done := make(chan Job, 1)
	go func() {
		j, _ := r.Run(context.Background(), "a", "r1", "local", "")
		done <- j
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got, _ := s.Get("a"); got.Status == Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job never reached running")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return goFile, done, n
}

// TestOwnRoundFinishCLIReportsAtSettle is the 2026-12-15 pgq-25 regression:
// the round runs `jarvis-jobs finish <own-id> 1` mid-round (the round prompt
// tells it to record the result). The CLI writes the failed state but must
// NOT fire the end-of-round effects — errq filed a fix job for a job that
// was still in its own round. The runner's settle at process exit reports
// once, with the authoritative state.
func TestOwnRoundFinishCLIReportsAtSettle(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_JOB_ID", "a")
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do a"})
	goFile, done, ends := runUntilGoCounted(t, s)

	rf := runner(t, s, `exit 0`)
	// finish returns the run error to its caller (the CLI prints it); the
	// state write is what matters here.
	if _, err := rf.Finish("a", 1, ""); err == nil || err.Error() != "agent exited with status 1" {
		t.Fatalf("finish err: want the exit-status error, got %v", err)
	}
	if *ends != 0 {
		t.Fatal("own-round finish CLI fired the end-of-round effects")
	}
	if got, _ := s.Get("a"); got.Status != Failed {
		t.Fatalf("stored after CLI finish: want failed, got %s", got.Status)
	}

	_ = os.WriteFile(goFile, nil, 0o644)
	j := <-done
	if j.Status != Failed {
		t.Fatalf("round ended: want failed, got %s", j.Status)
	}
	if *ends != 1 {
		t.Fatalf("end-of-round effects: want 1 (the settle), got %d", *ends)
	}
	if got, _ := s.Get("a"); got.Status != Failed || got.Error == "" {
		t.Fatalf("stored: want failed with an error, got %q %q", got.Status, got.Error)
	}
}

// TestOwnRoundFinishThenRequeueFilesNoReport: the gated-round pattern —
// record the outcome, then hand the job back to the queue. Nothing is
// reported: the job is ready again, not failed.
func TestOwnRoundFinishThenRequeueFilesNoReport(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_JOB_ID", "a")
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do a"})
	goFile, done, ends := runUntilGoCounted(t, s)

	rf := runner(t, s, `exit 0`)
	if _, err := rf.Finish("a", 1, ""); err == nil {
		t.Fatal("finish should return the exit-status error")
	}
	// What `jarvis-jobs requeue` does from inside the round: mark the
	// self-requeue and put the job back.
	if err := s.MarkSelfRequeue("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("a", State{Status: Ready}); err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(goFile, nil, 0o644)
	j := <-done
	if j.Status != Ready {
		t.Fatalf("round ended: want ready, got %s", j.Status)
	}
	if *ends != 0 {
		t.Fatalf("end-of-round effects: want 0 (job handed back), got %d", *ends)
	}
	if got, _ := s.Get("a"); got.Status != Ready {
		t.Fatalf("stored: want ready, got %s", got.Status)
	}
}

// TestOtherRoundFinishStillReports: the CLI's end-of-round effects are
// suppressed ONLY for the job's own live round. A finish for another job
// (post-reboot recovery, an operator) still reports immediately — otherwise
// a genuinely failed round would never reach errq.
func TestOtherRoundFinishStillReports(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do a"})
	if err := s.SetStatus("a", State{Status: Running}); err != nil {
		t.Fatal(err)
	}
	n := 0
	rf := runner(t, s, `exit 0`)
	rf.OnEnd = func(Job, string) { n++ }
	// No round lock held and JARVIS_JOB_ID unset: not an own round.
	if _, err := rf.Finish("a", 1, ""); err == nil {
		t.Fatal("finish should return the exit-status error")
	}
	if n != 1 {
		t.Fatalf("end-of-round effects: want 1, got %d", n)
	}
}

// TestYieldedSince covers the time comparison and its fail-closed cases.
func TestYieldedSince(t *testing.T) {
	cases := []struct {
		w, s string
		want bool
	}{
		{"2026-12-13T16:10:00Z", "2026-12-13T16:00:00Z", true},
		{"2026-12-13T16:00:00Z", "2026-12-13T16:00:00Z", true},
		{"2026-12-13T15:00:00Z", "2026-12-13T16:00:00Z", false}, // an older round's yield
		{"", "2026-12-13T16:00:00Z", false},
		{"2026-12-13T16:10:00Z", "", false},
	}
	for _, c := range cases {
		if got := yieldedSince(c.w, c.s); got != c.want {
			t.Errorf("yieldedSince(%q, %q) = %v, want %v", c.w, c.s, got, c.want)
		}
	}
}
