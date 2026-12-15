// mirror_test.go — the db-mode write and mirror tests (card
// agentjob-db-mirror). They run against a fresh schema per test
// (jobdbtest) and skip without JARVIS_TEST_PG_DSN, like the read-path
// tests.
//
// The contract under test: in db mode a write goes through the FOR UPDATE
// transaction, and the local files are a faithful mirror of the committed
// row — job.json and state.json match the row's spec and state field for
// field, the job_files rows land on disk, mirroring twice changes nothing,
// and a mirror failure never fails the caller's committed write (it is
// logged with MirrorLogPrefix).
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// mirrorSetup opens a store in db mode against a fresh schema. The env
// var must be set BEFORE Open: resolveMode reads it, and a files-mode
// store never reaches PoolFor.
func mirrorSetup(t *testing.T) *Store {
	t.Helper()
	_, dsn := jobdbtest.NewFor(t)
	t.Setenv("JARVIS_PG_DSN", dsn)
	t.Setenv(EnvJobsBackend, string(ModeDB))

	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if s.Mode() != ModeDB {
		t.Fatalf("mode = %q, want %q", s.Mode(), ModeDB)
	}
	return s
}

// mirrorRow reads one job's committed spec/state bytes straight from the
// table — the source of truth the mirror answers from.
func mirrorRow(t *testing.T, s *Store, id string) (specB []byte, stateB []byte) {
	t.Helper()
	pool, err := PoolFor(s)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	err = pool.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).
		Scan(&specB, &stateB)
	if err != nil {
		t.Fatalf("select row %s: %v", id, err)
	}
	return specB, stateB
}

// mirrorAssertFilesMatchRow unmarshals the mirrored job.json and
// state.json and compares them to the row field for field.
func mirrorAssertFilesMatchRow(t *testing.T, s *Store, id string) {
	t.Helper()
	specB, stateB := mirrorRow(t, s, id)
	var wantSpec Spec
	var wantState State
	if err := json.Unmarshal(specB, &wantSpec); err != nil {
		t.Fatalf("unmarshal row spec %s: %v", id, err)
	}
	if err := json.Unmarshal(stateB, &wantState); err != nil {
		t.Fatalf("unmarshal row state %s: %v", id, err)
	}
	gotJob := filepath.Join(s.JobDir(id), "job.json")
	gotState := filepath.Join(s.JobDir(id), "state.json")
	b, err := os.ReadFile(gotJob)
	if err != nil {
		t.Fatalf("read mirrored job.json %s: %v", id, err)
	}
	var gotSpec Spec
	if err := json.Unmarshal(b, &gotSpec); err != nil {
		t.Fatalf("unmarshal mirrored job.json %s: %v", id, err)
	}
	if !reflect.DeepEqual(gotSpec, wantSpec) {
		t.Errorf("job.json of %s does not match the row spec:\n got %+v\nwant %+v", id, gotSpec, wantSpec)
	}
	b, err = os.ReadFile(gotState)
	if err != nil {
		t.Fatalf("read mirrored state.json %s: %v", id, err)
	}
	var gotState2 State
	if err := json.Unmarshal(b, &gotState2); err != nil {
		t.Fatalf("unmarshal mirrored state.json %s: %v", id, err)
	}
	if !reflect.DeepEqual(gotState2, wantState) {
		t.Errorf("state.json of %s does not match the row state:\n got %+v\nwant %+v", id, gotState2, wantState)
	}
}

// TestMirrorIngest: Ingest in db mode puts the row in first and mirrors
// both documents from the committed row; the mirrored files match the row
// field for field.
func TestMirrorIngest(t *testing.T) {
	s := mirrorSetup(t)
	sp := Spec{
		ID: "mirror-ingest", Title: "ingest mirror", Instructions: "do the thing",
		Class: ClassFix, Priority: 42, Owner: "nathan",
		Tags: []string{"photo"}, CreatedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC),
	}
	added, err := s.Ingest(sp)
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if !added {
		t.Fatal("ingest: added = false, want true")
	}
	mirrorAssertFilesMatchRow(t, s, sp.ID)

	// Idempotent: a second ingest changes nothing and answers false.
	added, err = s.Ingest(sp)
	if err != nil || added {
		t.Fatalf("second ingest = (%v, %v), want (false, nil)", added, err)
	}
}

