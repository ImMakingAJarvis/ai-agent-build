package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The Phase-6 basicAuth middleware (2026-10-22) only activated when
// DASHBOARD_USER/DASHBOARD_PASS reached the container — and they never
// did (they sat in local.env, which compose does not load), so the LAN
// dashboard answered 200 with no login until 2026-12-12. These tests pin
// the flow: credentials gate every page, /healthz stays open for the
// System map's credential-less probe.
func TestBasicAuthGatesEveryPage(t *testing.T) {
	s := &Server{authUser: "jarvis", authPass: "test-pass"}
	var served bool
	h := s.basicAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served = true
		w.WriteHeader(http.StatusOK)
	}))

	// No credentials: 401 + the header that makes the browser prompt.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no creds: want 401, got %d", rec.Code)
	}
	if rec.Header().Get("WWW-Authenticate") == "" {
		t.Error("no creds: missing WWW-Authenticate (browser would not prompt)")
	}
	if served {
		t.Error("no creds: handler ran")
	}

	// Wrong password: 401.
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/state", nil)
	req.SetBasicAuth("jarvis", "wrong")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong pass: want 401, got %d", rec.Code)
	}

	// Wrong user: 401.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/state", nil)
	req.SetBasicAuth("nathan", "test-pass")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong user: want 401, got %d", rec.Code)
	}

	// Right credentials: through.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/html/machine", nil)
	req.SetBasicAuth("jarvis", "test-pass")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !served {
		t.Fatalf("right creds: want 200 and handler run, got %d served=%v", rec.Code, served)
	}
}

// /healthz must answer without credentials even behind basicAuth: the
// System map probes each spec's health target (specs/dashboard.md) with a
// plain GET, and a 401 there would paint the dashboard's own map node down.
func TestHealthzStaysOpenBehindBasicAuth(t *testing.T) {
	s := &Server{authUser: "jarvis", authPass: "test-pass"}
	h := s.basicAuth(s.routes())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz without creds: want 200, got %d", rec.Code)
	}
	if body := rec.Body.String(); body != "ok\n" {
		t.Errorf("healthz body: want %q, got %q", "ok\n", body)
	}

	// The page itself is still gated on the same mux.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("index without creds: want 401, got %d", rec.Code)
	}
}

// The login is OFF by default (Nathan, 2026-12-12): credentials alone do
// not switch it on — only DASHBOARD_AUTH=on with both set does. The
// multi-user login (mu-9) replaces it.
func TestLoginOffUnlessSwitchedOn(t *testing.T) {
	cases := []struct {
		name string
		s    *Server
		want int
	}{
		{"creds, switch off", &Server{authUser: "jarvis", authPass: "test-pass"}, http.StatusOK},
		{"no creds, switch on", &Server{authOn: true}, http.StatusOK},
		{"creds, switch on", &Server{authUser: "jarvis", authPass: "test-pass", authOn: true}, http.StatusUnauthorized},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		c.s.handler().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: healthz want 200, got %d", c.name, rec.Code)
		}
		if got := c.s.authActive(); got != (c.want == http.StatusUnauthorized) {
			t.Errorf("%s: authActive = %v", c.name, got)
		}
	}
}

// The login switch is fail-open by design (see authStartupNote), so the
// one combination where an operator believes the dashboard is protected
// and it is not — DASHBOARD_AUTH=on with the credentials incomplete —
// must at least say so. It used to start in total silence.
func TestAuthStartupNoteNeverSilentOnBrokenSwitch(t *testing.T) {
	cases := []struct {
		name     string
		s        *Server
		wantNote string // "" when nothing should be said
		warns    bool   // the note must name the open-to-LAN state
	}{
		{
			name:     "switch on, both creds",
			s:        &Server{authOn: true, authUser: "jarvis", authPass: "test-pass"},
			wantNote: "basic auth enabled",
		},
		{
			name:     "switch on, no creds at all",
			s:        &Server{authOn: true},
			wantNote: "NOT active",
			warns:    true,
		},
		{
			name:     "switch on, user only",
			s:        &Server{authOn: true, authUser: "jarvis"},
			wantNote: "NOT active",
			warns:    true,
		},
		{
			name:     "switch on, pass only",
			s:        &Server{authOn: true, authPass: "test-pass"},
			wantNote: "NOT active",
			warns:    true,
		},
		{
			name:     "creds, switch off",
			s:        &Server{authUser: "jarvis", authPass: "test-pass"},
			wantNote: "login is off",
		},
		{
			name:     "nothing configured",
			s:        &Server{},
			wantNote: "",
		},
	}
	for _, c := range cases {
		note := c.s.authStartupNote()
		if note == "" && c.wantNote == "" {
			continue
		}
		if !strings.Contains(note, c.wantNote) {
			t.Errorf("%s: note %q does not mention %q", c.name, note, c.wantNote)
		}
		if c.warns && !strings.Contains(note, "open to the LAN") {
			t.Errorf("%s: broken switch must say the dashboard is open, got %q", c.name, note)
		}
		// Every note case must agree with what the middleware actually does.
		if got := c.s.authActive(); got != (c.wantNote == "basic auth enabled") {
			t.Errorf("%s: authActive = %v but note = %q", c.name, got, note)
		}
	}
}
