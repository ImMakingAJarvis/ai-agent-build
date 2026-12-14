package dashboard

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
)

// testStoreWithSecret opens a store in a temp dir holding one known
// secret and returns the store plus the value (never printed).
func testStoreWithSecret(t *testing.T) (*secrets.Store, string) {
	t.Helper()
	st, err := secrets.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	val := "sk-test-secret-value-0123456789"
	if err := st.Put("test-key", val); err != nil {
		t.Fatal(err)
	}
	return st, val
}

func TestBuildLogRedactorFromStore(t *testing.T) {
	st, val := testStoreWithSecret(t)
	lr := buildLogRedactor(st)
	out := lr.apply("token is " + val + " here")
	if strings.Contains(out, val) {
		t.Fatal("known secret value survived Apply")
	}
	if !strings.Contains(out, "[redacted]") {
		t.Fatalf("expected a redaction placeholder, got %q", out)
	}
	if lr.hold < minStreamHold {
		t.Fatalf("hold %d < floor %d", lr.hold, minStreamHold)
	}
}

func TestBuildLogRedactorNilStore(t *testing.T) {
	lr := buildLogRedactor(nil)
	if lr == nil || lr.r == nil {
		t.Fatal("nil store must still yield a usable redactor")
	}
	// A well-known token pattern is redacted without any store.
	out := lr.apply("key ghp_" + strings.Repeat("a", 36))
	if strings.Contains(out, "ghp_") {
		t.Fatal("token pattern survived Apply")
	}
}

// TestRawStreamRedactsAcrossChunks puts a secret value across the
// handler's 32 KiB chunk boundary: the sliding window must still redact
// it (the carry re-evaluates a match that straddles two reads).
func TestRawStreamRedactsAcrossChunks(t *testing.T) {
	st, val := testStoreWithSecret(t)
	dir := t.TempDir()
	jobs, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Ingest(agentjob.Spec{ID: "leaky"}); err != nil {
		t.Fatal(err)
	}
	// One long line so the value lands inside the second 32 KiB read.
	line := strings.Repeat("a", 32700) + val + strings.Repeat("b", 200) + "\n"
	if err := jobs.WriteFile("leaky", "transcript.txt", []byte(line)); err != nil {
		t.Fatal(err)
	}
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl")}
	s.secrets = &secretsState{store: st}
	s.refreshRedactor()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/jobs/{id}/log/stream", s.handleJobLogStream)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/jobs/leaky/log/stream?tail=0", nil))
	body := rec.Body.String()
	if strings.Contains(body, val) {
		t.Fatal("secret value crossed the wire in the raw stream")
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatal("expected a redaction placeholder in the raw stream")
	}
	if !strings.Contains(body, strings.Repeat("a", 100)) || !strings.Contains(body, strings.Repeat("b", 100)) {
		t.Fatal("sliding window dropped non-secret bytes")
	}
}

func TestLiveParserRedactsToolResult(t *testing.T) {
	st, val := testStoreWithSecret(t)
	red := buildLogRedactor(st).r
	p := &LiveParser{red: red}
	line := `{"type":"user","message":{"content":[{"type":"tool_result","content":"` + val + `"}]}}`
	evs := p.Feed(line)
	if len(evs) != 1 {
		t.Fatalf("events=%d", len(evs))
	}
	if strings.Contains(evs[0].Body, val) {
		t.Fatal("tool result carried the secret")
	}
	if !strings.Contains(evs[0].Body, "[redacted]") {
		t.Fatalf("expected placeholder, got %q", evs[0].Body)
	}
	// A parser with no redactor is unchanged (nil is the identity).
	p2 := &LiveParser{}
	evs2 := p2.Feed(line)
	if !strings.Contains(evs2[0].Body, val) {
		t.Fatal("nil redactor should be the identity")
	}
}

func TestJobLogHTMLRedactsSecret(t *testing.T) {
	st, val := testStoreWithSecret(t)
	dir := t.TempDir()
	jobs, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Ingest(agentjob.Spec{ID: "leaky2"}); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","message":{"content":[{"type":"tool_result","content":"output: ` + val + `"}]}}` + "\n"
	if err := jobs.WriteFile("leaky2", "transcript.txt", []byte(line)); err != nil {
		t.Fatal(err)
	}
	tmpl, err := template.New("").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl"), tmpl: tmpl}
	s.secrets = &secretsState{store: st}
	s.refreshRedactor()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /html/jobs/{id}", s.handleJobLogHTML)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/html/jobs/leaky2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, val) {
		t.Fatal("secret value served on the job log page")
	}
	if !strings.Contains(body, "[redacted]") {
		t.Fatal("expected a redaction placeholder on the job log page")
	}
}