// Tests for the mu-9 login: the LAN bypass, the Discord OAuth code flow
// (against a fake Discord), the signed session cookie, the role gates and
// the §6 record filtering. The old basicAuth tests go with basicAuth —
// docs/multi-user.md §7.1 replaced the shared password with Discord
// OAuth, so there is nothing left to pin.
package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// testAuthServer builds a Server with a real secrets store in a temp dir
// and a users.json carrying nathan (owner) + partner (member).
func testAuthServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := secrets.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	usersPath := filepath.Join(dir, "users.json")
	us, err := users.Add(nil, users.User{ID: "nathan", DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, DiscordUserID: "111"})
	if err != nil {
		t.Fatal(err)
	}
	us, err = users.Add(us, users.User{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember, DiscordUserID: "4242"})
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Save(usersPath, us); err != nil {
		t.Fatal(err)
	}
	return &Server{
		secrets: &secretsState{store: store},
		users:   &usersState{usersPath: usersPath},
		historyPath: filepath.Join(dir, "jobs.jsonl"),
	}
}

// withViewer runs h as the given user (as requireLogin would).
func withViewer(u users.User, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUserKey{}, u)))
	})
}

func TestBypassInjectsDefaultOwner(t *testing.T) {
	s := testAuthServer(t) // authOn false
	var got users.User
	h := s.requireLogin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = s.viewer(r)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if got.ID != users.DefaultOwner || got.Role != users.RoleOwner {
		t.Errorf("bypass viewer = %+v, want the default owner", got)
	}
}

func TestAuthOnNoSessionRedirectsToLogin(t *testing.T) {
	s := testAuthServer(t)
	s.authOn = true
	h := s.requireLogin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler ran without a session")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/kanban", nil))
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "/auth/login?next=") {
		t.Errorf("code=%d location=%q, want 302 to /auth/login", rec.Code, rec.Header().Get("Location"))
	}
	// API callers get 401 JSON, not a redirect into a login page.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/state", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("api code=%d, want 401", rec.Code)
	}
}

func TestHealthzAndMeStayOpen(t *testing.T) {
	s := testAuthServer(t)
	s.authOn = true
	h := s.requireLogin(s.routes())
	for _, p := range []string{"/healthz", "/api/me"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code == http.StatusFound || rec.Code == http.StatusUnauthorized {
			t.Errorf("%s: code=%d, must stay open", p, rec.Code)
		}
	}
}

func TestAuthOnWithoutCredsAnswersSetupPage(t *testing.T) {
	s := testAuthServer(t)
	s.authOn = true
	rec := httptest.NewRecorder()
	s.handleAuthLogin(rec, httptest.NewRequest("GET", "/auth/login", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code=%d, want 503", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "jarvis-secrets add") || !strings.Contains(body, secretOAuthID) {
		t.Errorf("setup page does not name the missing secret: %.120s", body)
	}
}

func TestSessionKeyGeneratedAndStored(t *testing.T) {
	s := testAuthServer(t)
	k1, err := s.sessionKey()
	if err != nil || len(k1) < 32 {
		t.Fatalf("sessionKey: %v (len %d)", err, len(k1))
	}
	k2, err := s.sessionKey()
	if err != nil || string(k1) != string(k2) {
		t.Fatalf("second sessionKey differs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.secrets.store.Root(), secretSessionKey)); err != nil {
		t.Errorf("key not stored: %v", err)
	}
}

func TestSessionSignVerifyTamperExpiry(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	good := sessionPayload{UserID: "partner", IssuedAt: now, ExpiresAt: now.Add(time.Hour)}
	v, err := signSession(key, good)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := verifySession(key, v); !ok || p.UserID != "partner" {
		t.Error("valid cookie rejected")
	}
	if _, ok := verifySession(key, v+"x"); ok {
		t.Error("tampered signature accepted")
	}
	if _, ok := verifySession([]byte("other-key-0123456789abcdef0123456789"), v); ok {
		t.Error("wrong key accepted")
	}
	expired := sessionPayload{UserID: "partner", IssuedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour)}
	ev, _ := signSession(key, expired)
	if _, ok := verifySession(key, ev); ok {
		t.Error("expired cookie accepted")
	}
	if _, ok := verifySession(key, "garbage"); ok {
		t.Error("garbage accepted")
	}
}

// fakeDiscord stands in for discord.com: token + /users/@me.
func fakeDiscord(t *testing.T, discordID string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"access_token": "tok"})
	})
	mux.HandleFunc("/api/users/@me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"id": discordID, "username": "partner", "global_name": "Partner"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestCallbackFlowMember(t *testing.T) {
	s := testAuthServer(t)
	s.authOn = true
	if err := s.secrets.store.Put(secretOAuthID, "cid"); err != nil {
		t.Fatal(err)
	}
	if err := s.secrets.store.Put(secretOAuthSecret, "csecret"); err != nil {
		t.Fatal(err)
	}
	discord := fakeDiscord(t, "4242")
	t.Setenv("JARVIS_DISCORD_API", discord.URL)
	t.Setenv("DASHBOARD_PUBLIC_URL", "http://example.test:8080")

	// /auth/login: 302 to the fake Discord with state + next, state cookie set.
	rec := httptest.NewRecorder()
	s.handleAuthLogin(rec, httptest.NewRequest("GET", "/auth/login?next=/kanban", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("login code=%d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, discord.URL+"/oauth2/authorize?") || !strings.Contains(loc, "scope=identify") {
		t.Fatalf("authorize url = %q", loc)
	}
	var stateVal string
	for _, c := range rec.Result().Cookies() {
		if c.Name == stateCookie {
			stateVal = strings.SplitN(c.Value, "|", 2)[0]
		}
	}
	if stateVal == "" {
		t.Fatal("no state cookie")
	}

	// Wrong state is refused.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/auth/callback?code=x&state=nope", nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: stateVal + "|/kanban"})
	s.handleAuthCallback(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("bad state code=%d, want 403", rec.Code)
	}

	// Right state: 302 to next + session cookie.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/auth/callback?code=x&state="+stateVal, nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: stateVal + "|/kanban"})
	s.handleAuthCallback(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/kanban" {
		t.Fatalf("callback code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	var session *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			session = c
		}
	}
	if session == nil || !session.HttpOnly {
		t.Fatal("no HttpOnly session cookie")
	}

	// The session authenticates as partner.
	sreq := httptest.NewRequest("GET", "/", nil)
	sreq.AddCookie(session)
	u, ok := s.sessionUser(sreq)
	if !ok || u.ID != "partner" || u.Role != users.RoleMember {
		t.Fatalf("sessionUser = %+v %v", u, ok)
	}

	// An unknown Discord id is refused, not registered.
	other := fakeDiscord(t, "999999")
	t.Setenv("JARVIS_DISCORD_API", other.URL)
	rec = httptest.NewRecorder()
	ureq := httptest.NewRequest("GET", "/auth/callback?code=x&state="+stateVal, nil)
	ureq.AddCookie(&http.Cookie{Name: stateCookie, Value: stateVal + "|/"})
	s.handleAuthCallback(rec, ureq)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not in users.json") {
		t.Errorf("unknown discord: code=%d body=%.80s", rec.Code, rec.Body.String())
	}
}

func TestRequireOwnerGates(t *testing.T) {
	s := testAuthServer(t)
	member := users.User{ID: "partner", Role: users.RoleMember}
	h := s.requireOwner(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// Anonymous/bypass viewer is the owner default: passes.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("default viewer code=%d, want pass", rec.Code)
	}
	// A member gets 403 JSON on /api/ and the owner page on pages.
	rec = httptest.NewRecorder()
	withViewer(member, h).ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("member api code=%d, want 403", rec.Code)
	}
}

