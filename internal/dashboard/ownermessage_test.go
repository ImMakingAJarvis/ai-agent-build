package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/inbox"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	// New() resolves the broker URL through queue.ResolveURL (JDB t6).
	// These handler tests never dial, so any syntactically valid URL is
	// enough; the point is only that the server is constructed.
	t.Setenv("RABBITMQ_URL", "amqp://test:test@127.0.0.1:5672")
	s, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

// TestNewRequiresBroker pins the JDB t6 contract: with no broker named by
// either source, New() fails with the resolver's message unchanged instead
// of falling back to a default the operator never set.
func TestNewRequiresBroker(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("RABBITMQ_URL", "")
	_, err := New()
	if err == nil {
		t.Fatal("New() must fail when no broker is configured")
	}
	if !strings.Contains(err.Error(), "RABBITMQ_URL is not set") {
		t.Fatalf("error must be the resolver's own, got: %v", err)
	}
}

func TestOwnerMessageEndpoint(t *testing.T) {
	s := newTestServer(t)

	req := httptest.NewRequest("POST", "/api/owner-message",
		strings.NewReader(`{"message":"  skip the benchmarks  "}`))
	w := httptest.NewRecorder()
	s.handleOwnerMessage(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if got := inbox.Count(); got != 1 {
		t.Fatalf("pending = %d, want 1", got)
	}
	// No job running: the response says the message waits for the next round.
	if !strings.Contains(w.Body.String(), "no job is running") {
		t.Fatalf("response = %s", w.Body.String())
	}

	// A running job is named in the response.
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "j1", Title: "T"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	if got := s.currentAgentJobID(); got != "j1" {
		t.Fatalf("currentAgentJobID = %q", got)
	}
	req2 := httptest.NewRequest("POST", "/api/owner-message",
		strings.NewReader(`{"message":"fix the tests"}`))
	w2 := httptest.NewRecorder()
	s.handleOwnerMessage(w2, req2)
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), "j1") {
		t.Fatalf("status = %d, body %s", w2.Code, w2.Body.String())
	}

	// Empty and bad bodies are rejected and leave the inbox untouched.
	for _, body := range []string{`{"message":"   "}`, `not json`} {
		req3 := httptest.NewRequest("POST", "/api/owner-message", strings.NewReader(body))
		w3 := httptest.NewRecorder()
		s.handleOwnerMessage(w3, req3)
		if w3.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d", body, w3.Code)
		}
	}
	if got := inbox.Count(); got != 2 {
		t.Fatalf("pending = %d, want 2", got)
	}
}
