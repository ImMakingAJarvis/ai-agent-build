package web

// The tests of card m9-6m (login and sessions): GET /ui/login renders
// the form for a browser that has no session, POST /ui/login with the
// loopd token sets the loopd_ui cookie and 302s to /ui/, a wrong
// password 401s and re-renders the form, the session cookie lets a
// non-loopback request through the guard where without it the request
// 302s to /ui/login, X-Forwarded-For is still refused, and POST
// /ui/logout clears both the cookie and the session.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testShell builds the web shell for the page tests: the test token and
// a one-hour session ttl. The pages under test read through their own
// fake client, so what matters is only that the shell is wired the way
// the daemon wires it (card m9-6m).
func testShell(c Client) http.Handler {
	return New(c, "test-token", time.Hour)
}

// loginStub is a Client whose every read fails: the login flow and the
// guard never call it, and a page reached with a valid cookie answers
// its error banner with 200 — enough to prove the request passed.
type loginStub struct{}

func (loginStub) Overview(context.Context) (Overview, error) {
	return Overview{}, io.EOF
}
func (loginStub) Waiting(context.Context) (Waiting, error)       { return Waiting{}, io.EOF }
func (loginStub) Events(context.Context) (io.ReadCloser, error)  { return nil, io.EOF }
func (loginStub) Queue(context.Context) (Queue, error)           { return Queue{}, io.EOF }
func (loginStub) Order(context.Context, []string) error          { return io.EOF }
func (loginStub) Hold(context.Context, string, string) error     { return io.EOF }
func (loginStub) Release(context.Context, string) error          { return io.EOF }
func (loginStub) SetClass(context.Context, string, string) error { return io.EOF }
func (loginStub) Connections(context.Context) (Conns, error)     { return Conns{}, io.EOF }
func (loginStub) Task(context.Context, string) (Task, error)     { return Task{}, io.EOF }
func (loginStub) TaskMessages(context.Context, string) ([]Message, error) {
	return nil, io.EOF
}
func (loginStub) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, io.EOF
}
func (loginStub) Decide(context.Context, string, string, string, string) error {
	return io.EOF
}
func (loginStub) History(context.Context, int) (History, error) { return History{}, io.EOF }
func (loginStub) ConfigDoc(context.Context) (ConfigDoc, error)  { return ConfigDoc{}, io.EOF }
func (loginStub) SaveConfig(context.Context, string) error      { return io.EOF }
func (loginStub) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, io.EOF
}
func (loginStub) SecretsAdd(context.Context, string, string) error { return io.EOF }
func (loginStub) SecretsRemove(context.Context, string) error      { return io.EOF }

// lanAddr is a RemoteAddr that is not loopback: the box's LAN address.
const lanAddr = "111.1.2.27:55555"

