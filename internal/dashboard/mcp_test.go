package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// mcpFixture is a dashboard Server pointed at a temp job store and a temp
// token file, with a helper that issues a JSON-RPC call and decodes it.
type mcpFixture struct {
	srv      *Server
	storeDir string
	tokenDir string
}

func newMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	dir := t.TempDir()
	st, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{
		ID: "mcp-1", Title: "First job", Driver: "local", Class: "build", Priority: 5,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("mcp-1", agentjob.State{Status: agentjob.Ready}); err != nil {
		t.Fatal(err)
	}

	tokenDir := t.TempDir()
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl")}
	s.mcpTokens = newTokenCache(filepath.Join(tokenDir, "mcp-tokens.json"))
	return &mcpFixture{srv: s, storeDir: dir, tokenDir: tokenDir}
}

// tokenPath is the token file the fixture's cache reads.
func (f *mcpFixture) tokenPath() string {
	return filepath.Join(f.tokenDir, "mcp-tokens.json")
}

// addToken issues a bearer token for the role and returns it.
func (f *mcpFixture) addToken(t *testing.T, caller string, role jobops.Role) string {
	t.Helper()
	bearer, err := jobops.AddToken(f.tokenPath(), caller, role)
	if err != nil {
		t.Fatal(err)
	}
	return bearer
}

// rpc issues a JSON-RPC request and returns the status and the decoded body.
func (f *mcpFixture) rpc(t *testing.T, bearer, method string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": method, "params": params,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	f.srv.handler().ServeHTTP(rec, req)

	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("response is not JSON: %v (%s)", err, rec.Body.String())
		}
	}
	return rec.Code, out
}

// callTool runs tools/call. It returns the result text and, separately, the
// failure: an RPC error, or — when the dispatcher ran the tool and the tool
// itself failed — the text the handler's error was rendered into, reported
// through isError. A caller that only reads the text cannot tell a tool
// failure from a tool answer, so the helper tells them apart.
func (f *mcpFixture) callTool(t *testing.T, bearer, name string, args map[string]any) (string, string) {
	t.Helper()
	status, body := f.rpc(t, bearer, "tools/call", map[string]any{
		"name": name, "arguments": args,
	})
	if status != http.StatusOK {
		t.Fatalf("tools/call %s: status %d body %v", name, status, body)
	}
	result, _ := body["result"].(map[string]any)
	if result == nil {
		rpcErr, _ := body["error"].(map[string]any)
		msg, _ := rpcErr["message"].(string)
		return "", msg
	}
	isError, _ := result["isError"].(bool)
	content, _ := result["content"].([]any)
	var text string
	if len(content) > 0 {
		if c, ok := content[0].(map[string]any); ok {
			text, _ = c["text"].(string)
		}
	}
	if isError {
		return text, text
	}
	return text, ""
}

// TestMCPNoTokenIs401 is the acceptance check: an unauthenticated call is
// refused with 401 and a flat "bad token", for every method.
func TestMCPNoTokenIs401(t *testing.T) {
	f := newMCPFixture(t)

	for _, method := range []string{"tools/list", "tools/call", "initialize"} {
		status, body := f.rpc(t, "", method, map[string]any{"name": "queue", "arguments": map[string]any{}})
		if status != http.StatusUnauthorized {
			t.Errorf("%s without a token: status %d, want 401", method, status)
		}
		if got := body["error"]; got != "bad token" {
			t.Errorf("%s without a token: error %v, want \"bad token\"", method, got)
		}
	}
}

// TestMCPBadTokenIs401: a token that is not in the file is refused the same
// way as a missing one, so a caller cannot probe for real ids.
func TestMCPBadTokenIs401(t *testing.T) {
	f := newMCPFixture(t)
	f.addToken(t, "reader-one", jobops.RoleReader)

	status, body := f.rpc(t, "not-a-real-token", "tools/list", nil)
	if status != http.StatusUnauthorized {
		t.Errorf("status %d, want 401", status)
	}
	if got := body["error"]; got != "bad token" {
		t.Errorf("error %v, want \"bad token\"", got)
	}
}