// TestMirrorSetStatus: SetStatus in db mode commits through the FOR UPDATE
// transaction and the files are rewritten from the committed row — new
// status, new fields, all matching.
func TestMirrorSetStatus(t *testing.T) {
	s := mirrorSetup(t)
	sp := Spec{ID: "mirror-status", Title: "status mirror", Instructions: "run",
		Class: ClassBuild, Priority: 10, Owner: "nathan",
		CreatedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	st := State{Status: Done, StartedAt: "2026-12-15T10:00:00Z",
		FinishedAt: "2026-12-15T11:00:00Z", PRURL: "https://example.invalid/pr/9"}
	if err := s.SetStatus(sp.ID, st); err != nil {
		t.Fatalf("set status: %v", err)
	}
	mirrorAssertFilesMatchRow(t, s, sp.ID)

	// The read path agrees: Get answers the committed row, not the files.
	j, err := s.Get(sp.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != Done || j.PRURL != st.PRURL {
		t.Errorf("get = %+v, want status %q pr %q", j.State, Done, st.PRURL)
	}
}

// TestMirrorDbFiles: the job_files rows mirror to the job's directory —
// continuation.json and a markdown file land on disk byte for byte, and a
// row that shadows a store-owned name (job.json) is skipped, never
// clobbering the committed document.
func TestMirrorDbFiles(t *testing.T) {
	s := mirrorSetup(t)
	sp := Spec{ID: "mirror-files", Title: "file mirror", Instructions: "x",
		Class: ClassBuild, Priority: 10, Owner: "nathan",
		CreatedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	ctx := context.Background()
	pool, err := PoolFor(s)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	cont := []byte(`{"note":"resume here"}`)
	md := []byte("# handoff\n\nfirst thing on return\n")
	for name, body := range map[string][]byte{
		"continuation.json": cont,
		"handoff.md":        md,
		"job.json":          []byte(`{"clobbered":true}`), // shadow: skipped
	} {
		if err := jobdb.PutFile(ctx, pool, sp.ID, name, body); err != nil {
			t.Fatalf("put file %s: %v", name, err)
		}
	}
	s.mirrorJob(sp.ID)

	got, err := os.ReadFile(filepath.Join(s.JobDir(sp.ID), "continuation.json"))
	if err != nil || string(got) != string(cont) {
		t.Fatalf("continuation.json = (%q, %v), want %q", got, err, cont)
	}
	got, err = os.ReadFile(filepath.Join(s.JobDir(sp.ID), "handoff.md"))
	if err != nil || string(got) != string(md) {
		t.Fatalf("handoff.md = (%q, %v), want %q", got, err, md)
	}
	jobB, err := os.ReadFile(filepath.Join(s.JobDir(sp.ID), "job.json"))
	if err != nil {
		t.Fatalf("read job.json: %v", err)
	}
	if strings.Contains(string(jobB), "clobbered") {
		t.Error("job.json was clobbered by a job_files row named job.json")
	}
	mirrorAssertFilesMatchRow(t, s, sp.ID)
}

// TestMirrorIdempotent: mirroring the same committed row twice leaves the
// same bytes on disk and logs nothing.
func TestMirrorIdempotent(t *testing.T) {
	s := mirrorSetup(t)
	sp := Spec{ID: "mirror-idem", Title: "idempotent", Instructions: "x",
		Class: ClassBuild, Priority: 10, Owner: "nathan",
		CreatedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	first, err := os.ReadFile(filepath.Join(s.JobDir(sp.ID), "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	s.mirrorJob(sp.ID)
	s.mirrorJob(sp.ID)
	second, err := os.ReadFile(filepath.Join(s.JobDir(sp.ID), "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	if string(first) != string(second) {
		t.Errorf("state.json changed across mirrors:\n first %s\nsecond %s", first, second)
	}
	if b, err := os.ReadFile(filepath.Join(s.dir, "jobdb-errors.log")); err == nil {
		t.Errorf("mirror logged errors it should not have: %s", b)
	}
}

// TestMirrorNeverFailsCaller: mirrorJob on a job with no row does not
// panic and does not return — it logs with the stable MirrorLogPrefix so
// a counter can watch it. (A write's committed result never depends on
// the mirror: writeThroughDB calls it after commit and ignores nothing.)
func TestMirrorNeverFailsCaller(t *testing.T) {
	s := mirrorSetup(t)
	s.mirrorJob("mirror-no-such-job") // must not panic
	b, err := os.ReadFile(filepath.Join(s.dir, "jobdb-errors.log"))
	if err != nil {
		t.Fatalf("read jobdb-errors.log: %v", err)
	}
	if !strings.Contains(string(b), MirrorLogPrefix) {
		t.Errorf("jobdb-errors.log lacks %q:\n%s", MirrorLogPrefix, b)
	}
	if !strings.Contains(string(b), "mirror-no-such-job") {
		t.Errorf("jobdb-errors.log lacks the job id:\n%s", b)
	}

	// And a write to a missing job fails the caller (row absent) without
	// touching the mirror log.
	err = s.writeThroughDB("mirror-no-such-job", func(j *Job) error { return nil })
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("writeThroughDB missing row = %v, want an os.ErrNotExist error", err)
	}
}

// TestMirrorHold: Hold in db mode parks a ready job, clears its pin and
// mirrors — all in one transaction, so the files match the row.
func TestMirrorHold(t *testing.T) {
	s := mirrorSetup(t)
	sp := Spec{ID: "mirror-hold", Title: "hold mirror", Instructions: "x",
		Class: ClassBuild, Priority: 10, Pin: 3, Owner: "nathan",
		CreatedAt: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := s.Hold(sp.ID, "  owner said so  "); err != nil {
		t.Fatalf("hold: %v", err)
	}
	mirrorAssertFilesMatchRow(t, s, sp.ID)
	j, err := s.Get(sp.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != Parked || !j.Held || j.HeldReason != "owner said so" || j.Pin != 0 {
		t.Errorf("hold = %+v (status %q held %v reason %q pin %d)",
			j.State, j.Status, j.Held, j.HeldReason, j.Pin)
	}
	// A second hold is refused: the job is parked, not ready.
	if err := s.Hold(sp.ID, "again"); err == nil {
		t.Error("second hold succeeded, want the not-ready error")
	}
}
