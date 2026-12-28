package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

func testBox(t *testing.T) (*box, *agentjob.Store) {
	t.Helper()
	share := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", share)
	t.Setenv("JARVIS_JOBS_BACKEND", "files")
	t.Setenv("DISCORD_BOT_TOKEN", "")
	t.Setenv("DISCORD_OWNER_ID", "")
	store, err := agentjob.Open(share)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	history, err := queue.NewHistory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(history.Close)
	planning := filepath.Join(share, "planning")
	if err := os.MkdirAll(planning, 0o755); err != nil {
		t.Fatal(err)
	}
	return &box{share: share, planning: planning, store: store, history: history,
		outcome: func() string { return "" }}, store
}

func TestReviewsReadsQueueSnapshot(t *testing.T) {
	b, _ := testBox(t)
	path := b.data("queue.json")
	if err := os.WriteFile(path, []byte(`{"ready":[1,2,3],"batch":3,"cooldown_minutes":60}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ready, batch := b.Reviews()
	if ready != 3 || batch != 3 || b.ReviewCooldown() != time.Hour {
		t.Fatalf("ready %d batch %d cooldown %s", ready, batch, b.ReviewCooldown())
	}
	if err := os.WriteFile(path, []byte(`{"ready":4,"batch_size":4}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ready, batch = b.Reviews()
	if ready != 4 || batch != 4 || b.ReviewCooldown() != 10*time.Minute {
		t.Fatalf("count form: ready %d batch %d cooldown %s", ready, batch, b.ReviewCooldown())
	}
	old := time.Now().Add(-2 * reviewQueueStaleAfter)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	ready, batch = b.Reviews()
	if ready != 0 || batch != 0 {
		t.Fatalf("stale queue returned ready %d batch %d", ready, batch)
	}
}

func TestPlanRetriesErrorsThenFails(t *testing.T) {
	b, store := testBox(t)
	j := agentjob.Job{Spec: agentjob.Spec{ID: "plan-retry", Title: "retry", Instructions: "not json"}}
	if _, err := store.Ingest(j.Spec); err != nil {
		t.Fatal(err)
	}
	if err := store.Hold(j.ID, "test"); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= maxErrors; attempt++ {
		b.plan(context.Background(), j, "test-model")
		got, err := store.Get(j.ID)
		if err != nil {
			t.Fatal(err)
		}
		if attempt < maxErrors && got.Status != agentjob.Parked {
			t.Fatalf("attempt %d left status %q, want parked for a retry", attempt, got.Status)
		}
		if attempt == maxErrors {
			if got.Status != agentjob.Failed || !strings.Contains(got.Error, "parse plan job") {
				t.Fatalf("third error left status %q, error %q; want a failed job", got.Status, got.Error)
			}
		}
		raw, err := os.ReadFile(b.data("errors.json"))
		if err != nil {
			t.Fatal(err)
		}
		var tally map[string]int
		if err := json.Unmarshal(raw, &tally); err != nil {
			t.Fatal(err)
		}
		if attempt < maxErrors && tally[j.ID] != attempt {
			t.Fatalf("attempt %d recorded error tally %d", attempt, tally[j.ID])
		}
		if attempt == maxErrors && tally[j.ID] != 0 {
			t.Fatalf("failed job retained error tally %d", tally[j.ID])
		}
	}
}