// TestMCPToolsList is the acceptance check: the catalog names the read tools
// and the write tools (card jmc-6), and nothing else.
func TestMCPToolsList(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	status, body := f.rpc(t, tok, "tools/list", nil)
	if status != http.StatusOK {
		t.Fatalf("status %d, want 200", status)
	}
	result, _ := body["result"].(map[string]any)
	tools, _ := result["tools"].([]any)

	got := map[string]bool{}
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		name, _ := tool["name"].(string)
		got[name] = true
	}
	for _, want := range []string{
		"queue", "job_show", "job_log", "jobs_recent",
		"job_add", "job_requeue", "job_skip", "job_hold", "job_release",
		"job_stop", "job_message", "plan_upload", "board_comment",
	} {
		if !got[want] {
			t.Errorf("tools/list is missing %q (got %v)", want, got)
		}
	}
	if len(got) != 13 {
		t.Errorf("tools/list has %d tools, want 13: %v", len(got), got)
	}
}

// TestMCPReaderCanCallQueue is the acceptance check: a reader token reads
// the queue and sees the job's one-line rendering.
func TestMCPReaderCanCallQueue(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	text, rpcErr := f.callTool(t, tok, "queue", map[string]any{})
	if rpcErr != "" {
		t.Fatalf("queue: rpc error %q", rpcErr)
	}
	if !strings.Contains(text, "mcp-1") {
		t.Errorf("queue output lacks the job:\n%s", text)
	}
	if !strings.Contains(text, "ready") || !strings.Contains(text, "First job") {
		t.Errorf("queue line lacks status or title:\n%s", text)
	}
}

// TestMCPJobShow: spec and state render as JSON, and acceptance.txt is
// appended when the job has one.
func TestMCPJobShow(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("mcp-1", "acceptance.txt",
		[]byte("one\nstill builds green\n")); err != nil {
		t.Fatal(err)
	}

	text, rpcErr := f.callTool(t, tok, "job_show", map[string]any{"id": "mcp-1"})
	if rpcErr != "" {
		t.Fatalf("job_show: rpc error %q", rpcErr)
	}
	if !strings.Contains(text, `"status"`) || !strings.Contains(text, `"ready"`) {
		t.Errorf("job_show lacks the state JSON:\n%s", text)
	}
	if !strings.Contains(text, "still builds green") {
		t.Errorf("job_show lacks the acceptance tail:\n%s", text)
	}

	if _, rpcErr := f.callTool(t, tok, "job_show", map[string]any{"id": "nope-9"}); rpcErr == "" {
		t.Error("job_show on a missing id: want an error")
	}
	if _, rpcErr := f.callTool(t, tok, "job_show", map[string]any{}); rpcErr == "" {
		t.Error("job_show without an id: want an error")
	}
}

