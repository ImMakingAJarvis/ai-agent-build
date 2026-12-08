// models_test.go covers POST /v1/models/{id}/suspend (card m6-2i) and
// POST /v1/models/{id}/resume and GET /v1/models/{id}/state (card
// m6-2j) with a fake Suspender: the grace the handler passes, the
// error mapping, the unknown-model 404, the nil-Suspender 503 and the
// Guard's token check.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// fakeSuspender is a Suspender (cards m6-2i, m6-2j) for the handler
// tests: it records the grace Suspend was called with, keeps the
// suspended marker the state route reads (Suspend sets it, Resume
// clears it), and answers with what the test set on it.
type fakeSuspender struct {
	model     string
	grace     time.Duration // set by Suspend; the tests check it
	result    SuspendOut
	err       error
	resumeOut ResumeOut // set by the tests; Resume returns it
	resumeErr error
	suspended bool
}

func (f *fakeSuspender) ModelID() string { return f.model }
func (f *fakeSuspender) Suspended() bool { return f.suspended }
func (f *fakeSuspender) Resume(context.Context) (ResumeOut, error) {
	f.suspended = false
	return f.resumeOut, f.resumeErr
}
func (f *fakeSuspender) Suspend(_ context.Context, grace time.Duration) (SuspendOut, error) {
	f.grace = grace
	f.suspended = true
	return f.result, f.err
}

// newSuspendServer builds a Server with the given Suspender (nil for a
// server without one) over a fresh temp store.
func newSuspendServer(t *testing.T, sp Suspender) *Server {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return New(Deps{
		Store:     store,
		Redactor:  redact.New(nil),
		Token:     testToken,
		Version:   "test",
		Suspender: sp,
	})
}

// postSuspend runs POST path against the handler with the bearer token
// and the given body ("" for no body).
func postSuspend(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(http.MethodPost, path, nil)
	} else {
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSuspendOK(t *testing.T) {
	fake := &fakeSuspender{
		model:  "brain",
		result: SuspendOut{Parked: []string{"j1", "j2"}, Preempted: "j3", Snapshots: []string{"j1"}},
	}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/suspend", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var out SuspendOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(out.Parked) != 2 || out.Parked[0] != "j1" || out.Parked[1] != "j2" {
		t.Fatalf("parked = %v, want [j1 j2]", out.Parked)
	}
	if out.Preempted != "j3" {
		t.Fatalf("preempted = %q, want j3", out.Preempted)
	}
	if len(out.Snapshots) != 1 || out.Snapshots[0] != "j1" {
		t.Fatalf("snapshots = %v, want [j1]", out.Snapshots)
	}
}

func TestSuspendDefaultGrace(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/suspend", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if fake.grace != time.Duration(-1) {
		t.Fatalf("grace = %v, want -1 (the Suspender's default)", fake.grace)
	}
}

func TestSuspendGraceBody(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/suspend", `{"grace_ms":5000}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if fake.grace != 5000*time.Millisecond {
		t.Fatalf("grace = %v, want 5s", fake.grace)
	}
}

func TestSuspendUnknownModel404(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/other/suspend", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestSuspendNoSuspender503(t *testing.T) {
	s := newSuspendServer(t, nil)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/suspend", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestSuspendBusy504(t *testing.T) {
	fake := &fakeSuspender{model: "brain", err: errors.New("loop: tick did not stop")}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/suspend", "")
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("code = %d, want 504 (body %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "loop: tick did not stop") {
		t.Fatalf("body %q does not carry the message", body)
	}
}

func TestSuspendBadBody400(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	for name, body := range map[string]string{
		"not json":   `{not json`,
		"negative":   `{"grace_ms":-1}`,
		"wrong type": `{"grace_ms":"five"}`,
	} {
		rec := postSuspend(t, s.Handler(), "/v1/models/brain/suspend", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: code = %d, want 400 (body %s)", name, rec.Code, rec.Body.String())
		}
	}
	if fake.grace != 0 {
		t.Fatalf("Suspend ran on a bad body (grace %v)", fake.grace)
	}
}

func TestSuspendNeedsToken(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	req := httptest.NewRequest(http.MethodPost, "/v1/models/brain/suspend", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestResumeOK(t *testing.T) {
	fake := &fakeSuspender{
		model:     "brain",
		suspended: true,
		resumeOut: ResumeOut{Released: []string{"j1"}, StillWaiting: []string{"j2"}},
	}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/resume", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var out ResumeOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(out.Released) != 1 || out.Released[0] != "j1" {
		t.Fatalf("released = %v, want [j1]", out.Released)
	}
	if len(out.StillWaiting) != 1 || out.StillWaiting[0] != "j2" {
		t.Fatalf("still_waiting = %v, want [j2]", out.StillWaiting)
	}
}

func TestResumeNotSuspendedOK(t *testing.T) {
	// Resuming a model that is not suspended is idempotent: 200 with
	// empty lists.
	fake := &fakeSuspender{
		model:     "brain",
		resumeOut: ResumeOut{Released: []string{}, StillWaiting: []string{}},
	}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/resume", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var out ResumeOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, rec.Body.String())
	}
	if len(out.Released) != 0 || len(out.StillWaiting) != 0 {
		t.Fatalf("released = %v, still_waiting = %v, want both empty", out.Released, out.StillWaiting)
	}
}

func TestResumeUnknown404(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	rec := postSuspend(t, s.Handler(), "/v1/models/other/resume", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestResumeNoSuspender503(t *testing.T) {
	s := newSuspendServer(t, nil)
	rec := postSuspend(t, s.Handler(), "/v1/models/brain/resume", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestModelStateReflectsSuspend(t *testing.T) {
	type stateOut struct {
		ID        string `json:"id"`
		Suspended bool   `json:"suspended"`
	}
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	h := s.Handler()
	state := func() stateOut {
		rec := getWithToken(t, h, "/v1/models/brain/state")
		if rec.Code != http.StatusOK {
			t.Fatalf("state: code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		var st stateOut
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatalf("state: unmarshal: %v (body %s)", err, rec.Body.String())
		}
		if st.ID != "brain" {
			t.Fatalf("state id = %q, want brain", st.ID)
		}
		return st
	}
	rec := postSuspend(t, h, "/v1/models/brain/suspend", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("suspend: code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if st := state(); !st.Suspended {
		t.Fatal("state after suspend: suspended = false, want true")
	}
	rec = postSuspend(t, h, "/v1/models/brain/resume", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("resume: code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if st := state(); st.Suspended {
		t.Fatal("state after resume: suspended = true, want false")
	}
}

func TestModelStateUnknown404(t *testing.T) {
	fake := &fakeSuspender{model: "brain"}
	s := newSuspendServer(t, fake)
	rec := getWithToken(t, s.Handler(), "/v1/models/other/state")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}