func TestSafeRedirect(t *testing.T) {
	if !safeRedirect("/kanban") {
		t.Error("/kanban refused")
	}
	if safeRedirect("//evil.test") || safeRedirect("http://evil.test") || safeRedirect("") {
		t.Error("off-origin next accepted")
	}
}

func TestFilteringByViewer(t *testing.T) {
	s := testAuthServer(t)
	member := users.User{ID: "partner", Role: users.RoleMember}
	recs := []JobRecord{
		{ID: "a", Owner: "partner"},
		{ID: "b", Owner: "nathan"},
		{ID: "c"}, // ownerless = nathan's
	}
	ownerReq := httptest.NewRequest("GET", "/api/jobs", nil)
	// owner sees all
	if got := s.filterJobRecords(recs, ownerReq); len(got) != 3 {
		t.Errorf("owner sees %d, want 3", len(got))
	}
	// member sees only own
	mreq := httptest.NewRequest("GET", "/api/jobs", nil)
	mreq = mreq.WithContext(context.WithValue(context.Background(), ctxUserKey{}, member))
	got := s.filterJobRecords(recs, mreq)
	if len(got) != 1 || got[0].ID != "a" {
		t.Errorf("member sees %+v, want only a", got)
	}
	// agent jobs + bands filter the same way
	jobs := []agentjob.Job{{Spec: agentjob.Spec{ID: "x", Owner: "partner"}}, {Spec: agentjob.Spec{ID: "y", Owner: "nathan"}}}
	aj := s.filterAgentJobs(jobs, mreq)
	if len(aj) != 1 || aj[0].ID != "x" {
		t.Errorf("agent jobs: %+v", aj)
	}
	bands := []queueBand{{Name: "build", Jobs: []queueJob{{ID: "x", Owner: "partner"}, {ID: "y", Owner: "nathan"}}}}
	fb := s.filterQueueBands(bands, mreq)
	if len(fb[0].Jobs) != 1 || fb[0].Jobs[0].ID != "x" {
		t.Errorf("bands: %+v", fb[0].Jobs)
	}
}

func TestJobVisibleForHistoryFallback(t *testing.T) {
	dir := t.TempDir()
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl")}
	line := func(id, owner string) string {
		b, _ := json.Marshal(map[string]any{"id": id, "owner": owner, "status": "done"})
		return string(b) + "\n"
	}
	if err := os.WriteFile(s.historyPath, []byte(line("mine", "partner")+line("yours", "nathan")), 0o644); err != nil {
		t.Fatal(err)
	}
	member := users.User{ID: "partner", Role: users.RoleMember}
	mreq := httptest.NewRequest("GET", "/jobs/mine", nil).WithContext(context.WithValue(context.Background(), ctxUserKey{}, member))
	if !s.jobVisibleFor(mreq, "mine") {
		t.Error("member blocked from own job")
	}
	if s.jobVisibleFor(mreq, "yours") {
		t.Error("member sees another user's job")
	}
	if !s.jobVisibleFor(mreq, "ghost") {
		t.Error("unknown id should defer to the handler's own 404")
	}
}