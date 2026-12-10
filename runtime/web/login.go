// login.go is the sign-in and sign-out of the web shell (card m9-6m):
// GET /ui/login renders the form, POST /ui/login checks the password
// field against the loopd bearer token with a constant-time compare and
// answers a session cookie, POST /ui/logout clears it. The three routes
// are reachable without a session — that is the point of them — and are
// the only /ui/ paths the session guard in web.go lets through besides
// loopback requests and the static assets. The login page follows
// docs/runtime/mockups/login.html: a standalone document with the
// password form and the note that the password is the token.
package web

import (
	"crypto/subtle"
	"html/template"
	"net/http"
)

// loginTemplates is the login page's own template set: the page is a
// standalone document (no layout, no nav — an anonymous browser has
// nothing to navigate to), so it parses on its own, like each page's set
// does for its "content" block.
var loginTemplates = template.Must(template.ParseFS(assets,
	"templates/login.html"))

// loginData is what the login template receives: Error is the message
// shown when a sign-in attempt failed (wrong password), empty on the
// first render of the form.
type loginData struct {
	Error string
}

// loginPage serves GET /ui/login (card m9-6m): the sign-in form,
// reachable without a session.
type loginPage struct{}

func (p loginPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	renderLogin(w, http.StatusOK, "")
}

// loginAction answers POST /ui/login (card m9-6m): the password field is
// the loopd bearer token, compared in constant time like the API's
// Guard. On success the session store mints a cookie value, the loopd_ui
// cookie is set (HttpOnly, SameSite=Lax, Path=/ui/, the ttl) and the
// browser is 302'd to /ui/. On failure the form is re-rendered with 401
// and the error — no cookie, no redirect.
type loginAction struct {
	token    string
	sessions *Sessions
}

func (a loginAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	password := r.FormValue("password")
	if subtle.ConstantTimeCompare([]byte(password), []byte(a.token)) != 1 {
		renderLogin(w, http.StatusUnauthorized,
			"Wrong password. The password is the loopd bearer token.")
		return
	}
	setSessionCookie(w, a.sessions.Issue(), a.sessions.TTL())
	http.Redirect(w, r, "/ui/", http.StatusFound)
}

// logoutAction answers POST /ui/logout (card m9-6m): the session behind
// the cookie is dropped from the store and the cookie is expired in the
// browser, then the browser goes back to the login page. Signing out a
// cookie that is already gone (expired, or never issued) is harmless.
type logoutAction struct {
	sessions *Sessions
}

func (a logoutAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookieName); err == nil {
		a.sessions.Clear(c.Value)
	}
	clearSessionCookie(w)
	http.Redirect(w, r, "/ui/login", http.StatusFound)
}

// renderLogin answers with the login form: the status (200 on the first
// render, 401 on a wrong password) and, when msg is non-empty, the
// error line above the form.
func renderLogin(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := loginTemplates.Execute(w, loginData{Error: msg}); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}
