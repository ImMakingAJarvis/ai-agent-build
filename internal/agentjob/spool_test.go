package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// fakeNetErr is a net.Error for the classifier table: net.Dial and the
// like return errors with these bits set.
type fakeNetErr struct {
	msg       string
	timeout   bool
	temporary bool
}

func (e fakeNetErr) Error() string   { return e.msg }
func (e fakeNetErr) Timeout() bool   { return e.timeout }
func (e fakeNetErr) Temporary() bool { return e.temporary }

func TestClassifyTable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil is not an error", nil, false},
		{"plain error is hard", errors.New("boom"), false},
		{"syntax error is hard", &pgconn.PgError{Code: "42601", Message: "syntax error"}, false},
		{"unique violation is hard", &pgconn.PgError{Code: "23505"}, false},
		{"missing file is hard (errno implements net.Error)", &fs.PathError{Op: "open", Path: "/x", Err: fs.ErrNotExist}, false},
		{"connection exception class 08 is safe", &pgconn.PgError{Code: "08006", Message: "connection failure"}, true},
		{"class 08 via SafeToRetry", &pgconn.PgError{Code: "08001"}, true},
		{"admin shutdown 57P01 is safe", &pgconn.PgError{Code: "57P01", Message: "admin_shutdown"}, true},
		{"wrapped PgError 08 still safe", fmt.Errorf("dial: %w", &pgconn.PgError{Code: "08006"}), true},
		{"wrapped admin shutdown still safe", fmt.Errorf("query: %w", &pgconn.PgError{Code: "57P01"}), true},
		{"wrapped syntax error still hard", fmt.Errorf("query: %w", &pgconn.PgError{Code: "42601"}), false},
		{"net.Error timeout is safe", fakeNetErr{msg: "i/o timeout", timeout: true}, true},
		{"net.Error temporary is safe", fakeNetErr{msg: "temp", temporary: true}, true},
		{"net.Error neither is hard", fakeNetErr{msg: "no"}, false},
		{"wrapped net.Error timeout is safe", fmt.Errorf("wrap: %w", fakeNetErr{msg: "timeout", timeout: true}), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.err); got != tc.want {
				t.Errorf("classify(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// shortWindow shrinks the retry knobs for the duration of a test and
// restores them.
func shortWindow(t *testing.T) {
	t.Helper()
	oldW, oldB, oldM := spoolRetryWindow, spoolRetryBase, spoolRetryMax
	spoolRetryWindow = 60 * time.Millisecond
	spoolRetryBase = 5 * time.Millisecond
	spoolRetryMax = 10 * time.Millisecond
	t.Cleanup(func() {
		spoolRetryWindow, spoolRetryBase, spoolRetryMax = oldW, oldB, oldM
	})
}

// spoolDirIn returns a fresh temp spool dir wired through the env var.
func spoolDirIn(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "jobdb-spool")
	t.Setenv(EnvSpoolDir, dir)
	return dir
}

func TestSpoolDirDefault(t *testing.T) {
	t.Setenv(EnvSpoolDir, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	got, err := SpoolDir()
	if err != nil {
		t.Fatalf("SpoolDir: %v", err)
	}
	want := filepath.Join(home, ".local", "state", "jarvis", "jobdb-spool")
	if got != want {
		t.Errorf("SpoolDir() = %q, want %q", got, want)
	}
}

func TestSpoolWriteFileFormat(t *testing.T) {
	dir := spoolDirIn(t)
	w := SpooledWrite{
		JobID: "abc123def456",
		Op:    "finish",
		State: State{Status: Done, Summary: "ok"},
	}
	if err := SpoolWrite(w); err != nil {
		t.Fatalf("SpoolWrite: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("spool dir has %d files, want 1", len(entries))
	}
	name := entries[0].Name()
	// <RFC3339-nanos>_<jobid>_<op>.json
	pattern := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z_abc123def456_finish\.json$`)
	if !pattern.MatchString(name) {
		t.Errorf("spool file %q does not match <RFC3339-nanos>_<jobid>_<op>.json", name)
	}
	info, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("spool file mode = %o, want 600", mode)
	}
	// The file holds the full write payload.
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	var got SpooledWrite
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal spool file: %v", err)
	}
	if got.JobID != w.JobID || got.Op != w.Op || got.State.Status != Done ||
		got.State.Summary != "ok" || got.At == "" {
		t.Errorf("spooled payload does not round trip: %+v", got)
	}
	// No temp files left behind.
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".spool-") {
			t.Errorf("temp file %q left in spool dir", e.Name())
		}
	}
}

func TestSpoolSettleSuccessNoSpool(t *testing.T) {
	dir := spoolDirIn(t)
	shortWindow(t)
	calls := 0
	err := SettleWrite(context.Background(), SpooledWrite{JobID: "j1", Op: "finish"},
		func(ctx context.Context) error { calls++; return nil })
	if err != nil {
		t.Fatalf("SettleWrite: %v", err)
	}
	if calls != 1 {
		t.Errorf("write called %d times, want 1", calls)
	}
	assertSpoolEmpty(t, dir)
}

func TestSpoolSettleHardErrorNotSpooled(t *testing.T) {
	dir := spoolDirIn(t)
	shortWindow(t)
	hard := &pgconn.PgError{Code: "42601", Message: "syntax error"}
	calls := 0
	err := SettleWrite(context.Background(), SpooledWrite{JobID: "j1", Op: "finish"},
		func(ctx context.Context) error { calls++; return hard })
	if !errors.Is(err, hard) {
		t.Errorf("SettleWrite error = %v, want the hard error itself", err)
	}
	if calls != 1 {
		t.Errorf("hard error retried %d times, want 1", calls)
	}
	assertSpoolEmpty(t, dir)
}

func TestSpoolSettleRetriesThenSpools(t *testing.T) {
	dir := spoolDirIn(t)
	shortWindow(t)
	outage := &pgconn.PgError{Code: "08006", Message: "connection failure"}
	calls := 0
	w := SpooledWrite{
		JobID:      "deadbeef",
		Op:         "finish",
	}
	err := SettleWrite(context.Background(), w, func(ctx context.Context) error {
		calls++
		return outage
	})
	if !errors.Is(err, ErrSpooled) {
		t.Fatalf("SettleWrite error = %v, want it to wrap ErrSpooled", err)
	}
	if !errors.Is(err, outage) {
		t.Errorf("SettleWrite error = %v, want the last database error inside it", err)
	}
	if calls < 2 {
		t.Errorf("write attempted %d times, want retries within the window", calls)
	}
	// Exactly one spool file with the full payload.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("spool dir has %d files, want 1", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var got SpooledWrite
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.JobID != w.JobID || got.Op != w.Op {
		t.Errorf("spooled payload mismatch: %+v", got)
	}
}

func TestSpoolSettleContextDoneSpools(t *testing.T) {
	dir := spoolDirIn(t)
	shortWindow(t)
	ctx, cancel := context.WithCancel(context.Background())
	outage := fakeNetErr{msg: "connection reset", temporary: true}
	err := SettleWrite(ctx, SpooledWrite{JobID: "j9", Op: "settle"},
		func(ctx context.Context) error { cancel(); return outage })
	if !errors.Is(err, ErrSpooled) {
		t.Fatalf("SettleWrite error = %v, want ErrSpooled", err)
	}
	assertSpoolNotEmpty(t, dir)
}

func TestSpoolReplayRoundTrip(t *testing.T) {
	dir := spoolDirIn(t)
	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	// Spool three writes OUT of chronological order; replay must apply
	// them oldest first.
	for i, at := range []time.Time{base.Add(2 * time.Second), base, base.Add(time.Second)} {
		w := SpooledWrite{
			At:    at.Format(time.RFC3339Nano),
			JobID: fmt.Sprintf("job%d", i),
			Op:    "finish",
		}
		if err := SpoolWrite(w); err != nil {
			t.Fatalf("SpoolWrite: %v", err)
		}
	}
	var applied []string
	n, err := replayWith(context.Background(), func(ctx context.Context, w SpooledWrite) error {
		applied = append(applied, w.JobID)
		return nil
	})
	if err != nil {
		t.Fatalf("replayWith: %v", err)
	}
	if n != 3 {
		t.Errorf("replayed %d, want 3", n)
	}
	want := []string{"job1", "job2", "job0"} // chronological: base, +1s, +2s
	if strings.Join(applied, ",") != strings.Join(want, ",") {
		t.Errorf("applied order = %v, want %v", applied, want)
	}
	assertSpoolEmpty(t, dir)
}

func TestSpoolReplayDeadDatabaseKeepsFile(t *testing.T) {
	dir := spoolDirIn(t)
	// Nothing listens on port 1: every dial is refused.
	t.Setenv("JARVIS_PG_DSN", "postgres://nobody@127.0.0.1:1/nodb?sslmode=disable")
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	t.Setenv("JARVIS_JOBS_BACKEND", string(ModeDB))
	if err := SpoolWrite(SpooledWrite{JobID: "spooljob1", Op: "finish", State: State{Status: Done}}); err != nil {
		t.Fatalf("SpoolWrite: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n, err := Replay(ctx, s)
	if err == nil {
		t.Fatal("Replay against a dead database returned nil error")
	}
	if n != 0 {
		t.Errorf("replayed %d against a dead database, want 0", n)
	}
	assertSpoolNotEmpty(t, dir)
}

func TestSpoolReplayQuarantinesCorruptFile(t *testing.T) {
	dir := spoolDirIn(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A corrupt file and one good file.
	if err := os.WriteFile(filepath.Join(dir, "2026-01-01T00:00:00Z_badopt_finish.json"),
		[]byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := SpooledWrite{At: "2026-01-02T00:00:00Z", JobID: "goodjob", Op: "finish"}
	if err := SpoolWrite(good); err != nil {
		t.Fatal(err)
	}
	var applied []string
	n, err := replayWith(context.Background(), func(ctx context.Context, w SpooledWrite) error {
		applied = append(applied, w.JobID)
		return nil
	})
	if err != nil {
		t.Fatalf("replayWith: %v", err)
	}
	if n != 1 || len(applied) != 1 || applied[0] != "goodjob" {
		t.Errorf("replayWith = (%d, %v), want 1 applied [goodjob]", n, applied)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-01-01T00:00:00Z_badopt_finish.json.bad")); err != nil {
		t.Errorf("corrupt file was not quarantined to .bad: %v", err)
	}
	assertSpoolEmpty(t, dir)
}

func TestSpoolReplayNoDir(t *testing.T) {
	t.Setenv(EnvSpoolDir, filepath.Join(t.TempDir(), "does-not-exist"))
	n, err := replayWith(context.Background(), func(ctx context.Context, w SpooledWrite) error {
		t.Error("apply called with no spool dir")
		return nil
	})
	if err != nil || n != 0 {
		t.Errorf("replayWith = (%d, %v), want (0, nil)", n, err)
	}
}

func TestSpoolReplayStopsOnApplyFailure(t *testing.T) {
	dir := spoolDirIn(t)
	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		w := SpooledWrite{
			At:    base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
			JobID: fmt.Sprintf("job%d", i),
			Op:    "finish",
		}
		if err := SpoolWrite(w); err != nil {
			t.Fatal(err)
		}
	}
	boom := errors.New("database down again")
	n, err := replayWith(context.Background(), func(ctx context.Context, w SpooledWrite) error {
		if w.JobID == "job1" {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) {
		t.Errorf("replayWith error = %v, want the apply failure", err)
	}
	if n != 1 {
		t.Errorf("replayed %d before the failure, want 1 (oldest first)", n)
	}
	// job1 (the failure) and job2 (never reached) must still be on disk;
	// job0 was applied and deleted.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("spool dir has %d files after failure, want 2", len(entries))
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "job0") {
			t.Errorf("applied file %q was not deleted", e.Name())
		}
	}
}

func assertSpoolEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return // dir never created: empty
		}
		t.Fatalf("readdir spool dir: %v", err)
	}
	// Quarantined files (*.bad) are not pending writes.
	var pending []os.DirEntry
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".bad") {
			pending = append(pending, e)
		}
	}
	if len(pending) != 0 {
		t.Fatalf("spool dir not empty: %v", pending)
	}
}

func assertSpoolNotEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir spool dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("spool dir is empty, want the spooled file")
	}
}
// A spooled settle lands through the normal write path once the database is
// back; a job that moved on keeps its state and gets a stale_write event.
func TestSpoolReplayAppliesOrRecordsStale(t *testing.T) {
	s, pool := dbStore(t)
	spoolDirIn(t)
	ctx := context.Background()
	for _, id := range []string{"spool-live", "spool-moved"} {
		if _, err := s.Ingest(Spec{ID: id, Title: id}); err != nil {
			t.Fatalf("ingest %s: %v", id, err)
		}
		j, err := s.Claim(id, "round-1", "local", 1)
		if err != nil {
			t.Fatalf("claim %s: %v", id, err)
		}
		st := j.State
		st.Status, st.Summary = Done, "spooled result"
		if err := SpoolWrite(SpooledWrite{JobID: id, Op: "finish", State: st}); err != nil {
			t.Fatal(err)
		}
	}
	// The lease reaper put the second job back while the database was away.
	if err := s.SetStatus("spool-moved", State{Status: Ready}); err != nil {
		t.Fatal(err)
	}
	if n, err := Replay(ctx, s); err != nil || n != 2 {
		t.Fatalf("Replay = %d, %v; want 2, nil", n, err)
	}
	for id, want := range map[string]string{"spool-live": Done, "spool-moved": Ready} {
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != want {
			t.Errorf("%s status = %s, want %s", id, j.Status, want)
		}
	}
	var stale int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_events WHERE job_id = 'spool-moved' AND event = $1`,
		string(EventStaleWrite)).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 1 {
		t.Errorf("stale_write events = %d, want 1", stale)
	}
}