// TestMCPJobLog: output.txt wins, transcript.txt is the fallback, and the
// line count is honoured and clamped.
func TestMCPJobLog(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("mcp-1", "output.txt", []byte("line-a\nline-b\nline-c\n")); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("mcp-1", "transcript.txt", []byte("transcript-should-not-win\n")); err != nil {
		t.Fatal(err)
	}

	text, rpcErr := f.callTool(t, tok, "job_log", map[string]any{"id": "mcp-1", "lines": 10})
	if rpcErr != "" {
		t.Fatalf("job_log: rpc error %q", rpcErr)
	}
	if !strings.Contains(text, "line-c") || strings.Contains(text, "transcript") {
		t.Errorf("job_log did not prefer output.txt:\n%s", text)
	}

	// A job with only a transcript falls back to it.
	if _, err := st.Ingest(agentjob.Spec{ID: "mcp-2", Title: "Transcript only"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("mcp-2", agentjob.State{Status: agentjob.Ready}); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteFile("mcp-2", "transcript.txt", []byte("only-transcript\n")); err != nil {
		t.Fatal(err)
	}
	text, rpcErr = f.callTool(t, tok, "job_log", map[string]any{"id": "mcp-2"})
	if rpcErr != "" {
		t.Fatalf("job_log fallback: rpc error %q", rpcErr)
	}
	if !strings.Contains(text, "only-transcript") {
		t.Errorf("job_log did not fall back to transcript.txt:\n%s", text)
	}

	// No log at all is a clean answer, not an RPC error.
	if _, err := st.Ingest(agentjob.Spec{ID: "mcp-3", Title: "No log"}); err != nil {
		t.Fatal(err)
	}
	text, rpcErr = f.callTool(t, tok, "job_log", map[string]any{"id": "mcp-3"})
	if rpcErr != "" {
		t.Fatalf("job_log with no log: rpc error %q", rpcErr)
	}
	if !strings.Contains(text, "no log") {
		t.Errorf("job_log with no log: %q", text)
	}
}

// TestMCPJobsRecent: finished jobs come back newest first with their error.
func TestMCPJobsRecent(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ id, status, finished, err string }{
		{"old-done", agentjob.Done, "2026-01-01T00:00:00Z", ""},
		{"new-failed", agentjob.Failed, "2026-06-01T00:00:00Z", "boom went wrong"},
		{"mcp-1", agentjob.Ready, "", ""}, // not finished: excluded
	} {
		if _, err := st.Ingest(agentjob.Spec{ID: c.id, Title: c.id}); err != nil {
			t.Fatal(err)
		}
		state := agentjob.State{Status: c.status, FinishedAt: c.finished, Error: c.err}
		if err := st.SetStatus(c.id, state); err != nil {
			t.Fatal(err)
		}
	}

	text, rpcErr := f.callTool(t, tok, "jobs_recent", map[string]any{})
	if rpcErr != "" {
		t.Fatalf("jobs_recent: rpc error %q", rpcErr)
	}
	if strings.Contains(text, "mcp-1") {
		t.Errorf("jobs_recent included a non-finished job:\n%s", text)
	}
	if !strings.Contains(text, "new-failed") || !strings.Contains(text, "boom went wrong") {
		t.Errorf("jobs_recent lacks the failed job or its error:\n%s", text)
	}
	newer := strings.Index(text, "new-failed")
	older := strings.Index(text, "old-done")
	if newer == -1 || older == -1 || newer > older {
		t.Errorf("jobs_recent is not newest first:\n%s", text)
	}
}

// TestMCPTokenReloadOnWrite: the cache follows the file's mtime, so a token
// added after the first load starts working without a restart.
func TestMCPTokenReloadOnWrite(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	if status, _ := f.rpc(t, tok, "tools/list", nil); status != http.StatusOK {
		t.Fatalf("initial token: status %d, want 200", status)
	}

	// AddToken rewrites the file, so the mtime moves. A second token added
	// afterwards must be honoured without a restart.
	newTok := f.addToken(t, "reader-two", jobops.RoleReader)
	forwardMtime(t, f.tokenPath())

	if status, _ := f.rpc(t, newTok, "tools/list", nil); status != http.StatusOK {
		t.Errorf("token added after the cache loaded: status %d, want 200", status)
	}
	// The original still works: the reload replaced, not cleared.
	if status, _ := f.rpc(t, tok, "tools/list", nil); status != http.StatusOK {
		t.Errorf("original token after reload: status %d, want 200", status)
	}
}

// forwardMtime pushes a file's mtime forward by a second so a cache keyed on
// mtime cannot serve a stale hit on a coarse-granularity filesystem.
func forwardMtime(t *testing.T, path string) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	at := fi.ModTime().Add(time.Second)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// TestMCPMissingTokenFileIs401: no token file at all fails closed.
func TestMCPMissingTokenFileIs401(t *testing.T) {
	f := newMCPFixture(t)
	f.srv.mcpTokens = newTokenCache(filepath.Join(f.tokenDir, "does-not-exist.json"))

	if status, _ := f.rpc(t, "whatever", "tools/list", nil); status != http.StatusUnauthorized {
		t.Errorf("status %d, want 401 with no token file", status)
	}
}

// TestMCPRouteOutsideLoginGate: /mcp answers on its own bearer check even
// with DASHBOARD_AUTH on, and an unknown path still goes through the gate.
func TestMCPRouteOutsideLoginGate(t *testing.T) {
	f := newMCPFixture(t)
	f.srv.authOn = true
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	if status, _ := f.rpc(t, tok, "tools/list", nil); status != http.StatusOK {
		t.Errorf("/mcp with auth on and a valid token: status %d, want 200", status)
	}
	// An anonymous page request is still redirected to login.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	f.srv.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Errorf("GET / anonymous with auth on: status %d, want 302", rec.Code)
	}
}

// TestMCPBearerParsing covers the header forms the front door accepts and
// rejects.
func TestMCPBearerParsing(t *testing.T) {
	cases := []struct {
		header string
		ok     bool
		token  string
	}{
		{"Bearer abc123", true, "abc123"},
		{"bearer abc123", true, "abc123"},
		{"Basic abc123", false, ""},
		{"Bearer", false, ""},
		{"", false, ""},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if c.header != "" {
			req.Header.Set("Authorization", c.header)
		}
		got, ok := bearerToken(req)
		if ok != c.ok || (ok && got != c.token) {
			t.Errorf("bearerToken(%q) = (%q,%v), want (%q,%v)", c.header, got, ok, c.token, c.ok)
		}
	}
}

