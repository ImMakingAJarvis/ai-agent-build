package agentjob

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// The db read path and the file mirror (card pgq-13). Every test here runs
// against its own fresh schema (jobdbtest) and skips without
// JARVIS_TEST_PG_DSN — plain `go test ./...` stays green without a
// database. The suite-wide acceptance run is
// JARVIS_JOBS_BACKEND=db scripts/test-pg.

// dbStore returns a store in db mode wired to a fresh test schema: the test
// guard in Open builds the pool from JARVIS_TEST_PG_DSN when
// JARVIS_PG_DSN is empty, so the store never touches a live database.
func dbStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	if os.Getenv(jobdbtest.DSNEnv) == "" {
		t.Skipf("no %s; run scripts/test-pg", jobdbtest.DSNEnv)
	}
	t.Setenv("JARVIS_PG_DSN", "")
	t.Setenv("JARVIS_JOBS_BACKEND", string(ModeDB))
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open db store: %v", err)
	}
	if s.ps == nil || s.ps.pool == nil {
		s.Close()
		t.Fatal("db-mode Open did not wire the test schema")
	}
	t.Cleanup(s.Close)
	return s, s.ps.pool
}

// skipUnlessFiles skips tests that hand-write job documents into a store
// directory and read them back. The files mode's Get migrates them on first
// read; the db modes answer from Postgres, where a hand-written file was
// never ingested. The old-format migration has no db-mode equivalent
// (ingest is the only way rows come to be), so these belong to the files
// suite only.
func skipUnlessFiles(t *testing.T, s *Store) {
	t.Helper()
	if m := s.Mode(); m == ModeDB || m == ModeDBOnly {
		t.Skipf("hand-written job files are files-mode migration only (backend %q)", m)
	}
}

func dbVersion(t *testing.T, pool *pgxpool.Pool, jobID string) int64 {
	t.Helper()
	var v int64
	if err := pool.QueryRow(context.Background(), `SELECT version FROM jobs WHERE id = $1`, jobID).Scan(&v); err != nil {
		t.Fatalf("version query: %v", err)
	}
	return v
}

