package main

// The tests of card ELR-129 (M4.8f): the web shell is mounted at /ui/
// on the same listener as the API, it stays loopback only, and the mount
// does not open the API's bearer-token guard.

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// uiDaemon runs the daemon the way run does in main (a real store in a
// temp dir, the "test-token" token file, a free 127.0.0.1 port) and
// returns its base URL once /healthz answers 200.
func uiDaemon(t *testing.T) string {
	t.Helper()
	d, cfg, addr, _ := testDaemon(t, 10)
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() { errs <- run(ctx, cfg, d) }()
	base := "http://" + addr
	waitServing(t, base)
	t.Cleanup(func() {
		cancel()
		if err := <-errs; err != nil {
			t.Errorf("run: %v", err)
		}
	})
	return base
}

// TestUIMountedOnListener: GET /ui/ on the API listener answers 200 and
// the page carries the five Overview sections (card ELR-129, M4.8f).
func TestUIMountedOnListener(t *testing.T) {
	base := uiDaemon(t)
	code, body := doGet(t, base+"/ui/", "")
	if code != http.StatusOK {
		t.Fatalf("GET /ui/: got %d, want 200", code)
	}
	for _, section := range []string{
		`id="slots"`, `id="waiting"`, `id="next"`, `id="models"`, `id="alerts"`,
	} {
		if !strings.Contains(body, section) {
			t.Errorf("GET /ui/: the page is missing the section %s", section)
		}
	}
}

// TestUIRejectsForwardedFor: a request that claims to be forwarded from
// off-box gets 403 — the shell is loopback only (card ELR-129).
func TestUIRejectsForwardedFor(t *testing.T) {
	base := uiDaemon(t)
	req, err := http.NewRequest(http.MethodGet, base+"/ui/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Forwarded-For", "111.1.2.27")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET /ui/ with X-Forwarded-For: got %d, want 403", resp.StatusCode)
	}
}

// TestAPIStillNeedsTokenWithUIMounted: mounting /ui/ does not open the
// API — the Guard still requires the bearer token on /v1 (card ELR-129).
func TestAPIStillNeedsTokenWithUIMounted(t *testing.T) {
	base := uiDaemon(t)
	if code, _ := doGet(t, base+"/v1/state", ""); code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/state without a token: got %d, want 401", code)
	}
	code, body := doGet(t, base+"/v1/state", "Bearer test-token")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/state with the token: got %d, want 200: %s", code, body)
	}
}