// --- card jmc-7: the audit card's endpoint and its doc -------------------

// auditPathFor is the audit log the fixture's jobops writes to. The fixture
// points JOBOPS_AUDIT here so a test never touches the real log.
func auditPathFor(f *mcpFixture) string {
	return filepath.Join(f.storeDir, "jobops-audit.jsonl")
}

// pointAuditAt sends the handler's audit log into the fixture's temp dir,
// the way TestMCPOwnerRequeuePaidDriverIsAudited does — without it the
// handler reads the real default path and the test writes nowhere it looks.
func pointAuditAt(t *testing.T, f *mcpFixture) {
	t.Helper()
	t.Setenv("JOBOPS_AUDIT", auditPathFor(f))
}

func writeAudit(t *testing.T, f *mcpFixture, entries ...jobops.Entry) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(auditPathFor(f)), 0o700); err != nil {
		t.Fatal(err)
	}
	buf := &bytes.Buffer{}
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(auditPathFor(f), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func getJobopsAudit(t *testing.T, f *mcpFixture, url string) (jobopsAuditResp, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	f.srv.handleJobopsAudit(rec, httptest.NewRequest(http.MethodGet, url, nil))
	var got jobopsAuditResp
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decoding audit response: %v (body %q)", err, rec.Body.String())
		}
	}
	return got, rec
}

// A missing log file is an empty list, not an error: no job operation has
// run yet, and the card must still render.
func TestJobopsAuditMissingFileIsEmpty(t *testing.T) {
	f := newMCPFixture(t)
	pointAuditAt(t, f)
	got, rec := getJobopsAudit(t, f, "/api/jobops/audit")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got.Entries == nil {
		t.Error("entries is nil; the card wants an empty JSON array")
	}
	if len(got.Entries) != 0 {
		t.Errorf("entries = %d, want 0", len(got.Entries))
	}
	if got.Path == "" {
		t.Error("path is empty; the card shows where it read from")
	}
}

// The last hundred, newest first, and the refusals are in there: a caller
// that was told no is the point of the card.
func TestJobopsAuditNewestFirstWithRefusals(t *testing.T) {
	f := newMCPFixture(t)
	pointAuditAt(t, f)
	now := time.Now()
	writeAudit(t, f,
		jobops.Entry{At: now.Add(-2 * time.Minute), Caller: "agent-bots", Role: jobops.RoleAgent, Op: "job_add", Job: "a", OK: true},
		jobops.Entry{At: now.Add(-time.Minute), Caller: "agent-bots", Role: jobops.RoleAgent, Op: "job_stop", Job: "b", OK: false, Error: "agent may change only the jobs it created"},
		jobops.Entry{At: now, Caller: "nathan-mac", Role: jobops.RoleOwner, Op: "job_hold", Job: "c", OK: true},
	)

	got, rec := getJobopsAudit(t, f, "/api/jobops/audit")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	if len(got.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(got.Entries))
	}
	if got.Entries[0].Op != "job_hold" || got.Entries[0].Caller != "nathan-mac" {
		t.Errorf("newest first broken: first is %+v", got.Entries[0])
	}
	// The refusal is the middle entry by time; find it rather than index it,
	// so the assertion is about the entry and not about the sort.
	var refused *jobops.Entry
	for i := range got.Entries {
		if got.Entries[i].Op == "job_stop" {
			refused = &got.Entries[i]
		}
	}
	if refused == nil {
		t.Fatal("the refused job_stop is missing from the list — refusals must be kept")
	}
	if refused.OK {
		t.Error("the refusal came back as ok")
	}
	if !strings.Contains(refused.Error, "only the jobs it created") {
		t.Errorf("the refusal's reason was dropped or altered: %q", refused.Error)
	}
}

