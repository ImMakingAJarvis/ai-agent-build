package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestQueue(t *testing.T) {
	t.Run("round trip", func(t *testing.T) {
		share := t.TempDir()
		want := Queue{
			Ready:     2,
			BatchSize: 10,
			PRs: []QueuePR{
				{PR: 3, Title: "three", Round: 1, MaxRounds: 3, State: StateReady},
				{PR: 4, Title: "four", Round: 2, MaxRounds: 3, State: StateWaitingCoder, Why: "F2"},
			},
		}
		if err := WriteQueue(share, want); err != nil {
			t.Fatalf("WriteQueue: %v", err)
		}
		got, err := ReadQueue(share)
		if err != nil {
			t.Fatalf("ReadQueue: %v", err)
		}
		if got.Updated == 0 {
			t.Error("Updated was not set")
		}
		if got.Ready != want.Ready || got.BatchSize != want.BatchSize || !reflect.DeepEqual(got.PRs, want.PRs) {
			t.Errorf("queue = %+v, want %+v", got, want)
		}
		if gotPath := QueuePath(share); gotPath != filepath.Join(share, "review", "queue.json") {
			t.Errorf("QueuePath = %q", gotPath)
		}
		info, err := os.Stat(QueuePath(share))
		if err != nil {
			t.Fatalf("stat queue: %v", err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("queue mode = %o, want 0644", info.Mode().Perm())
		}
	})

	t.Run("nine ready rows", func(t *testing.T) {
		share := t.TempDir()
		prs := make([]QueuePR, 9)
		for i := range prs {
			prs[i] = QueuePR{PR: i + 1, Round: 1, MaxRounds: 3, State: StateReady}
		}
		want := Queue{Updated: 123, Ready: 9, BatchSize: 10, PRs: prs}
		if err := WriteQueue(share, want); err != nil {
			t.Fatalf("WriteQueue: %v", err)
		}
		got, err := ReadQueue(share)
		if err != nil {
			t.Fatalf("ReadQueue: %v", err)
		}
		if got.Updated != 123 || got.Ready != 9 || got.BatchSize != 10 || len(got.PRs) != 9 {
			t.Errorf("queue = %+v, want updated=123 ready=9 batch_size=10 rows=9", got)
		}
	})
}
