package agentjob

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The outage spool (card pgq-15): what counts as a connection error, the
// retry-then-spool policy for the runner's final write, and the replay that
// drains the spool fenced as usual. The first two run anywhere; the replay
// tests need a database and skip without JARVIS_TEST_PG_DSN (scripts/test-pg).

func TestIsConnectionError(t *testing.T) {
	fakeNet := &fakeNetError{}
	// Regression: syscall.Errno implements net.Error, so a *fs.PathError
	// wrapping an ENOENT (a missing job's lock file, a missing spool) must
	// NOT classify as a connection error.
	_, pathErr := os.Open(filepath.Join(t.TempDir(), "no-such-file"))
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"logic error", errors.New("syntax error at or near"), false},
		{"os.ErrNotExist", os.ErrNotExist, false},
		{"wrapped ErrNotExist", fmt.Errorf("lock: %w", os.ErrNotExist), false},
		{"PathError ENOENT", pathErr, false},
		{"net error", fakeNet, true},
		{"wrapped net error", fmt.Errorf("dial: %w", fakeNet), true},
		{"sqlstate 08006", &pgconn.PgError{Code: "08006"}, true},
		{"sqlstate 08001 wrapped", fmt.Errorf("query: %w", &pgconn.PgError{Code: "08001"}), true},
		{"sqlstate 57P01", &pgconn.PgError{Code: "57P01"}, true},
		{"sqlstate 23505 is logic", &pgconn.PgError{Code: "23505"}, false},
		{"sqlstate 42P01 is logic", &pgconn.PgError{Code: "42P01"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsConnectionError(c.err); got != c.want {
				t.Errorf("IsConnectionError(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

// fakeNetError is a net.Error that is not a real socket failure.
type fakeNetError struct{}

func (fakeNetError) Error() string   { return "fake net error" }
func (fakeNetError) Timeout() bool   { return false }
func (fakeNetError) Temporary() bool { return false }

var _ net.Error = fakeNetError{}

// TestSettleWriteSpoolsOnConnectionError is the card's first test: a failing
// fake connection — a DSN pointing at a dead port — makes the final write
// fail; after the retry budget the write is spooled to a 0600 file with the
// settled state, and the caller sees ErrSpooled. A logic error, by contrast,
// is returned untouched and spools nothing.
func TestSettleWriteSpoolsOnConnectionError(t *testing.T) {
	t.Setenv("JARVIS_JOBS_BACKEND", ModeDB)
	// Port 1 on localhost: nothing listens, the dial fails immediately.
	t.Setenv("JARVIS_PG_DSN", "postgres://x:y@127.0.0.1:1/x?sslmode=disable")
	spoolDir := t.TempDir()
	t.Setenv("JARVIS_SPOOL_DIR", spoolDir)
	// Shrink the card's 10 s / 15 min so the test runs in milliseconds.
	oldI, oldB := spoolRetryInterval, spoolRetryBudget
	spoolRetryInterval, spoolRetryBudget = 2*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { spoolRetryInterval, spoolRetryBudget = oldI, oldB })

	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	if !s.readsDB() {
		t.Fatal("store did not enter db mode")
	}

	const id = "pgq15-spool"
	j := Job{
		Spec:  Spec{ID: id, Title: "spool me", CreatedAt: time.Now().UTC()},
		State: State{Status: Running, StartedAt: time.Now().UTC().Format(time.RFC3339)},
	}
	r := &Runner{Store: s}
	_, err = r.finish(j, nil, "output", nil, 0, "", 0)
	if !errors.Is(err, ErrSpooled) {
		t.Fatalf("finish err = %v, want ErrSpooled", err)
	}

	files, err := SpoolFiles()
	if err != nil || len(files) != 1 {
		t.Fatalf("spool files = %v (err %v), want exactly one", files, err)
	}
	path := filepath.Join(spoolDir, files[0])
	if !strings.HasPrefix(files[0], id+"-") || !strings.HasSuffix(files[0], ".json") {
		t.Errorf("spool file name = %q, want <id>-<unix>.json", files[0])
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("spool file mode = %v (err %v), want 0600", fi.Mode(), err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read spool file: %v", err)
	}
	var rec SpoolRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		t.Fatalf("unmarshal spool record: %v\n%s", err, b)
	}
	if rec.ID != id {
		t.Errorf("record id = %q, want %q", rec.ID, id)
	}
	if rec.Worker == "" {
		t.Error("record worker is empty — the replay could not fence it")
	}
	// The round ended without an error: fn settled the job done, and that is
	// what the spool carries (not the running state it was written from).
	if rec.State.Status != Done {
		t.Errorf("record state = %q, want done", rec.State.Status)
	}
	if rec.At.IsZero() {
		t.Error("record has no timestamp")
	}
}

// TestSettleWriteLogicErrorIsNotSpooled: a logic error — here fn itself
// failing, the simplest deterministic non-connection error — is returned
// untouched: no retry, no spool file.
func TestSettleWriteLogicErrorIsNotSpooled(t *testing.T) {
	spoolDir := t.TempDir()
	t.Setenv("JARVIS_SPOOL_DIR", spoolDir)
	t.Setenv("JARVIS_JOBS_BACKEND", ModeFiles)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	const id = "pgq15-logic"
	if _, err := s.Ingest(Spec{ID: id, Title: "logic error"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	logicErr := errors.New("logic error: not a connection problem")
	_, err = s.SettleWrite(Job{Spec: Spec{ID: id}}, Event{}, func(j *Job) error {
		return logicErr
	})
	if !errors.Is(err, logicErr) {
		t.Errorf("SettleWrite err = %v, want the logic error untouched", err)
	}
	if errors.Is(err, ErrSpooled) {
		t.Error("a logic error was spooled — it must never be retried")
	}
	if n := SpoolCount(); n != 0 {
		t.Errorf("spool count = %d after a logic error, want 0", n)
	}
}

// TestReplayAppliesSpooledWrite is the card's second test: a spool file
// written while postgres was down is applied by the replay — the row carries
// the spooled state and the file is gone.
func TestReplayAppliesSpooledWrite(t *testing.T) {
	s, _ := dbStore(t)
	spoolDir := t.TempDir()
	t.Setenv("JARVIS_SPOOL_DIR", spoolDir)

	const id = "pgq15-replay"
	if _, err := s.Ingest(Spec{ID: id, Title: "replay me"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	now := time.Now().UTC()
	rec := SpoolRecord{
		ID: id, Worker: "box/local/1", At: now,
		State: State{Status: Done, Summary: "spooled finish", FinishedAt: now.Format(time.RFC3339)},
	}
	if _, err := SpoolWrite(rec); err != nil {
		t.Fatalf("spool write: %v", err)
	}
	if n := SpoolCount(); n != 1 {
		t.Fatalf("spool count = %d, want 1 before the replay", n)
	}

	applied, recorded, err := s.ReplaySpool()
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if applied != 1 || recorded != 0 {
		t.Errorf("replay = %d applied, %d recorded, want 1/0", applied, recorded)
	}
	j, err := s.Get(id)
	if err != nil {
		t.Fatalf("get after replay: %v", err)
	}
	if j.Status != Done || j.Summary != "spooled finish" {
		t.Errorf("job = %q %q, want done with the spooled summary", j.Status, j.Summary)
	}
	if n := SpoolCount(); n != 0 {
		t.Errorf("spool count = %d after the replay, want 0", n)
	}
}

// TestReplayAfterLeaseMovedRecordsStaleWrite is the card's third test: the
// spooled write's lease has moved to another worker — the replay is fenced
// (pgq-14), the write is refused, a stale_write with the spooled summary is
// recorded, and the file is removed. The job itself is untouched.
func TestReplayAfterLeaseMovedRecordsStaleWrite(t *testing.T) {
	s, pool := dbStore(t)
	spoolDir := t.TempDir()
	t.Setenv("JARVIS_SPOOL_DIR", spoolDir)

	const id = "pgq15-stale"
	if _, err := s.Ingest(Spec{ID: id, Title: "stale replay"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	// Another worker claimed the job: the row's lease no longer belongs to
	// the worker that spooled the write.
	if _, err := s.ClaimAs("other/worker", id); err != nil {
		t.Fatalf("claim-as: %v", err)
	}
	rec := SpoolRecord{
		ID: id, Worker: "box/local/1", At: time.Now().UTC(),
		State: State{Status: Done, Summary: "the spooled summary"},
	}
	if _, err := SpoolWrite(rec); err != nil {
		t.Fatalf("spool write: %v", err)
	}

	applied, recorded, err := s.ReplaySpool()
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if applied != 0 || recorded != 1 {
		t.Errorf("replay = %d applied, %d recorded, want 0/1", applied, recorded)
	}
	j, err := s.Get(id)
	if err != nil {
		t.Fatalf("get after replay: %v", err)
	}
	if j.Status == Done {
		t.Error("the fenced write applied — the job is done, want it untouched (claimed)")
	}
	if !contains(dbEvents(t, pool, id), EventStaleWrite) {
		t.Errorf("events = %v, want a %q", dbEvents(t, pool, id), EventStaleWrite)
	}
	// The stale_write carries the spooled summary: nothing silently lost.
	var detail []byte
	if err := pool.QueryRow(t.Context(),
		`SELECT detail FROM job_events WHERE job_id = $1 AND event = $2 ORDER BY seq DESC LIMIT 1`,
		id, EventStaleWrite).Scan(&detail); err != nil {
		t.Fatalf("stale_write detail query: %v", err)
	}
	if !strings.Contains(string(detail), "the spooled summary") {
		t.Errorf("stale_write detail = %s, want it to carry the spooled summary", detail)
	}
	if n := SpoolCount(); n != 0 {
		t.Errorf("spool count = %d after the recorded replay, want 0", n)
	}
}

func contains(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}