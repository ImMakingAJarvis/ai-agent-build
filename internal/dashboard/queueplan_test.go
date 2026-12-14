// queueplan_test.go — GET /api/queue/plan and the cloud-workers switch
// (card pq-3, parallel queue plan).
package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	if n := get(); n != 3 {
		t.Fatalf("default workers = %d, want 3", n)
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
