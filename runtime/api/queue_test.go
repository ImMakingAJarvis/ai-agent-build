// queue_test.go covers the Queue read endpoint (card m5-6g): the token
// guard, the empty answer, the flat Entry order, the title from the
// store, the error path and the redaction of every string.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// queueServer builds a Server with the given Queue dep (nil allowed)
// over a fresh temp store, redacting the given known values.
func queueServer(t *testing.T, q func() ([]sched.Entry, error), values ...string) (*Server, *agentjob.Store) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return New(Deps{
		Store:    store,
		Redactor: redact.New(values),
		Token:    testToken,
		Version:  "test",
		Queue:    q,
	}), store
}

// sampleEntries is a small ready order for the queue tests.
func sampleEntries() []sched.Entry {
	return []sched.Entry{
		{ID: "j1", Position: 1, Class: "build", Base: 5, Effective: 5, Pin: 0, Starts: true,
			Reason: "priority 5; first in line; starts now"},
		{ID: "j2", Position: 2, Class: "build", Base: 5, Effective: 5.5, Pin: 0, Starts: false,
			Reason: "priority 5; behind j1: the slot is taken; waits"},
	}
}

func TestQueueRequiresToken(t *testing.T) {
	s, _ := queueServer(t, func() ([]sched.Entry, error) { return sampleEntries(), nil })
	rec := getNoToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"unauthorized"}` {
		t.Fatalf("body = %q, want the guard's 401 body", body)
	}
}

func TestQueueNilIsEmpty(t *testing.T) {
	s, _ := queueServer(t, nil)
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	// writeJSON round-trips through a map, so the keys come out
	// alphabetical.
	if body := rec.Body.String(); body != `{"backlog":[],"queue":[]}` {
		t.Fatalf("body = %q, want %q (queue and backlog are [], not null)", body, `{"backlog":[],"queue":[]}`)
	}
	// A Queue that returns nil answers the same empty queue.
	s2, _ := queueServer(t, func() ([]sched.Entry, error) { return nil, nil })
	if body := getWithToken(t, s2.Handler(), "/v1/queue").Body.String(); body != `{"backlog":[],"queue":[]}` {
		t.Fatalf("nil result: body = %q, want %q", body, `{"backlog":[],"queue":[]}`)
	}
}

func TestQueueOrderAndFlatJSON(t *testing.T) {
	s, store := queueServer(t, func() ([]sched.Entry, error) { return sampleEntries(), nil })
	for _, id := range []string{"j1", "j2"} {
		if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t" + id}); err != nil {
			t.Fatal(err)
		}
	}
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Queue []map[string]any `json:"queue"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(body.Queue) != 2 {
		t.Fatalf("queue = %v, want 2 items", body.Queue)
	}
	wantKeys := []string{"id", "position", "class", "base", "effective", "pin", "starts", "reason", "title"}
	wantSet := make(map[string]bool, len(wantKeys))
	for _, k := range wantKeys {
		wantSet[k] = true
	}
	for i, item := range body.Queue {
		if len(item) != len(wantKeys) {
			t.Fatalf("item %d has keys %v, want exactly %v", i, item, wantKeys)
		}
		for k := range item {
			if !wantSet[k] {
				t.Fatalf("item %d has unexpected key %q (keys %v)", i, k, item)
			}
		}
	}
	if body.Queue[0]["id"] != "j1" || body.Queue[1]["id"] != "j2" {
		t.Fatalf("order = %v, %v, want j1 then j2 (Entry order)", body.Queue[0]["id"], body.Queue[1]["id"])
	}
	if body.Queue[0]["position"] != float64(1) || body.Queue[1]["position"] != float64(2) {
		t.Fatalf("positions = %v, %v, want 1, 2", body.Queue[0]["position"], body.Queue[1]["position"])
	}
	if body.Queue[0]["starts"] != true || body.Queue[1]["starts"] != false {
		t.Fatalf("starts = %v, %v, want true, false", body.Queue[0]["starts"], body.Queue[1]["starts"])
	}
	if body.Queue[1]["reason"] != "priority 5; behind j1: the slot is taken; waits" {
		t.Fatalf("reason = %v, want the second entry's reason", body.Queue[1]["reason"])
	}
}

func TestQueueTitleFromStore(t *testing.T) {
	s, store := queueServer(t, func() ([]sched.Entry, error) { return sampleEntries(), nil })
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "build the thing"}); err != nil {
		t.Fatal(err)
	}
	// j2 has no job in the store: its title is empty.
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Queue []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(body.Queue) != 2 {
		t.Fatalf("queue = %v, want 2 items", body.Queue)
	}
	if body.Queue[0].Title != "build the thing" {
		t.Fatalf("queue[0].title = %q, want the store's title", body.Queue[0].Title)
	}
	if body.Queue[1].Title != "" {
		t.Fatalf("queue[1].title = %q, want empty for a gone job", body.Queue[1].Title)
	}
}

