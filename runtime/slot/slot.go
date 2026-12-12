// Package slot decides which engine slot a job runs in, and when a job's
// KV cache is saved to a snapshot or restored from one (ELR-1, M2.3,
// cards ELR-21/ELR-22).
//
// The Manager keeps, under one mutex, one record per configured slot:
// the job currently RUNNING a tick in it (holder, "" if none), the job
// whose KV cache is still in it (warm, "" if none), the tokens that
// cache holds, and a lastReleased counter that increases on every
// Release. The rules the tests pin:
//
//   - A job that has a warm slot still holding its KV cache gets it back
//     with Warm true (no save, no restore, no engine calls at all).
//   - A job with no warm slot takes a cold free slot when one exists
//     (lowest number first).
//   - When every slot is warm for other jobs, the manager evicts the
//     least recently released one; a job whose cache holds at least
//     SnapshotMinTokens is saved to a snapshot named "<jobID>.bin" (with
//     the engine's current fingerprint) before its slot is taken.
//   - A job that acquires a slot and has a snapshot whose fingerprint
//     matches the engine's current model gets it restored, with
//     Restored true; a mismatched snapshot is dropped, not restored.
//   - With no free slot and nothing evictable, Acquire returns
//     ErrNoSlot.
//
// The engine and jobs calls run while holding the mutex: ticks are long
// and acquires are rare, so the simple-and-correct order wins.
package slot

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// Config names the slots this manager may use, the smallest KV cache
// worth saving, and the hook for a saved snapshot: a job released with
// fewer tokens than SnapshotMinTokens is evicted without a snapshot,
// because re-prefilling it is cheaper than saving and restoring it.
type Config struct {
	Slots             []int
	SnapshotMinTokens int
	// OnSave, when set, is called after each successful SaveSlot (the
	// loop wires it to loopd_snapshot_saves_total).
	OnSave func()
	// Tiers, when set, is the snapshot tier store the manager consults
	// before it restores and tells it after it saves (ELR-1, M7.1);
	// nil means no tiers, and the behaviour is exactly as without this
	// field (card m7-1f).
	Tiers Tiers
}

// Tiers is the snapshot tier store the slot manager consults (ELR-1,
// M7.1). The slot package does not import the store (runtime/snaptier);
// it declares the two small calls it needs, and a manager built without
// Tiers behaves exactly as before the hook existed (card m7-1f).
type Tiers interface {
	// Written is called after each successful SaveSlot of name.
	Written(name string)
	// Ensure makes name available to the engine before RestoreSlot; an
	// error satisfying errors.Is(err, fs.ErrNotExist) means no tier has
	// it.
	Ensure(name string) error
}

// JobState is what the job store records about a job's slot history:
// whether it is running now, the tokens its KV cache holds, and the
// snapshot it can be restored from ("" if none) with the fingerprint of
// the model that wrote it.
type JobState struct {
	ID                  string
	Running             bool
	Tokens              int
	Snapshot            string
	SnapshotFingerprint string
}

// Jobs is the job store the slot manager reads and writes.
type Jobs interface {
	// Get returns the job's recorded state.
	Get(id string) (JobState, error)
	// SetSnapshot records the snapshot file, the fingerprint of the
	// model that wrote it, and the tokens it holds.
	SetSnapshot(id, file, fingerprint string, tokens int) error
	// SetWarmSlot records the slot the job's KV cache is currently warm
	// in; a nil pointer clears it.
	SetWarmSlot(id string, slot *int) error
}

// Lease is a job's hold on a slot for one run.
type Lease struct {
	JobID    string
	Slot     int
	Warm     bool // the slot already held the job's KV cache
	Restored bool // the slot was refilled from the job's snapshot
}

// ErrNoSlot is returned by Acquire when every slot the manager may use
// is held by a running job and none can be evicted.
var ErrNoSlot = errors.New("slot: none free")

// ChatOwner is the owner name every chat lease carries; the slot
// manager never calls Jobs for it (a chat request is not a store job:
// it has no snapshot and no state).
const ChatOwner = "chat"

// slotRecord is the manager's bookkeeping for one engine slot.
type slotRecord struct {
	num          int
	holder       string // job RUNNING a tick in the slot, "" if none
	warm         string // job whose KV cache is in the slot, "" if none
	tokens       int    // tokens the warm cache holds
	lastReleased int    // release counter value of the last Release
}

