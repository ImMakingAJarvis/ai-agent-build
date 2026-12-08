package ledger

import (
	"errors"
	"testing"
	"time"
)

// The suite pins the behaviour of the ledger (card m7-3b, tests
// first). Every test is skipped until card m7-3c implements the
// eviction pass and removes the t.Skip lines.

func TestEvictSnapshotsBeforeWeights(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var snapEvicted, weightEvicted int
	l := New(100, Evictors{
		Snapshot: func(name string) (int64, error) { snapEvicted++; return 60, nil },
		Weight:   func(path string) (int64, error) { weightEvicted++; return 60, nil },
	})
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 60, Touch: t0, Fallback: true})
	l.Put(Holder{Name: "/w/model.gguf", Kind: KindWeight, Bytes: 60, Touch: t0.Add(time.Hour), Fallback: true})
	if l.Usage() != 120 {
		t.Fatalf("Usage = %d, want 120", l.Usage())
	}
	if snapEvicted != 1 {
		t.Errorf("snapshot evictor calls = %d, want 1", snapEvicted)
	}
	if weightEvicted != 0 {
		t.Errorf("weight evictor calls = %d, want 0 (snapshot evicted first)", weightEvicted)
	}
	if l.Usage() != 60 {
		t.Errorf("Usage after the pass = %d, want 60", l.Usage())
	}
	for _, h := range l.Holders() {
		if h.Kind == KindSnapshot {
			t.Errorf("snapshot %q still held after the pass", h.Name)
		}
	}
}

func TestWeightsEvictedAfterSnapshots(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var weightEvicted int
	l := New(100, Evictors{
		Weight: func(path string) (int64, error) { weightEvicted++; return 150, nil },
	})
	l.Put(Holder{Name: "/w/model.gguf", Kind: KindWeight, Bytes: 150, Touch: t0, Fallback: true})
	if weightEvicted != 1 {
		t.Errorf("weight evictor calls = %d, want 1 (no snapshot left)", weightEvicted)
	}
	if l.Usage() != 0 {
		t.Errorf("Usage after the pass = %d, want 0", l.Usage())
	}
}

func TestResidentNeverEvicted(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var weightEvicted int
	l := New(100, Evictors{
		Weight: func(path string) (int64, error) { weightEvicted++; return 150, nil },
	})
	l.Put(Holder{Name: "/w/model.gguf", Kind: KindWeight, Bytes: 150, Touch: t0, Resident: true, Fallback: true})
	if weightEvicted != 0 {
		t.Errorf("weight evictor calls = %d, want 0 (Resident is never a victim)", weightEvicted)
	}
	if l.Usage() != 150 {
		t.Errorf("Usage = %d, want 150 (stays over the cap)", l.Usage())
	}
}

func TestNoFallbackNeverEvicted(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var snapEvicted, weightEvicted int
	l := New(100, Evictors{
		Snapshot: func(name string) (int64, error) { snapEvicted++; return 150, nil },
		Weight:   func(path string) (int64, error) { weightEvicted++; return 150, nil },
	})
	l.Put(Holder{Name: "/w/model.gguf", Kind: KindWeight, Bytes: 150, Touch: t0}) // no Fallback
	if snapEvicted != 0 || weightEvicted != 0 {
		t.Errorf("evictor calls = %d snapshot, %d weight; want 0, 0 (no fallback, no candidate)", snapEvicted, weightEvicted)
	}
	if l.Usage() != 150 {
		t.Errorf("Usage = %d, want 150 (the pass stops over the cap)", l.Usage())
	}
	if st := l.Stats(); st.EvictedWeights != 0 || st.EvictErrors != 0 {
		t.Errorf("Stats = %+v, want no evictions and no errors", st)
	}
}

func TestEvictErrorSkipsHolder(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var evicted []string
	l := New(100, Evictors{
		Snapshot: func(name string) (int64, error) {
			if name == "snap-bad" {
				return 0, errors.New("disk full")
			}
			evicted = append(evicted, name)
			return 60, nil
		},
	})
	l.Put(Holder{Name: "snap-bad", Kind: KindSnapshot, Bytes: 60, Touch: t0, Fallback: true})
	l.Put(Holder{Name: "snap-good", Kind: KindSnapshot, Bytes: 60, Touch: t0.Add(time.Hour), Fallback: true})
	st := l.Stats()
	if st.EvictErrors != 1 {
		t.Errorf("EvictErrors = %d, want 1", st.EvictErrors)
	}
	if st.EvictedSnapshots != 1 {
		t.Errorf("EvictedSnapshots = %d, want 1", st.EvictedSnapshots)
	}
	if len(evicted) != 1 || evicted[0] != "snap-good" {
		t.Errorf("evicted = %v, want [snap-good] (the failed holder is skipped, the healthy one still evicted)", evicted)
	}
	if l.Usage() != 60 {
		t.Errorf("Usage = %d, want 60 (snap-bad stays)", l.Usage())
	}
}

