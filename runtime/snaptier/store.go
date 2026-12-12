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
// The RAM budget (cards m7-2b/m7-2c) bounds the total RAM the
// snapshots occupy: SetCap sets the bound in bytes (0 = no cap) and
// Waiting marks a name as waiting on the owner's approval, so its
// snapshot is evicted before any less recently used one. Each tracked
// name keeps its RAM file size, the time of the last Written or
// Ensure that touched it in RAM, and its waiting flag in budget;
// ramBytes is the running sum and capBytes the bound. evict
// enforces the bound after every event that can grow the tier: it
// removes the coldest evictable name (waiting first, then least
// recently touched, only with a file in diskDir and no copy in
// flight) until the tier fits or no candidate is left.
//
// Holders and EvictRAM (card m7-3e) hand the per-name state to the
// unified memory budget's ledger (runtime/ledger): the ledger lists
// the tracked names and evicts one RAM file through the store.
type Store struct {
	ramDir  string
	diskDir string

	ch   chan string
	done chan struct{}

	mu      sync.Mutex
	states  map[string]state
	pending int

	// RAM budget (card m7-2c), all under mu.
	budget           map[string]budgetEntry
	ramBytes         int64 // sum of the tracked RAM files' sizes
	capBytes         int64 // the bound; 0 = no cap
	touchSeq         int64 // monotonic touch order, an LRU tiebreak
	evictions        int64
	evictionsWaiting int64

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

// budgetEntry is a tracked name's RAM footprint (card m7-2c): the
// size of its RAM file, when the last Written or Ensure touched it in
// RAM, and whether it waits on the owner's approval.
type budgetEntry struct {
	size    int64
	touched time.Time
	seq     int64 // the touchSeq at the last touch: orders equal times
	waiting bool
}

// Stats counts the store's tiering decisions: how often Ensure found
// the name in RAM, restored it from disk, or missed it, and how many
// write-behind copies succeeded or failed. The budget fields (card
// m7-2b): RAMBytes is the sum of the sizes of the files the RAM tier
// holds, CapBytes the bound (0 = none), Evictions the snapshots
// evicted from RAM and EvictionsWaiting the share of those that were
// flagged waiting.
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
		budget:  make(map[string]budgetEntry),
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
// ".." is ignored. The RAM file is tracked for the budget (size by
// stat, touched now) and the tier is evicted down to the cap
// afterwards (card m7-2c).
func (s *Store) Written(name string) {
	if !validName(name) {
		return
	}
	s.mu.Lock()
	inPipeline := false
	if st, ok := s.states[name]; ok && (st == stateQueued || st == stateCopying) {
		// already in the pipeline: it will be copied once, reading
		// the latest RAM bytes when the copy runs (a missing key
		// reads as the zero state, so check ok)
		inPipeline = true
	} else {
		// not in the pipeline (or a dead cancelled letter): enqueue
		s.states[name] = stateQueued
		s.pending++
	}
	// The engine just wrote the RAM file: track its size and the
	// touch; a stat that finds the file gone untracks the name.
	if fi, err := os.Stat(filepath.Join(s.ramDir, name)); err == nil {
		s.touch(name, fi.Size())
	} else if errors.Is(err, fs.ErrNotExist) {
		s.untrack(name)
	}
	s.mu.Unlock()

	if !inPipeline {
	enqueue:
		for {
			select {
			case s.ch <- name:
				break enqueue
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
	// The touch may have grown the tier past the cap.
	s.evict()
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

		_, err := CopyAtomic(filepath.Join(s.ramDir, name), filepath.Join(s.diskDir, name))
		if err != nil {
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

		if err == nil {
			// The durable copy just landed: the name is evictable
			// now, so the pass may free its RAM file (card m7-2c).
			s.evict()
		}
	}
}

// Ensure makes ramDir/name exist: already there -> RAMHits++; else
// copy diskDir/name into ramDir with CopyAtomic -> DiskHits++;
// neither -> Misses++ and return ErrMissing. A bad name returns an
// error. The store mutex is held across both stat and the copy, so two
// goroutines Ensuring the same name copy it once (rare; simple is
// fine) (card m7-1e). A hit or a restore refreshes the name's RAM
// budget touch, and a stat that finds the RAM file gone untracks the
// name (card m7-2c); the mutex is dropped before the eviction pass a
// restore may trigger.
func (s *Store) Ensure(name string) error {
	if !validName(name) {
		return fmt.Errorf("snaptier: Ensure: bad name %q", name)
	}
	s.mu.Lock()

	if fi, err := os.Stat(filepath.Join(s.ramDir, name)); err == nil {
		// Already in RAM: the hit refreshes the touch; the size
		// comes from the stat just done.
		s.ramHits++
		s.touch(name, fi.Size())
		s.mu.Unlock()
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		s.mu.Unlock()
		return err
	} else {
		// The stat found the RAM file gone: untrack the name.
		s.untrack(name)
	}

	// RAM copy is gone. Is the disk copy there?
	diskPath := filepath.Join(s.diskDir, name)
	if _, err := os.Stat(diskPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.misses++
			s.mu.Unlock()
			return ErrMissing
		}
		s.mu.Unlock()
		return err
	}

	if _, err := CopyAtomic(diskPath, filepath.Join(s.ramDir, name)); err != nil {
		s.mu.Unlock()
		return err
	}
	s.diskHits++
	// The restored RAM file is tracked again: size by stat, touched now.
	if fi, err := os.Stat(filepath.Join(s.ramDir, name)); err == nil {
		s.touch(name, fi.Size())
	}
	s.mu.Unlock()
	// The restored file may have grown the tier past the cap.
	s.evict()
	return nil
}

// Drop removes name from both tiers; a missing file is not an error,
// and a copy of that name still in the write-behind pipeline is
// cancelled (run checks the mark before it copies and skips it). A
// bad name returns an error. Dropping also frees the name's tracked
// RAM bytes (card m7-2c).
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
	// The RAM file is about to go: drop it from the budget.
	s.untrack(name)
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
// cap. Setting the first cap or a lower one evicts at once: the pass
// removes the coldest evictable snapshots until the tier fits or no
// candidate is left.
func (s *Store) SetCap(bytes int64) {
	s.mu.Lock()
	down := bytes > 0 && (bytes < s.capBytes || s.capBytes == 0)
	s.capBytes = bytes
	s.mu.Unlock()
	if down {
		s.evict()
	}
}

// Waiting flags name as a task that waits on the owner's approval:
// the longest waits, so its snapshot is the coldest and is evicted
// before any less recently used one. Flagging a name on evicts at
// once. Bad names are ignored, like Written.
func (s *Store) Waiting(name string, waiting bool) {
	if !validName(name) {
		return
	}
	s.mu.Lock()
	if e, ok := s.budget[name]; ok {
		e.waiting = waiting
		s.budget[name] = e
	}
	s.mu.Unlock()
	if waiting {
		s.evict()
	}
}

// Holder is one tracked name as the unified budget's ledger (card
// m7-3e) reads it: the RAM file's size, its last touch, the waiting
// flag, and whether a disk copy exists right now.
type Holder struct {
	Name     string
	Bytes    int64
	Touch    time.Time
	Waiting  bool
	Fallback bool // a disk copy exists right now
}

// Holders reads the per-name state: one Holder per tracked name,
// sorted by name.
func (s *Store) Holders() []Holder {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Holder, 0, len(s.budget))
	for name, e := range s.budget {
		fallback := false
		if _, err := os.Stat(filepath.Join(s.diskDir, name)); err == nil {
			fallback = true
		}
		out = append(out, Holder{
			Name:     name,
			Bytes:    e.size,
			Touch:    e.touched,
			Waiting:  e.waiting,
			Fallback: fallback,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// evict enforces the RAM budget (card m7-2c): under the mutex, while
// a cap is set and the tracked RAM usage is over it, remove the
// coldest evictable snapshot's RAM file and count it. pickVictim
// chooses the victim (waiting first, then least recently touched,
// only names with a file in diskDir and no write-behind copy in
// flight); when no candidate is left the pass stops, over the cap.
// Each eviction is logged with the name.
func (s *Store) evict() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.capBytes > 0 && s.ramBytes > s.capBytes {
		name, ok := s.pickVictim()
		if !ok {
			return // no evictable name: stay over the cap until one is
		}
		e := s.budget[name]
		s.untrack(name)
		switch err := os.Remove(filepath.Join(s.ramDir, name)); {
		case err == nil:
			s.evictions++
			if e.waiting {
				s.evictionsWaiting++
			}
			log.Printf("snaptier: evict %s", name)
		case errors.Is(err, fs.ErrNotExist):
			// gone between the candidate check and the remove: the
			// bookkeeping is fixed, nothing was evicted
		default:
			log.Printf("snaptier: evict %s: %v", name, err)
		}
	}
}

// pickVictim chooses the eviction victim among the budget entries:
// waiting names first, then the least recently touched (the touchSeq
// orders touches the clock cannot separate); a name qualifies only
// with a file in diskDir and no write-behind copy in flight. The
// caller holds s.mu.
func (s *Store) pickVictim() (string, bool) {
	var (
		best    string
		bestW   bool
		bestT   time.Time
		bestSeq int64
		have    bool
	)
	for name, e := range s.budget {
		if _, inFlight := s.states[name]; inFlight {
			continue // a copy is queued or running
		}
		if _, err := os.Stat(filepath.Join(s.diskDir, name)); err != nil {
			continue // no durable copy: evicting would lose the data
		}
		better := !have ||
			(e.waiting && !bestW) ||
			(!e.waiting && !bestW &&
				(e.touched.Before(bestT) ||
					(e.touched.Equal(bestT) && e.seq < bestSeq)))
		if better {
			best, bestW, bestT, bestSeq, have = name, e.waiting, e.touched, e.seq, true
		}
	}
	return best, have
}

// EvictRAM removes name's RAM file, keeping the disk copy, and returns
// the bytes freed. A name without a disk copy is refused (0, nil),
// like the cap pass of card m7-2c; bad names return an error. It is
// the ledger's snapshot evictor (card m7-3h): the per-name state and
// the store's RAM byte count are updated the way the pass does
// (untrack), but the store's own eviction counters are the pass's.
func (s *Store) EvictRAM(name string) (int64, error) {
	if !validName(name) {
		return 0, fmt.Errorf("snaptier: EvictRAM: bad name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.budget[name]
	if !ok {
		return 0, nil // unknown: nothing tracked
	}
	if _, inFlight := s.states[name]; inFlight {
		return 0, nil // mid-copy: refused, like the pass's candidate check
	}
	if _, err := os.Stat(filepath.Join(s.diskDir, name)); err != nil {
		return 0, nil // no finished disk copy: evicting would lose the data
	}
	// The named victim: the pass's eviction of one name (card m7-2c).
	s.untrack(name)
	switch err := os.Remove(filepath.Join(s.ramDir, name)); {
	case err == nil:
		return e.size, nil
	case errors.Is(err, fs.ErrNotExist):
		// gone between the candidate check and the remove: the
		// bookkeeping is fixed, nothing was freed
		return 0, nil
	default:
		log.Printf("snaptier: EvictRAM %s: %v", name, err)
		return 0, err
	}
}

// touch records that name was just written or found in RAM: its size
// is size (the stat the caller just did) and its touch is now; a
// waiting flag already set is kept. The caller holds s.mu.
func (s *Store) touch(name string, size int64) {
	var waiting bool
	if e, ok := s.budget[name]; ok {
		s.ramBytes -= e.size
		waiting = e.waiting
	}
	s.touchSeq++
	s.budget[name] = budgetEntry{size: size, touched: time.Now(), seq: s.touchSeq, waiting: waiting}
	s.ramBytes += size
}

// untrack forgets name (its RAM file is gone): drop the entry and its
// bytes from the running total. The caller holds s.mu.
func (s *Store) untrack(name string) {
	if e, ok := s.budget[name]; ok {
		delete(s.budget, name)
		s.ramBytes -= e.size
	}
}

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
		RAMHits:          s.ramHits,
		DiskHits:         s.diskHits,
		Misses:           s.misses,
		Copied:           s.copied,
		CopyErrors:       s.copyErrors,
		RAMBytes:         s.ramBytes,
		CapBytes:         s.capBytes,
		Evictions:        s.evictions,
		EvictionsWaiting: s.evictionsWaiting,
		Pending:          s.pending,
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
