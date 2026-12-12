// Package fixmem is the fix memory of the review loop (ELR-1, L2): a
// small file store of records, each one a symptom (what the reviewer said
// was wrong), the fix that worked, the attempts that did not, and a
// confidence between 0 and 1. When the loop queues a fix child, it matches
// the reviewer's reason against the records and appends the best matches to
// the child's instructions as hints — matches are hints, never truth, and
// the fix child must verify each before relying on it. When a later review
// approves the fix, the record gains a success and its confidence rises;
// when the fix is sent back or escalates, the attempt is recorded as not
// worked and the confidence falls.
package fixmem

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"
)

// maxAttempts is how many failed attempts a record keeps: the newest ones
// only, the oldest is dropped (card l2-2-store).
const maxAttempts = 5

// Attempt is one fix that did not work, with the time it was recorded.
type Attempt struct {
	Fix string    `json:"fix"`
	At  time.Time `json:"at"`
}

// Record is one symptom and what has been tried against it.
type Record struct {
	Symptom    string    `json:"symptom"`
	Fix        string    `json:"fix,omitempty"`
	Attempts   []Attempt `json:"attempts,omitempty"`
	Successes  int       `json:"successes"`
	Fails      int       `json:"fails"`
	Confidence float64   `json:"confidence"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// NoteOutcome records the result of a fix against the symptom. Worked: the
// fix is remembered as the one that worked, a success is counted and the
// confidence rises by 0.1 (capped at 1). Not worked: a failure is counted,
// the attempt is kept (at most the last maxAttempts, oldest dropped) and
// the confidence falls by 0.1 (floored at 0); the existing Fix is left
// untouched — a failure does not erase a fix that previously worked. Either
// way UpdatedAt is stamped with now.
func (r *Record) NoteOutcome(worked bool, fix string, now time.Time) {
	if worked {
		r.Fix = fix
		r.Successes++
		r.Confidence = math.Min(1, r.Confidence+0.1)
	} else {
		r.Fails++
		r.Attempts = append(r.Attempts, Attempt{Fix: fix, At: now})
		if len(r.Attempts) > maxAttempts {
			r.Attempts = r.Attempts[len(r.Attempts)-maxAttempts:]
		}
		r.Confidence = math.Max(0, r.Confidence-0.1)
	}
	r.UpdatedAt = now
}

// Store is a file-backed collection of records. The file is a JSON array;
// a missing or empty file is an empty store, not an error.
type Store struct {
	path string
}

// Open returns a Store for path, creating the parent directory (0755) if
// needed. The file itself is not created — the first Save does that.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return &Store{path: path}, nil
}

// Load reads the records. A missing or empty file returns (nil, nil);
// malformed JSON is an error.
func (s *Store) Load() ([]Record, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var recs []Record
	if err := json.Unmarshal(b, &recs); err != nil {
		return nil, fmt.Errorf("fixmem: %s: %w", s.path, err)
	}
	return recs, nil
}

// Save writes records as a JSON array, atomically: a temp file in the same
// directory is written (mode 0600) and then renamed over path, so a reader
// never sees a half-written store.
func (s *Store) Save(records []Record) error {
	b, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// NoteOutcome records a fix result for symptom: the record is loaded (or
// started fresh at confidence 0.5), the outcome is noted on it, and the
// store is saved.
func (s *Store) NoteOutcome(symptom, fix string, worked bool, now time.Time) error {
	recs, err := s.Load()
	if err != nil {
		return err
	}
	var rec *Record
	for i := range recs {
		if recs[i].Symptom == symptom {
			rec = &recs[i]
			break
		}
	}
	if rec == nil {
		recs = append(recs, Record{Symptom: symptom, Confidence: 0.5})
		rec = &recs[len(recs)-1]
	}
	rec.NoteOutcome(worked, fix, now)
	return s.Save(recs)
}