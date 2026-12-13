package planesync

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// fakePlane answers the calls these cards make and records each request
// body: POST /work-items/ (create), GET /projects/<p>/states/ (StateByName),
// PATCH /work-items/<id>/ (SetState), and POST /work-items/<id>/comments/
// (AddComment).
type fakePlane struct {
	mu       sync.Mutex
	created  []map[string]any
	patches  []map[string]any
	comments []string
	order    []string // one token per request, in arrival order
	nextSeq  int
}

func (f *fakePlane) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		// GET .../states/ — the StateByName source. A bare array is a
		// single page, which the client's list decode accepts.
		if r.Method == http.MethodGet && strings.HasSuffix(path, "/states/") {
			f.mu.Lock()
			f.order = append(f.order, "states")
			f.mu.Unlock()
			json.NewEncoder(w).Encode([]map[string]any{
				// The states the mirror opens items in (pf-5): a real
				// board has the standard set; the fake used to answer
				// only these three, so resolving "Plan review" failed
				// and the bounded retry burned minutes.
				{"id": "st-planning", "name": "Planning", "group": "started", "sequence": 3},
				{"id": "st-planreview", "name": "Plan review", "group": "started", "sequence": 3},
				{"id": "st-inprogress", "name": "In Progress", "group": "started", "sequence": 4},
				{"id": "st-done", "name": "Done", "group": "completed", "sequence": 6},
				{"id": "st-blocked", "name": "Blocked", "group": "cancelled", "sequence": 7},
			})
			return
		}
		// PATCH .../work-items/<id>/ — SetState.
		if r.Method == http.MethodPatch && strings.Contains(path, "/work-items/") && !strings.HasSuffix(path, "/work-items/") {
			var raw map[string]any
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.patches = append(f.patches, raw)
			f.order = append(f.order, "patch:"+fmt.Sprint(raw["state"]))
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"state": raw["state"]})
			return
		}
		// POST .../work-items/<id>/comments/ — AddComment.
		if r.Method == http.MethodPost && strings.HasSuffix(path, "/comments/") {
			var raw map[string]any
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.comments = append(f.comments, fmt.Sprint(raw["comment_html"]))
			f.order = append(f.order, "comment:"+fmt.Sprint(raw["comment_html"]))
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"id": "c1", "comment_html": raw["comment_html"]})
			return
		}
		// POST .../work-items/ — create.
		if r.Method != http.MethodPost || !strings.HasSuffix(path, "/work-items/") {
			http.NotFound(w, r)
			return
		}
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.nextSeq++
		seq := f.nextSeq
		f.created = append(f.created, raw)
		f.order = append(f.order, "create")
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{
			"id":          fmt.Sprintf("wi-%d", seq),
			"name":        raw["name"],
			"parent":      raw["parent"],
			"sequence_id": seq,
		})
	})
}

// patchStates returns the state id of every SetState call, in order.
func (f *fakePlane) patchStates() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.patches))
	for _, p := range f.patches {
		out = append(out, fmt.Sprint(p["state"]))
	}
	return out
}

func (f *fakePlane) commentList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.comments...)
}

func (f *fakePlane) orderLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.order...)
}

// newTestSyncer builds a Syncer against a fake plane server and a map
// file in a temp dir.
func newTestSyncer(t *testing.T) (*Syncer, *fakePlane) {
	t.Helper()
	fake := &fakePlane{}
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "testkey", Workspace: "testws"})
	if err != nil {
		t.Fatalf("plane.New: %v", err)
	}
	return New(Config{
		Plane:    c,
		Project:  "proj-1",
		EpicItem: "epic-1",
		MapPath:  filepath.Join(t.TempDir(), "map.json"),
		// A failed plane call retries with a real backoff; these tests
		// are about the happy path, so the pauses are recorded, not
		// waited out (the backoff itself has its own test).
		Sleep: func(time.Duration) {},
	}), fake
}

