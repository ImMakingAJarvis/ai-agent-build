package reviewmerge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// parkJob puts a job through the real transitions into waiting on corrs:
// ingest, claim, running, yield — the same path a review sender takes when
// it parks on the review corr.
func parkJob(t *testing.T, s *agentjob.Store, id string, corrs []string) {
	t.Helper()
	sp := agentjob.Spec{
		ID:           id,
		Title:        "test job " + id,
		Branch:       "phase-test",
		Class:        agentjob.ClassBuild,
		Priority:     80,
		Instructions: "parked by the test",
	}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(id, "r1", "local", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(id, agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	if err := s.Yield(id, corrs, time.Now().Add(2*time.Hour), "parked on the review corr"); err != nil {
		t.Fatal(err)
	}
}

func statusOf(t *testing.T, s *agentjob.Store, id string) string {
	t.Helper()
	j, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return j.Status
}

func TestShouldSettle(t *testing.T) {
	mk := func(action string, merged bool, base string) Event {
		var e Event
		e.Action = action
		e.PullRequest.Merged = merged
		e.PullRequest.Base.Ref = base
		return e
	}
	for _, tc := range []struct {
		name string
		ev   Event
		want bool
	}{
		{"merged to main", mk("closed", true, "main"), true},
		{"closed not merged", mk("closed", false, "main"), false},
		{"merged to another base", mk("closed", true, "phase-x"), false},
		{"opened", mk("opened", false, "main"), false},
		{"reopened", mk("reopened", false, "main"), false},
	} {
		if got := ShouldSettle(tc.ev); got != tc.want {
			t.Errorf("%s: ShouldSettle = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCorrsFor(t *testing.T) {
	if got := CorrsFor(351); got != "rev-351-" {
		t.Errorf("CorrsFor(351) = %q", got)
	}
}

func TestSettleRecord(t *testing.T) {
	dir := t.TempDir()
	rec := reviewstate.Record{PR: 351, Branch: "phase-x", ReviewerModel: "sonnet", Token: "sonnet"}
	if err := reviewstate.Save(dir, rec); err != nil {
		t.Fatal(err)
	}
	s := Settler{Dir: dir, Now: func() time.Time { return time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC) }}

	out, err := s.Settle(351)
	if err != nil {
		t.Fatal(err)
	}
	if !out.RecordSettled || out.RecordAlready {
		t.Errorf("outcome = %+v, want RecordSettled", out)
	}
	got, err := reviewstate.Load(dir, 351)
	if err != nil {
		t.Fatal(err)
	}
	if got.SettledBy != "merge" || got.SettledAt == "" {
		t.Errorf("record not settled: %+v", got)
	}

	// Idempotent: a second settle does not re-stamp.
	out2, err := s.Settle(351)
	if err != nil {
		t.Fatal(err)
	}
	if !out2.RecordAlready || out2.RecordSettled {
		t.Errorf("second outcome = %+v, want RecordAlready", out2)
	}
	got2, _ := reviewstate.Load(dir, 351)
	if got2.SettledAt != got.SettledAt {
		t.Errorf("SettledAt moved: %q -> %q", got.SettledAt, got2.SettledAt)
	}
}

func TestSettleWakesParkedAuthor(t *testing.T) {
	dir := t.TempDir()
	data := t.TempDir()
	store, err := agentjob.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	parkJob(t, store, "job-351", []string{"rev-351-abc123"})
	// A job parked on another PR's review corr must not be touched.
	parkJob(t, store, "job-999", []string{"rev-999-xyz789"})

	s := Settler{Dir: dir, Store: store}
	out, err := s.Settle(351)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 || out.Results[0] != "job-351 rev-351-abc123" {
		t.Errorf("Results = %v", out.Results)
	}
	if len(out.Woken) != 1 || out.Woken[0] != "job-351" {
		t.Errorf("Woken = %v, want [job-351]", out.Woken)
	}
	if st := statusOf(t, store, "job-351"); st != agentjob.Ready {
		t.Errorf("job-351 status = %q, want ready", st)
	}
	if st := statusOf(t, store, "job-999"); st != agentjob.Waiting {
		t.Errorf("job-999 status = %q, want waiting (other PR's corr)", st)
	}
	// The result is recorded in the sidecar with the merge-as-approval ref.
	b, err := os.ReadFile(filepath.Join(store.JobDir("job-351"), "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res map[string]agentjob.Result
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	r, ok := res["rev-351-abc123"]
	if !ok {
		t.Fatalf("results sidecar missing the corr: %v", res)
	}
	if r.Ref == "" || len(r.Ref) < len("merge-as-approval") {
		t.Errorf("result ref = %q", r.Ref)
	}
}

func TestSettlePartialCorrsStayParked(t *testing.T) {
	dir := t.TempDir()
	data := t.TempDir()
	store, err := agentjob.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	// The job waits on this PR's review corr AND another corr: the merge
	// resolves only its own, so the job stays parked (ErrWaitOnUnmet).
	parkJob(t, store, "job-multi", []string{"rev-77-a", "rev-88-b"})

	s := Settler{Dir: dir, Store: store}
	out, err := s.Settle(77)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 {
		t.Errorf("Results = %v, want the rev-77 corr recorded", out.Results)
	}
	if len(out.Woken) != 0 {
		t.Errorf("Woken = %v, want none (a further corr is outstanding)", out.Woken)
	}
	if st := statusOf(t, store, "job-multi"); st != agentjob.Waiting {
		t.Errorf("status = %q, want waiting", st)
	}
}

func TestSettleNoRecordNoJob(t *testing.T) {
	// No record and no jobs: an empty store and an empty dir.
	data := t.TempDir()
	store, err := agentjob.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	s := Settler{Dir: t.TempDir(), Store: store}
	out, err := s.Settle(404)
	if err != nil {
		t.Fatal(err)
	}
	if out.RecordSettled || out.RecordAlready || len(out.Results) != 0 || len(out.Woken) != 0 {
		t.Errorf("outcome = %+v, want empty", out)
	}
}

func TestSettleBadPR(t *testing.T) {
	s := Settler{Dir: t.TempDir()}
	if _, err := s.Settle(0); err == nil {
		t.Fatal("Settle(0) want error")
	}
}