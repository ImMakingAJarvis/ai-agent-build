// Discord OAuth2 login, signed session cookie and role gates (multi-user
// plan card mu-9; contract in docs/multi-user.md §7).
//
// DASHBOARD_AUTH=off (the default) is the LAN bypass: every request runs
// as nathan with the owner role, exactly as before mu-9. DASHBOARD_AUTH=on
// switches the login on: pages require a valid `jarvis_session` cookie,
// issued by the Discord authorization-code flow (scope `identify`; client
// id/secret live in the secrets store, never in the repo or env). The
// callback maps the Discord id through users.ByDiscordID — an unknown or
// disabled id is refused ("ask Nathan to add you"); there is no
// self-registration.
//
// mu-9 replaces the old shared-password basicAuth (docs/multi-user.md
// §7.1: the placeholder password "must be dropped before DASHBOARD_AUTH=on
// is ever set"; the login is Discord OAuth now).
package dashboard

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

const (
	// sessionCookie carries the signed login payload.
	sessionCookie = "jarvis_session"
	// stateCookie binds the OAuth `state` param to the browser that
	// started the flow (CSRF), and carries the post-login redirect.
	stateCookie = "jarvis_oauth_state"

	// sessionTTL is the 7-day session lifetime (docs/multi-user.md §7).
	sessionTTL = 7 * 24 * time.Hour
	// stateTTL bounds how long a half-finished login stays valid.
	stateTTL = 10 * time.Minute

	// Secret names in the secrets store (write-only; read locally).
	secretSessionKey  = "dashboard-session-key"
	secretOAuthID     = "discord-oauth-client-id"
	secretOAuthSecret = "discord-oauth-client-secret"

	// defaultPublicURL is the redirect base when DASHBOARD_PUBLIC_URL is
	// unset: the box's LAN address — the standing rule is that a link
	// shown to the owner is never localhost, and Discord requires the
	// redirect URI to match the registered one exactly.
	defaultPublicURL = "http://111.1.2.27:8080"
	// defaultDiscordAPI is the real Discord; JARVIS_DISCORD_API overrides
	// it so the whole flow can be exercised against a fake in tests.
	defaultDiscordAPI = "https://discord.com"
)

// ctxUserKey holds the authenticated user for one request.
type ctxUserKey struct{}

