package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// postWithToken POSTs body to path with the bearer token.
func postWithToken(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// postNoToken POSTs body to path without any Authorization header.
func postNoToken(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec
}

// hangTool blocks until its context is done: the shape of a running tool
// call that a cancel has to stop.
type hangTool struct{}

func (hangTool) Spec() ops.Spec { return ops.Spec{Name: "hang", Class: ops.Normal} }
func (hangTool) Run(ctx context.Context, c ops.Call, progress func()) ops.Result {
	<-ctx.Done()
	return ops.Result{}
}

// waitRunningOp polls until opID appears in the runner's live ops.
func waitRunningOp(t *testing.T, r *ops.Runner, opID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, id := range r.Running() {
			if id == opID {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("op %s never showed as running", opID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCreateTask201(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	var mu sync.Mutex
	var submitted []string
	s := New(Deps{
		Store:    store,
		Redactor: redact.New(nil),
		Token:    testToken,
		Version:  "test",
		Submitter: func(jobID string) error {
			mu.Lock()
			submitted = append(submitted, jobID)
			mu.Unlock()
			return nil
		},
	})
	rec := postWithToken(t, s.Handler(), "/v1/tasks",
		`{"title":"the task","instructions":"do the thing","branch":"b","acceptance":["go test ./..."]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("code = %d, want 201 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if body.ID == "" {
		t.Fatalf("id empty (body %s)", rec.Body.String())
	}
	job, err := store.Get(body.ID)
	if err != nil {
		t.Fatalf("job not in the store: %v", err)
	}
	if job.Title != "the task" || job.Instructions != "do the thing" ||
		job.Branch != "b" || job.Driver != "loop" || job.Status != agentjob.Ready ||
		len(job.Acceptance) != 1 || job.Acceptance[0] != "go test ./..." {
		t.Fatalf("job = %+v, want the created task, ready", job)
	}
	mu.Lock()
	got := append([]string(nil), submitted...)
	mu.Unlock()
	if len(got) != 1 || got[0] != body.ID {
		t.Fatalf("submitted = %v, want [%s]", got, body.ID)
	}
}

func TestCreateTaskEmptyInstructions400(t *testing.T) {
	s, _ := newTestServer(t)
	rec := postWithToken(t, s.Handler(), "/v1/tasks", `{"title":"t","instructions":"  "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestCreateTaskBadJSON400(t *testing.T) {
	s, _ := newTestServer(t)
	rec := postWithToken(t, s.Handler(), "/v1/tasks", `{not json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestCreateTaskConflict409(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := New(Deps{
		Store: store,
		Token: testToken,
		Submit: func(TaskRequest) (string, error) {
			return "", fmt.Errorf("task already exists: %w", ErrConflict)
		},
	})
	rec := postWithToken(t, s.Handler(), "/v1/tasks", `{"instructions":"x"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("code = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestCancelStopsRunningOps(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutOp("j1", agentjob.LoopOp{ID: "op1", Tool: "hang", Status: agentjob.OpRunning}); err != nil {
		t.Fatal(err)
	}
	doneCh := make(chan ops.Result, 1)
	runner := &ops.Runner{
		Registry: ops.NewRegistry(hangTool{}),
		Timeouts: map[ops.Class]time.Duration{ops.Normal: 10 * time.Second},
		OnDone:   func(jobID, opID string, res ops.Result) { doneCh <- res },
	}
	if err := runner.Start(ops.Call{JobID: "j1", OpID: "op1", Name: "hang"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunningOp(t, runner, "op1")

	s := New(Deps{Store: store, Runner: runner, Token: testToken})
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/cancel", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	select {
	case res := <-doneCh:
		if res.Status != agentjob.OpCancelled {
			t.Fatalf("op result = %+v, want status %q", res, agentjob.OpCancelled)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OnDone did not arrive after the cancel")
	}
	job, err := store.Get("j1")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Parked {
		t.Fatalf("job status = %q, want %q (stopped is the store's parked status)", job.Status, agentjob.Parked)
	}
}

func TestCancelTwiceIsNoop(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/cancel", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel %d: code = %d, want 200 (body %s)", i+1, rec.Code, rec.Body.String())
		}
	}
	job, err := store.Get("j1")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Parked {
		t.Fatalf("job status = %q, want %q", job.Status, agentjob.Parked)
	}
}

func TestCancelUnknown404(t *testing.T) {
	s, _ := newTestServer(t)
	rec := postWithToken(t, s.Handler(), "/v1/tasks/nope/cancel", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != `{"error":"not found"}` {
		t.Fatalf("body = %q, want %q", body, `{"error":"not found"}`)
	}
}

// TestCancelThenPause: {"then":"pause"} on a running job parks no one —
// the job comes out paused, resumable without a re-queue.
func TestCancelThenPause(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/cancel", `{"then":"pause"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	job, err := store.Get("j1")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Paused {
		t.Fatalf("job status = %q, want %q", job.Status, agentjob.Paused)
	}
}

// TestCancelThenRestart: {"then":"restart"} on a running job re-queues
// it ready — the loop claims it again.
func TestCancelThenRestart(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/cancel", `{"then":"restart"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	job, err := store.Get("j1")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Ready {
		t.Fatalf("job status = %q, want %q", job.Status, agentjob.Ready)
	}
}

// TestCancelThenRestartNotRunning: the store's Restart silently no-ops
// on a job that is not running, so a restart of a claimed job must fall
// through to the direct status write — the response must say what the
// job really is.
func TestCancelThenRestartNotRunning(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("j1", agentjob.State{Status: agentjob.Claimed}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/cancel", `{"then":"restart"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	job, err := store.Get("j1")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Ready {
		t.Fatalf("job status = %q, want %q — Restart no-ops off running, the fallback must land it ready", job.Status, agentjob.Ready)
	}
}

// TestCancelThenUnknown400: an unknown then is a 400 and changes
// nothing.
func TestCancelThenUnknown400(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/cancel", `{"then":"bogus"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	job, err := store.Get("j1")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if job.Status != agentjob.Ready {
		t.Fatalf("job status = %q, want %q (a 400 changes nothing)", job.Status, agentjob.Ready)
	}
}

// ingestTree ingests a three-level task tree root -> child -> grand.
func ingestTree(t *testing.T, store *agentjob.Store) {
	t.Helper()
	for _, sp := range []agentjob.Spec{
		{ID: "root", Title: "r", Instructions: "i"},
		{ID: "child", Title: "c", Instructions: "i", ParentID: "root"},
		{ID: "grand", Title: "g", Instructions: "i", ParentID: "child"},
	} {
		if _, err := store.Ingest(sp); err != nil {
			t.Fatalf("ingest %s: %v", sp.ID, err)
		}
	}
}

// TestCancelCascadesToDescendants: cancelling the root of a three-level
// tree cancels the whole tree — the child's running op is cancelled and
// every descendant lands in the same then-state as the root (card
// m8-4f). The grandchild is ready (not started): its cancel must take
// the direct SetStatus fallback, not Store.Stop.
func TestCancelCascadesToDescendants(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	ingestTree(t, store)
	for _, id := range []string{"root", "child"} {
		if err := store.SetStatus(id, agentjob.State{Status: agentjob.Running}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PutOp("child", agentjob.LoopOp{ID: "op1", Tool: "hang", Status: agentjob.OpRunning}); err != nil {
		t.Fatal(err)
	}
	doneCh := make(chan ops.Result, 1)
	runner := &ops.Runner{
		Registry: ops.NewRegistry(hangTool{}),
		Timeouts: map[ops.Class]time.Duration{ops.Normal: 10 * time.Second},
		OnDone:   func(jobID, opID string, res ops.Result) { doneCh <- res },
	}
	if err := runner.Start(ops.Call{JobID: "child", OpID: "op1", Name: "hang"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunningOp(t, runner, "op1")

	s := New(Deps{Store: store, Runner: runner, Token: testToken})
	rec := postWithToken(t, s.Handler(), "/v1/tasks/root/cancel", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if body.ID != "root" || body.Status != agentjob.Parked {
		t.Fatalf("response = %+v, want the root parked", body)
	}
	select {
	case res := <-doneCh:
		if res.Status != agentjob.OpCancelled {
			t.Fatalf("op result = %+v, want status %q", res, agentjob.OpCancelled)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OnDone did not arrive after the cancel")
	}
	for _, id := range []string{"root", "child", "grand"} {
		job, err := store.Get(id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if job.Status != agentjob.Parked {
			t.Fatalf("%s status = %q, want %q (stop cascades to the whole tree)", id, job.Status, agentjob.Parked)
		}
	}
}

// TestCancelCascadeLeavesFinishedDescendants: a cancel that lands after
// a descendant finished cleanly must not touch the finished job — the
// rest of the tree still cascades (card m8-4f).
func TestCancelCascadeLeavesFinishedDescendants(t *testing.T) {
	s, store := newTestServer(t)
	ingestTree(t, store)
	for _, id := range []string{"root", "grand"} {
		if err := store.SetStatus(id, agentjob.State{Status: agentjob.Running}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetStatus("child", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/root/cancel", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	for id, want := range map[string]string{
		"root":  agentjob.Parked,
		"child": agentjob.Done, // finished: the cascade leaves it where it is
		"grand": agentjob.Parked,
	} {
		job, err := store.Get(id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if job.Status != want {
			t.Fatalf("%s status = %q, want %q", id, job.Status, want)
		}
	}
}

// TestCancelThenPauseCascades: {"then":"pause"} on the root parks no
// one — every descendant of the running tree comes out paused, like the
// root (card m8-4f).
func TestCancelThenPauseCascades(t *testing.T) {
	s, store := newTestServer(t)
	ingestTree(t, store)
	for _, id := range []string{"root", "child", "grand"} {
		if err := store.SetStatus(id, agentjob.State{Status: agentjob.Running}); err != nil {
			t.Fatal(err)
		}
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/root/cancel", `{"then":"pause"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	for _, id := range []string{"root", "child", "grand"} {
		job, err := store.Get(id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if job.Status != agentjob.Paused {
			t.Fatalf("%s status = %q, want %q (pause cascades to the whole tree)", id, job.Status, agentjob.Paused)
		}
	}
}

func TestMessageAppended(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/messages", `{"text":"please hurry"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	msgs, err := store.Messages("j1")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("len(msgs) = %d, want 1", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Fatalf("role = %q, want %q", msgs[0].Role, "user")
	}
	var text string
	if err := json.Unmarshal(msgs[0].Content, &text); err != nil {
		t.Fatalf("unmarshal content: %v", err)
	}
	if text != "please hurry" {
		t.Fatalf("content = %q, want %q", text, "please hurry")
	}
}

func TestMessageEmpty400(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	rec := postWithToken(t, s.Handler(), "/v1/tasks/j1/messages", `{"text":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestWritesRequireToken(t *testing.T) {
	s, store := newTestServer(t)
	if _, err := store.Ingest(agentjob.Spec{ID: "j1", Title: "j", Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	calls := []struct {
		path string
		body string
	}{
		{"/v1/tasks", `{"instructions":"x"}`},
		{"/v1/tasks/j1/cancel", ""},
		{"/v1/tasks/j1/messages", `{"text":"x"}`},
		{"/v1/tasks/j1/approvals", "{}"},
	}
	for _, c := range calls {
		rec := postNoToken(t, s.Handler(), c.path, c.body)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: code = %d, want 401 (body %s)", c.path, rec.Code, rec.Body.String())
		}
		if body := rec.Body.String(); body != `{"error":"unauthorized"}` {
			t.Fatalf("%s: body = %q, want %q", c.path, body, `{"error":"unauthorized"}`)
		}
	}
}

// TestCreateTaskPublishesEvent: a create and a message each publish their
// loop event with the right payload (card m9-2a).
func TestCreateTaskPublishesEvent(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	var mu sync.Mutex
	var events []struct {
		typ   string
		jobID string
		data  map[string]string
	}
	s := New(Deps{
		Store:    store,
		Redactor: redact.New(nil),
		Token:    testToken,
		Version:  "test",
		PublishEvent: func(typ, jobID string, data map[string]string) {
			mu.Lock()
			events = append(events, struct {
				typ   string
				jobID string
				data  map[string]string
			}{typ, jobID, data})
			mu.Unlock()
		},
	})
	rec := postWithToken(t, s.Handler(), "/v1/tasks",
		`{"title":"the task","instructions":"do the thing"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("code = %d, want 201 (body %s)", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rec = postWithToken(t, s.Handler(), "/v1/tasks/"+created.ID+"/messages", `{"text":"a note"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	mu.Lock()
	got := make([]struct {
		typ   string
		jobID string
		data  map[string]string
	}, len(events))
	copy(got, events)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("events = %+v, want task.submitted then user.message", got)
	}
	if got[0].typ != "task.submitted" || got[0].jobID != created.ID || got[0].data["title"] != "the task" {
		t.Errorf("first event = %+v, want task.submitted with the title", got[0])
	}
	if got[1].typ != "user.message" || got[1].jobID != created.ID || got[1].data["text"] != "a note" {
		t.Errorf("second event = %+v, want user.message with the text", got[1])
	}
}