// Manager assigns jobs to slots.
type Manager struct {
	mu       sync.Mutex
	cfg      Config
	eng      engine.Engine
	jobs     Jobs
	slots    []*slotRecord
	releases int // increases on every Release
}

// New returns a Manager for cfg's slots, backed by eng and jobs.
func New(cfg Config, eng engine.Engine, jobs Jobs) *Manager {
	m := &Manager{cfg: cfg, eng: eng, jobs: jobs}
	m.slots = make([]*slotRecord, len(cfg.Slots))
	for i, n := range cfg.Slots {
		m.slots[i] = &slotRecord{num: n}
	}
	return m
}

// Acquire assigns a slot to jobID, restoring its snapshot when one is
// saved and its fingerprint matches the engine's current model.
func (m *Manager) Acquire(ctx context.Context, jobID string) (Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var (
		s       *slotRecord
		lease   Lease
		evicted bool
	)

	// 1. The job's own warm slot, still free: it already holds the job's
	// KV cache, so the lease is warm and costs no engine calls.
	for _, st := range m.slots {
		if st.holder == "" && st.warm == jobID {
			s = st
			lease = Lease{JobID: jobID, Slot: st.num, Warm: true}
			break
		}
	}

	// 2. Else a cold slot, lowest number first.
	if s == nil {
		for _, st := range m.slots {
			if st.holder == "" && st.warm == "" {
				s = st
				break
			}
		}
	}

	// 3. Else evict the least recently released free slot.
	if s == nil {
		for _, st := range m.slots {
			if st.holder != "" {
				continue
			}
			if s == nil || st.lastReleased < s.lastReleased {
				s = st
			}
		}
		if s == nil {
			return Lease{}, ErrNoSlot
		}
		evicted = true
		if err := m.evictSlot(ctx, s); err != nil {
			return Lease{}, err
		}
	}

	if !lease.Warm {
		// A slot taken in step 2 or 3 is a cold lease; its Restored
		// flag is set below when the job's snapshot comes back.
		lease = Lease{JobID: jobID, Slot: s.num}
	}
	if !lease.Warm {
		// A job the store has not recorded yet (a fresh job) has no
		// snapshot: a Get failure is the empty state, not a failure.
		js, err := m.jobs.Get(jobID)
		if err != nil {
			js = JobState{}
		}
		if js.Snapshot != "" && !m.eng.Caps().SlotSave {
			// The engine cannot restore snapshots (Caps().SlotSave
			// false — the OpenAI-compatible vllm client): a reference
			// left by a llama.cpp run is dropped, whatever the slot
			// still holds is erased, and the tick re-prefills — the
			// degradation the engine contract promises when SlotSave
			// is false.
			if err := m.jobs.SetSnapshot(jobID, "", "", 0); err != nil {
				return Lease{}, err
			}
			if err := m.eng.EraseSlot(ctx, s.num); err != nil {
				return Lease{}, err
			}
		} else if js.Snapshot != "" {
			info, err := m.eng.Info(ctx)
			if err != nil {
				return Lease{}, err
			}
			if js.SnapshotFingerprint == info.Fingerprint() {
				if m.cfg.Tiers != nil {
					// Ask the tier store to make the snapshot available
					// before the engine restores it (card m7-1g).
					if err := m.cfg.Tiers.Ensure(js.Snapshot); err != nil {
						if !errors.Is(err, fs.ErrNotExist) {
							return Lease{}, err
						}
						// No tier has the snapshot: clear the reference
						// and drop whatever the slot still holds, and
						// continue without Restored — the tick re-reads
						// the prompt and prefills fresh.
						if err := m.jobs.SetSnapshot(jobID, "", "", 0); err != nil {
							return Lease{}, err
						}
						if err := m.eng.EraseSlot(ctx, s.num); err != nil {
							return Lease{}, err
						}
					} else {
						if err := m.eng.RestoreSlot(ctx, s.num, js.Snapshot); err != nil {
							return Lease{}, err
						}
						lease.Restored = true
					}
				} else {
					if err := m.eng.RestoreSlot(ctx, s.num, js.Snapshot); err != nil {
						return Lease{}, err
					}
					lease.Restored = true
				}
			} else {
				// Stale: the tick will re-read the prompt, so drop the
				// snapshot from the store.
				if err := m.jobs.SetSnapshot(jobID, "", "", 0); err != nil {
					return Lease{}, err
				}
			}
		} else if evicted {
			// The evicted cache was too small to save, so the slot still
			// holds it: drop it before the new job's tick.
			if err := m.eng.EraseSlot(ctx, s.num); err != nil {
				return Lease{}, err
			}
		}
	}

	// Record the warm slot before taking the holder, so a jobs error
	// leaves the slot with holder == "".
	num := s.num
	if err := m.jobs.SetWarmSlot(jobID, &num); err != nil {
		return Lease{}, err
	}
	s.holder = jobID
	s.warm = jobID
	return lease, nil
}