// submittedEvent builds a task.submitted loop event with a string-map
// payload, the shape the publishers send (runtime/api/write.go).
func submittedEvent(t *testing.T, jobID string, payload map[string]string) queue.LoopEvent {
	t.Helper()
	ev := queue.NewLoopEvent(queue.EvTaskSubmitted, jobID)
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		ev.Payload = b
	}
	return ev
}

// loopEvent builds a loop event of type typ for jobID with a JSON payload
// built from the given string map (nil = no payload), the shape the
// publishers send.
func loopEvent(t *testing.T, typ, jobID string, payload map[string]string) queue.LoopEvent {
	t.Helper()
	ev := queue.NewLoopEvent(typ, jobID)
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		ev.Payload = b
	}
	return ev
}

// commentBeforePatch reports whether want appears in order before patch.
func commentBeforePatch(order []string, want, patch string) bool {
	w, p := -1, -1
	for i, tok := range order {
		switch {
		case tok == want && w == -1:
			w = i
		case tok == patch && p == -1:
			p = i
		}
	}
	return w != -1 && p != -1 && w < p
}

// submitFirst applies a task.submitted for jobID so the job has its Plane
// item (wi-1), the mapping the state and comment events build on.
func submitFirst(t *testing.T, s *Syncer, jobID string) {
	t.Helper()
	if err := s.Apply(submittedEvent(t, jobID, map[string]string{"title": "Do the thing"})); err != nil {
		t.Fatalf("Apply(task.submitted): %v", err)
	}
}

func (f *fakePlane) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created)
}

func (f *fakePlane) first() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.created) == 0 {
		return nil
	}
	return f.created[0]
}

func TestApplyTaskSubmittedCreatesItem(t *testing.T) {
	s, fake := newTestSyncer(t)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing", "summary": "because the card says so"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if fake.count() != 1 {
		t.Fatalf("creates = %d, want 1", fake.count())
	}
	created := fake.first()
	if created["name"] != "Do the thing" {
		t.Errorf("name = %v, want %q", created["name"], "Do the thing")
	}
	if created["parent"] != "epic-1" {
		t.Errorf("parent = %v, want Config.EpicItem %q", created["parent"], "epic-1")
	}
	// The summary, then the loop-guard marker (pf-5): every mirrored
	// item carries its internal job id, so plane-bridge can skip the
	// webhooks its own writes cause.
	desc, _ := created["description_html"].(string)
	if !strings.HasPrefix(desc, "because the card says so") {
		t.Errorf("description_html = %v, want it to start with the payload summary", created["description_html"])
	}
	if !strings.HasSuffix(desc, queue.JobMarker("job-1")) {
		t.Errorf("description_html = %v, want it to end with %q", created["description_html"], queue.JobMarker("job-1"))
	}

	// The mapping is recorded in the map on disk, not only in memory.
	m, err := LoadMap(s.cfg.MapPath)
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if item, ok := m.Get("job-1"); !ok || item != "wi-1" {
		t.Errorf("map[\"job-1\"] = %q (ok=%v), want \"wi-1\"", item, ok)
	}

	// No title in the payload: the name falls back to "job <id>", and
	// a payload epic overrides Config.EpicItem.
	ev2 := submittedEvent(t, "job-2", map[string]string{"epic": "custom-epic"})
	if err := s.Apply(ev2); err != nil {
		t.Fatalf("Apply second: %v", err)
	}
	if fake.count() != 2 {
		t.Fatalf("creates = %d, want 2", fake.count())
	}
	fake.mu.Lock()
	second := fake.created[1]
	fake.mu.Unlock()
	if second["name"] != "job job-2" {
		t.Errorf("second name = %v, want %q", second["name"], "job job-2")
	}
	if second["parent"] != "custom-epic" {
		t.Errorf("second parent = %v, want %q", second["parent"], "custom-epic")
	}
}

