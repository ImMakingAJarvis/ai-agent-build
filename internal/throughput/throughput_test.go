package throughput

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// writeRound puts one finished job in the store with the fields Collect
// reads: the driver it ran with, its wall time, and the slot it leased.
func writeRound(t *testing.T, st *agentjob.Store, id, ranWith, status string, start, end time.Time, slot *int) {
	t.Helper()
	if _, err := st.Ingest(agentjob.Spec{ID: id, Title: id, Driver: "local"}); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	err := st.SetStatus(id, agentjob.State{
		Status:     status,
		RanWith:    ranWith,
		StartedAt:  start.UTC().Format(time.RFC3339),
		FinishedAt: end.UTC().Format(time.RFC3339),
		Slot:       slot,
	})
	if err != nil {
		t.Fatalf("set status %s: %v", id, err)
	}
}

func TestCollectFiltersAndWindows(t *testing.T) {
	st, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	slot := 1
	base := fixedNow.Add(-3 * time.Hour)
	// A local round inside the window, a cloud round (not the local lane),
	// a local round still running, and a local round older than the window.
	writeRound(t, st, "local-1", "local", agentjob.Done, base, base.Add(10*time.Minute), &slot)
	writeRound(t, st, "cloud-1", "sonnet", agentjob.Done, base, base.Add(10*time.Minute), nil)
	writeRound(t, st, "running-1", "local", agentjob.Running, base, base, nil)
	writeRound(t, st, "old-1", "local", agentjob.Done, base.Add(-48*time.Hour), base.Add(-48*time.Hour).Add(5*time.Minute), nil)

	rounds, err := Collect(st, fixedNow.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) != 1 || rounds[0].ID != "local-1" {
		ids := make([]string, len(rounds))
		for i, r := range rounds {
			ids[i] = r.ID
		}
		t.Fatalf("rounds = %v, want [local-1]", ids)
	}
	if rounds[0].Wall != 10*time.Minute {
		t.Fatalf("wall = %s", rounds[0].Wall)
	}
	if rounds[0].Slot == nil || *rounds[0].Slot != 1 {
		t.Fatalf("slot = %v, want 1", rounds[0].Slot)
	}
	if rounds[0].Concurrency != 1 {
		t.Fatalf("concurrency = %d, want 1", rounds[0].Concurrency)
	}
}

func TestAttachSumsTheRoundsWindow(t *testing.T) {
	r := Round{
		ID: "r", StartedAt: fixedNow.Add(-30 * time.Minute), FinishedAt: fixedNow,
	}
	w := MetricsWindow{
		Since: fixedNow.Add(-time.Hour),
		Requests: []EngineRequest{
			{Time: fixedNow.Add(-25 * time.Minute), PromptTokens: 1000, OutputTokens: 100, DecodeMS: 1000},
			{Time: fixedNow.Add(-10 * time.Minute), PromptTokens: 2000, OutputTokens: 300, DecodeMS: 2000},
			// Before the round started: another round's, or chat's.
			{Time: fixedNow.Add(-40 * time.Minute), PromptTokens: 9999, OutputTokens: 9999, DecodeMS: 9999},
		},
	}
	got := Attach([]Round{r}, w)[0]
	if !got.EngineOK {
		t.Fatal("EngineOK = false")
	}
	if got.PromptTokens != 3000 || got.OutputTokens != 400 {
		t.Fatalf("tokens = %d/%d, want 3000/400", got.PromptTokens, got.OutputTokens)
	}
	if got.DecodeSec != 3 {
		t.Fatalf("decode = %vs", got.DecodeSec)
	}
	if got.TokS != 400.0/3.0 {
		t.Fatalf("tok/s = %v", got.TokS)
	}
}

func TestAttachLeavesUncoveredRoundsAlone(t *testing.T) {
	r := Round{ID: "r", StartedAt: fixedNow.Add(-48 * time.Hour), FinishedAt: fixedNow.Add(-47 * time.Hour)}
	w := MetricsWindow{
		Since:    fixedNow.Add(-time.Hour),
		Requests: []EngineRequest{{Time: fixedNow.Add(-10 * time.Minute), OutputTokens: 10, DecodeMS: 100}},
	}
	got := Attach([]Round{r}, w)[0]
	if got.EngineOK || got.OutputTokens != 0 {
		t.Fatalf("a round the engine log does not cover got numbers: %+v", got)
	}
}

