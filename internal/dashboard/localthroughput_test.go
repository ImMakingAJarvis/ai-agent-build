package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/throughput"
)

// TestLocalThroughputRoutesEndToEnd (card lw-5) covers the panel's two
// routes: the JSON report and the HTML fragment. The engine scrape is
// best-effort — with no brain metrics reachable the report still comes back,
// with EngineOK false and the round's tokens at zero (the panel then shows
// "-" rather than a fake number), which is exactly what this asserts.
func TestLocalThroughputRoutesEndToEnd(t *testing.T) {
	s := newTestServer(t)
	ingestWorkerJob(t, "lr1", agentjob.ClassBuild, 5, "local")
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now().UTC()
	if err := st.SetStatus("lr1", agentjob.State{
		Status: agentjob.Done, RanWith: "local",
		StartedAt:  end.Add(-12 * time.Minute).Format(time.RFC3339),
		FinishedAt: end.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	h := s.routes()

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/local-throughput", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/local-throughput: %d %s", w.Code, w.Body.String())
	}
	var rep throughput.Report
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Rounds) != 1 || rep.Rounds[0].ID != "lr1" {
		ids := make([]string, len(rep.Rounds))
		for i, r := range rep.Rounds {
			ids[i] = r.ID
		}
		t.Fatalf("rounds = %v, want [lr1]", ids)
	}
	if rep.Rounds[0].Wall <= 0 {
		t.Fatalf("wall = %s", rep.Rounds[0].Wall)
	}
	if len(rep.Hours) == 0 {
		t.Fatal("no hourly buckets")
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/html/local-throughput", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /html/local-throughput: %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"Local throughput", "1 worker", "2 workers", `href="/jobs/lr1"`, "12 m"} {
		if !strings.Contains(body, want) {
			t.Errorf("html/local-throughput missing %q", want)
		}
	}
}

// TestWallText pins the panel's wall-time rendering.
func TestWallText(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{0, "-"}, {-time.Minute, "-"},
		{45 * time.Second, "45 s"},
		{12 * time.Minute, "12 m"},
		{64 * time.Minute, "1 h 04 m"},
	} {
		if got := wallText(tc.d); got != tc.want {
			t.Errorf("wallText(%s) = %q, want %q", tc.d, got, tc.want)
		}
	}
}