// AcquireChat borrows a slot for a chat request, which is not a store
// job: its lease carries ChatOwner, its KV cache may stay warm in the
// slot so the next turn of the conversation reuses the prefix, and the
// manager never calls the Jobs store for it (no snapshot, no state).
// The pick order the tests pin: among slots with no holder, a slot
// warm for ChatOwner first (the conversation reuses its own cache,
// warm, with no engine calls at all), then the prefer slot when it is
// cold, then any cold slot (lowest number first), and only then the
// free slot with the smallest lastReleased, whose warm owner is
// evicted as Acquire's step 3 evicts it except that a ChatOwner cache
// is neither saved nor recorded. A prefer slot that is not in
// Config.Slots is ignored; with no free slot the result is ErrNoSlot.
func (m *Manager) AcquireChat(ctx context.Context, prefer int) (Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var (
		s    *slotRecord
		warm bool
	)

	// 1. The chat's own warm slot, still free: it already holds the
	// conversation's KV cache, so the lease is warm and costs no
	// engine calls.
	for _, st := range m.slots {
		if st.holder == "" && st.warm == ChatOwner {
			s = st
			warm = true
			break
		}
	}

	// 2. Else the prefer slot, when it is cold.
	if s == nil {
		for _, st := range m.slots {
			if st.num == prefer && st.holder == "" && st.warm == "" {
				s = st
				break
			}
		}
	}

	// 3. Else any cold slot, lowest number first.
	if s == nil {
		for _, st := range m.slots {
			if st.holder == "" && st.warm == "" {
				s = st
				break
			}
		}
	}

	// 4. Else evict the least recently released free slot, as
	// Acquire's step 3 does: a ChatOwner cache is neither saved to a
	// snapshot nor recorded in the jobs store.
	if s == nil {
		for _, st := range m.slots {
			if st.holder != "" {
				continue
			}
			if s == nil || st.lastReleased < s.lastReleased {
				s = st
			}
		}
		if s == nil {
			return Lease{}, ErrNoSlot
		}
		if err := m.evictSlot(ctx, s); err != nil {
			return Lease{}, err
		}
	}

	// The manager's record is the only record of the chat's warm slot:
	// the lease is never saved, restored or recorded in the Jobs store.
	s.holder = ChatOwner
	s.warm = ChatOwner
	return Lease{JobID: ChatOwner, Slot: s.num, Warm: warm}, nil
}