func TestByHourFillsEmptyHours(t *testing.T) {
	mk := func(id string, minAgo int) Round {
		end := fixedNow.Add(-time.Duration(minAgo) * time.Minute)
		return Round{ID: id, FinishedAt: end, StartedAt: end.Add(-5 * time.Minute),
			OutputTokens: 100, Concurrency: 1}
	}
	hours := ByHour([]Round{mk("a", 130), mk("b", 10), mk("c", 5)}, fixedNow.Add(-3*time.Hour), fixedNow)
	if len(hours) < 3 {
		t.Fatalf("hours = %d, want the empty ones filled in", len(hours))
	}
	// 12:00 sharp is the clock, so the two recent rounds fall in the 11:00
	// hour and the 10:00 hour (130 min back) stands alone.
	var h10, h11 Hour
	for _, h := range hours {
		switch h.At.Hour() {
		case 10:
			h10 = h
		case 11:
			h11 = h
		}
	}
	if h10.Jobs != 0 {
		t.Fatalf("10:00 = %+v, want the empty hour filled with zeros", h10)
	}
	if h11.Jobs != 2 || h11.OutputTokens != 200 {
		t.Fatalf("11:00 = %+v, want 2 jobs / 200 tokens", h11)
	}
}

func TestSummarySplitsOneAndTwo(t *testing.T) {
	solo := soloRound("solo", time.Hour, 200)
	a, b := pair(t, 10*time.Minute, 150, 150)[0], pair(t, 10*time.Minute, 150, 150)[1]
	one, two := Summary([]Round{solo, a, b})
	if one.Rounds != 1 || one.Measured != 1 || one.MedianTokS != 200 {
		t.Fatalf("one-worker side = %+v", one)
	}
	if two.Rounds != 2 || two.Workers != 2 {
		t.Fatalf("two-worker side = %+v", two)
	}
	if two.JobsPerHour <= 0 {
		t.Fatalf("jobs/hour = %v", two.JobsPerHour)
	}
}

func TestBaselineNeedsMinSamples(t *testing.T) {
	rounds := []Round{
		soloRound("a", time.Hour, 200), soloRound("b", 2*time.Hour, 200),
		soloRound("c", 3*time.Hour, 200), soloRound("d", 4*time.Hour, 200),
	}
	b := BaselineOf(rounds, fixedNow, 7*24*time.Hour, MinBaselineSamples)
	if b.Samples != 4 {
		t.Fatalf("samples = %d", b.Samples)
	}
	// A round from eight days ago is outside the baseline window.
	rounds = append(rounds, soloRound("e", 8*24*time.Hour, 999))
	b = BaselineOf(rounds, fixedNow, 7*24*time.Hour, MinBaselineSamples)
	if b.Samples != 4 {
		t.Fatalf("samples = %d, want the stale round dropped", b.Samples)
	}
}

// TestCollectSkipsRoundWithoutStart pins the improve-lw5 fix: a finished
// local job whose store never recorded a started_at (a deploy or plan job,
// say) has no window to attribute. Before the fix its wall was end minus
// the zero time — an int64-max overflow — and its window overlapped every
// other round, so the concurrency count and the 1-vs-2 split came out
// nonsense (every round "parallel", jobs/hour absurd).
func TestCollectSkipsRoundWithoutStart(t *testing.T) {
	st, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := fixedNow.Add(-2 * time.Hour)
	writeRound(t, st, "ok-1", "local", agentjob.Done, base, base.Add(10*time.Minute), nil)
	if _, err := st.Ingest(agentjob.Spec{ID: "nostart-1", Title: "nostart-1", Driver: "local"}); err != nil {
		t.Fatal(err)
	}
	err = st.SetStatus("nostart-1", agentjob.State{
		Status:     agentjob.Done,
		RanWith:    "local",
		FinishedAt: base.Add(30 * time.Minute).UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	rounds, err := Collect(st, fixedNow.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) != 1 || rounds[0].ID != "ok-1" {
		ids := make([]string, len(rounds))
		for i, r := range rounds {
			ids[i] = r.ID
		}
		t.Fatalf("rounds = %v, want [ok-1]", ids)
	}
}

// TestEngineWindowAsksForJSON pins the improve-lw5 fix: Strata
// content-negotiates /metrics — an openmetrics/text Accept gets the
// Prometheus "#" stream, which fails to JSON-decode and silently zeroes
// every round's tok/s (engine_ok=false everywhere, the note reads
// "invalid character '#'"). The scrape must ask for JSON.
func TestEngineWindowAsksForJSON(t *testing.T) {
	var gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"requests":[{"time":1797244092.4,"prompt_tokens":58061,"output_tokens":1614,"decode_ms":5979.3}],"totals":{"since":1797128382}}`)
	}))
	defer srv.Close()
	e := &Engine{URL: srv.URL, KeyFile: "/nonexistent-key-file"}
	win, err := e.Window(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept = %q, want application/json", gotAccept)
	}
	if len(win.Requests) != 1 || win.Requests[0].OutputTokens != 1614 || win.Requests[0].DecodeMS != 5979.3 {
		t.Fatalf("requests = %+v", win.Requests)
	}
	if win.Since.IsZero() {
		t.Fatal("since = zero, want the engine's totals.since")
	}
}
