// dbbackend_test.go — the read-path parity tests (card
// agentjob-db-read-path). They run against a fresh schema per test
// (jobdbtest) and skip without JARVIS_TEST_PG_DSN: run them with
// scripts/test-pg or set the variable by hand.
//
// The contract under test: a job upserted into Postgres and written into
// the files store reads back IDENTICALLY from both backends — same ids,
// same states, same priorities, same queue order — while the list view
// really omits the instructions field and Get really carries it.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// dbbSeed is one job written into BOTH backends by the test.
type dbbSeed struct {
	id string
	sp Spec
	st State
}

// dbbSeeds is the mixed-state set every TestDBBackend subtest reads:
// a running parent with a ready and a done child, a fix, a background
// done, three waiting jobs (deadline passed, deadline future, no
// deadline), a pinned ready job, an owner-less ready job (the mu-3
// fallback) and a failed job.
func dbbSeeds() []dbbSeed {
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	past := base.Add(-time.Hour)
	future := base.Add(time.Hour)
	instr := strings.Repeat("card text for the picker to never need ", 40)
	mk := func(i int) string { return base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339) }
	return []dbbSeed{
		{
			id: "dbb-parent",
			sp: Spec{ID: "dbb-parent", Title: "the parent", Instructions: instr,
				Class: ClassBuild, Priority: 10, CreatedAt: base, Owner: "nathan"},
			st: State{Status: Running, StartedAt: mk(1), Round: "r1"},
		},
		{
			id: "dbb-child-ready",
			sp: Spec{ID: "dbb-child-ready", Title: "ready child", Instructions: instr,
				Class: ClassBuild, Priority: 50, ParentID: "dbb-parent", RootID: "dbb-parent",
				CreatedAt: base.Add(time.Minute), Owner: "nathan"},
			st: State{Status: Ready},
		},
		{
			id: "dbb-child-done",
			sp: Spec{ID: "dbb-child-done", Title: "done child", Instructions: instr,
				Class: ClassBuild, Priority: 20, ParentID: "dbb-parent", RootID: "dbb-parent",
				CreatedAt: base.Add(2 * time.Minute), Owner: "nathan"},
			st: State{Status: Done, StartedAt: mk(3), FinishedAt: mk(4), PRURL: "https://example.invalid/pr/1"},
		},
		{
			id: "dbb-fix",
			sp: Spec{ID: "dbb-fix", Title: "a fix", Instructions: instr,
				Class: ClassFix, Priority: 100, CreatedAt: base.Add(3 * time.Minute), Owner: "nathan"},
			st: State{Status: Running, StartedAt: mk(5)},
		},
		{
			id: "dbb-bg-done",
			sp: Spec{ID: "dbb-bg-done", Title: "background", Instructions: instr,
				Class: ClassBackground, Source: "migrate", Priority: 0,
				CreatedAt: base.Add(4 * time.Minute), Owner: "nathan"},
			st: State{Status: Done, FinishedAt: mk(6)},
		},
		{
			// Stalled: waiting with a deadline already passed.
			id: "dbb-wait-stalled",
			sp: Spec{ID: "dbb-wait-stalled", Title: "stalled wait", Instructions: instr,
				Class: ClassBuild, Priority: 5, CreatedAt: base.Add(5 * time.Minute),
				Owner: "nathan", WaitOn: []string{"img1"}, WaitUntil: &past},
			st: State{Status: Waiting, WaitingSince: mk(7), WaitNote: "waiting on the photo"},
		},
		{
			// Not stalled: the deadline is still ahead.
			id: "dbb-wait-future",
			sp: Spec{ID: "dbb-wait-future", Title: "future wait", Instructions: instr,
				Class: ClassBuild, Priority: 5, CreatedAt: base.Add(6 * time.Minute),
				Owner: "nathan", WaitOn: []string{"tr-1"}, WaitUntil: &future},
			st: State{Status: Waiting, WaitingSince: mk(8)},
		},
		{
			// Not stalled: waiting by design, no deadline at all.
			id: "dbb-wait-forever",
			sp: Spec{ID: "dbb-wait-forever", Title: "no deadline", Instructions: instr,
				Class: ClassBuild, Priority: 5, CreatedAt: base.Add(7 * time.Minute), Owner: "nathan"},
			st: State{Status: Waiting, WaitingSince: mk(9)},
		},
		{
			// Pinned ready: pinKey puts it first among the ready jobs.
			id: "dbb-pinned",
			sp: Spec{ID: "dbb-pinned", Title: "pinned", Instructions: instr,
				Class: ClassBuild, Priority: 1, Pin: 3, CreatedAt: base.Add(8 * time.Minute), Owner: "nathan"},
			st: State{Status: Ready},
		},
		{
			// No owner: both backends must read it as DefaultOwner.
			id: "dbb-noowner",
			sp: Spec{ID: "dbb-noowner", Title: "ownerless", Instructions: instr,
				Class: ClassBuild, Priority: 7, CreatedAt: base.Add(9 * time.Minute)},
			st: State{Status: Ready},
		},
		{
			id: "dbb-failed",
			sp: Spec{ID: "dbb-failed", Title: "failed", Instructions: instr,
				Class: ClassFix, Priority: 3, CreatedAt: base.Add(10 * time.Minute), Owner: "nathan"},
			st: State{Status: Failed, StartedAt: mk(11), FinishedAt: mk(12), Error: "boom"},
		},
	}
}