// sessionPayload is what the signed cookie carries (§7).
type sessionPayload struct {
	UserID    string    `json:"user_id"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// viewer returns the request's authenticated user. With the login off it
// is the default owner (nathan), so every handler can call viewer without
// checking the flag.
func (s *Server) viewer(r *http.Request) users.User {
	if u, ok := r.Context().Value(ctxUserKey{}).(users.User); ok {
		return u
	}
	return users.DefaultUser()
}

// sessionKey returns the HMAC key for session cookies, generating and
// storing it on first use (§7: "key in the secrets store
// dashboard-session-key, generated on first start if absent").
func (s *Server) sessionKey() ([]byte, error) {
	store := s.secrets.store
	if _, err := os.Stat(filepath.Join(store.Root(), secretSessionKey)); err == nil {
		v, err := store.Get(secretSessionKey)
		if err != nil {
			return nil, err
		}
		if k := []byte(strings.TrimSpace(v)); len(k) >= 32 {
			return k, nil
		}
		return nil, fmt.Errorf("secret %q is too short to be a session key", secretSessionKey)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%x", buf)
	if err := store.Put(secretSessionKey, key); err != nil {
		return nil, fmt.Errorf("store %s: %w", secretSessionKey, err)
	}
	return []byte(key), nil
}

// signSession renders the cookie value: base64url(payload).base64url(sig).
func signSession(key []byte, p sessionPayload) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// verifySession checks the signature and the expiry, and returns the
// payload. Tampered, truncated or expired values are rejected.
func verifySession(key []byte, value string) (sessionPayload, bool) {
	var p sessionPayload
	body, sig, ok := strings.Cut(value, ".")
	if !ok || body == "" || sig == "" {
		return p, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return p, false
	}
	wantSig, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return p, false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	if !hmac.Equal(mac.Sum(nil), wantSig) {
		return p, false
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return p, false
	}
	if p.UserID == "" || time.Now().After(p.ExpiresAt) {
		return p, false
	}
	return p, true
}

// setSessionCookie writes the signed cookie. Secure is set only when the
// request arrived over TLS (§7); the dashboard serves plain HTTP on the
// LAN, so in practice it is HttpOnly + SameSite=Lax.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, u users.User) {
	key, err := s.sessionKey()
	if err != nil {
		http.Error(w, "session key unavailable: "+err.Error(), http.StatusInternalServerError)
		return
	}
	now := time.Now()
	val, err := signSession(key, sessionPayload{
		UserID:    u.ID,
		IssuedAt:  now.UTC(),
		ExpiresAt: now.Add(sessionTTL).UTC(),
	})
	if err != nil {
		http.Error(w, "session error", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    val,
		Path:     "/",
		Expires:  now.Add(sessionTTL),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// sessionUser resolves the request's session cookie to a live user
// record: signature and expiry must verify, and the user must still exist
// in users.json and not be disabled (a removed user's cookie stops
// working at once, not at expiry).
func (s *Server) sessionUser(r *http.Request) (users.User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return users.User{}, false
	}
	key, err := s.sessionKey()
	if err != nil {
		return users.User{}, false
	}
	p, ok := verifySession(key, c.Value)
	if !ok {
		return users.User{}, false
	}
	list, err := users.Load(s.users.usersPath)
	if err != nil {
		return users.User{}, false
	}
	u, ok := users.Get(list, p.UserID)
	if !ok || u.Disabled {
		return users.User{}, false
	}
	return u, true
}

// requireLogin is the auth middleware. Open paths: /healthz (the System
// map and stack probes are credential-less), the /auth/* flow itself and
// /api/me (the nav chip reads the login state from it; anonymous callers
// get logged_in:false, nothing else).
//
// With the login off (DASHBOARD_AUTH != on) every request is injected as
// the default owner — the LAN bypass of §7, unchanged behaviour. With it
// on, a missing or invalid session gets 302 to /auth/login?next=... for
// pages and 401 JSON for /api/ and /html/ callers (fragments and fetches
// that must not follow a redirect into a login page).
func (s *Server) requireLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/healthz" || p == "/api/me" || strings.HasPrefix(p, "/auth/") {
			next.ServeHTTP(w, r)
			return
		}
		if !s.authOn {
			next.ServeHTTP(w, r.WithContext(
				context.WithValue(r.Context(), ctxUserKey{}, users.DefaultUser())))
			return
		}
		if u, ok := s.sessionUser(r); ok {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUserKey{}, u)))
			return
		}
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/html/") {
			respondJSONStatus(w, map[string]any{"error": "login required"}, http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(p), http.StatusFound)
	})
}

// requireOwner wraps the owner-only routes (§7: /users, /settings,
// /secrets). A member gets 403 — these pages are not other users'
// records, so there is nothing to hide the existence of.
func (s *Server) requireOwner(next func(http.ResponseWriter, *http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.viewer(r).Role != users.RoleOwner {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				respondJSONStatus(w, map[string]any{"error": "owner only"}, http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, authPage("Owner only", "This page is for the owner. <a href=\"/\">Back to the queue</a>."))
			return
		}
		next(w, r)
	})
}

// handleMe reports the login state for the nav chip: who the viewer is
// and whether the login is on at all. Anonymous callers get LoggedIn
// false and no user data.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{"auth_on": s.authOn, "logged_in": false}
	if s.authOn {
		if u, ok := s.sessionUser(r); ok {
			resp["logged_in"] = true
			resp["user_id"] = u.ID
			resp["display_name"] = u.DisplayName
			resp["role"] = u.Role
		}
	} else {
		resp["logged_in"] = true
		resp["user_id"] = users.DefaultOwner
		resp["display_name"] = users.DefaultUser().DisplayName
		resp["role"] = users.RoleOwner
		resp["bypass"] = true
	}
	respondJSONStatus(w, resp, http.StatusOK)
}

// oauthCreds reads the client id/secret from the secrets store (§7).
func (s *Server) oauthCreds() (id, secret string, err error) {
	store := s.secrets.store
	id, err = store.Get(secretOAuthID)
	if err != nil {
		return "", "", fmt.Errorf("secret %s missing (%v) — add it with: jarvis-secrets add %s", secretOAuthID, secretOAuthID, secretOAuthID)
	}
	secret, err = store.Get(secretOAuthSecret)
	if err != nil {
		return "", "", fmt.Errorf("secret %s missing — add it with: jarvis-secrets add %s", secretOAuthSecret, secretOAuthSecret)
	}
	id, secret = strings.TrimSpace(id), strings.TrimSpace(secret)
	if id == "" || secret == "" {
		return "", "", errors.New("discord-oauth client id/secret is empty")
	}
	return id, secret, nil
}

// publicURL is the base the OAuth redirect_uri is built from (never the
// request's Host — that would let a forged Host steer the code to an
// attacker's redirect).
func (s *Server) publicURL() string {
	if u := strings.TrimSpace(os.Getenv("DASHBOARD_PUBLIC_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultPublicURL
}

// discordAPI is the OAuth/REST base (the JARVIS_DISCORD_API test knob).
func (s *Server) discordAPI() string {
	if u := strings.TrimSpace(os.Getenv("JARVIS_DISCORD_API")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultDiscordAPI
}

// handleAuthLogin starts the authorization-code flow: a random `state`
// (bound to this browser by a short-lived cookie, together with the
// post-login redirect) and a 302 to Discord's authorize page.
func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.authOn {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	clientID, _, err := s.oauthCreds()
	if err != nil {
		s.die(w, http.StatusServiceUnavailable, "Login not configured", err.Error()+
			"\nOr set DASHBOARD_AUTH=off in the dashboard env and restart to keep the LAN bypass.")
		return
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		http.Error(w, "state error", http.StatusInternalServerError)
		return
	}
	state := fmt.Sprintf("%x", buf)
	next := r.URL.Query().Get("next")
	if !safeRedirect(next) {
		next = "/"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookie,
		Value:    state + "|" + next,
		Path:     "/",
		Expires:  time.Now().Add(stateTTL),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", s.publicURL()+"/auth/callback")
	q.Set("response_type", "code")
	q.Set("scope", "identify")
	q.Set("state", state)
	http.Redirect(w, r, s.discordAPI()+"/oauth2/authorize?"+q.Encode(), http.StatusFound)
}

// safeRedirect keeps the post-login redirect on this origin: only
// absolute paths, never "//host" or "http://…".
func safeRedirect(next string) bool {
	return strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//")
}

// handleAuthCallback finishes the flow: checks `state` against the
// cookie, exchanges the code, reads /users/@me, maps the Discord id to a
// user record and sets the session cookie. Unknown or disabled ids are
// refused — no self-registration (§7).
func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if !s.authOn {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		s.die(w, http.StatusBadRequest, "Discord refused the login",
			"Discord returned <code>"+htmlEscape(e)+"</code>. <a href=\"/auth/login\">Try again</a>.")
		return
	}
	code, state := q.Get("code"), q.Get("state")
	if code == "" || state == "" {
		s.die(w, http.StatusBadRequest, "Bad callback", "Missing code or state. <a href=\"/auth/login\">Try again</a>.")
		return
	}
	// State check against the cookie (§7).
	c, err := r.Cookie(stateCookie)
	if err != nil {
		s.die(w, http.StatusForbidden, "Login expired", "No login state cookie — start again. <a href=\"/auth/login\">Log in</a>.")
		return
	}
	wantState, next, _ := strings.Cut(c.Value, "|")
	if wantState == "" || subtle.ConstantTimeCompare([]byte(wantState), []byte(state)) != 1 {
		s.die(w, http.StatusForbidden, "State mismatch", "The login state does not match — start again. <a href=\"/auth/login\">Log in</a>.")
		return
	}
	if !safeRedirect(next) {
		next = "/"
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0), HttpOnly: true})

	clientID, clientSecret, err := s.oauthCreds()
	if err != nil {
		s.die(w, http.StatusServiceUnavailable, "Login not configured", err.Error())
		return
	}
	token, err := s.exchangeCode(r, clientID, clientSecret, code)
	if err != nil {
		s.die(w, http.StatusBadGateway, "Discord token exchange failed", htmlEscape(err.Error()))
		return
	}
	discordID, username, err := s.fetchDiscordUser(r, token)
	if err != nil {
		s.die(w, http.StatusBadGateway, "Discord profile fetch failed", htmlEscape(err.Error()))
		return
	}
	list, err := users.Load(s.users.usersPath)
	if err != nil {
		s.die(w, http.StatusInternalServerError, "Users store unreadable", htmlEscape(err.Error()))
		return
	}
	u, ok := users.ByDiscordID(list, discordID)
	if !ok {
		s.die(w, http.StatusForbidden, "Not registered",
			"Discord account <b>"+htmlEscape(username)+"</b> (id "+htmlEscape(discordID)+
				") is not in users.json. Ask Nathan to add you on the <a href=\"/users\">Users</a> page — there is no self-registration.")
		return
	}
	if u.Disabled {
		s.die(w, http.StatusForbidden, "Account disabled", "This account is disabled. Ask Nathan.")
		return
	}
	s.setSessionCookie(w, r, u)
	http.Redirect(w, r, next, http.StatusFound)
}

// exchangeCode runs the authorization-code grant against Discord.
func (s *Server) exchangeCode(r *http.Request, clientID, clientSecret, code string) (string, error) {
	form := url.Values{}
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", s.publicURL()+"/auth/callback")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.discordAPI()+"/api/oauth2/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.discordClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("discord: %s", truncate(string(body), 200))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return "", errors.New("discord: no access_token in token response")
	}
	return out.AccessToken, nil
}

// fetchDiscordUser reads GET /users/@me with the access token (scope
// identify: id + profile names).
func (s *Server) fetchDiscordUser(r *http.Request, token string) (id, username string, err error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.discordAPI()+"/api/users/@me", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.discordClient().Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("discord: %s", truncate(string(body), 200))
	}
	var me struct {
		ID         string `json:"id"`
		Username   string `json:"username"`
		GlobalName string `json:"global_name"`
	}
	if err := json.Unmarshal(body, &me); err != nil || me.ID == "" {
		return "", "", errors.New("discord: unreadable /users/@me response")
	}
	name := me.GlobalName
	if name == "" {
		name = me.Username
	}
	return me.ID, name, nil
}

func (s *Server) discordClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

// handleAuthLogout clears the session cookie (§7: "Logout clears it").
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	clearSessionCookie(w)
	http.Redirect(w, r, "/", http.StatusFound)
}

// die renders one of the small standalone auth pages (error, refusal,
// not-configured). They are not in templates/: they must render even when
// the template set or the users store is broken.
func (s *Server) die(w http.ResponseWriter, status int, title, bodyHTML string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, authPage(title, bodyHTML))
}

func authPage(title, bodyHTML string) string {
	return `<!DOCTYPE html><html><head><meta charset="utf-8"><title>JARVIS — ` + htmlEscape(title) + `</title>
<style>body{background:#0d1117;color:#c9d1d9;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Helvetica,Arial,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
.card{background:#161b22;border:1px solid #30363d;border-radius:10px;padding:28px 32px;max-width:560px}
h1{font-size:1.1rem;margin:0 0 12px}p,li{font-size:.9rem;line-height:1.5;color:#8b949e}code{background:#1c2129;padding:1px 5px;border-radius:4px;color:#c9d1d9}
a{color:#58a6ff}</style></head><body><div class="card"><h1>` + htmlEscape(title) + `</h1><p>` + bodyHTML + `</p></div></body></html>`
}

func htmlEscape(s string) string {
	var b strings.Builder
	htmlEscapeString(&b, s)
	return b.String()
}

func htmlEscapeString(b *strings.Builder, s string) {
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&#34;")
		default:
			b.WriteRune(r)
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
// respondJSONStatus writes a JSON body with an explicit status (the
// package respondJSON is 200-only).
func respondJSONStatus(w http.ResponseWriter, v any, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
