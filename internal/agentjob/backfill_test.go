package agentjob

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// The backfill / verify / export seam (card pgq-10). Every test here runs
// against its own fresh schema (jobdbtest) and skips without
// JARVIS_TEST_PG_DSN — plain `go test ./...` stays green without a
// database. The fixture store (testdata/backfill/store) holds three good
// jobs (done, failed, ready), one job.json the store cannot parse (bad)
// and one directory without a job.json (skipped), two settings files plus
// the root band_order.json, and a jobs.jsonl with two rounds for one id.

// backfillStore copies the fixture store into a temp dir, opens it in dual
// mode and wires JARVIS_PG_DSN at a fresh test schema.
func backfillStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool, dsn := jobdbtest.NewFor(t)
	t.Setenv("JARVIS_PG_DSN", dsn)
	t.Setenv("JARVIS_JOBS_BACKEND", string(ModeDual))
	dir := t.TempDir()
	copyTree(t, filepath.Join("testdata", "backfill", "store"), dir)
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open fixture store: %v", err)
	}
	return s, pool
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixtures: %v", err)
	}
}

func dbCount(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	// table comes from the fixed lists below, never from input.
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestBackfillFixtureTwice is acceptance (1): backfilling the fixture
// copy inserts the three good jobs (the bad job.json is counted bad, the
// directory without one is skipped), a second pass inserts nothing, and
// verify then exits clean.
func TestBackfillFixtureTwice(t *testing.T) {
	s, pool := backfillStore(t)
	ctx := context.Background()

	rep, err := s.Backfill(ctx, false)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if rep.JobsInserted != 3 || rep.JobsExisting != 0 || rep.JobsBad != 1 {
		t.Errorf("first pass = %+v, want inserted 3 existing 0 bad 1", rep)
	}
	if rep.SettingsInserted != 3 { // cloud_workers, served, band_order
		t.Errorf("settings inserted = %d, want 3", rep.SettingsInserted)
	}
	// done-1 and failed-2 carry ingested/claimed/started/finished +
	// backfilled; ready-3 only ingested + backfilled.
	if rep.EventsInserted != 12 {
		t.Errorf("events inserted = %d, want 12", rep.EventsInserted)
	}
	if n := dbCount(t, pool, "jobs"); n != 3 {
		t.Errorf("jobs rows = %d, want 3", n)
	}
	if n := dbCount(t, pool, "store_settings"); n != 3 {
		t.Errorf("store_settings rows = %d, want 3", n)
	}
	if n := dbCount(t, pool, "job_files"); n != 1 {
		t.Errorf("job_files rows = %d, want 1 (continuation.md of pgq10-done-1)", n)
	}

	// The synthetic ledger: backdated events in kind order, actor
	// "backfill", detail {"synthetic":true}.
	got := dbEvents(t, pool, "pgq10-done-1")
	want := []string{EventIngested, EventClaimed, EventStarted, EventFinished, EventBackfilled}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events for pgq10-done-1 = %v, want %v", got, want)
	}
	var actor string
	var detail []byte
	err = pool.QueryRow(ctx,
		`SELECT actor, detail FROM job_events WHERE job_id = $1 AND event = $2`,
		"pgq10-done-1", EventBackfilled).Scan(&actor, &detail)
	if err != nil {
		t.Fatalf("backfilled event: %v", err)
	}
	// jsonb re-renders the detail ({"synthetic": true}), so compare it as
	// JSON: exactly one key, synthetic true.
	var det map[string]any
	if err := json.Unmarshal(detail, &det); err != nil || len(det) != 1 || det["synthetic"] != true {
		t.Errorf("backfilled event = actor %q detail %s, want backfill / {\"synthetic\":true}", actor, detail)
	} else if actor != "backfill" {
		t.Errorf("backfilled event actor = %q, want backfill", actor)
	}

	// Second pass: everything exists, nothing is written, the bad job is
	// still bad.
	rep2, err := s.Backfill(ctx, false)
	if err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if rep2.JobsInserted != 0 || rep2.JobsExisting != 3 || rep2.JobsBad != 1 {
		t.Errorf("second pass = %+v, want inserted 0 existing 3 bad 1", rep2)
	}
	if rep2.RunsInserted != 0 || rep2.RunsExisting != 3 {
		t.Errorf("second pass runs = %+v, want inserted 0 existing 3", rep2)
	}
	if rep2.SettingsInserted != 0 || rep2.SettingsExisting != 3 {
		t.Errorf("second pass settings = %+v, want inserted 0 existing 3", rep2)
	}
	if rep2.EventsInserted != 0 || rep2.FilesInserted != 0 {
		t.Errorf("second pass extras = %+v, want 0 events and 0 files", rep2)
	}

	rep3, err := s.Verify(ctx, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !rep3.Clean() || rep3.Checked != 3 {
		t.Errorf("verify after backfill = %+v, want clean over 3 ids", rep3)
	}
}

// TestBackfillRunsPairing is acceptance (3): the jobs.jsonl fixture holds
// two rounds for pgq10-done-1 (a running record closed by its terminal
// rewrite, then a failed round) and one never-closed round for
// pgq10-ready-3 — two runs for the done job, the unpaired one "unknown".
func TestBackfillRunsPairing(t *testing.T) {
	s, pool := backfillStore(t)
	ctx := context.Background()
	if _, err := s.Backfill(ctx, false); err != nil {
		t.Fatalf("backfill: %v", err)
	}

	rows, err := pool.Query(ctx, `
		SELECT job_id, started_at, outcome, source, duration_ms, finished_at IS NOT NULL, error
		FROM job_runs ORDER BY job_id, started_at`)
	if err != nil {
		t.Fatalf("query runs: %v", err)
	}
	defer rows.Close()
	type run struct {
		id       string
		outcome  string
		source   string
		durMs    *int64
		finished bool
		err      *string
	}
	var got []run
	for rows.Next() {
		var (
			r  run
			st time.Time // timestamptz will not scan into a string
		)
		if err := rows.Scan(&r.id, &st, &r.outcome, &r.source, &r.durMs, &r.finished, &r.err); err != nil {
			t.Fatalf("scan run: %v", err)
		}
		got = append(got, r)
	}
	if len(got) != 3 {
		t.Fatalf("runs = %d, want 3: %+v", len(got), got)
	}
	done1 := got[0]
	done2 := got[1]
	if done1.id != "pgq10-done-1" || done1.outcome != "completed" || done1.source != "history" {
		t.Errorf("round 1 = %+v, want pgq10-done-1 completed history", done1)
	}
	if done1.durMs == nil || *done1.durMs != 300000 || !done1.finished {
		t.Errorf("round 1 duration/finished = %d/%v, want 300000/true", done1.durMs, done1.finished)
	}
	if done2.outcome != "failed" || done2.err == nil || *done2.err != "boom" {
		t.Errorf("round 2 = %+v, want failed with error boom", done2)
	}
	ready := got[2]
	if ready.id != "pgq10-ready-3" || ready.outcome != "unknown" || ready.finished {
		t.Errorf("unpaired run = %+v, want pgq10-ready-3 unknown, not finished", ready)
	}
}

// TestBackfillDryRunWritesNothing: -dry-run counts the same pass without
// writing a row — then the real pass inserts everything.
func TestBackfillDryRunWritesNothing(t *testing.T) {
	s, pool := backfillStore(t)
	ctx := context.Background()
	rep, err := s.Backfill(ctx, true)
	if err != nil {
		t.Fatalf("dry-run backfill: %v", err)
	}
	if !rep.DryRun || rep.JobsInserted != 3 || rep.JobsBad != 1 || rep.RunsInserted != 3 {
		t.Errorf("dry-run report = %+v, want inserted 3 jobs / 1 bad / 3 runs", rep)
	}
	for _, table := range []string{"jobs", "job_events", "job_files", "store_settings", "job_runs"} {
		if n := dbCount(t, pool, table); n != 0 {
			t.Errorf("dry run wrote %d rows to %s", n, table)
		}
	}
	if _, err := s.Backfill(ctx, false); err != nil {
		t.Fatalf("real backfill: %v", err)
	}
	if n := dbCount(t, pool, "jobs"); n != 3 {
		t.Errorf("jobs rows = %d, want 3 after the real pass", n)
	}
}

// TestVerifyDetectsDrift is acceptance (2): changing one field in a
// fixture's state.json makes verify fail and name the field; a job
// directory without its row is "missing" and a row without its directory
// is "extra".
func TestVerifyDetectsDrift(t *testing.T) {
	s, pool := backfillStore(t)
	ctx := context.Background()
	if _, err := s.Backfill(ctx, false); err != nil {
		t.Fatalf("backfill: %v", err)
	}

	// One field changed in state.json: verify names state.summary.
	p := filepath.Join(s.JobDir("pgq10-done-1"), "state.json")
	var st State
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	st.Summary = "changed by the test"
	nb, _ := json.MarshalIndent(st, "", "  ")
	if err := os.WriteFile(p, nb, 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Verify(ctx, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if len(rep.Differs) != 1 || rep.Differs[0].ID != "pgq10-done-1" {
		t.Fatalf("differs = %+v, want exactly pgq10-done-1", rep.Differs)
	}
	if !reflect.DeepEqual(rep.Differs[0].Fields, []string{"state.summary"}) {
		t.Errorf("fields = %v, want [state.summary]", rep.Differs[0].Fields)
	}

	// A job directory whose row is gone: missing. A row whose directory
	// is gone: extra.
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, "pgq10-ready-3"); err != nil {
		t.Fatal(err)
	}
	ghost := jobdb.JobRow{
		ID: "pgq10-ghost", Spec: []byte(`{"id":"pgq10-ghost"}`), State: []byte(`{"status":"ready"}`),
		Pool: "brain", Grp: "pgq10-ghost", Affinity: "box",
	}
	if _, err := jobdb.InsertJobIfMissing(ctx, pool, ghost); err != nil {
		t.Fatal(err)
	}
	rep, err = s.Verify(ctx, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !reflect.DeepEqual(rep.Missing, []string{"pgq10-ready-3"}) {
		t.Errorf("missing = %v, want [pgq10-ready-3]", rep.Missing)
	}
	if !reflect.DeepEqual(rep.Extra, []string{"pgq10-ghost"}) {
		t.Errorf("extra = %v, want [pgq10-ghost]", rep.Extra)
	}
	// The drifted job is still named.
	if len(rep.Differs) != 1 {
		t.Errorf("differs = %+v, want the drifted job still reported", rep.Differs)
	}
}

// TestVerifyFixRepairsFromFiles: in files/dual the files are the truth —
// -fix upserts the drifted row and restores a missing one, and the next
// verify is clean.
func TestVerifyFixRepairsFromFiles(t *testing.T) {
	s, pool := backfillStore(t)
	ctx := context.Background()
	if _, err := s.Backfill(ctx, false); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	p := filepath.Join(s.JobDir("pgq10-done-1"), "state.json")
	b, _ := os.ReadFile(p)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["summary"] = "changed by the test"
	nb, _ := json.Marshal(m)
	if err := os.WriteFile(p, nb, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, "pgq10-ready-3"); err != nil {
		t.Fatal(err)
	}

	rep, err := s.Verify(ctx, VerifyOptions{Fix: true})
	if err != nil {
		t.Fatalf("verify -fix: %v", err)
	}
	if rep.Fixed != 2 {
		t.Fatalf("fixed = %d, want 2 (one differs, one missing)", rep.Fixed)
	}
	var summary string
	if err := pool.QueryRow(ctx, `SELECT state->>'summary' FROM jobs WHERE id = $1`, "pgq10-done-1").Scan(&summary); err != nil {
		t.Fatal(err)
	}
	if summary != "changed by the test" {
		t.Errorf("row summary = %q, want the file's value", summary)
	}
	if n := dbCount(t, pool, "jobs"); n != 3 {
		t.Errorf("jobs rows = %d, want 3 after the fix", n)
	}
	after, err := s.Verify(ctx, VerifyOptions{})
	if err != nil {
		t.Fatalf("re-verify: %v", err)
	}
	if !after.Clean() {
		t.Errorf("after -fix = %+v, want clean", after)
	}
}

// TestExportWritesEveryRow: export is the rollback path out of dbonly —
// job.json, state.json and the stored job_files of every row land under
// the target directory, readable by the store again.
func TestExportWritesEveryRow(t *testing.T) {
	s, pool := backfillStore(t)
	ctx := context.Background()
	if _, err := s.Backfill(ctx, false); err != nil {
		t.Fatalf("backfill: %v", err)
	}
	out := t.TempDir()
	rep, err := s.Export(ctx, out)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if rep.Jobs != 3 || rep.Files != 1 {
		t.Errorf("export report = %+v, want 3 jobs / 1 file", rep)
	}
	dir := filepath.Join(out, "jobs", "pgq10-done-1")
	b, err := os.ReadFile(filepath.Join(dir, "job.json"))
	if err != nil {
		t.Fatalf("exported job.json: %v", err)
	}
	var sp Spec
	if err := json.Unmarshal(b, &sp); err != nil {
		t.Fatalf("exported job.json is not a Spec: %v", err)
	}
	if sp.ID != "pgq10-done-1" || sp.Title != "backfill fixture: a job that finished" {
		t.Errorf("exported spec = %+v, want the fixture's", sp)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Errorf("exported state.json: %v", err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "continuation.md"))
	if err != nil {
		t.Fatalf("exported continuation.md: %v", err)
	}
	var body []byte
	if err := pool.QueryRow(ctx, `SELECT body FROM job_files WHERE job_id = $1 AND name = $2`,
		"pgq10-done-1", "continuation.md").Scan(&body); err != nil {
		t.Fatal(err)
	}
	if string(md) != string(body) {
		t.Errorf("exported continuation.md != stored body")
	}
	// The exported store opens and reads back.
	s2, err := Open(out)
	if err != nil {
		t.Fatalf("open exported store: %v", err)
	}
	j, err := s2.Get("pgq10-done-1")
	if err != nil || j.Status != Done {
		t.Errorf("Get after export = %+v, %v, want the done fixture", j, err)
	}
}

// dbEvents reads a job's event ledger back, in seq order.
func dbEvents(t *testing.T, pool *pgxpool.Pool, jobID string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT event FROM job_events WHERE job_id = $1 ORDER BY seq`, jobID)
	if err != nil {
		t.Fatalf("events query: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			t.Fatalf("events scan: %v", err)
		}
		out = append(out, e)
	}
	return out
}
