// Package ledger tracks the snapshot and weight files held in RAM and
// the page cache against a byte cap, evicting the least recently
// touched evictable holder first when the cap is exceeded.
//
// It generalizes the snaptier RAM cap (runtime/snaptier, card m7-2c)
// to two classes of file: snapshots (KindSnapshot, evicted to the
// disk tier first) and weights (KindWeight, evicted from the page
// cache last). Card m7-3b fixed the API, the bookkeeping and the test
// suite; card m7-3c implements the eviction pass.
package ledger

import (
	"sort"
	"sync"
	"time"
)

// Kind names the two classes of file the ledger tracks.
type Kind int

const (
	KindSnapshot Kind = iota // RAM snapshot file; evicted to the disk tier first
	KindWeight               // model file in the page cache; evicted last
)

// Holder is one file the ledger tracks.
type Holder struct {
	Name     string // snapshot name for snapshots; model file path for weights
	Kind     Kind
	Bytes    int64
	Touch    time.Time // last use; the pass evicts the least recently touched
	Resident bool      // weight: locked in the engine; never a victim
	Fallback bool      // a cheaper copy exists (snapshot on disk / weight file on disk)
}

// Evictors release the two classes of holder; each returns the bytes
// freed.
type Evictors struct {
	Snapshot func(name string) (int64, error) // remove the RAM file, keep the disk copy; bytes freed
	Weight   func(path string) (int64, error) // drop the file's page-cache pages; bytes freed
}

// Stats counts what the eviction passes have done.
type Stats struct {
	EvictedSnapshots int64
	EvictedWeights   int64
	EvictErrors      int64
	FreedBytes       int64
}

// Ledger tracks holders against a byte cap.
type Ledger struct {
	mu      sync.Mutex
	capB    int64 // the bound; 0 = no cap
	ev      Evictors
	holders map[string]Holder
	usage   int64 // running sum of the holders' bytes
	stats   Stats
}

// New returns an empty ledger with the given byte cap (0 = no cap) and
// the evictors the pass calls.
func New(capBytes int64, ev Evictors) *Ledger {
	return &Ledger{
		capB:    capBytes,
		ev:      ev,
		holders: make(map[string]Holder),
	}
}

// SetCap changes the cap in bytes (0 = no cap) and runs the pass, so a
// lower cap evicts at once.
func (l *Ledger) SetCap(bytes int64) {
	l.mu.Lock()
	l.capB = bytes
	l.pass()
	l.mu.Unlock()
}

// Put upserts h by Name (an empty Name is ignored) and runs the pass.
func (l *Ledger) Put(h Holder) {
	if h.Name == "" {
		return
	}
	l.mu.Lock()
	if old, ok := l.holders[h.Name]; ok {
		l.usage -= old.Bytes
	}
	l.holders[h.Name] = h
	l.usage += h.Bytes
	l.pass()
	l.mu.Unlock()
}

// Touch refreshes the LRU position of the named holder to now; unknown
// names are ignored.
func (l *Ledger) Touch(name string) {
	l.mu.Lock()
	if h, ok := l.holders[name]; ok {
		h.Touch = time.Now()
		l.holders[name] = h
	}
	l.mu.Unlock()
}

// Drop forgets the named holder, leaving it on its own (no evictor is
// called); unknown names are ignored.
func (l *Ledger) Drop(name string) {
	l.mu.Lock()
	if h, ok := l.holders[name]; ok {
		l.usage -= h.Bytes
		delete(l.holders, name)
	}
	l.mu.Unlock()
}

// Usage returns the tracked bytes.
func (l *Ledger) Usage() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.usage
}

// Cap returns the byte cap (0 = no cap).
func (l *Ledger) Cap() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.capB
}

// Holders returns a copy of the holders, sorted by name.
func (l *Ledger) Holders() []Holder {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Holder, 0, len(l.holders))
	for _, h := range l.holders {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Stats returns the eviction counters.
func (l *Ledger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// pass evicts until the usage is at or under the cap; it is a no-op
// when the cap is 0 or the usage already fits. A victim is a holder
// that is not Resident and has a Fallback copy, tried least recently
// touched first with KindSnapshot before KindWeight. A failed evictor
// counts in Stats.EvictErrors and its holder is skipped for the rest of
// the pass. Callers hold l.mu.
func (l *Ledger) pass() {
	if l.capB <= 0 || l.usage <= l.capB {
		return
	}
	var victims []Holder
	for _, h := range l.holders {
		if !h.Resident && h.Fallback {
			victims = append(victims, h)
		}
	}
	sort.Slice(victims, func(i, j int) bool {
		if victims[i].Kind != victims[j].Kind {
			return victims[i].Kind < victims[j].Kind
		}
		if !victims[i].Touch.Equal(victims[j].Touch) {
			return victims[i].Touch.Before(victims[j].Touch)
		}
		return victims[i].Name < victims[j].Name
	})
	for _, h := range victims {
		if l.usage <= l.capB {
			return
		}
		var evict func(string) (int64, error)
		if h.Kind == KindSnapshot {
			evict = l.ev.Snapshot
		} else {
			evict = l.ev.Weight
		}
		if evict == nil {
			continue
		}
		freed, err := evict(h.Name)
		if err != nil {
			l.stats.EvictErrors++
			continue // failed holder: skipped for the rest of the pass
		}
		if h.Kind == KindSnapshot {
			l.stats.EvictedSnapshots++
		} else {
			l.stats.EvictedWeights++
		}
		l.stats.FreedBytes += freed
		l.usage -= freed
		delete(l.holders, h.Name)
	}
}
