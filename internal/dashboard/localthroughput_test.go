package dashboard

import (
	"encoding/json"
	"fmt"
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

// TestLocalThroughputUsesConfiguredEngine pins the container wiring: the
// panel must scrape the dashboard's configured brain, not its own loopback
// interface, and reuse the key the machine panel already loaded.
func TestLocalThroughputUsesConfiguredEngine(t *testing.T) {
	end := time.Now().UTC()
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"requests":[{"time":%f,"prompt_tokens":100,"output_tokens":20,"decode_ms":1000}],"totals":{"since":%f}}`,
			float64(end.Unix()), float64(end.Add(-time.Hour).Unix()))
	}))
	defer srv.Close()

	s := newTestServer(t)
	s.engineURL = srv.URL
	s.engineAuthKey = "test-key"
	s.httpClient = srv.Client()
	// A legacy host-loopback override must not displace the explicit URL.
	t.Setenv("BRAIN_METRICS_URL", "http://127.0.0.1:1/metrics")
	t.Setenv("BRAIN_METRICS_KEY_FILE", "")

	ingestWorkerJob(t, "lr-configured", agentjob.ClassBuild, 5, "local")
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("lr-configured", agentjob.State{
		Status: agentjob.Done, RanWith: "local",
		StartedAt:  end.Add(-12 * time.Minute).Format(time.RFC3339),
		FinishedAt: end.Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}

	rep, err := s.localThroughput()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.EngineOK || len(rep.Rounds) != 1 || !rep.Rounds[0].EngineOK {
		t.Fatalf("engine metrics were not attached: %+v", rep)
	}
	if rep.Rounds[0].PromptTokens != 100 || rep.Rounds[0].OutputTokens != 20 || rep.Rounds[0].TokS != 20 {
		t.Fatalf("round metrics = %+v, want 100/20 tokens at 20 tok/s", rep.Rounds[0])
	}
	if gotPath != "/metrics" || gotAuth != "Bearer test-key" {
		t.Fatalf("scrape path/auth = %q/%q, want /metrics/Bearer test-key", gotPath, gotAuth)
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