func TestQueueError500(t *testing.T) {
	s, _ := queueServer(t, func() ([]sched.Entry, error) {
		return nil, errors.New("boom")
	})
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"queue: boom"}` {
		t.Fatalf("body = %q, want %q", body, `{"error":"queue: boom"}`)
	}
}

func TestQueueRedactsReason(t *testing.T) {
	const secret = "queue-secret-value-42"
	entries := sampleEntries()
	entries[0].Reason = "priority 5 with " + secret + " in it; first in line; starts now"
	s, _ := queueServer(t, func() ([]sched.Entry, error) { return entries, nil }, secret)
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("response contains the secret: %s", body)
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatalf("response does not carry the redaction placeholder: %s", body)
	}
}

// backlogServer is a queueServer (no ready order) over a fresh store, with a
// helper that ingests a loop job with the given spec fields already set.
func backlogServer(t *testing.T, values ...string) (*Server, *agentjob.Store) {
	return queueServer(t, nil, values...)
}

// loopJob builds a Spec that is a loop task (Driver = DriverLoop) ready to
// be ingested.
func loopJob(id, title string, at time.Time) agentjob.Spec {
	return agentjob.Spec{ID: id, Title: title, Driver: agentjob.DriverLoop, CreatedAt: at}
}

func ingestLoop(t *testing.T, store *agentjob.Store, sp agentjob.Spec) {
	t.Helper()
	if _, err := store.Ingest(sp); err != nil {
		t.Fatalf("ingest %s: %v", sp.ID, err)
	}
}

// getBacklog serves /v1/queue and decodes the backlog list.
func getBacklog(t *testing.T, s *Server) []BacklogItem {
	t.Helper()
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Backlog []BacklogItem `json:"backlog"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	return body.Backlog
}