func TestSetCapTriggersPass(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var snapEvicted int
	l := New(1000, Evictors{
		Snapshot: func(name string) (int64, error) { snapEvicted++; return 500, nil },
	})
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 500, Touch: t0, Fallback: true})
	if snapEvicted != 0 {
		t.Fatalf("evicted before SetCap")
	}
	l.SetCap(100)
	if snapEvicted != 1 {
		t.Errorf("snapshot evictor calls = %d, want 1 (lowering the cap evicts at once)", snapEvicted)
	}
	if l.Usage() != 0 {
		t.Errorf("Usage = %d, want 0", l.Usage())
	}
	if l.Cap() != 100 {
		t.Errorf("Cap = %d, want 100", l.Cap())
	}
}

func TestPutUpsertUsage(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	l := New(0, Evictors{})
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 100, Touch: t0})
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 100, Touch: t0.Add(time.Hour)})
	if l.Usage() != 100 {
		t.Errorf("Usage = %d, want 100 (upsert counts once)", l.Usage())
	}
	if got := len(l.Holders()); got != 1 {
		t.Errorf("Holders = %d entries, want 1", got)
	}
}

func TestTouchRefreshesLRU(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var evicted []string
	l := New(1000, Evictors{
		Snapshot: func(name string) (int64, error) {
			evicted = append(evicted, name)
			return 60, nil
		},
	})
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 60, Touch: t0, Fallback: true})
	l.Put(Holder{Name: "snap-b", Kind: KindSnapshot, Bytes: 60, Touch: t0.Add(time.Hour), Fallback: true})
	l.Touch("snap-a") // snap-a is now the most recently touched
	l.SetCap(100)     // usage 120 > 100: the pass evicts the LRU, snap-b
	if len(evicted) != 1 || evicted[0] != "snap-b" {
		t.Errorf("evicted = %v, want [snap-b] (the touched holder survives)", evicted)
	}
	l.Touch("no-such-holder") // unknown names are ignored
	if len(l.Holders()) != 1 {
		t.Errorf("Holders = %d entries, want 1", len(l.Holders()))
	}
}

func TestDropAndHoldersSorted(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	l := New(0, Evictors{})
	l.Put(Holder{Name: "charlie", Kind: KindSnapshot, Bytes: 10, Touch: t0})
	l.Put(Holder{Name: "alpha", Kind: KindSnapshot, Bytes: 10, Touch: t0})
	l.Put(Holder{Name: "bravo", Kind: KindWeight, Bytes: 10, Touch: t0})
	h := l.Holders()
	if len(h) != 3 {
		t.Fatalf("Holders = %d entries, want 3", len(h))
	}
	if h[0].Name != "alpha" || h[1].Name != "bravo" || h[2].Name != "charlie" {
		t.Fatalf("Holders not sorted by name: %q, %q, %q", h[0].Name, h[1].Name, h[2].Name)
	}
	h[0].Name = "mutated"
	if got := l.Holders()[0].Name; got != "alpha" {
		t.Errorf("mutating the copy changed the ledger: %q, want alpha", got)
	}
	l.Drop("bravo")
	h = l.Holders()
	if len(h) != 2 || h[0].Name != "alpha" || h[1].Name != "charlie" {
		t.Errorf("after Drop: %v, want alpha and charlie", h)
	}
	if l.Usage() != 20 {
		t.Errorf("Usage after Drop = %d, want 20", l.Usage())
	}
	l.Drop("unknown") // unknown names are ignored
	if got := len(l.Holders()); got != 2 {
		t.Errorf("Holders after unknown Drop = %d, want 2", got)
	}
}

func TestCapZeroNeverEvicts(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	t0 := time.Now()
	var snapEvicted, weightEvicted int
	l := New(0, Evictors{
		Snapshot: func(name string) (int64, error) { snapEvicted++; return 100, nil },
		Weight:   func(path string) (int64, error) { weightEvicted++; return 100, nil },
	})
	l.Put(Holder{Name: "snap-a", Kind: KindSnapshot, Bytes: 100, Touch: t0, Fallback: true})
	l.Put(Holder{Name: "/w/model.gguf", Kind: KindWeight, Bytes: 100, Touch: t0, Fallback: true})
	if l.Usage() != 200 {
		t.Errorf("Usage = %d, want 200", l.Usage())
	}
	if snapEvicted != 0 || weightEvicted != 0 {
		t.Errorf("evictor calls = %d snapshot, %d weight; want 0, 0 (no cap)", snapEvicted, weightEvicted)
	}
}

func TestPutIgnoresEmptyName(t *testing.T) {
	t.Skip("enabled by card m7-3c")
	l := New(0, Evictors{})
	l.Put(Holder{Kind: KindSnapshot, Bytes: 100, Touch: time.Now()})
	if l.Usage() != 0 {
		t.Errorf("Usage = %d, want 0 (empty Name ignored)", l.Usage())
	}
	if got := len(l.Holders()); got != 0 {
		t.Errorf("Holders = %d entries, want 0", got)
	}
}
