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