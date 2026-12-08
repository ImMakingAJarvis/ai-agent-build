// models_test.go covers POST /v1/models/{id}/suspend (card m6-2i) with
// a fake Suspender: the grace the handler passes, the error mapping,
// the unknown-model 404, the nil-Suspender 503 and the Guard's token
// check.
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

// fakeSuspender is a Suspender (card m6-2i) for the handler tests: it
// records the grace Suspend was called with and answers with what the
// test set on it.
type fakeSuspender struct {
	model     string
	grace     time.Duration // set by Suspend; the tests check it
	result    SuspendOut
	err       error
	suspended bool
}

func (f *fakeSuspender) ModelID() string { return f.model }
func (f *fakeSuspender) Suspended() bool { return f.suspended }
func (f *fakeSuspender) Resume(context.Context) (ResumeOut, error) {
	return ResumeOut{}, nil
}
func (f *fakeSuspender) Suspend(_ context.Context, grace time.Duration) (SuspendOut, error) {
	f.grace = grace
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
