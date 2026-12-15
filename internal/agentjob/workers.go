package agentjob

// workers.go — the workers rows (card pgq-18). Every `jarvis-jobs next`
// says "I am here, this is what I am running"; the rows are what
// `jarvis-jobs nodes` prints and what the dashboard reads to show which
// lanes are alive. An idle worker is a row too: a lane that stopped
// calling next ages out of the table, which is the signal that matters.
//
// The file copy under <dir>/workers/ is the truth in files mode (one JSON
// document per worker id, so two lanes never write the same file); the
// database copy (jobdb.UpsertWorker, migration 0001's workers table) is
// written in dual and db modes, logged and never returned on failure — a
// worker announcing itself must not be able to fail the pick.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// Worker is one picker's row: who it is, which pool it serves, what it is
// running ("" when idle) and when it last called next.
type Worker struct {
	ID        string            `json:"id"`
	Node      string            `json:"node"`
	Pool      string            `json:"pool"`
	Info      map[string]string `json:"info,omitempty"`
	JobID     string            `json:"job_id,omitempty"`
	StartedAt time.Time         `json:"started_at"`
	LastSeen  time.Time         `json:"last_seen"`
}

// workersDir is where the file rows live.
func (s *Store) workersDir() string { return filepath.Join(s.dir, "workers") }

// workerPath is one worker's file. The id carries slashes (box/local/1),
// so they become "%2F" — one flat directory, no nesting to create.
func (s *Store) workerPath(id string) string {
	return filepath.Join(s.workersDir(), strings.ReplaceAll(id, "/", "%2F")+".json")
}

// UpsertWorker writes the worker's row and stamps last_seen. started_at
// survives a rewrite under the same id: the first sighting wins, so an
// uptime column means something. A db-mode failure is logged, not
// returned — the file row is already on disk.
func (s *Store) UpsertWorker(w Worker) error {
	if w.ID == "" {
		return fmt.Errorf("agentjob: UpsertWorker: worker id is required")
	}
	now := time.Now().UTC()
	w.LastSeen = now
	if w.Node == "" {
		w.Node = nodeName()
	}
	path := s.workerPath(w.ID)
	if err := os.MkdirAll(s.workersDir(), 0o755); err != nil {
		return err
	}
	if old, err := s.readWorkerFile(path); err == nil && !old.StartedAt.IsZero() {
		w.StartedAt = old.StartedAt
	}
	if w.StartedAt.IsZero() {
		w.StartedAt = now
	}
	if err := writeJSON(path, w); err != nil {
		return err
	}
	s.mirrorWorker(w)
	return nil
}

// readWorkerFile reads one row from disk (a missing or unreadable file is
// an error the callers treat as "no previous row").
func (s *Store) readWorkerFile(path string) (Worker, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Worker{}, err
	}
	var w Worker
	if err := json.Unmarshal(b, &w); err != nil {
		return Worker{}, fmt.Errorf("agentjob: worker %s: %w", path, err)
	}
	return w, nil
}

// Workers returns every worker row the store can see: the files under
// <dir>/workers/, plus the database's rows in dual and db modes (which may
// include workers on other nodes). Duplicate ids collapse to the newest
// last_seen. A db failure leaves the file answer intact.
func (s *Store) Workers() ([]Worker, error) {
	byID := map[string]Worker{}
	entries, err := os.ReadDir(s.workersDir())
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			w, err := s.readWorkerFile(filepath.Join(s.workersDir(), e.Name()))
			if err != nil || w.ID == "" {
				continue
			}
			byID[w.ID] = w
		}
	}
	if s.wantsDB() {
		if pool, err := s.db(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
			rows, err := jobdb.ListWorkers(ctx, pool)
			cancel()
			if err != nil {
				s.dbError("", "workers-list", err)
			}
			for _, r := range rows {
				if cur, ok := byID[r.ID]; ok && cur.LastSeen.After(r.LastSeen) {
					continue
				}
				byID[r.ID] = workerFromRow(r)
			}
		}
	}
	out := make([]Worker, 0, len(byID))
	for _, w := range byID {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// workerFromRow converts a database row to the store's type.
func workerFromRow(r jobdb.WorkerRow) Worker {
	info := map[string]string{}
	for k, v := range r.Info {
		info[k] = fmt.Sprint(v)
	}
	return Worker{
		ID: r.ID, Node: r.Node, Pool: r.Pool, Info: info,
		JobID: r.JobID, StartedAt: r.StartedAt, LastSeen: r.LastSeen,
	}
}

// mirrorWorker writes the row into the database in dual and db modes.
// Failures go to jobdb-errors.log.
func (s *Store) mirrorWorker(w Worker) {
	if !s.wantsDB() {
		return
	}
	pool, err := s.db()
	if err != nil {
		s.dbError(w.ID, "workers-connect", err)
		return
	}
	info := make(map[string]any, len(w.Info))
	for k, v := range w.Info {
		info[k] = v
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbTxTimeout)
	defer cancel()
	if err := jobdb.UpsertWorker(ctx, pool, jobdb.WorkerRow{
		ID: w.ID, Node: w.Node, Pool: w.Pool, Info: info,
		JobID: w.JobID, StartedAt: w.StartedAt, LastSeen: w.LastSeen,
	}); err != nil {
		s.dbError(w.ID, "workers-upsert", err)
	}
}
