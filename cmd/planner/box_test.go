package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planner"
)

func TestReviewsQueue(t *testing.T) {
	dir := t.TempDir()
	b := &box{share: dir}
	path := filepath.Join(dir, "review", "queue.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	write := func(updated time.Time, ready, batch int) {
		t.Helper()
		raw, err := json.Marshal(struct {
			Updated   int64 `json:"updated"`
			Ready     int   `json:"ready"`
			BatchSize int   `json:"batch_size"`
		}{updated.Unix(), ready, batch})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantReady, wantBatch int) {
		t.Helper()
		ready, batch := b.Reviews()
		if ready != wantReady || batch != wantBatch {
			t.Fatalf("Reviews() = (%d, %d), want (%d, %d)", ready, batch, wantReady, wantBatch)
		}
	}

	write(now.Add(-5*time.Minute), 7, 10)
	check(7, 10)
	write(now.Add(-16*time.Minute), 7, 10)
	check(0, 10)
	write(now, 4, 0)
	check(4, 10)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(0, 10)
}

func TestReviewCooldownFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review.yaml")
	content := []byte(`month_cap_usd: 10
max_open_prs: 2
max_rounds: 3
max_open_points: 10
author_job_class: build
batch:
  cooldown_minutes: 30
`)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	b := &box{}
	t.Setenv("REVIEW_CONFIG", path)
	if got := b.ReviewCooldown(); got != 30*time.Minute {
		t.Fatalf("ReviewCooldown() = %s, want 30m", got)
	}
	t.Setenv("REVIEW_CONFIG", filepath.Join(dir, "missing.yaml"))
	if got := b.ReviewCooldown(); got != 60*time.Minute {
		t.Fatalf("ReviewCooldown() with missing config = %s, want 60m", got)
	}
}

func TestPublishServing(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	t.Setenv("JARVIS_JOBS_BACKEND", "files")
	store, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	b := &box{share: dir, planning: dir, store: store}
	readServing := func() (any, bool) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var state map[string]any
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		value, ok := state["serving"]
		return value, ok
	}

	b.publish(planner.DefaultSettings(), planner.State{Phase: planner.Running, Serving: "reviews"})
	if value, ok := readServing(); !ok || value != "reviews" {
		t.Fatalf("published serving = %v (present %v), want reviews", value, ok)
	}
	b.publish(planner.DefaultSettings(), planner.State{Phase: planner.Running, Serving: ""})
	if value, ok := readServing(); !ok || value != "" {
		t.Fatalf("published serving = %v (present %v), want present and empty", value, ok)
	}
}