func TestApplyDuplicateTaskSubmittedDoesNotCreateSecondItem(t *testing.T) {
	s, fake := newTestSyncer(t)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// A re-queue publishes a fresh task.submitted for the same job.
	evDup := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	if err := s.Apply(evDup); err != nil {
		t.Fatalf("Apply duplicate: %v", err)
	}
	if fake.count() != 1 {
		t.Errorf("creates = %d, want 1 (the duplicate must not create a second item)", fake.count())
	}
}

func TestApplyUnknownEventIsNoOp(t *testing.T) {
	s, fake := newTestSyncer(t)

	for _, typ := range []string{queue.EvTaskDone, queue.EvTaskReady, "frobnicate.whatever"} {
		ev := queue.NewLoopEvent(typ, "job-1")
		if err := s.Apply(ev); err != nil {
			t.Fatalf("Apply(%s): %v", typ, err)
		}
	}
	if fake.count() != 0 {
		t.Errorf("creates = %d, want 0 (no item for a job that was never submitted)", fake.count())
	}
}

func TestMapSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "map.json") // Save must create the dir
	in := &Map{
		Items:   map[string]string{"job-1": "wi-1", "job-2": "wi-2"},
		Applied: map[string][]string{"job-1": {"ev-1", "ev-2"}, "job-2": {"ev-3"}},
		// The per-job project (pf-5): an epic record's item lives in the
		// project its own mirror scaffolded, not the default one.
		Projects: map[string]string{"job-2": "EPIC-2"},
	}
	if err := in.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if st.Mode().Perm() != 0600 {
		t.Errorf("file mode = %o, want 0600", st.Mode().Perm())
	}
	got, err := LoadMap(path)
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if !reflect.DeepEqual(in, got) {
		t.Errorf("round trip = %+v, want %+v", got, in)
	}
}

