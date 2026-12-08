package snaptier

import (
	"context"
	"fmt"
	"io/fs"
)

// Store keeps the engine's snapshot files in two tiers: ramDir, the
// engine's mount (fast, volatile — lost on a reboot), and diskDir
// (durable). Written queues a write-behind copy of a name to disk;
// Ensure makes a name present in RAM, restoring it from disk when the
// RAM copy is gone; Scan lists the names a reboot lost from RAM.
//
// Card m7-1c pins the API with zero-value stubs; the tests in
// store_test.go are written against it and stay skipped until card
// m7-1d (New, Written, Flush, Close, Stats — the write-behind) and
// card m7-1e (Ensure, Drop, Scan) implement it.
type Store struct {
	ramDir  string
	diskDir string
}

// Stats counts the store's tiering decisions: how often Ensure found
// the name in RAM, restored it from disk, or missed it, and how many
// write-behind copies succeeded or failed.
type Stats struct {
	RAMHits, DiskHits, Misses, Copied, CopyErrors int64
	Pending int // copies queued or running
}

// ErrMissing is returned by Ensure when a name is in neither tier.
var ErrMissing = fmt.Errorf("snaptier: snapshot in neither tier: %w", fs.ErrNotExist)

// New creates diskDir (0o755) if missing; ramDir must already exist
// (it is the engine's mount), else New returns an error. queue is the
// write-behind channel's capacity, and New starts the write-behind
// goroutine. (card m7-1c stub; card m7-1d implements it)
func New(ramDir, diskDir string, queue int) (*Store, error) {
	return &Store{}, nil
}

// Written reports that the engine just wrote ramDir/name and queues a
// durable copy to diskDir/name. It never blocks the caller: when the
// queue is full, the OLDEST queued name is dropped (the next Written
// or Scan re-queues it). A name that is empty, has a "/" or contains
// ".." is ignored. (card m7-1c stub; card m7-1d implements it)
func (s *Store) Written(name string) {}

// Ensure makes ramDir/name exist: already there -> RAMHits++; else
// copy diskDir/name into ramDir with CopyAtomic -> DiskHits++;
// neither -> Misses++ and return ErrMissing. A bad name returns an
// error. (card m7-1c stub; card m7-1e implements it)
func (s *Store) Ensure(name string) error { return nil }

// Drop removes name from both tiers; a missing file is not an error,
// and a copy of that name still queued is cancelled. A bad name
// returns an error. (card m7-1c stub; card m7-1e implements it)
func (s *Store) Drop(name string) error { return nil }

// Scan lists the names in diskDir that are not in ramDir (what a
// reboot lost from RAM), sorted. (card m7-1c stub; card m7-1e
// implements it)
func (s *Store) Scan() []string { return nil }

// Flush blocks until Pending == 0 or ctx is done. (card m7-1c stub;
// card m7-1d implements it)
func (s *Store) Flush(ctx context.Context) error { return nil }

// Stats reports the counters; Pending is the number of copies queued
// or running. (card m7-1c stub; card m7-1d implements it)
func (s *Store) Stats() Stats { return Stats{} }

// Close flushes with a 30 s limit, then stops the write-behind
// goroutine; it is safe to call twice. (card m7-1c stub; card m7-1d
// implements it)
func (s *Store) Close() error { return nil }
