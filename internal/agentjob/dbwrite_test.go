package agentjob

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// The dual write (card pgq-9). Every test here runs against its own fresh
// schema (jobdbtest) and skips without JARVIS_TEST_PG_DSN — plain
// `go test ./...` stays green without a database.

// dualStore returns a store in dual mode wired to a fresh test schema:
// JARVIS_PG_DSN points at the schema (infra.PostgresDSN takes it outright)
// and JARVIS_JOBS_BACKEND names the mode.
func dualStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool, dsn := jobdbtest.NewFor(t)
	t.Setenv("JARVIS_PG_DSN", dsn)
	t.Setenv("JARVIS_JOBS_BACKEND", ModeDual)
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	return s, pool
}

// dbEvents returns the job's event names in ledger order.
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

func dbOutbox(t *testing.T, pool *pgxpool.Pool) []struct{ JobID, Key, Reason string } {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT job_id, routing_key, reason FROM job_outbox ORDER BY id`)
	if err != nil {
		t.Fatalf("outbox query: %v", err)
	}
	defer rows.Close()
	var out []struct{ JobID, Key, Reason string }
	for rows.Next() {
		var r struct{ JobID, Key, Reason string }
		if err := rows.Scan(&r.JobID, &r.Key, &r.Reason); err != nil {
			t.Fatalf("outbox scan: %v", err)
		}
		out = append(out, r)
	}
	return out
}

// TestDualLifecycle drives ingest -> claim -> started -> finished and
// checks the database holds what the files hold, with the four events in
// order and exactly the ingest doorbell in the outbox.
func TestDualLifecycle(t *testing.T) {
	s, pool := dualStore(t)
	ctx := context.Background()

	const id = "pgq9-life"
	if added, err := s.Ingest(Spec{ID: id, Title: "dual lifecycle", CreatedAt: time.Now().UTC()}); err != nil || !added {
		t.Fatalf("ingest: added=%v err=%v", added, err)
	}
	if _, err := s.Claim(id, "round-1", "local", 1); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := s.update(id, Event{Kind: EventStarted, Detail: map[string]any{"round": "round-1"}},
		func(j *Job) error {
			j.State.Status = Running
			j.State.StartedAt = time.Now().UTC().Format(time.RFC3339)
			return nil
		}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := s.SetStatus(id, State{Status: Done, FinishedAt: time.Now().UTC().Format(time.RFC3339), Summary: "ok"}); err != nil {
		t.Fatalf("finish: %v", err)
	}

	// The row matches the documents on disk. jsonb normalises, so the
	// comparison is semantic: both sides through map[string]any.
	var specB, stateB []byte
	if err := pool.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).Scan(&specB, &stateB); err != nil {
		t.Fatalf("row query: %v", err)
	}
	for name, db := range map[string][]byte{"job.json": specB, "state.json": stateB} {
		fileB, err := os.ReadFile(filepath.Join(s.JobDir(id), name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		var fileDoc, dbDoc any
		if err := json.Unmarshal(fileB, &fileDoc); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		if err := json.Unmarshal(db, &dbDoc); err != nil {
			t.Fatalf("unmarshal db %s: %v", name, err)
		}
		// The store's read path materialises Owner (Get reads an empty
		// owner as DefaultOwner), and the first update after ingest
		// mirrors that normalised spec — the file keeps its original
		// bytes. Compare the spec on the normalised document; the state
		// has no such field.
		if name == "job.json" {
			if m, ok := fileDoc.(map[string]any); ok {
				if _, has := m["owner"]; !has {
					m["owner"] = DefaultOwner
				}
			}
		}
		if !reflect.DeepEqual(fileDoc, dbDoc) {
			t.Errorf("%s: database document != file document\n file: %s\n db:   %s", name, fileB, db)
		}
	}
	// Derived columns and the pool routing follow Design §3.
	var status, poolName, affinity, grp string
	var version int64
	if err := pool.QueryRow(ctx,
		`SELECT status, pool, affinity, grp, version FROM jobs WHERE id = $1`, id).
		Scan(&status, &poolName, &affinity, &grp, &version); err != nil {
		t.Fatalf("derived query: %v", err)
	}
	if status != Done || poolName != PoolBrain || affinity != DefaultAffinity || grp != id || version != 4 {
		t.Errorf("row = status %q pool %q affinity %q grp %q version %d, want done brain box %q 4",
			status, poolName, affinity, grp, version, id)
	}

	// The four events, in order.
	got := dbEvents(t, pool, id)
	want := []string{EventIngested, EventClaimed, EventStarted, EventFinished}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}

	// One doorbell: the ingest put the job on the brain.box queue. The
	// finish frees a slot, but no other job in the group is ready, so rule 4
	// adds nothing.
	out := dbOutbox(t, pool)
	if len(out) != 1 || out[0].JobID != id || out[0].Key != "brain.box" || out[0].Reason != EventIngested {
		t.Errorf("outbox = %+v, want one %s/%s/%s row", out, id, "brain.box", EventIngested)
	}
}

// TestDualIngestRingsDoorbell: an ingested ready job leaves exactly one
// outbox row, routed to the pool its driver names.
func TestDualIngestRingsDoorbell(t *testing.T) {
	s, pool := dualStore(t)

	if _, err := s.Ingest(Spec{ID: "pgq9-ring", Title: "ring", Tags: []string{"node:m1"}}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	out := dbOutbox(t, pool)
	if len(out) != 1 || out[0].JobID != "pgq9-ring" || out[0].Key != "brain.m1" || out[0].Reason != EventIngested {
		t.Errorf("outbox = %+v, want one pgq9-ring/brain.m1/%s row", out, EventIngested)
	}
}

// TestDualDoneRingsDependentDoorbell (rule 3): a job turning done rings a
// doorbell for each ready job that depends on it.
func TestDualDoneRingsDependentDoorbell(t *testing.T) {
	s, pool := dualStore(t)

	if _, err := s.Ingest(Spec{ID: "pgq9-dep1", Title: "dep"}); err != nil {
		t.Fatalf("ingest dep1: %v", err)
	}
	if _, err := s.Ingest(Spec{ID: "pgq9-dep2", Title: "dependent", DependsOn: []string{"pgq9-dep1"}}); err != nil {
		t.Fatalf("ingest dep2: %v", err)
	}
	if _, err := s.update("pgq9-dep1", Event{}, func(j *Job) error {
		j.State.Status = Done
		j.State.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		return nil
	}); err != nil {
		t.Fatalf("finish dep1: %v", err)
	}

	var found bool
	for _, r := range dbOutbox(t, pool) {
		if r.JobID == "pgq9-dep2" && r.Reason == EventDepUnblocked && r.Key == "brain.box" {
			found = true
		}
	}
	if !found {
		// The error log is the mirror's only voice — show it, or the
		// failure is a mystery.
		logB, _ := os.ReadFile(filepath.Join(s.Dir(), "jobdb-errors.log"))
		t.Fatalf("no dep_unblocked doorbell for pgq9-dep2 in %+v\njobdb-errors.log:\n%s",
			dbOutbox(t, pool), logB)
	}
}

// TestDualFilesAndSettingsMirror: a coordination file written through
// Store.WriteFile lands in job_files (an artifact does not), and a setting
// lands in store_settings as the text the file holds.
func TestDualFilesAndSettingsMirror(t *testing.T) {
	s, pool := dualStore(t)

	if _, err := s.Ingest(Spec{ID: "pgq9-files", Title: "files"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	body := []byte("# continuation\nresume here")
	if err := s.WriteFile("pgq9-files", "continuation.md", body); err != nil {
		t.Fatalf("write continuation: %v", err)
	}
	if err := s.WriteFile("pgq9-files", "output.txt", []byte("artifact")); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	var got []byte
	err := pool.QueryRow(context.Background(),
		`SELECT body FROM job_files WHERE job_id = 'pgq9-files' AND name = 'continuation.md'`).Scan(&got)
	if err != nil || string(got) != string(body) {
		t.Fatalf("job_files row: got=%q err=%v", got, err)
	}
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM job_files WHERE job_id = 'pgq9-files'`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Errorf("job_files rows = %d, want 1 (artifacts are not mirrored)", n)
	}

	if err := s.SetSetting("cloud_workers", "2"); err != nil {
		t.Fatalf("set setting: %v", err)
	}
	fileB, err := os.ReadFile(filepath.Join(s.settingsDir(), "cloud_workers.json"))
	if err != nil {
		t.Fatalf("read setting file: %v", err)
	}
	var setting string
	err = pool.QueryRow(context.Background(),
		`SELECT value FROM store_settings WHERE name = 'cloud_workers'`).Scan(&setting)
	if err != nil || setting != string(fileB) {
		t.Errorf("store_settings row = %q (err %v), want the file's text %q", setting, err, fileB)
	}
}

