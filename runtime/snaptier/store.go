package snaptier

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store keeps the engine's snapshot files in two tiers: ramDir, the
// engine's mount (fast, volatile — lost on a reboot), and diskDir
// (durable). Written queues a write-behind copy of a name to disk;
// Ensure makes a name present in RAM, restoring it from disk when the
// RAM copy is gone; Scan lists the names a reboot lost from RAM.
//
// The write-behind (card m7-1d) is one goroutine (run) that copies
// queued names from ramDir to diskDir, one at a time, fed by a
// channel of capacity queue. A mutex-guarded map tracks each name's
// state so a name already in the pipeline is copied once, after its
// latest write, and a copy cancelled by Drop (card m7-1e) is skipped.
// pending counts the names queued or copying.
//
// The RAM budget (card m7-2b) bounds the total RAM the snapshots
// occupy: SetCap sets the bound in bytes (0 = no cap) and Waiting
// marks a name as waiting on the owner's approval, so its snapshot is
// evicted before any less recently used one. The eviction pass is
// card m7-2c; until then the two methods are stubs and the Stats
// budget fields stay zero.
type Store struct {
	ramDir  string
	diskDir string

	ch   chan string
	done chan struct{}

	mu      sync.Mutex
	states  map[string]state
	pending int

	ramHits, diskHits, misses int64
	copied, copyErrors        int64

	closeOnce sync.Once
}

// state is a name's position in the write-behind pipeline.
type state int

const (
	stateQueued    state = iota // waiting in the channel
	stateCopying                // the goroutine is copying it now
	stateCancelled              // Drop cancelled it before the copy ran
)

// Stats counts the store's tiering decisions: how often Ensure found
// the name in RAM, restored it from disk, or missed it, and how many
// write-behind copies succeeded or failed. The budget fields (card
// m7-2b): RAMBytes is the sum of the sizes of the files the RAM tier
// holds, CapBytes the bound (0 = none), Evictions the snapshots
// evicted from RAM and EvictionsWaiting the share of those that were
// flagged waiting; they stay zero until card m7-2c.
type Stats struct {
	RAMHits, DiskHits, Misses, Copied, CopyErrors   int64
	RAMBytes, CapBytes, Evictions, EvictionsWaiting int64
	Pending                                         int // copies queued or running
}

// ErrMissing is returned by Ensure when a name is in neither tier.
var ErrMissing = fmt.Errorf("snaptier: snapshot in neither tier: %w", fs.ErrNotExist)

