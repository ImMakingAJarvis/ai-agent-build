// auth.go holds the login-session store (card m9-6m): a LAN browser
// signs in at /ui/login with the loopd bearer token as the password and
// gets a session cookie in return, so the token itself never travels to
// the browser again. Sessions is that store — a mutex-guarded map of a
// random 32-byte hex cookie value to its expiry — which the /ui/ guard
// in web.go consults for every request that is not from loopback.
package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sync"
	"time"
)

// SessionCookieName is the cookie POST /ui/login sets on a successful
// sign-in: loopd_ui, scoped to Path=/ui/ so it is only sent to the web
// shell, HttpOnly so no script of the page can read it, and SameSite=Lax
// so a cross-site form post does not carry it.
const SessionCookieName = "loopd_ui"

// Sessions is the set of issued login sessions (card m9-6m). Issue hands
// out a fresh random cookie value and records its expiry; Valid reports
// whether a cookie value is still inside its ttl, cleaning expired
// entries up on the way past; Clear drops one (logout). Safe for
// concurrent use.
type Sessions struct {
	mu       sync.Mutex
	ttl      time.Duration
	sessions map[string]time.Time
}

// NewSessions returns a session store whose cookies live for ttl.
func NewSessions(ttl time.Duration) *Sessions {
	return &Sessions{ttl: ttl, sessions: make(map[string]time.Time)}
}

// Issue mints a new session: 32 random bytes in hex (the cookie value),
// expiring ttl from now. crypto/rand does not fail on a working system;
// a failure here means the daemon cannot mint sessions at all, so it is
// a panic, not a silent empty token.
func (s *Sessions) Issue() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("web: session token: " + err.Error())
	}
	value := hex.EncodeToString(buf)
	s.mu.Lock()
	s.sessions[value] = time.Now().Add(s.ttl)
	s.mu.Unlock()
	return value
}

// Valid reports whether token is the value of a session that has not
// expired. Expired entries are dropped as they are passed over, so the
// map cannot grow without bound while browsers sit on the login page.
func (s *Sessions) Valid(token string) bool {
	if token == "" {
		return false
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for value, expiry := range s.sessions {
		if !now.Before(expiry) {
			delete(s.sessions, value)
		}
	}
	expiry, ok := s.sessions[token]
	return ok && now.Before(expiry)
}

// Clear drops a session, so its cookie value stops validating (logout).
func (s *Sessions) Clear(token string) {
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
}

// TTL is the lifetime Issue gives each session — the login handler sets
// it as the cookie's Max-Age so browser and store agree on when it dies.
func (s *Sessions) TTL() time.Duration { return s.ttl }

// setSessionCookie writes the login cookie: HttpOnly, SameSite=Lax,
// Path=/ui/, alive for the store's ttl.
func setSessionCookie(w http.ResponseWriter, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/ui/",
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().Add(ttl),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// clearSessionCookie expires the login cookie in the browser; the
// matching server-side session is dropped by the caller.
func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/ui/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}
