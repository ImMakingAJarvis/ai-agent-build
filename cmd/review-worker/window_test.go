package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowOpen(t *testing.T) {
	t.Run("fresh marker and healthy engine", func(t *testing.T) {
		hold := filepath.Join(t.TempDir(), "planning-hold")
		if err := os.WriteFile(hold, []byte("hold\n"), 0o644); err != nil {
			t.Fatalf("write marker: %v", err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		if !windowOpen(context.Background(), hold, srv.URL, time.Now()) {
			t.Fatal("fresh marker and healthy engine should open the window")
		}
	})

	t.Run("fresh marker and unhealthy engine", func(t *testing.T) {
		hold := filepath.Join(t.TempDir(), "planning-hold")
		if err := os.WriteFile(hold, []byte("hold\n"), 0o644); err != nil {
			t.Fatalf("write marker: %v", err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		if windowOpen(context.Background(), hold, srv.URL, time.Now()) {
			t.Fatal("a health failure must close the window")
		}
	})

	t.Run("stale marker does not probe engine", func(t *testing.T) {
		hold := filepath.Join(t.TempDir(), "planning-hold")
		if err := os.WriteFile(hold, []byte("hold\n"), 0o644); err != nil {
			t.Fatalf("write marker: %v", err)
		}
		now := time.Now()
		old := now.Add(-200 * time.Second)
		if err := os.Chtimes(hold, old, old); err != nil {
			t.Fatalf("age marker: %v", err)
		}
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		if windowOpen(context.Background(), hold, srv.URL, now) {
			t.Fatal("a stale marker must close the window")
		}
		if got := requests.Load(); got != 0 {
			t.Fatalf("stale marker made %d engine request(s), want 0", got)
		}
	})

	t.Run("missing marker", func(t *testing.T) {
		hold := filepath.Join(t.TempDir(), "missing-planning-hold")
		if windowOpen(context.Background(), hold, "http://planner-engine:11437", time.Now()) {
			t.Fatal("a missing marker must close the window")
		}
	})
}
