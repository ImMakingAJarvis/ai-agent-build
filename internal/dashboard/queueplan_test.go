// queueplan_test.go — GET /api/queue/plan and the cloud-workers switch
// (card pq-3, parallel queue plan).
package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func getQueuePlan(t *testing.T, s *Server) queuePlanResponse {
	t.Helper()
	w := httptest.NewRecorder()
	s.handleQueuePlan(w, httptest.NewRequest("GET", "/api/queue/plan", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/queue/plan: %d %s", w.Code, w.Body.String())
	}
	var r queuePlanResponse
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func planIDs(jobs []planJob) []string {
	out := make([]string, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.ID)
	}
	return out
}

func TestQueuePlanSections(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)

	ingestAgentJob(t, "qp-run", "feat", 5, nil)
	if err := st.SetStatus("qp-run", agentjob.State{
		Status: agentjob.Running, Lane: "cloud", Worker: 2,
		StartedAt: started, RanWith: "claude",
	}); err != nil {
		t.Fatal(err)
	}
	ingestAgentJob(t, "qp-ready", "feat", 5, nil)
	ingestAgentJob(t, "qp-dep", "feat", 5, []string{"qp-missing"})
	ingestAgentJob(t, "qp-back", "feat", 5, nil)
	if err := st.MarkBackoff("qp-back", "gpu busy", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "qp-brain-tag", Title: "brain", Class: "feat", Priority: 5,
		Tags: []string{agentjob.TagNeedsBrain}}); err != nil {
		t.Fatal(err)
	}

	r := getQueuePlan(t, s)

	// Running: lane, worker, driver and start time.
	if len(r.Running) != 1 || r.Running[0].ID != "qp-run" {
		t.Fatalf("running = %v", planIDs(r.Running))
	}
	rj := r.Running[0]
	if rj.Lane != "cloud" || rj.Worker != 2 || rj.Driver != "claude" || rj.StartedAt != started {
		t.Errorf("running row wrong: %+v", rj)
	}

	// Runnable now: qp-ready (the tagged needs-brain job lands in Waiting).
	if len(r.Runnable) != 1 || r.Runnable[0].ID != "qp-ready" {
		t.Fatalf("runnable = %v", planIDs(r.Runnable))
	}
	if r.Runnable[0].Group == "" {
		t.Error("runnable row has no group chip")
	}

	// Waiting: each with its structured reason.
	waiting := map[string]planJob{}
	for _, j := range r.Waiting {
		waiting[j.ID] = j
	}
	dep, ok := waiting["qp-dep"]
	if !ok || len(dep.Reasons) != 1 || dep.Reasons[0].Kind != "deps" || len(dep.Reasons[0].IDs) != 1 || dep.Reasons[0].IDs[0] != "qp-missing" {
		t.Errorf("qp-dep reasons wrong: %+v", dep)
	}
	if dep.Reason != "after qp-missing" {
		t.Errorf("qp-dep text = %q", dep.Reason)
	}
	back, ok := waiting["qp-back"]
	if !ok || len(back.Reasons) != 1 || back.Reasons[0].Kind != "backoff" || back.Reasons[0].Why != "gpu busy" {
		t.Errorf("qp-back reasons wrong: %+v", back)
	}
	if !strings.HasPrefix(back.Reason, "retry ") || !strings.Contains(back.Reason, ": gpu busy") {
		t.Errorf("qp-back text = %q", back.Reason)
	}
	if back.Reasons[0].At == "" {
		t.Error("backoff reason has no deadline (page renders it in the viewer's timezone)")
	}
	brain, ok := waiting["qp-brain-tag"]
	if !ok || len(brain.Reasons) != 1 || brain.Reasons[0].Kind != "brain" || brain.Reason != "waits for the brain" {
		t.Errorf("needs-brain job wrong: %+v", brain)
	}
}