func TestLoadMapMissingFileIsEmpty(t *testing.T) {
	m, err := LoadMap(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if len(m.Items) != 0 || len(m.Applied) != 0 {
		t.Errorf("missing file = %+v, want an empty map", m)
	}
}

func TestApplyTaskReadySetsInProgress(t *testing.T) {
	s, fake := newTestSyncer(t)
	submitFirst(t, s, "job-1")

	if err := s.Apply(loopEvent(t, queue.EvTaskReady, "job-1", nil)); err != nil {
		t.Fatalf("Apply(task.ready): %v", err)
	}
	if got := fake.patchStates(); len(got) != 1 || got[0] != "st-inprogress" {
		t.Errorf("SetState calls = %v, want [st-inprogress]", got)
	}
	if got := fake.commentList(); len(got) != 0 {
		t.Errorf("comments = %v, want none for task.ready", got)
	}
}

func TestApplyTaskDoneCommentsThenDone(t *testing.T) {
	s, fake := newTestSyncer(t)
	submitFirst(t, s, "job-1")

	ev := loopEvent(t, queue.EvTaskDone, "job-1", map[string]string{"status": "done", "summary": "finished the thing"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply(task.done): %v", err)
	}
	if got := fake.commentList(); len(got) != 1 || got[0] != CommentPrefix+"finished the thing" {
		t.Errorf("comments = %v, want [%q]", got, CommentPrefix+"finished the thing")
	}
	if got := fake.patchStates(); len(got) != 1 || got[0] != "st-done" {
		t.Errorf("SetState calls = %v, want [st-done]", got)
	}
	// The comment lands before the state move.
	if got := fake.orderLog(); !commentBeforePatch(got, "comment:"+CommentPrefix+"finished the thing", "patch:st-done") {
		t.Errorf("request order = %v, want the task.done comment before the Done PATCH", got)
	}
}

func TestApplyTaskDoneFailedSetsBlocked(t *testing.T) {
	s, fake := newTestSyncer(t)
	submitFirst(t, s, "job-1")

	ev := loopEvent(t, queue.EvTaskDone, "job-1", map[string]string{"status": "failed", "summary": "it broke"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply(task.done failed): %v", err)
	}
	if got := fake.commentList(); len(got) != 1 || got[0] != CommentPrefix+"it broke" {
		t.Errorf("comments = %v, want [%q]", got, CommentPrefix+"it broke")
	}
	if got := fake.patchStates(); len(got) != 1 || got[0] != "st-blocked" {
		t.Errorf("SetState calls = %v, want [st-blocked]", got)
	}
}

func TestApplyUserMessageComments(t *testing.T) {
	s, fake := newTestSyncer(t)
	submitFirst(t, s, "job-1")

	if err := s.Apply(loopEvent(t, queue.EvUserMessage, "job-1", map[string]string{"text": "hello there"})); err != nil {
		t.Fatalf("Apply(user.message): %v", err)
	}
	if got := fake.commentList(); len(got) != 1 || got[0] != CommentPrefix+"hello there" {
		t.Errorf("comments = %v, want [%q]", got, CommentPrefix+"hello there")
	}
	if got := fake.patchStates(); len(got) != 0 {
		t.Errorf("SetState calls = %v, want none for user.message", got)
	}
}

func TestApplyRedeliveredEventIsIdempotent(t *testing.T) {
	s, fake := newTestSyncer(t)
	submitFirst(t, s, "job-1")

	// The same event value (same id) delivered twice.
	ev := loopEvent(t, queue.EvTaskDone, "job-1", map[string]string{"status": "done", "summary": "done once"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply first: %v", err)
	}
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply redelivery: %v", err)
	}
	if got := fake.commentList(); len(got) != 1 {
		t.Errorf("comments = %v, want exactly 1 (a redelivery must not double-comment)", got)
	}
	if got := fake.patchStates(); len(got) != 1 {
		t.Errorf("SetState calls = %v, want exactly 1 (a redelivery must not double-move)", got)
	}
}

func TestApplyUnmappedJobIsSkipped(t *testing.T) {
	s, fake := newTestSyncer(t)
	// No task.submitted for job-9: it has no Plane item.
	if err := s.Apply(loopEvent(t, queue.EvTaskDone, "job-9", map[string]string{"status": "done", "summary": "orphan"})); err != nil {
		t.Fatalf("Apply(task.done unmapped): %v", err)
	}
	if got := fake.commentList(); len(got) != 0 {
		t.Errorf("comments = %v, want none for a job with no mapping", got)
	}
	if got := fake.patchStates(); len(got) != 0 {
		t.Errorf("SetState calls = %v, want none for a job with no mapping", got)
	}
}

// flakyCreateServer answers POST .../work-items/ with status (and a
// Retry-After header when ra != "") for the first fails requests, then
// creates the item (id wi-1) like the fake plane. calls reports the total
// create attempts seen.
func flakyCreateServer(t *testing.T, fails, status int, ra string) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The state lookup an item's initial state needs (pf-5): it
		// always answers, so only the create is flaky and the attempt
		// count below stays about the create.
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/states/") {
			json.NewEncoder(w).Encode([]map[string]any{
				{"id": "st-planning", "name": "Planning", "group": "started", "sequence": 3},
				{"id": "st-planreview", "name": "Plan review", "group": "started", "sequence": 3},
			})
			return
		}
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/work-items/") {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n <= fails {
			if ra != "" {
				w.Header().Set("Retry-After", ra)
			}
			http.Error(w, "flaky plane", status)
			return
		}
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": "wi-1", "name": raw["name"], "sequence_id": 1})
	}))
	t.Cleanup(srv.Close)
	return srv, func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

// recordedSleep records the pauses passed to it instead of waiting — the
// Config.Sleep injection that keeps the backoff tests fast.
type recordedSleep struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (r *recordedSleep) sleep(d time.Duration) {
	r.mu.Lock()
	r.waits = append(r.waits, d)
	r.mu.Unlock()
}

func (r *recordedSleep) durations() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.waits...)
}