// postForm POSTs body to target through h from the given RemoteAddr
// with the given cookies and returns the recorder. h is one shell for
// the whole test: a session issued by it must still validate in it.
func postForm(h http.Handler, target, remote string, cookies []*http.Cookie, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = remote
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestLoginGETRendersForm(t *testing.T) {
	// From the LAN, with no session: the form itself must render, not a
	// redirect — this is where the browser lands.
	req := httptest.NewRequest(http.MethodGet, "/ui/login", nil)
	req.RemoteAddr = lanAddr
	rec := httptest.NewRecorder()
	testShell(loginStub{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /ui/login: status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<form method="post" action="/ui/login"`, `name="password"`,
		`type="password"`, "Sign in",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("login page missing %q", want)
		}
	}
}

func TestLoginPOSTRightTokenSetsCookie(t *testing.T) {
	rec := postForm(testShell(loginStub{}), "/ui/login", lanAddr, nil, "password=test-token")
	if rec.Code != http.StatusFound {
		t.Fatalf("POST /ui/login: status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/" {
		t.Errorf("Location = %q, want /ui/", loc)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != "loopd_ui" || SessionCookieName != "loopd_ui" {
		t.Errorf("cookie name = %q, want loopd_ui", c.Name)
	}
	if len(c.Value) != 64 {
		t.Errorf("cookie value = %q, want 64 hex chars", c.Value)
	}
	if c.Path != "/ui/" {
		t.Errorf("cookie Path = %q, want /ui/", c.Path)
	}
	if !c.HttpOnly {
		t.Error("cookie is not HttpOnly")
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie SameSite = %v, want Lax", c.SameSite)
	}
	if c.MaxAge != 3600 {
		t.Errorf("cookie MaxAge = %d, want 3600 (the one-hour test ttl)", c.MaxAge)
	}
}

func TestLoginPOSTWrongPassword401(t *testing.T) {
	h := testShell(loginStub{})
	rec := postForm(h, "/ui/login", lanAddr, nil, "password=not-the-token")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: status = %d, want 401", rec.Code)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("a failed sign-in set a cookie")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Wrong password") || !strings.Contains(body, `name="password"`) {
		t.Error("the failed sign-in did not re-render the form with the error")
	}
	// An empty password is a failure too.
	if rec := postForm(h, "/ui/login", lanAddr, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("empty password: status = %d, want 401", rec.Code)
	}
}

func TestLoginSessionCookiePassesGuard(t *testing.T) {
	h := testShell(loginStub{})
	// Without a cookie, a non-loopback request 302s to /ui/login.
	req := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	req.RemoteAddr = lanAddr
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/ui/login" {
		t.Fatalf("no cookie: status = %d, Location = %q, want 302 to /ui/login",
			rec.Code, rec.Header().Get("Location"))
	}
	// With the cookie from a real sign-in, the same request passes.
	login := postForm(h, "/ui/login", lanAddr, nil, "password=test-token")
	cookie := login.Result().Cookies()[0]
	req2 := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	req2.RemoteAddr = lanAddr
	req2.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Errorf("valid cookie: status = %d, want 200", rec2.Code)
	}
	// A garbage cookie value is not a session.
	req3 := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	req3.RemoteAddr = lanAddr
	req3.AddCookie(&http.Cookie{Name: SessionCookieName, Value: strings.Repeat("ab", 32)})
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusFound {
		t.Errorf("forged cookie: status = %d, want 302", rec3.Code)
	}
}

func TestLoginLoopbackStillPasses(t *testing.T) {
	// The loopback path is unchanged by the login: no cookie needed.
	req := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(loginStub{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback GET /ui/: status = %d, want 200", rec.Code)
	}
}

func TestLoginXForwardedForStillRefused(t *testing.T) {
	// The card keeps the LoopbackOnly refusal: a request that claims to
	// be forwarded is 403 even for the login routes and even from
	// loopback.
	for _, target := range []string{"/ui/", "/ui/login"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "127.0.0.1:44444"
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		rec := httptest.NewRecorder()
		testShell(loginStub{}).ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s with X-Forwarded-For: status = %d, want 403", target, rec.Code)
		}
	}
}

func TestLoginLogoutClearsCookie(t *testing.T) {
	// Sign in from the LAN, then sign out: the cookie is expired in the
	// browser and the session behind it no longer passes the guard.
	h := testShell(loginStub{})
	login := postForm(h, "/ui/login", lanAddr, nil, "password=test-token")
	cookie := login.Result().Cookies()[0]
	rec := postForm(h, "/ui/logout", lanAddr, []*http.Cookie{cookie}, "")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/ui/login" {
		t.Fatalf("POST /ui/logout: status = %d, Location = %q, want 302 to /ui/login",
			rec.Code, rec.Header().Get("Location"))
	}
	var cleared *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookieName {
			cleared = c
		}
	}
	if cleared == nil {
		t.Fatal("logout did not touch the loopd_ui cookie")
	}
	if cleared.MaxAge >= 0 {
		t.Errorf("logout cookie not expired: MaxAge = %d, want < 0", cleared.MaxAge)
	}
	// The old cookie value no longer passes the guard.
	req := httptest.NewRequest(http.MethodGet, "/ui/", nil)
	req.RemoteAddr = lanAddr
	req.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusFound {
		t.Errorf("after logout the old cookie still passes: status = %d, want 302", rec2.Code)
	}
}
