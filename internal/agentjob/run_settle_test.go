// run_settle_test.go — the finish path's settle write (card jobs-spool-cmd):
// where the database is the truth, an unreachable one is retried and then
// spooled, and a hard error is returned, never spooled.
package agentjob

import (
	"os"
	"strings"
	"testing"
)

// TestSettleOutageSpools: with the database refusing connections, settle
// retries through the (shortened) window and spools the state. The round is
// not failed.
func TestSettleOutageSpools(t *testing.T) {
	dir := spoolDirIn(t)
	shortWindow(t)
	// Port 1 on loopback: nothing listens, every dial is refused.
	t.Setenv("JARVIS_PG_DSN", "postgres://jarvis@127.0.0.1:1/jarvis?sslmode=disable")
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_JOBS_BACKEND", string(ModeDB))
	r := &Runner{Store: s}
	if err := r.settle("settle1", State{Status: Done}); err != nil {
		t.Fatalf("settle during an outage must not fail the round: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("spool dir: %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), "settle1_finish.json") {
		t.Fatalf("spool dir = %v, want one settle1 finish file", entries)
	}
}

// TestSettleHardErrorReturned: a missing DSN is a hard error. It is
// returned and never spooled: replaying it would fail the same way forever.
func TestSettleHardErrorReturned(t *testing.T) {
	dir := spoolDirIn(t)
	t.Setenv("JARVIS_PG_DSN", "")
	t.Setenv("JARVIS_TEST_PG_DSN", "")
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_JOBS_BACKEND", string(ModeDB))
	r := &Runner{Store: s}
	if err := r.settle("settle1", State{Status: Done}); err == nil {
		t.Fatal("settle with no DSN must return the hard error")
	}
	assertSpoolEmpty(t, dir)
}