func TestQueuePlanBlockedChains(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}

	// A three-link cascade behind a failed root, and a one-link cascade
	// behind a dep that has no store entry. The dependents are ingested
	// first: SetStatus runs the sweep, so marking the root failed parks
	// the whole chain (and the missing-dep job parks on its own ingest
	// path's next sweep).
	ingestAgentJob(t, "qp-bl-head", "build", 5, nil)
	ingestAgentJob(t, "qp-bl-a", "build", 5, []string{"qp-bl-head"})
	ingestAgentJob(t, "qp-bl-b", "build", 5, []string{"qp-bl-a"})
	ingestAgentJob(t, "qp-bl-c", "build", 5, []string{"qp-bl-b"})
	ingestAgentJob(t, "qp-bl-lonely", "build", 5, []string{"qp-bl-gone"})
	// Parked for another reason (no DepBlock): must not surface as blocked.
	ingestAgentJob(t, "qp-bl-other", "build", 5, nil)
	if err := st.SetStatus("qp-bl-other", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("qp-bl-head", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}
	// The sweep is at a fixpoint already: a second pass changes nothing.
	if changed, err := st.SweepDeps(); err != nil || len(changed) != 0 {
		t.Fatalf("second sweep: changed=%d err=%v", len(changed), err)
	}

	r := getQueuePlan(t, s)
	if len(r.Blocked) != 2 {
		t.Fatalf("blocked chains = %d: %+v", len(r.Blocked), r.Blocked)
	}

	// Biggest cascade first, nearest-root order within it.
	ch := r.Blocked[0]
	if ch.Root != "qp-bl-head" || ch.RootStatus != "failed" || ch.RootTitle != "T-qp-bl-head" {
		t.Errorf("chain head wrong: %+v", ch)
	}
	wantIDs := []string{"qp-bl-a", "qp-bl-b", "qp-bl-c"}
	if got := planIDs(ch.Jobs); len(got) != 3 || got[0] != wantIDs[0] || got[1] != wantIDs[1] || got[2] != wantIDs[2] {
		t.Errorf("chain jobs = %v, want %v", got, wantIDs)
	}
	wantBy := map[string]string{"qp-bl-a": "qp-bl-head", "qp-bl-b": "qp-bl-a", "qp-bl-c": "qp-bl-b"}
	for _, j := range ch.Jobs {
		if j.BlockedBy != wantBy[j.ID] {
			t.Errorf("%s blocked_by = %q, want %q", j.ID, j.BlockedBy, wantBy[j.ID])
		}
	}

	// The missing-dep cascade: root has no store entry.
	ch = r.Blocked[1]
	if ch.Root != "qp-bl-gone" || ch.RootStatus != "missing" || ch.RootTitle != "" {
		t.Errorf("missing chain wrong: %+v", ch)
	}
	if len(ch.Jobs) != 1 || ch.Jobs[0].ID != "qp-bl-lonely" || ch.Jobs[0].BlockedBy != "qp-bl-gone" {
		t.Errorf("missing chain jobs wrong: %+v", ch.Jobs)
	}

	// The failed root itself and the other parked job are not blocked rows.
	for _, c := range r.Blocked {
		for _, j := range c.Jobs {
			if j.ID == "qp-bl-head" || j.ID == "qp-bl-other" {
				t.Errorf("%s listed as a blocked job", j.ID)
			}
		}
	}
}

func TestQueuePlanBlockedCycleGuard(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	// A corrupt state the sweep could not produce: two parked jobs
	// dep-blocked on each other. The chain walk must terminate (visited
	// guard) and the endpoint must answer with each job at most once.
	ingestAgentJob(t, "qp-cy-a", "build", 5, []string{"qp-cy-b"})
	ingestAgentJob(t, "qp-cy-b", "build", 5, []string{"qp-cy-a"})
	for id, other := range map[string]string{"qp-cy-a": "qp-cy-b", "qp-cy-b": "qp-cy-a"} {
		if err := st.SetStatus(id, agentjob.State{Status: agentjob.Parked, DepBlock: other + ":dep-blocked"}); err != nil {
			t.Fatal(err)
		}
	}

	r := getQueuePlan(t, s)
	seen := map[string]bool{}
	for _, ch := range r.Blocked {
		for _, j := range ch.Jobs {
			if seen[j.ID] {
				t.Fatalf("job %s listed twice", j.ID)
			}
			seen[j.ID] = true
		}
	}
	if len(seen) != 2 {
		t.Fatalf("blocked jobs = %v, want both cycle jobs once", seen)
	}
}

