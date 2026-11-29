package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/tools"
)

// memRun runs the memory_search tool with the given args.
func memRun(t *testing.T, ms tools.MemorySearch, args string) ops.Result {
	t.Helper()
	return ms.Run(context.Background(), ops.Call{Args: json.RawMessage(args)}, func() {})
}

// memServer answers /search with the given hits JSON body.
func memServer(t *testing.T, body string, got *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			t.Errorf("path = %q, want /search", r.URL.Path)
		}
		if got != nil {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
}

const memHits = `{"results":[
 {"source":"job","path":"notes/agent/done.md","score":0.8234,
  "text":"shipped the vector graph (PR #101)"},
 {"source":"repo-doc","path":"docs/event-driven.md","score":0.51,
  "text":"the switchboard wakes the job when a result lands"}]}`

func TestSpecNameAndRequiredQuery(t *testing.T) {
	spec := tools.MemorySearch{}.Spec()
	if spec.Name != "memory_search" {
		t.Errorf("Name = %q, want memory_search", spec.Name)
	}
	var sch struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(spec.Schema, &sch); err != nil {
		t.Fatalf("schema does not parse: %v", err)
	}
	if len(sch.Required) != 1 || sch.Required[0] != "query" {
		t.Errorf("required = %v, want [query]", sch.Required)
	}
}

func TestRunPostsQueryKSource(t *testing.T) {
	var got map[string]any
	srv := memServer(t, memHits, &got)
	defer srv.Close()
	res := memRun(t, tools.MemorySearch{URL: srv.URL}, `{"query":"wake word","k":3,"source":"job"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status = %q, want done (err %q)", res.Status, res.Error)
	}
	if got["query"] != "wake word" || got["k"] != float64(3) || got["source"] != "job" {
		t.Errorf("posted %v, want query/k/source", got)
	}
}

func TestRunDefaultsKTo5(t *testing.T) {
	var got map[string]any
	srv := memServer(t, memHits, &got)
	defer srv.Close()
	res := memRun(t, tools.MemorySearch{URL: srv.URL}, `{"query":"wake word"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status = %q, want done (err %q)", res.Status, res.Error)
	}
	if got["k"] != float64(5) {
		t.Errorf("k = %v, want 5", got["k"])
	}
	if _, ok := got["source"]; ok {
		t.Errorf("source posted though absent: %v", got)
	}
}

func TestRunClampsKTo10(t *testing.T) {
	var got map[string]any
	srv := memServer(t, memHits, &got)
	defer srv.Close()
	res := memRun(t, tools.MemorySearch{URL: srv.URL}, `{"query":"wake word","k":50}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status = %q, want done (err %q)", res.Status, res.Error)
	}
	if got["k"] != float64(10) {
		t.Errorf("k = %v, want 10 (clamped)", got["k"])
	}
}

func TestRunFormatsHits(t *testing.T) {
	long := strings.Repeat("x", 450)
	body := fmt.Sprintf(`{"results":[{"source":"queue","path":"job-1","score":0.5,
 "text":"%s"}]}`, long)
	srv := memServer(t, body, nil)
	defer srv.Close()
	res := memRun(t, tools.MemorySearch{URL: srv.URL}, `{"query":"q"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status = %q, want done (err %q)", res.Status, res.Error)
	}
	for _, want := range []string{
		"queue job-1 (0.500)",
		strings.Repeat("x", 400),
	} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output missing %q-ish:\n%s", want[:20], res.Output)
		}
	}
	if strings.Contains(res.Output, strings.Repeat("x", 401)) {
		t.Errorf("output carries more than 400 chars of the hit text")
	}
}

func TestRunRedactsSecretsInHits(t *testing.T) {
	secret := "supersecretvalue123"
	body := fmt.Sprintf(`{"results":[{"source":"job","path":"j","score":0.9,
 "text":"token is %s here"}]}`, secret)
	srv := memServer(t, body, nil)
	defer srv.Close()
	ms := tools.MemorySearch{URL: srv.URL, Redactor: redact.New([]string{secret})}
	res := memRun(t, ms, `{"query":"q"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status = %q, want done (err %q)", res.Status, res.Error)
	}
	if strings.Contains(res.Output, secret) {
		t.Errorf("output carries the secret:\n%s", res.Output)
	}
	if !strings.Contains(res.Output, "[redacted]") {
		t.Errorf("output missing the redaction placeholder:\n%s", res.Output)
	}
}

func TestRunServiceDownIsFailedResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // the port is now refused
	res := memRun(t, tools.MemorySearch{URL: url}, `{"query":"q"}`)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status = %q, want failed", res.Status)
	}
	if res.Error == "" {
		t.Error("failed result without an error line")
	}
	if strings.Contains(res.Error, "\n") {
		t.Errorf("error is not one line: %q", res.Error)
	}
}

func TestRunTimeoutIsFailedResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()
	start := time.Now()
	res := memRun(t, tools.MemorySearch{
		URL:    srv.URL,
		Client: &http.Client{Timeout: 50 * time.Millisecond},
	}, `{"query":"q"}`)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status = %q, want failed", res.Status)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("run took %s, the timeout bound was not honoured", time.Since(start))
	}
}

func TestEmptyQueryIsFailedResult(t *testing.T) {
	seen := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = true
	}))
	defer srv.Close()
	for _, args := range []string{`{}`, `{"query":"  "}`} {
		res := memRun(t, tools.MemorySearch{URL: srv.URL}, args)
		if res.Status != agentjob.OpFailed {
			t.Errorf("args %s: status = %q, want failed", args, res.Status)
		}
	}
	if seen {
		t.Error("an empty query still reached the service")
	}
}
