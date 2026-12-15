// run_settle_test.go — the finish path's database settle write
// (card jobs-spool-cmd): the round's last write retries a dead database
// for the retry window, then spools the full record; a hard error is
// returned, never spooled.
package agentjob

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func settleStoreIn(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := s.SetMode(ModeDB); err != nil {
		t.Fatalf("set mode: %v", err)
	}
	if _, err := s.Ingest(Spec{ID: "settle1", Title: "settle test"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := s.SetStatus("settle1", State{Status: Done}); err != nil {
		t.Fatalf("set status: %v", err)
	}
	return s
}

// TestSettleDBOutageSpools: with the database refusing connections,
// settleDB retries through the (shortened) window and then spools the
// record. The round is not failed — settleDB returns nil — and the
// event is in jobdb-errors.log.
func TestSettleDBOutageSpools(t *testing.T) {
	dir := spoolDirIn(t)
	shortWindow(t)
	// Port 1 on loopback: nothing listens, every dial is refused.
	t.Setenv("JARVIS_PG_DSN", "postgres://jarvis@127.0.0.1:1/jarvis?sslmode=disable")
	s := settleStoreIn(t)
	r := &Runner{Store: s}
	if err := r.settleDB(mustJob(t, s, "settle1"), "running"); err != nil {
		t.Fatalf("settleDB during an outage must not fail the round: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("spool dir: %v", err)
	}
	var pending int
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			pending++
			if !strings.Contains(e.Name(), "settle1_finish") {
				t.Errorf("spool file %q, want the job id and op", e.Name())
			}
		}
	}
	if pending != 1 {
		t.Fatalf("spool dir has %d pending writes, want 1", pending)
	}
	// The settle was logged: jobdb-errors.log carries the event.
	logB, err := os.ReadFile(filepath.Join(s.Dir(), "jobdb-errors.log"))
	if err != nil {
		t.Fatalf("error log: %v", err)
	}
	if !strings.Contains(string(logB), "settle1\tsettle\t") {
		t.Errorf("jobdb-errors.log = %q, want a settle line for settle1", logB)
	}
}

// TestSettleDBHardErrorReturned: a missing DSN is a hard error — it is
// returned (the caller decides by mode) and never spooled: replaying it
// would fail the same way forever.
func TestSettleDBHardErrorReturned(t *testing.T) {
	dir := spoolDirIn(t)
	t.Setenv("JARVIS_PG_DSN", "")
	s := settleStoreIn(t)
	r := &Runner{Store: s}
	err := r.settleDB(mustJob(t, s, "settle1"), "running")
	if err == nil {
		t.Fatal("settleDB with no DSN must return the hard error")
	}
	assertSpoolEmpty(t, dir)
}

func TestFinishEventMapping(t *testing.T) {
	for status, want := range map[string]EventKind{
		Done:    EventFinished,
		Failed:  EventFailed,
		Waiting: EventWaiting,
		Ready:   EventRequeued,
		Parked:  EventParked,
		Paused:  EventKind("paused"),
	} {
		if got := finishEvent(status); got != want {
			t.Errorf("finishEvent(%q) = %q, want %q", status, got, want)
		}
	}
}

func mustJob(t *testing.T, s *Store, id string) Job {
	t.Helper()
	j, err := s.Get(id)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	return j
}