func TestQueuePlanRejectsNonGet(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	s.handleQueuePlan(w, httptest.NewRequest("POST", "/api/queue/plan", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d", w.Code)
	}
}

func TestCloudWorkersSwitch(t *testing.T) {
	s := newTestServer(t)

	get := func() int {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleCloudWorkers(w, httptest.NewRequest("GET", "/api/cloud-workers", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET: %d %s", w.Code, w.Body.String())
		}
		var r map[string]int
		json.Unmarshal(w.Body.Bytes(), &r)
		return r["workers"]
	}
	if n := get(); n != 1 {
		t.Fatalf("default workers = %d, want 1", n)
	}

	post := func(body string) int {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleCloudWorkers(w, httptest.NewRequest("POST", "/api/cloud-workers", strings.NewReader(body)))
		return w.Code
	}
	if c := post(`{"workers":5}`); c != http.StatusOK {
		t.Fatalf("POST 5 = %d", c)
	}
	if n := get(); n != 5 {
		t.Fatalf("after POST 5: %d", n)
	}
	for _, bad := range []string{`{"workers":0}`, `{"workers":7}`, `not json`} {
		if c := post(bad); c != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", bad, c)
		}
	}
	if n := get(); n != 5 {
		t.Fatalf("rejected POST changed the count: %d", n)
	}
}

// TestQueuePlanWaitingEdges covers the waiting-side branches the section
// test does not: several unmet deps joined in one reason text, a job
// carrying both a deps and a backoff reason (the " · " join), and a
// Plane run_task entry the picker never offers (the external reason).
func TestQueuePlanWaitingEdges(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	ingestAgentJob(t, "qp-we-x", "build", 5, nil)
	ingestAgentJob(t, "qp-we-y", "build", 5, nil)
	ingestAgentJob(t, "qp-we-two", "build", 5, []string{"qp-we-x", "qp-we-y"})
	ingestAgentJob(t, "qp-we-both", "build", 5, []string{"qp-we-miss"})
	if err := st.MarkBackoff("qp-we-both", "gpu busy", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// A Plane run_task entry: ready, no reasons of its own, and never
	// offered to the picker (TaskRunnerOwned) — the external reason.
	ingestAgentJob(t, "plane-run_task-we", "build", 5, nil)

	r := getQueuePlan(t, s)
	waiting := map[string]planJob{}
	for _, j := range r.Waiting {
		waiting[j.ID] = j
	}
	two, ok := waiting["qp-we-two"]
	if !ok || len(two.Reasons) != 1 || len(two.Reasons[0].IDs) != 2 {
		t.Fatalf("qp-we-two reasons wrong: %+v", two)
	}
	if two.Reason != "after qp-we-x, qp-we-y" {
		t.Errorf("qp-we-two text = %q", two.Reason)
	}
	both, ok := waiting["qp-we-both"]
	if !ok || len(both.Reasons) != 2 || both.Reasons[0].Kind != "deps" || both.Reasons[1].Kind != "backoff" {
		t.Fatalf("qp-we-both reasons wrong: %+v", both)
	}
	if !strings.HasPrefix(both.Reason, "after qp-we-miss · retry ") || !strings.HasSuffix(both.Reason, ": gpu busy") {
		t.Errorf("qp-we-both text = %q", both.Reason)
	}
	ext, ok := waiting["plane-run_task-we"]
	if !ok || len(ext.Reasons) != 1 || ext.Reasons[0].Kind != "external" || ext.Reason != "not offered to the picker" {
		t.Errorf("external job wrong: %+v", ext)
	}
}

// TestQueuePlanRunningOrder covers the running-section sort the single
// running job never exercises: oldest start first, a job without a start
// time sorts last, and an empty RanWith falls back to the spec driver.
func TestQueuePlanRunningOrder(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ingestAgentJob(t, "qp-ro-old", "build", 5, nil)
	ingestAgentJob(t, "qp-ro-new", "build", 5, nil)
	ingestAgentJob(t, "qp-ro-none", "build", 5, nil)
	if _, err := st.Ingest(agentjob.Spec{ID: "qp-ro-fb", Title: "T-qp-ro-fb", Class: "build",
		Priority: 5, Driver: "igpu"}); err != nil {
		t.Fatal(err)
	}
	st.SetStatus("qp-ro-fb", agentjob.State{Status: agentjob.Running, StartedAt: now.Add(-time.Hour).Format(time.RFC3339)})
	st.SetStatus("qp-ro-old", agentjob.State{Status: agentjob.Running, StartedAt: now.Add(-30 * time.Minute).Format(time.RFC3339)})
	st.SetStatus("qp-ro-new", agentjob.State{Status: agentjob.Running, StartedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)})
	st.SetStatus("qp-ro-none", agentjob.State{Status: agentjob.Running})

	r := getQueuePlan(t, s)
	want := []string{"qp-ro-fb", "qp-ro-old", "qp-ro-new", "qp-ro-none"}
	if got := planIDs(r.Running); len(got) != 4 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("running = %v, want %v", got, want)
	}
	// RanWith empty: the row's driver is the spec's, not "".
	if r.Running[0].Driver != "igpu" {
		t.Errorf("fallback driver = %q, want igpu", r.Running[0].Driver)
	}
}

