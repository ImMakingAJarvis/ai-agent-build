package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Queue is the review broker's on-disk snapshot for the planner controller.
type Queue struct {
	Updated   int64     `json:"updated"`
	Ready     int       `json:"ready"`
	BatchSize int       `json:"batch_size"`
	PRs       []QueuePR `json:"prs"`
}

// QueuePath returns the queue snapshot path below the Jarvis share dir.
func QueuePath(share string) string {
	return filepath.Join(share, "review", "queue.json")
}

// WriteQueue writes an indented snapshot, creating its parent directory.
func WriteQueue(share string, q Queue) error {
	if q.Updated == 0 {
		q.Updated = time.Now().Unix()
	}
	data, err := json.MarshalIndent(q, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(QueuePath(share)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(QueuePath(share), append(data, '\n'), 0o644)
}

// ReadQueue reads and decodes the queue snapshot.
func ReadQueue(share string) (Queue, error) {
	var q Queue
	data, err := os.ReadFile(QueuePath(share))
	if err != nil {
		return q, err
	}
	if err := json.Unmarshal(data, &q); err != nil {
		return Queue{}, err
	}
	return q, nil
}