// New creates diskDir (0o755) if missing; ramDir must already exist
// (it is the engine's mount), else New returns an error. queue is the
// write-behind channel's capacity, and New starts the write-behind
// goroutine.
func New(ramDir, diskDir string, queue int) (*Store, error) {
	fi, err := os.Stat(ramDir)
	if err != nil {
		return nil, fmt.Errorf("snaptier: ram dir: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("snaptier: ram dir %s is not a directory", ramDir)
	}
	if err := os.MkdirAll(diskDir, 0o755); err != nil {
		return nil, fmt.Errorf("snaptier: disk dir: %w", err)
	}
	if queue < 1 {
		queue = 1 // a full-queue drop frees one slot; there must be one
	}
	s := &Store{
		ramDir:  ramDir,
		diskDir: diskDir,
		ch:      make(chan string, queue),
		done:    make(chan struct{}),
		states:  make(map[string]state),
	}
	go s.run()
	return s, nil
}

// validName reports whether name may be a snapshot file name:
// non-empty, no "/" (no paths) and no ".." (no traversal).
func validName(name string) bool {
	return name != "" && !strings.Contains(name, "/") && !strings.Contains(name, "..")
}

// Written reports that the engine just wrote ramDir/name and queues a
// durable copy to diskDir/name. It never blocks the caller: when the
// queue is full, the OLDEST queued name is dropped (the next Written
// or Scan re-queues it). A name that is empty, has a "/" or contains
// ".." is ignored.
func (s *Store) Written(name string) {
	if !validName(name) {
		return
	}
	s.mu.Lock()
	if st, ok := s.states[name]; ok && (st == stateQueued || st == stateCopying) {
		// already in the pipeline: it will be copied once, reading
		// the latest RAM bytes when the copy runs (a missing key
		// reads as the zero state, so check ok)
		s.mu.Unlock()
		return
	}
	// not in the pipeline (or a dead cancelled letter): enqueue
	s.states[name] = stateQueued
	s.pending++
	s.mu.Unlock()

	for {
		select {
		case s.ch <- name:
			return
		default:
		}
		// Full: take the oldest name off with a non-blocking
		// receive, drop it, then send this one.
		select {
		case old := <-s.ch:
			s.mu.Lock()
			if s.states[old] == stateQueued {
				delete(s.states, old)
				s.pending--
			}
			s.mu.Unlock()
		default:
			// drained between the two selects: retry the send
		}
	}
}

// run is the write-behind goroutine: it copies each queued name from
// the RAM tier to the disk tier, one at a time, until Close closes
// the channel.
func (s *Store) run() {
	defer close(s.done)
	for name := range s.ch {
		s.mu.Lock()
		st, ok := s.states[name]
		if !ok || st == stateCancelled {
			// Drop cancelled it while it sat in the queue (card
			// m7-1e), or this pipeline entry already ran: no copy.
			delete(s.states, name)
			s.pending--
			s.mu.Unlock()
			continue
		}
		s.states[name] = stateCopying
		s.mu.Unlock()

		if _, err := CopyAtomic(filepath.Join(s.ramDir, name), filepath.Join(s.diskDir, name)); err != nil {
			s.mu.Lock()
			s.copyErrors++
			s.mu.Unlock()
			log.Printf("snaptier: write-behind copy %s: %v", name, err)
		} else {
			s.mu.Lock()
			s.copied++
			s.mu.Unlock()
		}

		s.mu.Lock()
		if cur := s.states[name]; cur == stateCopying || cur == stateCancelled {
			// finished (or cancelled mid-copy by Drop): the name is
			// out of the pipeline again
			delete(s.states, name)
		}
		s.pending--
		s.mu.Unlock()
	}
}

// Ensure makes ramDir/name exist: already there -> RAMHits++; else
// copy diskDir/name into ramDir with CopyAtomic -> DiskHits++;
// neither -> Misses++ and return ErrMissing. A bad name returns an
// error. The store mutex is held across both stat and the copy, so two
// goroutines Ensuring the same name copy it once (rare; simple is
// fine) (card m7-1e).
func (s *Store) Ensure(name string) error {
	if !validName(name) {
		return fmt.Errorf("snaptier: Ensure: bad name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := os.Stat(filepath.Join(s.ramDir, name)); err == nil {
		s.ramHits++
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	// RAM copy is gone. Is the disk copy there?
	diskPath := filepath.Join(s.diskDir, name)
	if _, err := os.Stat(diskPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.misses++
			return ErrMissing
		}
		return err
	}

	if _, err := CopyAtomic(diskPath, filepath.Join(s.ramDir, name)); err != nil {
		return err
	}
	s.diskHits++
	return nil
}

// Drop removes name from both tiers; a missing file is not an error,
// and a copy of that name still in the write-behind pipeline is
// cancelled (run checks the mark before it copies and skips it). A
// bad name returns an error.
func (s *Store) Drop(name string) error {
	if !validName(name) {
		return fmt.Errorf("snaptier: Drop: bad name %q", name)
	}
	s.mu.Lock()
	if _, inPipeline := s.states[name]; inPipeline {
		// Mark it cancelled; run skips the entry and clears it (and
		// accounts pending) when it reaches it.
		s.states[name] = stateCancelled
	}
	s.mu.Unlock()

	if err := os.Remove(filepath.Join(s.ramDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Join(s.diskDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// SetCap bounds the RAM tier in bytes: 0 (the zero value) means no
// cap. A lower cap evicts at once. (card m7-2b stub; card m7-2c
// implements it)
func (s *Store) SetCap(bytes int64) {}

// Waiting flags name as a task that waits on the owner's approval:
// the longest waits, so its snapshot is the coldest and is evicted
// before any less recently used one. Bad names are ignored, like
// Written. (card m7-2b stub; card m7-2c implements it)
func (s *Store) Waiting(name string, waiting bool) {}

// Scan lists the names in diskDir that are not in ramDir (what a
// reboot lost from RAM), sorted. Directories and temp files (a leading
// ".") in diskDir are ignored.
func (s *Store) Scan() []string {
	entries, err := os.ReadDir(s.diskDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.ramDir, e.Name())); err == nil {
			continue // present in RAM
		}
		out = append(out, e.Name())
	}
	sort.Strings(out) // ReadDir already sorts; kept explicit
	return out
}

// Flush blocks until Pending == 0 or ctx is done.
func (s *Store) Flush(ctx context.Context) error {
	for {
		s.mu.Lock()
		pending := s.pending
		s.mu.Unlock()
		if pending == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Stats reports the counters; Pending is the number of copies queued
// or running.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{
		RAMHits:    s.ramHits,
		DiskHits:   s.diskHits,
		Misses:     s.misses,
		Copied:     s.copied,
		CopyErrors: s.copyErrors,
		Pending:    s.pending,
	}
}

// Close flushes with a 30 s limit, then stops the write-behind
// goroutine; it is safe to call twice.
func (s *Store) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := s.Flush(ctx)
	cancel()
	s.closeOnce.Do(func() {
		close(s.ch)
		<-s.done
	})
	return err
}
