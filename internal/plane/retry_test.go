package plane

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Duration{
		"":                              0,
		"7":                             7 * time.Second,
		"-3":                            0,
		"soon":                          0,
		"Mon, 30 Nov 2026 12:01:00 GMT": time.Minute,
		"Mon, 30 Nov 2026 11:00:00 GMT": 0, // in the past
	}
	for h, want := range cases {
		if got := parseRetryAfter(h, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", h, got, want)
		}
	}
}

// With MaxRateAttempts 1 a 429 comes straight back, carrying Retry-After,
// instead of being slept on inside the client.
func TestMaxRateAttemptsOneReturns429(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "42")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c, err := New(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws", MaxRateAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = c.GetProject(ctx, "p")
	if !IsRateLimited(err) {
		t.Fatalf("err = %v, want a 429", err)
	}
	if calls != 1 {
		t.Fatalf("%d calls, want 1 (no retry)", calls)
	}
	if got := RateLimitWait(err); got != 42*time.Second {
		t.Fatalf("RateLimitWait = %v, want 42s", got)
	}
	if got := RateLimitWait(errors.New("x")); got != rateLimitPause {
		t.Fatalf("RateLimitWait(no header) = %v", got)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 42*time.Second {
		t.Fatalf("APIError.RetryAfter not set: %#v", err)
	}
}