// dbbSetup writes the seed set into both backends: the files store under
// a fresh dir (job.json + state.json, exactly what the store writes) and
// the jobs table through jobdb.UpsertJob. It returns the store; the pool
// comes from the store's own PoolFor, so the test exercises the real
// lazy-pool path.
func dbbSetup(t *testing.T) *Store {
	t.Helper()
	_, dsn := jobdbtest.NewFor(t)
	t.Setenv("JARVIS_PG_DSN", dsn)

	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	ctx := context.Background()
	pool, err := PoolFor(s)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	for _, sd := range dbbSeeds() {
		specB, err := json.Marshal(sd.sp)
		if err != nil {
			t.Fatalf("marshal spec %s: %v", sd.id, err)
		}
		stateB, err := json.Marshal(sd.st)
		if err != nil {
			t.Fatalf("marshal state %s: %v", sd.id, err)
		}
		// Files side: the job's directory with the two documents.
		if err := os.MkdirAll(s.JobDir(sd.id), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", sd.id, err)
		}
		if err := os.WriteFile(filepath.Join(s.JobDir(sd.id), "job.json"), specB, 0o644); err != nil {
			t.Fatalf("write job.json %s: %v", sd.id, err)
		}
		if err := os.WriteFile(filepath.Join(s.JobDir(sd.id), "state.json"), stateB, 0o644); err != nil {
			t.Fatalf("write state.json %s: %v", sd.id, err)
		}
		// DB side: one row, the routing columns the write path would use.
		job := Job{Spec: sd.sp, State: sd.st}
		row := jobdb.JobRow{
			ID: sd.id, Spec: specB, State: stateB,
			Pool: "default", Grp: sd.sp.Epic, Affinity: affinityFromJob(job),
		}
		if err := jobdb.UpsertJob(ctx, pool, row); err != nil {
			t.Fatalf("upsert %s: %v", sd.id, err)
		}
	}
	return s
}

// dbbIDs is the id sequence of a job slice, for order-sensitive compares.
func dbbIDs(jobs []Job) []string {
	out := make([]string, len(jobs))
	for i, j := range jobs {
		out[i] = j.ID
	}
	return out
}

