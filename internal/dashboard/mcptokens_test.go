package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// newMCPTokensServer builds a Server pointed at a throwaway token file and
// audit log, so a test never touches the real ~/.config/jarvis store. Both
// paths are read through mcpTokenPath()/mcpAuditPath() (JOBOPS_TOKENS /
// JOBOPS_AUDIT), which read the environment on every call — no caching to
// defeat here.
func newMCPTokensServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, "mcp-tokens.json")
	auditPath := filepath.Join(dir, "jobops-audit.jsonl")
	t.Setenv("JOBOPS_TOKENS", tokenPath)
	t.Setenv("JOBOPS_AUDIT", auditPath)
	return &Server{}, tokenPath, auditPath
}

func postMCPToken(t *testing.T, s *Server, caller, role string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(mcpTokenAddRequest{Caller: caller, Role: role})
	req := httptest.NewRequest("POST", "/api/mcp-tokens", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleMCPTokensAdd(w, req)
	return w
}

func deleteMCPToken(t *testing.T, s *Server, caller string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("DELETE", "/api/mcp-tokens/"+caller, nil)
	req.SetPathValue("caller", caller)
	w := httptest.NewRecorder()
	s.handleMCPTokensRevoke(w, req)
	return w
}

func TestMCPTokensAddListRevoke(t *testing.T) {
	s, tokenPath, _ := newMCPTokensServer(t)

	// Mint one.
	w := postMCPToken(t, s, "hermes-laptop", "agent")
	if w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	var add struct {
		Token  string `json:"token"`
		Caller string `json:"caller"`
		Role   string `json:"role"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &add); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(add.Token, jobops.TokenPrefix) {
		t.Errorf("token = %q, want the %q prefix", add.Token, jobops.TokenPrefix)
	}
	if add.Caller != "hermes-laptop" || add.Role != "agent" {
		t.Errorf("add response = %+v", add)
	}

	// The token is never in the file, only its hash.
	data, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), add.Token) {
		t.Error("token file contains the bearer token in plaintext")
	}

	// List shows caller/role/created and nothing else.
	w = httptest.NewRecorder()
	s.handleMCPTokensList(w, httptest.NewRequest("GET", "/api/mcp-tokens", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d", w.Code)
	}
	var list []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0]["caller"] != "hermes-laptop" || list[0]["role"] != "agent" {
		t.Fatalf("list = %v", list)
	}
	if _, ok := list[0]["sha256"]; ok {
		t.Error("list leaked the token hash")
	}
	if strings.Contains(w.Body.String(), add.Token) {
		t.Error("list leaked the token")
	}

	// Revoke.
	w = deleteMCPToken(t, s, "hermes-laptop")
	if w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}

	// Revoking again is a 404.
	w = deleteMCPToken(t, s, "hermes-laptop")
	if w.Code != http.StatusNotFound {
		t.Fatalf("re-remove: want 404, got %d", w.Code)
	}

	// The list is empty again.
	w = httptest.NewRecorder()
	s.handleMCPTokensList(w, httptest.NewRequest("GET", "/api/mcp-tokens", nil))
	var list2 []map[string]any
	json.Unmarshal(w.Body.Bytes(), &list2)
	if len(list2) != 0 {
		t.Fatalf("after revoke: %v", list2)
	}
}

func TestMCPTokensAddValidation(t *testing.T) {
	s, _, _ := newMCPTokensServer(t)
	for _, tc := range []struct {
		name   string
		caller string
		role   string
		want   int
	}{
		{"empty caller", "", "agent", http.StatusBadRequest},
		{"uppercase caller", "Hermes", "agent", http.StatusBadRequest},
		{"caller too short", "a", "agent", http.StatusBadRequest},
		{"caller too long", strings.Repeat("a", 33), "agent", http.StatusBadRequest},
		{"leading hyphen", "-hermes", "agent", http.StatusBadRequest},
		{"bad role", "hermes-laptop", "superuser", http.StatusBadRequest},
		{"empty role defaults to agent", "hermes-laptop", "", http.StatusOK},
		{"explicit owner role", "second-owner", "owner", http.StatusOK},
		{"explicit reader role", "hermes-reader", "reader", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postMCPToken(t, s, tc.caller, tc.role)
			if w.Code != tc.want {
				t.Errorf("got %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestMCPTokensAddDuplicateCaller(t *testing.T) {
	s, _, _ := newMCPTokensServer(t)
	if w := postMCPToken(t, s, "hermes-laptop", "agent"); w.Code != http.StatusOK {
		t.Fatalf("first add: %d %s", w.Code, w.Body.String())
	}
	w := postMCPToken(t, s, "hermes-laptop", "reader")
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate add: want 409, got %d %s", w.Code, w.Body.String())
	}
}

func TestMCPTokensAudit(t *testing.T) {
	s, _, auditPath := newMCPTokensServer(t)

	w := postMCPToken(t, s, "hermes-laptop", "agent")
	if w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body.String())
	}
	var add struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &add); err != nil {
		t.Fatal(err)
	}

	if w := deleteMCPToken(t, s, "hermes-laptop"); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}

	entries, err := jobops.ReadAudit(auditPath, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("want 2 audit entries (add + revoke), got %d: %+v", len(entries), entries)
	}
	// ReadAudit only reverses to newest-first when n actually truncated the
	// file (n < len(entries)); with n=10 over 2 entries it returns them
	// oldest-first, so match by op rather than by position.
	var addEntry, revokeEntry *jobops.Entry
	for i := range entries {
		switch entries[i].Op {
		case jobops.OpMCPAddToken:
			addEntry = &entries[i]
		case jobops.OpMCPRevokeToken:
			revokeEntry = &entries[i]
		}
	}
	if addEntry == nil {
		t.Fatal("no add entry audited")
	}
	if revokeEntry == nil {
		t.Fatal("no revoke entry audited")
	}
	if addEntry.Args["target_role"] != "agent" {
		t.Errorf("add entry target_role = %v, want agent", addEntry.Args["target_role"])
	}
	for _, e := range entries {
		// The caller is always the viewer: these routes sit behind
		// requireOwner, so by the time a handler runs the actor is an
		// owner (see mcpTokenAudit's comment).
		if e.Caller != users.DefaultOwner {
			t.Errorf("audit caller = %q, want %q (the viewer)", e.Caller, users.DefaultOwner)
		}
		if e.Role != jobops.RoleOwner {
			t.Errorf("audit role = %q, want owner", e.Role)
		}
		if e.Args["target_caller"] != "hermes-laptop" {
			t.Errorf("audit target_caller = %v, want hermes-laptop", e.Args["target_caller"])
		}
		data, _ := json.Marshal(e)
		if strings.Contains(string(data), add.Token) {
			t.Error("audit log leaked the token")
		}
	}
}

func TestMCPTokensPageRenders(t *testing.T) {
	s := &Server{}
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatal(err)
	}
	s.tmpl = tmpl
	w := httptest.NewRecorder()
	s.handleMCPTokensPage(w, httptest.NewRequest("GET", "/mcp-tokens", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("page: %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "Shown once") {
		t.Fatal("page missing the shown-once notice")
	}
	if !strings.Contains(body, "/api/mcp-tokens") {
		t.Fatal("page does not reference the API")
	}
	if !strings.Contains(body, "Generate token") {
		t.Fatal("page has no Generate token button")
	}
	if !strings.Contains(body, `~/.config/jarvis/mcp-token`) {
		t.Fatal("page does not show the save-to-file line")
	}
	if !strings.Contains(body, `claude mcp add --transport http`) {
		t.Fatal("page does not show the claude mcp add line")
	}
	if !strings.Contains(body, `class="sitenav"`) {
		t.Fatal("page rendered without the shared nav")
	}
}