// newRetrySyncer builds a Syncer against srv with the plane client set to
// MaxRateAttempts 1 — a 429 surfaces at once as *plane.APIError, so it is
// the Syncer's own bounded backoff that rides it out — and a recorded
// sleep.
func newRetrySyncer(t *testing.T, srv *httptest.Server, rec *recordedSleep) *Syncer {
	t.Helper()
	c, err := plane.New(plane.Config{
		BaseURL:         srv.URL,
		APIKey:          "testkey",
		Workspace:       "testws",
		MaxRateAttempts: 1,
	})
	if err != nil {
		t.Fatalf("plane.New: %v", err)
	}
	return New(Config{
		Plane:   c,
		Project: "proj-1",
		MapPath: filepath.Join(t.TempDir(), "map.json"),
		Sleep:   rec.sleep,
	})
}

// m9-2d: a 429 must not lose the event — Plane throttles twice (each with
// Retry-After: 1) and the item lands on the third call.
func TestApplyRetriesRateLimitUntilSuccess(t *testing.T) {
	rec := &recordedSleep{}
	srv, calls := flakyCreateServer(t, 2, http.StatusTooManyRequests, "1")
	s := newRetrySyncer(t, srv, rec)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := calls(); got != 3 {
		t.Errorf("create calls = %d, want exactly 3 (two 429s, then success)", got)
	}
	m, err := LoadMap(s.cfg.MapPath)
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if item, ok := m.Get("job-1"); !ok || item != "wi-1" {
		t.Errorf("map[\"job-1\"] = %q (ok=%v), want \"wi-1\" (the item must land)", item, ok)
	}
	if got := rec.durations(); !reflect.DeepEqual(got, []time.Duration{time.Second, time.Second}) {
		t.Errorf("sleeps = %v, want [1s 1s] (min(Retry-After, 60s) per 429)", got)
	}
}

// m9-2d: a 429 must not hold the consumer past a bound — Plane that
// throttles forever makes Apply return its error after exactly
// planeRetryAttempts attempts, with the pauses recorded, not waited.
func TestApplyReturnsErrorAfterFiveAttempts(t *testing.T) {
	rec := &recordedSleep{}
	srv, calls := flakyCreateServer(t, 1<<30, http.StatusTooManyRequests, "1")
	s := newRetrySyncer(t, srv, rec)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	err := s.Apply(ev)
	if err == nil {
		t.Fatal("Apply: want the 429 error back after five attempts, got nil")
	}
	var apiErr *plane.APIError
	if !errors.As(err, &apiErr) || !apiErr.IsStatus(http.StatusTooManyRequests) {
		t.Errorf("Apply error = %v, want the 429 *plane.APIError", err)
	}
	if got := calls(); got != 5 {
		t.Errorf("create calls = %d, want exactly 5 (the attempt bound)", got)
	}
	if got := rec.durations(); !reflect.DeepEqual(got, []time.Duration{time.Second, time.Second, time.Second, time.Second}) {
		t.Errorf("sleeps = %v, want [1s 1s 1s 1s] (recorded, not waited)", got)
	}
	m, err := LoadMap(s.cfg.MapPath)
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if _, ok := m.Get("job-1"); ok {
		t.Error("a failed create must not record a mapping")
	}
}

// m9-2d: a non-429 error (here a 500) takes the exponential backoff
// 2s, 4s, ... — not the Retry-After path.
func TestApplyBacksOffOnOtherErrors(t *testing.T) {
	rec := &recordedSleep{}
	srv, calls := flakyCreateServer(t, 2, http.StatusInternalServerError, "")
	s := newRetrySyncer(t, srv, rec)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := calls(); got != 3 {
		t.Errorf("create calls = %d, want exactly 3 (two 500s, then success)", got)
	}
	if got := rec.durations(); !reflect.DeepEqual(got, []time.Duration{2 * time.Second, 4 * time.Second}) {
		t.Errorf("sleeps = %v, want [2s 4s] (the exponential backoff)", got)
	}
}