// TestQueuePlanBlockedBranching covers the cascade shapes the linear test
// does not: one root blocking several cards at the SAME depth (the
// parallel-card case — a failed entry parks siblings, not just a chain),
// the within-chain id tie-break that only decides when two entries share
// a depth, the equal-size chain ordering (root id), and a skipped root.
func TestQueuePlanBlockedBranching(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	// One failed root with a branching cascade: two depth-1 siblings
	// (ingested out of id order — the tie-break must sort them, not keep
	// ingest order) and one depth-2 grandchild behind a sibling.
	ingestAgentJob(t, "qp-br-root", "build", 5, nil)
	ingestAgentJob(t, "qp-br-zulu", "build", 5, []string{"qp-br-root"})
	ingestAgentJob(t, "qp-br-alpha", "build", 5, []string{"qp-br-root"})
	ingestAgentJob(t, "qp-br-deep", "build", 5, []string{"qp-br-zulu"})
	if err := st.SetStatus("qp-br-root", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}
	// Two more one-job chains of equal size: a skipped root and a second
	// failed root. Equal chain lengths fall through to the root-id
	// tie-break, so qp-br-another must sort before qp-br-skip.
	ingestAgentJob(t, "qp-br-skip", "build", 5, nil)
	ingestAgentJob(t, "qp-br-only", "build", 5, []string{"qp-br-skip"})
	ingestAgentJob(t, "qp-br-another", "build", 5, nil)
	ingestAgentJob(t, "qp-br-solo", "build", 5, []string{"qp-br-another"})
	if err := st.SetStatus("qp-br-skip", agentjob.State{Status: agentjob.Skipped}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("qp-br-another", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}

	r := getQueuePlan(t, s)
	if len(r.Blocked) != 3 {
		t.Fatalf("blocked chains = %d: %+v", len(r.Blocked), r.Blocked)
	}
	// Biggest cascade first, then equal-size chains by root id.
	wantRoots := []string{"qp-br-root", "qp-br-another", "qp-br-skip"}
	for i, want := range wantRoots {
		if r.Blocked[i].Root != want {
			t.Errorf("chain %d root = %q, want %q", i, r.Blocked[i].Root, want)
		}
	}
	ch := r.Blocked[0]
	if ch.RootStatus != "failed" {
		t.Errorf("root status = %q, want failed", ch.RootStatus)
	}
	// Depth first, then id: the siblings alpha < zulu at depth 1, the
	// grandchild last at depth 2.
	wantJobs := []string{"qp-br-alpha", "qp-br-zulu", "qp-br-deep"}
	if got := planIDs(ch.Jobs); len(got) != 3 || got[0] != wantJobs[0] || got[1] != wantJobs[1] || got[2] != wantJobs[2] {
		t.Errorf("branching chain jobs = %v, want %v", got, wantJobs)
	}
	if r.Blocked[2].RootStatus != "skipped" {
		t.Errorf("skipped root status = %q", r.Blocked[2].RootStatus)
	}
	if len(r.Blocked[1].Jobs) != 1 || r.Blocked[1].Jobs[0].ID != "qp-br-solo" {
		t.Errorf("qp-br-another chain wrong: %+v", r.Blocked[1].Jobs)
	}
}

// TestQueuePlanNoCloudDriverOff pins the stranded-job marker: a ready job
// whose spec driver is a paid cloud driver, while the owner's no-cloud flag
// ($JARVIS_CONF/no-cloud) is set, stays in the picker's order but is marked
// driver_off — agent-cloud idles on the flag and agent-run's local lane
// excludes cloud drivers, so nothing will ever run it — and carries a
// "driver-off" waiting reason when it waits on something else anyway. The
// six opus plan jobs that sat ready for a week (2026-12-13 → 12-20) are
// exactly this case. Local-driver jobs are never marked, and clearing the
// flag clears every mark.
func TestQueuePlanNoCloudDriverOff(t *testing.T) {
	s := newTestServer(t)
	conf := t.TempDir()
	t.Setenv("JARVIS_CONF", conf)
	flag := filepath.Join(conf, "no-cloud")

	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	ingest := func(id, driver string, deps []string) {
		t.Helper()
		if _, err := st.Ingest(agentjob.Spec{ID: id, Title: "T-" + id, Class: "build",
			Priority: 5, Driver: driver, DependsOn: deps}); err != nil {
			t.Fatal(err)
		}
	}
	ingest("qpc-opus", "opus", nil)
	ingest("qpc-sonnet", "sonnet", nil)
	ingest("qpc-local", "", nil)
	ingest("qpc-dep", "opus", []string{"qpc-missing"})

	all := func(r queuePlanResponse) map[string]planJob {
		byID := map[string]planJob{}
		for _, j := range append(append(append([]planJob{}, r.Running...), r.Runnable...), r.Waiting...) {
			byID[j.ID] = j
		}
		return byID
	}

	// Flag set: the cloud jobs are marked, the local one is not, and the
	// dep-blocked cloud job carries both reasons.
	if err := os.WriteFile(flag, []byte("paid drivers off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	byID := all(getQueuePlan(t, s))
	if !byID["qpc-opus"].DriverOff || !byID["qpc-sonnet"].DriverOff {
		t.Errorf("cloud jobs not marked: opus=%+v sonnet=%+v", byID["qpc-opus"], byID["qpc-sonnet"])
	}
	if byID["qpc-local"].DriverOff {
		t.Errorf("local job marked: %+v", byID["qpc-local"])
	}
	dep := byID["qpc-dep"]
	var driverOff bool
	for _, reason := range dep.Reasons {
		if reason.Kind == "driver-off" && reason.Why == "opus" {
			driverOff = true
		}
	}
	if !driverOff {
		t.Errorf("qpc-dep missing the driver-off reason: %+v", dep.Reasons)
	}
	if !strings.Contains(dep.Reason, "driver opus is off (no-cloud flag)") {
		t.Errorf("qpc-dep reason text = %q", dep.Reason)
	}

	// Flag cleared: no marks and no reasons anywhere.
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	for id, j := range all(getQueuePlan(t, s)) {
		if j.DriverOff {
			t.Errorf("%s still marked after the flag cleared", id)
		}
		for _, reason := range j.Reasons {
			if reason.Kind == "driver-off" {
				t.Errorf("%s still carries a driver-off reason", id)
			}
		}
	}
}
