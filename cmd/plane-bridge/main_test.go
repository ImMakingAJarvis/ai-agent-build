package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planeepic"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
)

// fakePT records the events published through it and optionally fails.
type fakePT struct {
	err error
	got planetask.Event
}

func (f *fakePT) PublishPlaneTask(ctx context.Context, e planetask.Event) error {
	f.got = e
	return f.err
}

func TestQueueRelayNilFailsWithPublisherError(t *testing.T) {
	r := &queueRelay{}
	if err := r.PublishPlaneTask(context.Background(), planetask.Event{Action: planetask.ActionCreate}); err == nil {
		t.Fatal("expected error from empty relay")
	} else if !strings.Contains(err.Error(), "no planetask publisher") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestQueueRelaySwapsInPublisher(t *testing.T) {
	f := &fakePT{}
	r := &queueRelay{}
	r.set(f)

	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "wi-1"}
	if err := r.PublishPlaneTask(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if f.got.ItemID != "wi-1" || f.got.Action != planetask.ActionSchedule {
		t.Fatalf("fake got %+v", f.got)
	}

	// A swap replaces what publishes see next.
	r.set(&fakePT{err: errors.New("gone")})
	if err := r.PublishPlaneTask(context.Background(), e); err == nil || err.Error() != "gone" {
		t.Fatalf("expected the swapped-in error, got %v", err)
	}
}

func TestQueueRelayImplementsPlanetaskPublisher(t *testing.T) {
	var _ planetask.Publisher = (*queueRelay)(nil)
}

func TestSyncProjectMembersEscapeHatchSkipsPlane(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "k", Workspace: "jarvis"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIDGE_SYNC_MEMBERS", "0")
	syncProjectMembers(context.Background(), slog.Default(), planeepic.NewMemberSyncer(c))
	if hits.Load() != 0 {
		t.Fatalf("BRIDGE_SYNC_MEMBERS=0 still made %d Plane calls", hits.Load())
	}
}

func TestSyncProjectMembersSecondPassSkipsSweep(t *testing.T) {
	// A tiny workspace: one project, one member already on it. The first
	// pass sweeps (2 listing calls + 1 member read); the second must skip
	// the per-project work entirely — the incremental behaviour that keeps
	// the 5-minute catch-up tick from sweeping ~95 projects every time.
	var ws, projects, memberGets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/workspaces/jarvis/members/"):
			ws.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[{"id":"u1","email":"u1"}]`))
		case strings.HasSuffix(r.URL.Path, "/workspaces/jarvis/projects/"):
			projects.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"results":[{"id":"p1","name":"P1","identifier":"P1"}],"next_page_results":false}`))
		case strings.HasSuffix(r.URL.Path, "/members/"):
			memberGets.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`[{"id":"u1","email":"u1"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "k", Workspace: "jarvis", MaxRateAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	s := planeepic.NewMemberSyncer(c)
	s.Pause = 0
	log := slog.Default()
	syncProjectMembers(context.Background(), log, s)
	syncProjectMembers(context.Background(), log, s)
	if got := memberGets.Load(); got != 1 {
		t.Fatalf("per-project member reads across two passes = %d, want 1 (second pass should skip)", got)
	}
	if got := ws.Load(); got != 2 {
		t.Fatalf("workspace listings across two passes = %d, want 2 (one per pass)", got)
	}
}