// ?n= caps at 100 and rejects nonsense rather than returning everything.
func TestJobopsAuditNClamps(t *testing.T) {
	f := newMCPFixture(t)
	pointAuditAt(t, f)
	now := time.Now()
	var many []jobops.Entry
	for i := 0; i < 150; i++ {
		many = append(many, jobops.Entry{
			At: now.Add(time.Duration(i) * time.Second), Caller: "c", Role: jobops.RoleAgent,
			Op: "job_message", OK: true,
		})
	}
	writeAudit(t, f, many...)

	got, rec := getJobopsAudit(t, f, "/api/jobops/audit?n=1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	if len(got.Entries) != jobopsAuditLimit {
		t.Errorf("entries = %d, want the %d cap", len(got.Entries), jobopsAuditLimit)
	}
	if got.Entries[0].At.Before(many[149].At) {
		t.Error("the capped list is not the newest 100")
	}

	for _, bad := range []string{"?n=0", "?n=-5", "?n=abc"} {
		rec := httptest.NewRecorder()
		f.srv.handleJobopsAudit(rec, httptest.NewRequest(http.MethodGet, "/api/jobops/audit"+bad, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: code = %d, want 400", bad, rec.Code)
		}
	}
}

// The endpoint is owner-only like the rest of the settings page: a member
// gets 403 JSON, not somebody else's record of who called what. With the
// login off the viewer is the default owner, so that request passes — the
// same two cases TestRequireOwnerGates covers for /api/settings.
func TestJobopsAuditIsOwnerOnly(t *testing.T) {
	s := testAuthServer(t)
	h := s.requireOwner(s.handleJobopsAudit)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/jobops/audit", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("owner (login off) code = %d, want 200", rec.Code)
	}

	member := users.User{ID: "partner", Role: users.RoleMember}
	rec = httptest.NewRecorder()
	withViewer(member, h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/jobops/audit", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("member code = %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "owner only") {
		t.Errorf("member body = %q, want the owner-only error", rec.Body.String())
	}
}

// The doc is the setup instructions Nathan follows. A registered tool that
// the doc never names is a tool nobody can find, so the tool list is read
// from the server — not hardcoded here — and every name must appear.
func TestJobsMCPDocNamesEveryTool(t *testing.T) {
	f := newMCPFixture(t)
	doc, err := os.ReadFile(filepath.Join("../..", "docs", "jobs-mcp.md"))
	if err != nil {
		t.Fatalf("reading docs/jobs-mcp.md: %v", err)
	}
	srv := f.srv.mcpServer()
	if len(srv.Tools) == 0 {
		t.Fatal("no tools registered — the fixture or mcpServer is broken")
	}
	for _, tool := range srv.Tools {
		if !strings.Contains(string(doc), tool.Name) {
			t.Errorf("docs/jobs-mcp.md does not name the tool %q", tool.Name)
		}
	}
}

// The doc has to carry the four things the card asks for: the role table,
// the paid-driver rule, the audit file and both setups.
func TestJobsMCPDocCoversRolesRulesAuditAndSetups(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("../..", "docs", "jobs-mcp.md"))
	if err != nil {
		t.Fatalf("reading docs/jobs-mcp.md: %v", err)
	}
	text := string(doc)
	for _, want := range []string{
		"owner", "agent", "reader", // the three roles
		"sonnet", "opus", "haiku", // the paid drivers, named
		"jobops-audit.jsonl",             // the audit file
		"mcp-token add nathan-mac owner", // Nathan's Mac setup
		"mcp-token add agent-bots agent", // the on-box agent setup
		"http://111.1.2.27:8080/mcp",     // the LAN address, never localhost
	} {
		if !strings.Contains(text, want) {
			t.Errorf("docs/jobs-mcp.md is missing %q", want)
		}
	}
}

// TestJobsMCPDocAuditExampleUsesRealOpNames keeps the doc's audit example
// honest: its `op` field is a jobops operation name, never an MCP tool name.
// The example used to read "op":"job_add", which no line in the audit file
// ever carried (jobops records "add"), so anyone reading the file back
// against the doc was looking for a value that does not exist.
func TestJobsMCPDocAuditExampleUsesRealOpNames(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("../..", "docs", "jobs-mcp.md"))
	if err != nil {
		t.Fatalf("reading docs/jobs-mcp.md: %v", err)
	}
	ops := map[string]bool{
		jobops.OpQueue: true, jobops.OpShow: true, jobops.OpAdd: true,
		jobops.OpMessage: true, jobops.OpRequeue: true, jobops.OpSkip: true,
		jobops.OpHold: true, jobops.OpRelease: true, jobops.OpStop: true,
	}
	checked := 0
	for _, line := range strings.Split(string(doc), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, `{"at":`) {
			continue // not an audit example line
		}
		var entry jobops.Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Errorf("the doc's audit example is not valid JSON: %v", err)
			continue
		}
		checked++
		if !ops[entry.Op] {
			t.Errorf("audit example op %q is not a jobops operation (%v); the doc should name what the file holds",
				entry.Op, entry.Op)
		}
	}
	if checked == 0 {
		t.Error("docs/jobs-mcp.md carries no audit example line (a line starting with {\"at\":)")
	}
}