func TestBacklogHeld(t *testing.T) {
	s, store := backlogServer(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// A held job with a reason.
	ingestLoop(t, store, loopJob("h1", "held with reason", now))
	if err := store.Hold("h1", "wait for the owner"); err != nil {
		t.Fatal(err)
	}
	// A held job with an empty reason.
	ingestLoop(t, store, loopJob("h2", "held bare", now.Add(time.Second)))
	if err := store.Hold("h2", ""); err != nil {
		t.Fatal(err)
	}
	got := getBacklog(t, s)
	if len(got) != 2 {
		t.Fatalf("backlog = %v, want 2 items", got)
	}
	byID := map[string]BacklogItem{}
	for _, it := range got {
		byID[it.ID] = it
	}
	if it := byID["h1"]; it.Kind != "held" || it.Reason != "held by you: wait for the owner" {
		t.Fatalf("h1 = kind %q reason %q, want held / held by you: wait for the owner", it.Kind, it.Reason)
	}
	if it := byID["h2"]; it.Kind != "held" || it.Reason != "held by you" {
		t.Fatalf("h2 = kind %q reason %q, want held / held by you (no reason text)", it.Kind, it.Reason)
	}
	// Since is always empty: the store has no parked-at time.
	for _, it := range got {
		if it.Since != "" {
			t.Fatalf("%s since = %q, want empty (no parked-at time in the store)", it.ID, it.Since)
		}
	}
}

func TestBacklogBlocked(t *testing.T) {
	s, store := backlogServer(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// A terminally failed dependency.
	ingestLoop(t, store, loopJob("abc", "the failed dep", now))
	if err := store.SetStatus("abc", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}
	// A loop job behind it: the sweep parks it with DepBlock "abc:failed".
	sp := loopJob("d1", "behind abc", now.Add(time.Second))
	sp.DependsOn = []string{"abc"}
	ingestLoop(t, store, sp)
	if _, err := store.SweepDeps(); err != nil {
		t.Fatal(err)
	}
	got := getBacklog(t, s)
	if len(got) != 1 {
		t.Fatalf("backlog = %v, want 1 item", got)
	}
	if it := got[0]; it.ID != "d1" || it.Kind != "blocked" || it.Reason != "waiting on abc: failed" {
		t.Fatalf("d1 = id %q kind %q reason %q, want blocked / waiting on abc: failed", it.ID, it.Kind, it.Reason)
	}
}

func TestBacklogNightly(t *testing.T) {
	s, store := backlogServer(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sp := loopJob("n1", "the nightly", now)
	sp.Tags = []string{agentjob.TagNightly}
	ingestLoop(t, store, sp) // a nightly-tagged job is stored parked
	got := getBacklog(t, s)
	if len(got) != 1 {
		t.Fatalf("backlog = %v, want 1 item", got)
	}
	if it := got[0]; it.ID != "n1" || it.Kind != "nightly" || it.Reason != "waits for the nightly gate" {
		t.Fatalf("n1 = id %q kind %q reason %q, want nightly / waits for the nightly gate", it.ID, it.Kind, it.Reason)
	}
}

func TestBacklogOrder(t *testing.T) {
	s, store := backlogServer(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// held
	ingestLoop(t, store, loopJob("h1", "held", now))
	if err := store.Hold("h1", "keep"); err != nil {
		t.Fatal(err)
	}
	// two blocked behind one failed dep (b1 older than b2)
	ingestLoop(t, store, loopJob("abc", "failed dep", now))
	if err := store.SetStatus("abc", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}
	b1 := loopJob("b1", "blocked one", now.Add(time.Second))
	b1.DependsOn = []string{"abc"}
	ingestLoop(t, store, b1)
	b2 := loopJob("b2", "blocked two", now.Add(2*time.Second))
	b2.DependsOn = []string{"abc"}
	ingestLoop(t, store, b2)
	if _, err := store.SweepDeps(); err != nil {
		t.Fatal(err)
	}
	// nightly
	n1 := loopJob("n1", "nightly", now.Add(3*time.Second))
	n1.Tags = []string{agentjob.TagNightly}
	ingestLoop(t, store, n1)
	// two plain parked (p1 older than p2), parked via SetStatus
	ingestLoop(t, store, loopJob("p1", "parked one", now.Add(4*time.Second)))
	if err := store.SetStatus("p1", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	ingestLoop(t, store, loopJob("p2", "parked two", now.Add(5*time.Second)))
	if err := store.SetStatus("p2", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	got := getBacklog(t, s)
	var ids []string
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	// held first, then blocked (b1 before b2 by CreatedAt), nightly, parked
	// (p1 before p2 by CreatedAt).
	want := []string{"h1", "b1", "b2", "n1", "p1", "p2"}
	if len(ids) != len(want) {
		t.Fatalf("backlog order = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("backlog order = %v, want %v (position %d is %q, want %q)", ids, want, i, ids[i], want[i])
		}
	}
}

func TestBacklogSkipsNonLoopAndReady(t *testing.T) {
	s, store := backlogServer(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// A ready loop job: in the queue, never in the backlog.
	ingestLoop(t, store, loopJob("r1", "ready loop", now))
	// Parked but not a loop task (empty driver): skipped.
	ingestLoop(t, store, agentjob.Spec{ID: "np1", Title: "parked non-loop", CreatedAt: now})
	if err := store.SetStatus("np1", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	// Parked on another driver: skipped.
	ingestLoop(t, store, agentjob.Spec{ID: "sp1", Title: "parked sonnet", Driver: "sonnet", CreatedAt: now})
	if err := store.SetStatus("sp1", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	// Parked and a loop task: in the backlog.
	ingestLoop(t, store, loopJob("lp1", "parked loop", now))
	if err := store.SetStatus("lp1", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	got := getBacklog(t, s)
	if len(got) != 1 {
		t.Fatalf("backlog = %v, want exactly the parked loop job", got)
	}
	if it := got[0]; it.ID != "lp1" || it.Kind != "parked" || it.Reason != "parked" {
		t.Fatalf("lp1 = id %q kind %q reason %q, want parked / parked", it.ID, it.Kind, it.Reason)
	}
}

func TestBacklogEmptyIsArray(t *testing.T) {
	s, _ := backlogServer(t)
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"backlog":[]`) {
		t.Fatalf("body = %q, want the backlog key to be [] (always an array)", body)
	}
	if strings.Contains(body, `"backlog":null`) {
		t.Fatalf("body = %q, backlog must be an array, not null", body)
	}
}

func TestBacklogRedacts(t *testing.T) {
	const secret = "backlog-secret-42"
	s, store := backlogServer(t, secret)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// The secret in the title and in the hold reason.
	ingestLoop(t, store, loopJob("h1", "title with "+secret, now))
	if err := store.Hold("h1", secret); err != nil {
		t.Fatal(err)
	}
	rec := getWithToken(t, s.Handler(), "/v1/queue")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, secret) {
		t.Fatalf("response contains the secret: %s", body)
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatalf("response does not carry the redaction placeholder: %s", body)
	}
}
