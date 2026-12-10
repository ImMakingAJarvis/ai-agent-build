// history_test.go covers the finished-jobs feed (card m9-6c): the token
// guard, the nil-hook 503, the mixed-status filtering, the finished-desc
// order, the limit (default, ?limit=, cap) and the redaction of Title
// and PRURL.
package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// historyServer builds a Server with Deps.History wired to
// HistoryFromStore over the given store, redacting the given values.
func historyServer(t *testing.T, store *agentjob.Store, values ...string) *Server {
	t.Helper()
	return New(Deps{
		Store:    store,
		Redactor: redact.New(values),
		Token:    testToken,
		Version:  "test",
		History: func(limit int) (History, error) {
			return HistoryFromStore(store, limit)
		},
	})
}

// seedJob ingests a job and settles it with the given state.
func seedJob(t *testing.T, store *agentjob.Store, id, title, driver string, st agentjob.State) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: title, Instructions: "i", Driver: driver}); err != nil {
		t.Fatalf("ingest %s: %v", id, err)
	}
	if err := store.SetStatus(id, st); err != nil {
		t.Fatalf("set status %s: %v", id, err)
	}
}

// decodeHistory reads the GET /v1/history answer.
func decodeHistory(t *testing.T, body string) History {
	t.Helper()
	var h History
	if err := json.Unmarshal([]byte(body), &h); err != nil {
		t.Fatalf("decode body %q: %v", body, err)
	}
	return h
}

func TestHistoryRequiresToken(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := historyServer(t, store)
	rec := getNoToken(t, s.Handler(), "/v1/history")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestHistoryNilIs503(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := New(Deps{Store: store, Redactor: redact.New(nil), Token: testToken, Version: "test"})
	rec := getWithToken(t, s.Handler(), "/v1/history")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestHistoryMixedStatusesSortedAndLimited(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(min int) string { return base.Add(time.Duration(min) * time.Minute).Format(time.RFC3339) }
	// Two done, two failed — the feed's raw material; the rest must
	// never appear (ready, parked, running, skipped, waiting).
	seedJob(t, store, "j-done-old", "old done", "local", agentjob.State{Status: agentjob.Done, FinishedAt: at(1)})
	seedJob(t, store, "j-done-new", "new done", "sonnet", agentjob.State{Status: agentjob.Done, StartedAt: at(10), FinishedAt: at(20)})
	seedJob(t, store, "j-failed-mid", "mid failed", "igpu", agentjob.State{Status: agentjob.Failed, FinishedAt: at(10)})
	seedJob(t, store, "j-done-nofin", "done, no finished stamp", "local", agentjob.State{Status: agentjob.Done})
	seedJob(t, store, "j-ready", "ready", "local", agentjob.State{Status: agentjob.Ready})
	seedJob(t, store, "j-parked", "parked", "local", agentjob.State{Status: agentjob.Parked})
	seedJob(t, store, "j-running", "running", "local", agentjob.State{Status: agentjob.Running})
	seedJob(t, store, "j-skipped", "skipped", "local", agentjob.State{Status: agentjob.Skipped})
	seedJob(t, store, "j-waiting", "waiting", "local", agentjob.State{Status: agentjob.Waiting})

	s := historyServer(t, store)
	rec := getWithToken(t, s.Handler(), "/v1/history")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	h := decodeHistory(t, rec.Body.String())
	// done and failed only, finished descending; the job without a
	// FinishedAt sorts last.
	want := []string{"j-done-new", "j-failed-mid", "j-done-old", "j-done-nofin"}
	if len(h.Jobs) != len(want) {
		t.Fatalf("jobs = %d (%v), want %d", len(h.Jobs), h.Jobs, len(want))
	}
	for i, id := range want {
		if h.Jobs[i].ID != id {
			t.Errorf("job[%d].ID = %q, want %q", i, h.Jobs[i].ID, id)
		}
	}
	// The fields travel: status, driver and the started stamp.
	if j := h.Jobs[0]; j.Status != agentjob.Done || j.Driver != "sonnet" || j.Started != at(10) || j.Finished != at(20) {
		t.Errorf("job[0] = %+v, want done/sonnet with the seeded stamps", j)
	}
	// limit=1 takes the single most recent.
	rec = getWithToken(t, s.Handler(), "/v1/history?limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	h = decodeHistory(t, rec.Body.String())
	if len(h.Jobs) != 1 || h.Jobs[0].ID != "j-done-new" {
		t.Fatalf("limit=1 gave %+v, want only j-done-new", h.Jobs)
	}
	// limit=0 and a garbage limit are 400.
	for _, q := range []string{"limit=0", "limit=abc", "limit=-3"} {
		rec = getWithToken(t, s.Handler(), "/v1/history?"+q)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: code = %d, want 400 (body %s)", q, rec.Code, rec.Body.String())
		}
	}
}

func TestHistoryDefaultAndCapLimits(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	// 60 finished jobs: the default answers 50, an over-cap limit 200
	// is capped to what exists, and limit=60 answers all 60.
	for i := range 60 {
		id := "j" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		seedJob(t, store, id, id, "local", agentjob.State{
			Status:     agentjob.Done,
			FinishedAt: time.Date(2026, 12, 9, 12, 0, i, 0, time.UTC).Format(time.RFC3339),
		})
	}
	s := historyServer(t, store)
	rec := getWithToken(t, s.Handler(), "/v1/history")
	if h := decodeHistory(t, rec.Body.String()); len(h.Jobs) != 50 {
		t.Fatalf("default limit gave %d jobs, want 50", len(h.Jobs))
	}
	rec = getWithToken(t, s.Handler(), "/v1/history?limit=999")
	if h := decodeHistory(t, rec.Body.String()); len(h.Jobs) != 60 {
		t.Fatalf("limit=999 gave %d jobs, want the 60 that exist (cap 200)", len(h.Jobs))
	}
}

func TestHistoryRedacted(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	seedJob(t, store, "j-secret", "shipped with sk-SECRET-TOKEN-1234", "local", agentjob.State{
		Status:     agentjob.Done,
		FinishedAt: "2026-12-09T12:00:00Z",
		PRURL:      "https://github.com/o/r/pull/1?token=sk-SECRET-TOKEN-1234",
	})
	s := historyServer(t, store, "sk-SECRET-TOKEN-1234", "https://github.com/o/r/pull/1?token=sk-SECRET-TOKEN-1234")
	rec := getWithToken(t, s.Handler(), "/v1/history")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	h := decodeHistory(t, rec.Body.String())
	if len(h.Jobs) != 1 {
		t.Fatalf("jobs = %+v, want the one seeded job", h.Jobs)
	}
	j := h.Jobs[0]
	if j.Title == "shipped with sk-SECRET-TOKEN-1234" || j.PRURL == "https://github.com/o/r/pull/1?token=sk-SECRET-TOKEN-1234" {
		t.Fatalf("secret leaked: %+v", j)
	}
}

func TestHistoryEmptyIsArray(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := historyServer(t, store)
	rec := getWithToken(t, s.Handler(), "/v1/history")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"jobs":[]}` {
		t.Fatalf("body = %q, want an empty jobs array", body)
	}
}