func TestDBBackend(t *testing.T) {
	s := dbbSetup(t)
	seeds := dbbSeeds()
	now := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)

	// --- Get: same job from both backends, field for field -------------
	t.Run("GetParity", func(t *testing.T) {
		for _, sd := range seeds {
			fileJ, err := s.Get(sd.id)
			if err != nil {
				t.Fatalf("files Get %s: %v", sd.id, err)
			}
			dbJ, err := s.dbGet(sd.id)
			if err != nil {
				t.Fatalf("db Get %s: %v", sd.id, err)
			}
			if fileJ.ID != dbJ.ID || fileJ.Status != dbJ.Status ||
				fileJ.Priority != dbJ.Priority || fileJ.Title != dbJ.Title ||
				fileJ.Class != dbJ.Class || fileJ.Owner != dbJ.Owner ||
				fileJ.Instructions != dbJ.Instructions ||
				!fileJ.CreatedAt.Equal(dbJ.CreatedAt) {
				t.Errorf("db Get %s differs from files: %+v vs %+v", sd.id, dbJ, fileJ)
			}
			// mu-3: the owner-less job reads as DefaultOwner on both.
			if sd.id == "dbb-noowner" && dbJ.Owner != DefaultOwner {
				t.Errorf("db Get ownerless: owner = %q, want %q", dbJ.Owner, DefaultOwner)
			}
		}
		// A missing job: os.ErrNotExist on both paths.
		if _, err := s.Get("dbb-nope"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("files Get missing: err = %v, want os.ErrNotExist", err)
		}
		if _, err := s.dbGet("dbb-nope"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("db Get missing: err = %v, want os.ErrNotExist", err)
		}
	})

	// --- List: same ids in the same queue order --------------------------
	t.Run("ListParity", func(t *testing.T) {
		fileJobs, err := s.List()
		if err != nil {
			t.Fatalf("files List: %v", err)
		}
		dbJobs, err := s.dbList()
		if err != nil {
			t.Fatalf("db List: %v", err)
		}
		if len(fileJobs) != len(dbJobs) {
			t.Fatalf("List length: files %d, db %d", len(fileJobs), len(dbJobs))
		}
		fids, dids := dbbIDs(fileJobs), dbbIDs(dbJobs)
		for i := range fids {
			if fids[i] != dids[i] {
				t.Fatalf("List order differs at %d: files %q, db %q\nfiles: %v\ndb:   %v",
					i, fids[i], dids[i], fids, dids)
			}
			if fileJobs[i].Status != dbJobs[i].Status || fileJobs[i].Priority != dbJobs[i].Priority {
				t.Errorf("List[%d] %s: files (%s,%d) db (%s,%d)",
					i, fids[i], fileJobs[i].Status, fileJobs[i].Priority,
					dbJobs[i].Status, dbJobs[i].Priority)
			}
		}
	})

	// --- listLite really omits the instructions; Get carries them -------
	t.Run("LiteOmitsInstructions", func(t *testing.T) {
		dbJobs, err := s.dbList()
		if err != nil {
			t.Fatalf("db List: %v", err)
		}
		if len(dbJobs) != len(seeds) {
			t.Fatalf("db List returned %d jobs, want %d", len(dbJobs), len(seeds))
		}
		for _, j := range dbJobs {
			if j.Instructions != "" {
				t.Errorf("dbList %s: instructions present (%d bytes), want omitted by listLite",
					j.ID, len(j.Instructions))
			}
		}
		// Get is the full read: the parent's card text comes back whole.
		full, err := s.dbGet("dbb-parent")
		if err != nil {
			t.Fatalf("dbGet parent: %v", err)
		}
		if !strings.Contains(full.Instructions, "card text") {
			t.Errorf("dbGet parent: instructions = %q, want the full card text", full.Instructions)
		}
	})

	// --- Children: same children, same order, full documents -------------
	t.Run("ChildrenParity", func(t *testing.T) {
		fileCh, err := s.Children("dbb-parent")
		if err != nil {
			t.Fatalf("files Children: %v", err)
		}
		dbCh, err := s.dbChildren("dbb-parent")
		if err != nil {
			t.Fatalf("db Children: %v", err)
		}
		if len(fileCh) != 2 || len(dbCh) != 2 {
			t.Fatalf("Children length: files %d, db %d, want 2 and 2", len(fileCh), len(dbCh))
		}
		for i := range fileCh {
			if fileCh[i].ID != dbCh[i].ID || fileCh[i].Status != dbCh[i].Status ||
				fileCh[i].Priority != dbCh[i].Priority {
				t.Errorf("Children[%d]: files %+v vs db %+v", i, fileCh[i], dbCh[i])
			}
		}
		// Children carry the full documents (the caller may run a child).
		for _, c := range dbCh {
			if c.Instructions == "" {
				t.Errorf("dbChildren %s: instructions empty, want the full spec", c.ID)
			}
		}
		// A parent with no children answers nil on both paths.
		none, err := s.dbChildren("dbb-nope")
		if err != nil || len(none) != 0 {
			t.Errorf("dbChildren missing parent: (%v, %d jobs), want (nil, 0)", err, len(none))
		}
	})

	// --- StalledWaiting: the passed-deadline wait, and only it -----------
	t.Run("StalledWaitingParity", func(t *testing.T) {
		fileSt, err := s.StalledWaiting(now)
		if err != nil {
			t.Fatalf("files StalledWaiting: %v", err)
		}
		dbSt, err := s.dbStalledWaiting(now)
		if err != nil {
			t.Fatalf("db StalledWaiting: %v", err)
		}
		want := []string{"dbb-wait-stalled"}
		if len(fileSt) != 1 || fileSt[0].ID != "dbb-wait-stalled" {
			t.Fatalf("files StalledWaiting: got %v, want %v", dbbIDs(fileSt), want)
		}
		fids, dids := dbbIDs(fileSt), dbbIDs(dbSt)
		if len(fids) != len(dids) {
			t.Fatalf("StalledWaiting length: files %v, db %v", fids, dids)
		}
		for i := range fids {
			if fids[i] != dids[i] || fileSt[i].Status != dbSt[i].Status ||
				fileSt[i].Priority != dbSt[i].Priority {
				t.Errorf("StalledWaiting[%d]: files %+v vs db %+v", i, fileSt[i], dbSt[i])
			}
		}
	})
}