// TestDBLifecycle runs ingest -> claim -> finished and checks the row, the
// event ledger and the mirrored files: the transaction is the write, the
// files follow the commit.
func TestDBLifecycle(t *testing.T) {
	s, pool := dbStore(t)
	ctx := context.Background()

	const id = "pgq13-life"
	if added, err := s.Ingest(Spec{ID: id, Title: "db lifecycle"}); err != nil || !added {
		t.Fatalf("ingest: added=%v err=%v", added, err)
	}
	if _, err := s.Claim(id, "round-1", "local", 1); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := s.SetStatus(id, State{Status: Done, FinishedAt: time.Now().UTC().Format(time.RFC3339), Summary: "ok"}); err != nil {
		t.Fatalf("finish: %v", err)
	}

	// A second claim of a done job is refused (the claim rule is unchanged
	// by the read path — pgq-14 owns the claim's database form).
	if _, err := s.Claim(id, "round-2", "local", 2); err == nil {
		t.Error("claim of a done job succeeded, want refusal")
	}

	var specB, stateB []byte
	var status string
	var version int64
	if err := pool.QueryRow(ctx,
		`SELECT spec, state, status, version FROM jobs WHERE id = $1`, id).
		Scan(&specB, &stateB, &status, &version); err != nil {
		t.Fatalf("row query: %v", err)
	}
	if status != Done || version != 3 {
		t.Errorf("row = status %q version %d, want done 3 (ingest, claim, finish)", status, version)
	}

	// The mirror wrote the committed documents back into the job dir.
	for name, db := range map[string][]byte{"job.json": specB, "state.json": stateB} {
		fileB, err := os.ReadFile(filepath.Join(s.JobDir(id), name))
		if err != nil {
			t.Fatalf("mirror %s missing: %v", name, err)
		}
		var fileDoc, dbDoc any
		if err1, err2 := json.Unmarshal(fileB, &fileDoc), json.Unmarshal(db, &dbDoc); err1 != nil || err2 != nil {
			t.Fatalf("unmarshal %s: file %v db %v", name, err1, err2)
		}
		// Get normalises an empty owner to DefaultOwner and the first
		// update mirrors that normalised spec; the file keeps ingest's
		// bytes. Compare on the normalised document.
		if name == "job.json" {
			if m, ok := fileDoc.(map[string]any); ok {
				if _, has := m["owner"]; !has {
					m["owner"] = DefaultOwner
				}
			}
		}
		if !reflectEqual(fileDoc, dbDoc) {
			t.Errorf("%s: mirrored file != database document\n file: %s\n db:   %s", name, fileB, db)
		}
	}

	got := dbEvents(t, pool, id)
	want := []string{EventIngested, EventClaimed, EventFinished}
	if !reflectEqual(got, want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

func reflectEqual(a, b any) bool {
	// reflect.DeepEqual without importing reflect at every call site:
	// both sides come from encoding/json, so the comparison is on plain
	// maps, slices, strings and numbers.
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ab) == string(bb)
}

// TestDBReadsComeFromTheDatabase: with the job's whole directory gone, the
// store still answers Get and List — the database is the truth, the files
// are the mirror.
func TestDBReadsComeFromTheDatabase(t *testing.T) {
	s, _ := dbStore(t)

	const id = "pgq13-reads"
	if _, err := s.Ingest(Spec{ID: id, Title: "reads from db", Instructions: "card text"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := os.RemoveAll(s.JobDir(id)); err != nil {
		t.Fatalf("remove job dir: %v", err)
	}
	j, err := s.Get(id)
	if err != nil {
		t.Fatalf("get with the dir gone: %v", err)
	}
	if j.Title != "reads from db" || j.Instructions != "card text" || j.Status != Ready {
		t.Errorf("get = %+v, want the ingested spec ready", j)
	}
	jobs, err := s.List()
	if err != nil || len(jobs) != 1 || jobs[0].ID != id {
		t.Errorf("list = %+v (err %v), want the one job", jobs, err)
	}
	// A missing job answers the os.ErrNotExist the files mode answers.
	if _, err := s.Get("pgq13-absent"); err == nil {
		t.Error("get of an absent job succeeded")
	}
}

// TestDBListLiteStripsInstructions: the picker's walk carries no card text
// and computes the plan-worker flag in SQL; the full read path still
// returns the instructions.
func TestDBListLiteStripsInstructions(t *testing.T) {
	s, _ := dbStore(t)

	if _, err := s.Ingest(Spec{ID: "pgq13-tagged", Title: "tagged", Tags: []string{TagPlanWorker}, Instructions: "card"}); err != nil {
		t.Fatalf("ingest tagged: %v", err)
	}
	if _, err := s.Ingest(Spec{ID: "pgq13-trigger", Title: "trigger", Instructions: `{"trigger": "plan_epic", "epic": "e1"}`}); err != nil {
		t.Fatalf("ingest trigger: %v", err)
	}
	if _, err := s.Ingest(Spec{ID: "pgq13-plain", Title: "plain", Instructions: "do the thing"}); err != nil {
		t.Fatalf("ingest plain: %v", err)
	}

	lite, err := s.listLite()
	if err != nil {
		t.Fatalf("listLite: %v", err)
	}
	if len(lite) != 3 {
		t.Fatalf("listLite returned %d jobs, want 3", len(lite))
	}
	byID := map[string]Job{}
	for _, j := range lite {
		byID[j.ID] = j
	}
	for _, id := range []string{"pgq13-tagged", "pgq13-trigger", "pgq13-plain"} {
		j := byID[id]
		if j.Instructions != "" {
			t.Errorf("%s: lite spec carries instructions %q, want stripped", id, j.Instructions)
		}
	}
	if !byID["pgq13-tagged"].dbPlanWorker {
		t.Error("tagged job: dbPlanWorker false, want true")
	}
	if !byID["pgq13-trigger"].dbPlanWorker {
		t.Error("trigger job: dbPlanWorker false, want true")
	}
	if byID["pgq13-plain"].dbPlanWorker {
		t.Error("plain job: dbPlanWorker true, want false")
	}
	for _, id := range []string{"pgq13-tagged", "pgq13-trigger"} {
		if !PlanWorkerOwned(byID[id]) {
			t.Errorf("%s: PlanWorkerOwned false on the lite job, want true", id)
		}
	}
	if PlanWorkerOwned(byID["pgq13-plain"]) {
		t.Error("plain job: PlanWorkerOwned true, want false")
	}
	// The full read path keeps the card text.
	full, err := s.Get("pgq13-plain")
	if err != nil || full.Instructions != "do the thing" {
		t.Errorf("get = %+v (err %v), want the instructions back", full, err)
	}
}

// TestDBReadFileCoordination: a coordination file (a dbFiles name) reads
// back from job_files even with its file gone from disk; an artifact stays
// a disk file and never enters job_files.
func TestDBReadFileCoordination(t *testing.T) {
	s, pool := dbStore(t)

	const id = "pgq13-files"
	if _, err := s.Ingest(Spec{ID: id, Title: "files"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	body := []byte("# continuation\nresume here")
	if err := s.WriteFile(id, "continuation.md", body); err != nil {
		t.Fatalf("write continuation: %v", err)
	}
	if err := s.WriteFile(id, "output.txt", []byte("artifact")); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	var nFiles int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM job_files WHERE job_id = $1`, id).Scan(&nFiles); err != nil {
		t.Fatalf("job_files count: %v", err)
	}
	if nFiles != 1 {
		t.Errorf("job_files rows = %d, want 1 (artifacts are not mirrored)", nFiles)
	}
	// The coordination file answers from the database with its file gone.
	if err := os.Remove(filepath.Join(s.JobDir(id), "continuation.md")); err != nil {
		t.Fatalf("remove continuation: %v", err)
	}
	got, err := s.ReadFile(id, "continuation.md")
	if err != nil || string(got) != string(body) {
		t.Errorf("readFile = %q (err %v), want the job_files body", got, err)
	}
	// The artifact is still a disk file.
	got, err = s.ReadFile(id, "output.txt")
	if err != nil || string(got) != "artifact" {
		t.Errorf("readFile artifact = %q (err %v), want the disk bytes", got, err)
	}
}

// TestDBChildrenFromPostgres: the task tree answers from spec->>'parent_id',
// ordered by id, with the open count over the statuses that are still open.
func TestDBChildrenFromPostgres(t *testing.T) {
	s, _ := dbStore(t)

	if _, err := s.Ingest(Spec{ID: "pgq13-parent", Title: "parent"}); err != nil {
		t.Fatalf("ingest parent: %v", err)
	}
	for id, status := range map[string]string{
		"pgq13-c3": Waiting,
		"pgq13-c1": Done,
		"pgq13-c2": Ready,
	} {
		if _, err := s.Ingest(Spec{ID: id, Title: "child " + id, ParentID: "pgq13-parent"}); err != nil {
			t.Fatalf("ingest %s: %v", id, err)
		}
		if status != Ready {
			if err := s.SetStatus(id, State{Status: status}); err != nil {
				t.Fatalf("set %s: %v", id, err)
			}
		}
	}
	children, err := s.Children("pgq13-parent")
	if err != nil {
		t.Fatalf("children: %v", err)
	}
	var ids []string
	for _, c := range children {
		ids = append(ids, c.ID)
	}
	if !reflectEqual(ids, []string{"pgq13-c1", "pgq13-c2", "pgq13-c3"}) {
		t.Errorf("children = %v, want c1, c2, c3 in id order", ids)
	}
	n, err := s.OpenChildren("pgq13-parent")
	if err != nil {
		t.Fatalf("open children: %v", err)
	}
	if n != 2 {
		t.Errorf("open children = %d, want 2 (c2 ready, c3 waiting; c1 done is closed)", n)
	}
}

// TestDBStalledWaiting: the stalled walk reads the database — a waiting job
// past its deadline is stalled, one waiting by design (no deadline) is not,
// and a ready job is never in the list.
func TestDBStalledWaiting(t *testing.T) {
	s, _ := dbStore(t)
	now := time.Now().UTC()
	past := now.Add(-time.Hour)

	if _, err := s.Ingest(Spec{ID: "pgq13-stalled", Title: "stalled"}); err != nil {
		t.Fatalf("ingest stalled: %v", err)
	}
	if _, err := s.Ingest(Spec{ID: "pgq13-byledesign", Title: "by design"}); err != nil {
		t.Fatalf("ingest bydesign: %v", err)
	}
	if _, err := s.Ingest(Spec{ID: "pgq13-ready", Title: "ready"}); err != nil {
		t.Fatalf("ingest ready: %v", err)
	}
	if _, err := s.update("pgq13-stalled", Event{}, func(j *Job) error {
		j.State.Status = Waiting
		j.Spec.WaitUntil = &past
		return nil
	}); err != nil {
		t.Fatalf("park stalled: %v", err)
	}
	if _, err := s.update("pgq13-byledesign", Event{}, func(j *Job) error {
		j.State.Status = Waiting
		return nil
	}); err != nil {
		t.Fatalf("park bydesign: %v", err)
	}

	stalled, err := s.StalledWaiting(now)
	if err != nil {
		t.Fatalf("stalled waiting: %v", err)
	}
	if len(stalled) != 1 || stalled[0].ID != "pgq13-stalled" {
		t.Errorf("stalled = %+v, want only pgq13-stalled", stalled)
	}
}

// TestDBSettingsFromStoreSettings: a setting set through the store answers
// GetSetting with its file gone — store_settings is the truth in db mode.
func TestDBSettingsFromStoreSettings(t *testing.T) {
	s, _ := dbStore(t)

	if err := s.SetSetting(settingCloudWorkers, "3"); err != nil {
		t.Fatalf("set setting: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(s.Dir(), "settings")); err != nil {
		t.Fatalf("remove settings dir: %v", err)
	}
	v, err := s.GetSetting(settingCloudWorkers)
	if err != nil {
		t.Fatalf("get setting: %v", err)
	}
	if v != "3" {
		t.Errorf("setting = %q, want 3 (from store_settings)", v)
	}
}

// TestDBNoChangeKeepsVersion: an update fn that answers ErrNoChange writes
// nothing — no version bump, no event.
func TestDBNoChangeKeepsVersion(t *testing.T) {
	s, pool := dbStore(t)

	const id = "pgq13-nochange"
	if _, err := s.Ingest(Spec{ID: id, Title: "no change"}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if v := dbVersion(t, pool, id); v != 1 {
		t.Fatalf("version after ingest = %d, want 1", v)
	}
	if _, err := s.update(id, Event{}, func(j *Job) error { return ErrNoChange }); err != nil {
		t.Fatalf("no-change update: %v", err)
	}
	if v := dbVersion(t, pool, id); v != 1 {
		t.Errorf("version = %d after ErrNoChange, want 1", v)
	}
	if got := dbEvents(t, pool, id); !reflectEqual(got, []string{EventIngested}) {
		t.Errorf("events = %v, want only %q", got, EventIngested)
	}
}