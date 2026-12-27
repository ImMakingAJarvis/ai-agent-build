package dashboard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBenchPhase(t *testing.T) {
	rows := func(status ...string) []queueRow {
		var out []queueRow
		for i, s := range status {
			out = append(out, queueRow{ID: i + 1, Status: s})
		}
		return out
	}
	brainIn := benchWindow{}
	ours := benchWindow{Open: true, Ours: true}
	other := benchWindow{Open: true, For: []string{"game"}}
	for _, tc := range []struct {
		name  string
		alive bool
		runs  []queueRow
		win   benchWindow
		want  string
	}{
		{"dead runner beats its last snapshot", false, rows("running"), ours, benchPhaseDown},
		{"nothing queued", true, rows("done", "failed", "cancelled"), brainIn, benchPhaseIdle},
		{"somebody else's window, nothing queued", true, nil, other, benchPhaseIdle},
		{"queued, brain still in", true, rows("queued"), brainIn, benchPhaseWaiting},
		{"queued behind a game", true, rows("queued"), other, benchPhaseBlocked},
		{"between two runs", true, rows("queued", "done"), ours, benchPhaseStarting},
		{"in flight", true, rows("queued", "running"), ours, benchPhaseRunning},
		{"last run over", true, rows("done"), ours, benchPhaseRestoring},
	} {
		if got := benchPhase(queueInfo{Alive: tc.alive, Runs: tc.runs}, tc.win); got != tc.want {
			t.Errorf("%s: phase = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLoadBenchWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swap-window.json")
	if w := loadBenchWindow(path); w.Open || w.Ours || w.For == nil {
		t.Errorf("no file = %+v, want the brain in and a non-null for list", w)
	}
	benchWriteJSON(t, path, `{"for":["gpu-bench"],"opened_at":"2026-12-22T10:00:00Z"}`)
	if w := loadBenchWindow(path); !w.Open || !w.Ours || w.OpenedAt != "2026-12-22T10:00:00Z" {
		t.Errorf("bench window = %+v", w)
	}
	benchWriteJSON(t, path, `{"for":["game"]}`)
	if w := loadBenchWindow(path); !w.Open || w.Ours {
		t.Errorf("game window = %+v", w)
	}
}

// TestLoadBenchRequests: waiting requests, and refused ones with the runner's
// reason; temp files and old refusals stay out.
func TestLoadBenchRequests(t *testing.T) {
	data := benchData(t)
	dir := filepath.Join(data, "requests")
	rejected := filepath.Join(dir, "rejected")
	if err := os.MkdirAll(rejected, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := writeBenchRequest(data, "submit", map[string]any{"action": "submit", "recipes": []string{"nano-ultra"}}); err != nil {
		t.Fatal(err)
	}
	benchWriteJSON(t, filepath.Join(dir, ".pending-1.json"), `{"action":"submit","recipes":["half"]}`)
	got := loadBenchRequests(dir, time.Time{})
	if len(got) != 1 || got[0].Action != "submit" || len(got[0].Recipes) != 1 || got[0].Recipes[0] != "nano-ultra" {
		t.Fatalf("waiting = %+v", got)
	}
	if age := float64(time.Now().Unix()) - got[0].At; age < -2 || age > 60 {
		t.Errorf("at = %v, want about now", got[0].At)
	}

	now := time.Now()
	fresh := fmt.Sprintf("%d-submit.json", now.Add(-time.Hour).UnixNano())
	old := fmt.Sprintf("%d-submit.json", now.Add(-48*time.Hour).UnixNano())
	benchWriteJSON(t, filepath.Join(rejected, fresh), `{not json`)
	benchWriteJSON(t, filepath.Join(rejected, fresh+".reason"), "Expecting property name\n")
	benchWriteJSON(t, filepath.Join(rejected, old), `{"action":"submit","recipes":["gone"]}`)
	got = loadBenchRequests(rejected, now.Add(-benchRejectedFor))
	if len(got) != 1 || got[0].Reason != "Expecting property name" || got[0].Recipes == nil {
		t.Errorf("refused = %+v, want the fresh one with its reason", got)
	}
}

// TestBenchStateTellsMissingFromBroken: the page words each of these
// differently, so the feed has to keep them apart.
func TestBenchStateTellsMissingFromBroken(t *testing.T) {
	data := benchData(t)
	s := newTestServer(t)

	st := s.benchState()
	if st.Present || st.Alive || st.Phase != benchPhaseDown || st.Recipes != nil {
		t.Errorf("nothing published = %+v", st)
	}
	benchWriteJSON(t, filepath.Join(data, "recipes.json"), `[]`)
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{`)
	st = s.benchState()
	if !st.Present || !st.Alive || st.Readable || st.Recipes == nil {
		t.Errorf("broken queue, empty recipe list = %+v", st)
	}
	benchWriteJSON(t, filepath.Join(data, "queue.json"), `{"runs":[
		{"id":7,"recipe":"a","status":"queued","queued_at":5,"started_at":null,"run_s":null,"error":null}]}`)
	stale := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(filepath.Join(data, "queue.json"), stale, stale); err != nil {
		t.Fatal(err)
	}
	st = s.benchState()
	if !st.Readable || st.Alive || st.AgeS < 599 || len(st.Runs) != 1 || st.Runs[0].StartedAt != 0 {
		t.Errorf("stale queue = %+v", st)
	}
}

// TestBenchmarksPageRunSection: /benchmarks inlines the state for its script,
// with values from the runner's files escaped, keeps the fixed notes in the
// markup, and still renders the static report when nothing is published.
func TestBenchmarksPageRunSection(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "recipes.json"),
		`[{"name":"nano-compact","description":"</script><b>x","timeout_minutes":45.5}]`)
	benchWriteJSON(t, filepath.Join(data, "queue.json"),
		`{"updated":1,"runs":[{"id":7,"recipe":"nano-compact","status":"queued"}]}`)
	s := newTestServer(t)
	body := moeGet(t, s, "/benchmarks")
	for _, want := range []string{
		"Run a benchmark on the 4090",
		"Chat is down while benchmarks run.",
		"Every run uses 128K and 256K context.",
		`"phase":"waiting"`, `"name":"nano-compact"`, `"timeout_minutes":45.5`,
		"/api/benchruns/queue", "Ollama A/B",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, "</script><b>x") {
		t.Error("a recipe description can close the script element")
	}

	t.Setenv("BENCHRUN_RESULTS_DIR", filepath.Join(data, "nowhere", "runs"))
	body = moeGet(t, s, "/benchmarks")
	for _, want := range []string{`"phase":"down"`, `"recipes":null`, `"runs":[]`, "Ollama A/B"} {
		if !strings.Contains(body, want) {
			t.Errorf("nothing published: body missing %q", want)
		}
	}
}

// The Cancel button's only feedback used to be the row moving, up to 15 s
// later in calm mode, and the disabled button kept reading "Cancel" until the
// next poll. Both the request and its confirmation are now on the page.
func TestBenchmarksPageCancelFeedback(t *testing.T) {
	data := benchData(t)
	benchWriteJSON(t, filepath.Join(data, "queue.json"),
		`{"updated":1,"runs":[{"id":7,"recipe":"qwen4","status":"queued"}]}`)
	s := newTestServer(t)
	body := moeGet(t, s, "/benchmarks")
	for _, want := range []string{
		"btn.textContent = 'Cancelling\\u2026'",
		"msg('ok', 'Cancel sent for run #'",
		"It stays queued if the runner is down.",
		"Run #' + id + ' was not cancelled",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
}