// TestDualBadDSNKeepsFiles: with a database that will not answer, the file
// write still succeeds and one line lands in jobdb-errors.log — the mirror
// is never the caller's problem.
func TestDualBadDSNKeepsFiles(t *testing.T) {
	// The mode env is set BEFORE Open: the suite may run with a global
	// JARVIS_JOBS_BACKEND=db, and this test asserts dual behaviour.
	t.Setenv("JARVIS_JOBS_BACKEND", ModeDual)
	t.Setenv("JARVIS_PG_DSN", "postgres://nobody@127.0.0.1:1/nodb?sslmode=disable&connect_timeout=2")
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	added, err := s.Ingest(Spec{ID: "pgq9-bad", Title: "bad dsn"})
	if err != nil || !added {
		t.Fatalf("ingest with a dead database: added=%v err=%v, want true nil", added, err)
	}
	if _, err := os.Stat(filepath.Join(s.JobDir("pgq9-bad"), "job.json")); err != nil {
		t.Errorf("job.json missing: %v", err)
	}
	logB, err := os.ReadFile(filepath.Join(s.Dir(), "jobdb-errors.log"))
	if err != nil {
		t.Fatalf("read error log: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(logB), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("error log has %d lines, want 1:\n%s", len(lines), logB)
	}
	f := strings.Split(lines[0], "\t")
	if len(f) != 4 || f[1] != "pgq9-bad" || f[2] != "connect" {
		t.Errorf("error line = %q, want <ts>\\tpgq9-bad\\tconnect\\t<error>", lines[0])
	}
}

// TestDualModeSelection: the mode is the env, else the setting, else files;
// a mode the store does not know answers as files and never connects.
func TestDualModeSelection(t *testing.T) {
	// Env cleared BEFORE Open: the suite may run with a global
	// JARVIS_JOBS_BACKEND=db, and this test asserts the files default.
	t.Setenv("JARVIS_JOBS_BACKEND", "")
	t.Setenv("JARVIS_PG_DSN", "postgres://nobody@127.0.0.1:1/nodb?sslmode=disable&connect_timeout=1")
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()
	// SetMode in a store that just became dual mirrors the setting — the
	// mirror points at the dead endpoint above, so the test never touches a
	// live database (the failure is logged to the temp store, harmlessly).
	if got := s.Mode(); got != ModeFiles {
		t.Errorf("default mode = %q, want files", got)
	}
	if err := s.SetMode(ModeDual); err != nil {
		t.Fatalf("set dual: %v", err)
	}
	t.Setenv("JARVIS_JOBS_BACKEND", "")
	if got := s.Mode(); got != ModeDual {
		t.Errorf("setting mode = %q, want dual", got)
	}
	// db became settable with the read path (card pgq-13); dbonly is the
	// mode still refused (pgq-22 owns the write stop).
	if err := s.SetMode(ModeDB); err != nil {
		t.Errorf("set db: %v", err)
	}
	if err := s.SetMode(ModeDBOnly); err == nil {
		t.Error("mode dbonly accepted, want refusal before pgq-22")
	}
	if err := s.SetMode("nonsense"); err == nil {
		t.Error("unknown mode accepted")
	}
	if err := os.WriteFile(filepath.Join(s.settingsDir(), "jobs_backend.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("write corrupt setting: %v", err)
	}
	if got := s.Mode(); got != ModeFiles {
		t.Errorf("corrupt setting: mode = %q, want files", got)
	}
}
