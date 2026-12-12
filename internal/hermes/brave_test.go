package hermes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchBraveParsesResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Subscription-Token"); got != "test-key" {
			t.Errorf("subscription token = %q, want test-key", got)
		}
		if got := r.URL.Query().Get("q"); got != "rust async" {
			t.Errorf("q = %q, want rust async", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"web":{"results":[
			{"title":"<strong>Tokio</strong>","url":"https://example.com/tokio","description":"A <strong>runtime</strong>.","age":"2d"},
			{"title":"async-std","url":"https://example.com/async-std","description":"Another runtime."}
		]}}`))
	}))
	defer srv.Close()

	old := braveSearchURL
	braveSearchURL = srv.URL
	defer func() { braveSearchURL = old }()

	got, err := SearchBrave(context.Background(), "rust async", "test-key")
	if err != nil {
		t.Fatalf("SearchBrave: %v", err)
	}
	for _, want := range []string{"[Tokio](https://example.com/tokio)", "A runtime.", "(published 2d)", "[async-std](https://example.com/async-std)"} {
		if !strings.Contains(got, want) {
			t.Errorf("result missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "<") {
		t.Errorf("Brave highlight tags should be stripped, got:\n%s", got)
	}
}

func TestSearchBraveErrorsAndEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"type":"Error","detail":"invalid token"}`))
	}))
	defer srv.Close()

	old := braveSearchURL
	braveSearchURL = srv.URL
	defer func() { braveSearchURL = old }()

	if _, err := SearchBrave(context.Background(), "q", "bad-key"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("401 should be an error, got %v", err)
	}
	if _, err := SearchBrave(context.Background(), "q", ""); err == nil {
		t.Fatal("empty key should be an error")
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"web":{"results":[]}}`))
	}))
	defer empty.Close()
	braveSearchURL = empty.URL
	got, err := SearchBrave(context.Background(), "q", "test-key")
	if err != nil || got != "" {
		t.Fatalf("empty results: got (%q, %v), want (\"\", nil)", got, err)
	}
}

func TestBraveAPIKeyResolution(t *testing.T) {
	// Isolate HOME so the store lookup hits a temp dir, not the real one.
	home := t.TempDir()
	t.Setenv("HOME", home)

	// No env, no store file → empty (fallback path).
	t.Setenv("BRAVE_API_KEY", "")
	if got := BraveAPIKey(); got != "" {
		t.Fatalf("with nothing configured got %q, want empty", got)
	}

	// Store file only → the store value.
	storeDir := filepath.Join(home, ".local", "share", "jarvis", "secrets")
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, BraveSecretName), []byte("store-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := BraveAPIKey(); got != "store-key" {
		t.Fatalf("store key = %q, want store-key", got)
	}

	// Env wins over the store.
	t.Setenv("BRAVE_API_KEY", "env-key")
	if got := BraveAPIKey(); got != "env-key" {
		t.Fatalf("env key = %q, want env-key", got)
	}
}
