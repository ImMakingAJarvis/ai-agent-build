package dashboard

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
)

// The dashboard's MCP-token management API (dash-mcp-token-button): mint,
// list and revoke the bearer tokens POST /mcp authenticates against, from
// the browser instead of the CLI — so Nathan can issue a token for a new
// client (e.g. the laptop Hermes) without sudo or a shell on the box.
//
// Owner-only, like /api/secrets and /api/users: requireOwner wraps all
// three routes in dashboard.go, so a member never reaches these handlers.
//
// Everything here is jobops and nothing else: AddToken/RevokeToken are the
// same functions the `jarvis-jobs mcp-token` CLI calls, against the same
// file (mcpTokenPath()), so a token minted here and one minted from the CLI
// are interchangeable and /mcp's cache picks either up on its next mtime
// check — no restart, same as a CLI mint today.
//
// The token itself crosses the wire exactly once, in the POST response —
// the same rule as the secrets page (secrets.go). Only its sha256 is ever
// written (jobops.AddToken); no handler, log line or list response below
// ever sees or returns the plaintext again.

// mcpCallerRe is the caller-name shape the job asked for: 2-32 characters,
// lowercase letters, digits and hyphens, first character a letter or digit
// (never a leading hyphen).
var mcpCallerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)

// mcpRoleValid reports whether role is one of jobops' three roles.
func mcpRoleValid(role string) bool {
	switch jobops.Role(role) {
	case jobops.RoleOwner, jobops.RoleAgent, jobops.RoleReader:
		return true
	}
	return false
}

// mcpTokenCallerExists reports whether the token file already holds a token
// for this caller. jobops.AddToken itself does not check this — it appends
// unconditionally (TestMultipleTokensSameCaller covers that) — so the
// duplicate-caller rule is the dashboard API's, not the store's.
func mcpTokenCallerExists(path, caller string) (bool, error) {
	toks, err := jobops.LoadTokens(path)
	if err != nil {
		return false, err
	}
	for _, t := range toks.Tokens {
		if t.Caller == caller {
			return true, nil
		}
	}
	return false, nil
}

// mcpTokenAudit appends one entry to the jobops audit log for a mint or a
// revoke. The actor is always the viewer: this whole file sits behind
// requireOwner, so by the time a handler runs, s.viewer(r).Role is already
// users.RoleOwner (checked once, in requireOwner) — the actorRole below is
// not a guess, it is a fact the middleware established before this ran.
// The token itself is never passed in: args carries only the target caller
// and role, so nothing here can leak it into the log by accident.
func (s *Server) mcpTokenAudit(r *http.Request, op, caller, role string, ok bool, err error) {
	viewer := s.viewer(r)
	jobops.FileAudit(mcpAuditPath())(jobops.AuditEntry(
		viewer.ID, jobops.RoleOwner, op, "",
		map[string]any{"target_caller": caller, "target_role": role},
		ok, err,
	))
}

// handleMCPTokensList serves GET /api/mcp-tokens: caller, role and created
// for every token in the store — never the hash, never the token.
func (s *Server) handleMCPTokensList(w http.ResponseWriter, r *http.Request) {
	toks, err := jobops.LoadTokens(mcpTokenPath())
	if err != nil {
		http.Error(w, "token store: "+err.Error(), http.StatusInternalServerError)
		return
	}
	type item struct {
		Caller  string `json:"caller"`
		Role    string `json:"role"`
		Created string `json:"created"`
	}
	out := make([]item, 0, len(toks.Tokens))
	for _, t := range toks.Tokens {
		out = append(out, item{Caller: t.Caller, Role: string(t.Role), Created: t.Created})
	}
	respondJSON(w, out)
}

// mcpTokenAddRequest is the POST /api/mcp-tokens body.
type mcpTokenAddRequest struct {
	Caller string `json:"caller"`
	Role   string `json:"role"`
}

// handleMCPTokensAdd serves POST /api/mcp-tokens: mint a bearer token for a
// caller. Owner only. Role defaults to "agent"; "owner" is honoured only
// when the request spells it out — this endpoint grants no role the caller
// does not already have (it is itself owner-only), so honouring an explicit
// "owner" is not an escalation, just the CLI's `mcp-token add <caller>
// owner` through a browser.
func (s *Server) handleMCPTokensAdd(w http.ResponseWriter, r *http.Request) {
	var req mcpTokenAddRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		respondJSONStatus(w, map[string]any{"error": "bad request body"}, http.StatusBadRequest)
		return
	}
	caller := strings.TrimSpace(req.Caller)
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = string(jobops.RoleAgent)
	}
	if !mcpRoleValid(role) {
		respondJSONStatus(w, map[string]any{"error": "role must be owner, agent or reader"}, http.StatusBadRequest)
		return
	}
	if caller == "" {
		respondJSONStatus(w, map[string]any{"error": "caller is required"}, http.StatusBadRequest)
		return
	}
	if !mcpCallerRe.MatchString(caller) {
		respondJSONStatus(w, map[string]any{"error":
			"caller must match ^[a-z0-9][a-z0-9-]{1,31}$ — lowercase letters, digits and hyphens, 2-32 characters, not starting with a hyphen"},
			http.StatusBadRequest)
		return
	}

	path := mcpTokenPath()
	exists, err := mcpTokenCallerExists(path, caller)
	if err != nil {
		http.Error(w, "token store: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if exists {
		respondJSONStatus(w, map[string]any{"error": "caller already has a token: " + caller}, http.StatusConflict)
		return
	}

	token, err := jobops.AddToken(path, caller, jobops.Role(role))
	s.mcpTokenAudit(r, jobops.OpMCPAddToken, caller, role, err == nil, err)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": "could not mint token: " + err.Error()}, http.StatusInternalServerError)
		return
	}

	respondJSONStatus(w, map[string]any{
		"token":  token,
		"caller": caller,
		"role":   role,
	}, http.StatusOK)
}

// handleMCPTokensRevoke serves DELETE /api/mcp-tokens/{caller}: removes
// every token for that caller (jobops.RevokeToken removes all of them, not
// just the newest — a caller that ever had two tokens loses both here, same
// as the CLI).
func (s *Server) handleMCPTokensRevoke(w http.ResponseWriter, r *http.Request) {
	caller := r.PathValue("caller")
	if caller == "" {
		respondJSONStatus(w, map[string]any{"error": "caller is required"}, http.StatusBadRequest)
		return
	}
	path := mcpTokenPath()
	removed, err := jobops.RevokeToken(path, caller)
	s.mcpTokenAudit(r, jobops.OpMCPRevokeToken, caller, "", err == nil, err)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": "token store: " + err.Error()}, http.StatusInternalServerError)
		return
	}
	if removed == 0 {
		respondJSONStatus(w, map[string]any{"error": "no token for caller: " + caller}, http.StatusNotFound)
		return
	}
	respondJSONStatus(w, map[string]any{"ok": true, "removed": removed}, http.StatusOK)
}

// handleMCPTokensPage renders GET /mcp-tokens: the standalone page (the
// table of callers, the mint form, and the one-time token box). Follows
// the other standalone pages (secrets.html, users.html): the page carries
// no data of its own, the browser fetches /api/mcp-tokens on load and after
// every action.
func (s *Server) handleMCPTokensPage(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, "mcptokens.html", nil)
}