// evictSlot is the eviction Acquire's step 3, AcquireChat's step 4 and
// EraseWarm share, applied to a free slot that is warm for s.warm (the
// caller holds m.mu and s.warm is not ""): when a job's cache holds at
// least SnapshotMinTokens and the engine can save slots
// (Caps().SlotSave), it is saved to a snapshot named "<job>.bin" with
// the engine's current fingerprint and recorded in the jobs store — an
// engine without slot save (the OpenAI-compatible vllm client) has no
// snapshot to write, and the next Acquire simply re-prefills; the job's warm slot is cleared in the store either
// way, and the slot's record drops the warm job. A ChatOwner cache is
// neither saved nor recorded — a chat request is not a store job — and
// the record is only cleared: when the next owner is not ChatOwner the
// engine's cache is dropped through EraseSlot, as Acquire already does
// for a too-small cache (card m5-5c). An engine or jobs error is
// returned before the record is dropped, so the slot keeps its warm
// job.
func (m *Manager) evictSlot(ctx context.Context, s *slotRecord) error {
	w := s.warm
	if w != ChatOwner {
		if s.tokens >= m.cfg.SnapshotMinTokens && m.eng.Caps().SlotSave {
			info, err := m.eng.Info(ctx)
			if err != nil {
				return err
			}
			if _, err := m.eng.SaveSlot(ctx, s.num, w+".bin"); err != nil {
				return err
			}
			if m.cfg.OnSave != nil {
				m.cfg.OnSave()
			}
			if err := m.jobs.SetSnapshot(w, w+".bin", info.Fingerprint(), s.tokens); err != nil {
				return err
			}
			if m.cfg.Tiers != nil {
				m.cfg.Tiers.Written(w + ".bin")
			}
		}
		if err := m.jobs.SetWarmSlot(w, nil); err != nil {
			return err
		}
	}
	s.warm = ""
	return nil
}

// Release returns a slot to the pool, reporting the tokens the job's KV
// cache holds when the lease ends. The job stays warm in the slot.
func (m *Manager) Release(l Lease, tokens int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, st := range m.slots {
		if st.num != l.Slot {
			continue
		}
		st.holder = ""
		st.tokens = tokens
		m.releases++
		st.lastReleased = m.releases
		return
	}
}

// Forget drops the manager's record of jobID's warm slot, in every slot
// that is not running a tick: the slot is no longer offered to the job,
// and its next eviction treats the cache as any other's.
func (m *Manager) Forget(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, st := range m.slots {
		if st.holder == "" && st.warm == jobID {
			st.warm = ""
		}
	}
}

// Warm maps each slot the manager holds to the jobID whose KV cache is
// warm in it.
func (m *Manager) Warm() map[int]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int]string, len(m.slots))
	for _, st := range m.slots {
		if st.warm != "" {
			out[st.num] = st.warm
		}
	}
	return out
}

// Resident describes one configured slot for the caller of sched.Budget
// (ELR-1, M5.5): the job whose KV cache the slot holds (Job "" = the
// slot is cold), the tokens that cache holds from the last Release
// (0 for a cold slot), whether the slot is running a tick (holder !=
// ""), and the slot's lastReleased counter (0 if it was never released).
type Resident struct {
	Slot     int
	Job      string
	Tokens   int
	Running  bool
	LastUsed int64
}

// ErrSlotBusy is returned by EraseWarm when the slot is running a tick.
var ErrSlotBusy = errors.New("slot: busy")

// Resident reports what each slot's KV cache holds: one entry per
// configured slot, ordered by Slot, copied under the mutex (card
// m5-4f).
func (m *Manager) Resident() []Resident {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Resident, 0, len(m.slots))
	for _, st := range m.slots {
		out = append(out, Resident{
			Slot:     st.num,
			Job:      st.warm,
			Tokens:   st.tokens,
			Running:  st.holder != "",
			LastUsed: int64(st.lastReleased),
		})
	}
	return out
}

// EraseWarm drops the KV cache of an idle warm slot: when it holds at
// least SnapshotMinTokens it is first saved to a snapshot named
// "<jobID>.bin" and recorded in the jobs store, the job's warm slot is
// cleared, and the engine's slot is erased (the same eviction as
// Acquire's step 3). A slot running a tick returns ErrSlotBusy with
// nothing changed; a cold slot needs no engine call and returns nil;
// a slot the manager does not configure is an error (card m5-4f).
func (m *Manager) EraseWarm(ctx context.Context, slot int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var s *slotRecord
	for _, st := range m.slots {
		if st.num == slot {
			s = st
			break
		}
	}
	if s == nil {
		return fmt.Errorf("slot: %d is not configured", slot)
	}
	if s.holder != "" {
		return ErrSlotBusy
	}
	if s.warm == "" {
		return nil
	}
	if err := m.evictSlot(ctx, s); err != nil {
		return err
	}
	if err := m.eng.EraseSlot(ctx, s.num); err != nil {
		return err
	}
	// The slot is cold now: it holds no cache and no tokens, but its
	// lastReleased counter is kept, so its eviction order is unchanged.
	s.tokens = 0
	return nil
}
