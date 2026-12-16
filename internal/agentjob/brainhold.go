package agentjob

// brainhold.go — the brain-hold marker (docs/agent-lanes.md). A cloud job
// tagged needs-brain (a bench, gate or pilot that drives or measures the
// local model) must have the brain to itself. It takes the marker before
// it runs; while the marker is valid, the local lane (jarvis-jobs next
// -lane local) starts no driver-local round and the task-runner pauses
// its GPU location queue. Work already running is not interrupted: the
// needs-brain job waits for it to drain, and its marker is a reservation
// meanwhile, so a steady stream of short local jobs cannot starve it.

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BrainReserveTTL is how long a reservation (a hold whose job is still
// waiting to start) stays valid without being refreshed. The cloud lane
// refreshes it on every retry (every 30 s); a lane that stopped trying
// releases the brain after this long.
const BrainReserveTTL = 2 * time.Minute

// BrainHoldFile is the marker path: JARVIS_BRAIN_HOLD_FILE, else
// ~/.local/state/jarvis/brain-hold. Its content is the job id.
func BrainHoldFile() string {
	if p := os.Getenv("JARVIS_BRAIN_HOLD_FILE"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "jarvis", "brain-hold")
}

// BrainHolder returns the id of the job that holds the brain, or "". The
// marker counts while its job is claimed or running, or — as a
// reservation — while the job is still ready and the marker was written
// within BrainReserveTTL. Anything else (a finished job, a crash that
// left the file behind, a lane that gave up) is stale and holds nothing.
func (s *Store) BrainHolder(now time.Time) string {
	p := BrainHoldFile()
	if p == "" {
		return ""
	}
	fi, err := os.Stat(p)
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return ""
	}
	j, err := s.Get(id)
	if err != nil {
		return ""
	}
	switch j.Status {
	case Running, Claimed:
		return id
	case Ready:
		if now.Sub(fi.ModTime()) <= BrainReserveTTL {
			return id
		}
	}
	return ""
}

// offBrain lists the RanWith values of rounds that do not run on the
// brain. Everything else that is claimed or running counts as brain work:
// agent-run's local rounds, loopd's loop jobs, and the task-runner's
// cards, which record no RanWith at all.
var offBrain = map[string]bool{"haiku": true, "sonnet": true, "opus": true, "igpu": true, "photo": true}

// holdsBrain reports whether the job is occupying the brain right now:
// claimed or running, on a driver that uses it. A loop job is different:
// loopd marks it running only while it ticks, and claimed means it is
// waiting for its turn. A waiting job holds nothing, so it must not keep
// real work out of the local lane (15 idle review claims stopped
// agent-run for hours on 2026-12-16).
func holdsBrain(j Job) bool {
	if j.Status != Running && j.Status != Claimed {
		return false
	}
	if j.RanWith == DriverLoop {
		return j.Status == Running
	}
	return !offBrain[j.RanWith]
}

// BrainJobRunning returns the id of a claimed or running job that uses
// the brain (other than except), or "".
func (s *Store) BrainJobRunning(except string) string {
	jobs, err := s.List()
	if err != nil {
		return ""
	}
	for _, j := range jobs {
		if j.ID == except || !holdsBrain(j) {
			continue
		}
		return j.ID
	}
	return ""
}

// LocalRounds lists the claimed or running jobs that are brain rounds —
// the unit of parallelism the local lane counts (card lw-4). It is the
// same notion as BrainJobRunning: everything that is not off-brain, which
// covers agent-run's local rounds, the loop jobs loopd is ticking and the
// task-runner's cards (which record no driver at all).
func (s *Store) LocalRounds() ([]Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if !holdsBrain(j) {
			continue
		}
		out = append(out, j)
	}
	return out, nil
}

// StaleLeases lists the jobs whose brain-slot lease outlived its owner
// (card lw-4): claimed or running, a lease recorded, and the owner process
// gone — the same dead-owner rule claims follow. The dispatcher releases
// those leases before it hands work out, so a crashed round does not keep
// a build slot for the rest of the boot.
func (s *Store) StaleLeases() ([]Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if j.BrainLease == "" || (j.Status != Running && j.Status != Claimed) {
			continue
		}
		if s.claimDead(j) {
			out = append(out, j)
		}
	}
	return out, nil
}

// ClearBrainLease drops a job's lease record without touching anything
// else of its state (card lw-4). Used when the lease is released: the job
// goes back to ready or stays finished, and the slot is free again.
func (s *Store) ClearBrainLease(id string) error {
	_, err := s.update(id, Event{Kind: EventReleased}, func(j *Job) error {
		if j.BrainLease == "" {
			return ErrNoChange
		}
		j.BrainLease = ""
		j.Slot = nil
		return nil
	})
	return err
}

// RecordBrainLease puts a round's slot lease on its state (card lw-4):
// the lease id, the engine slot it drew, and how many local rounds were
// already running when the round started.
func (s *Store) RecordBrainLease(id, leaseID string, slot *int, atStart int) error {
	_, err := s.update(id, Event{Kind: EventDispatched, Detail: map[string]any{
		"lease": leaseID, "rounds_at_start": atStart,
	}}, func(j *Job) error {
		j.BrainLease = leaseID
		j.Slot = slot
		j.RoundsAtStart = atStart
		return nil
	})
	return err
}

// TakeBrainHold writes the marker for id (refreshing a reservation) and
// reports whether brain work is still running. busy == "" means the
// brain is free and the caller may run; release then removes the marker
// once the round ends, only while it still names id. busy != "" means
// the marker stays as a reservation — no new brain work starts — and the
// caller retries later; release is a no-op then.
func (s *Store) TakeBrainHold(id string) (release func(), busy string, err error) {
	noop := func() {}
	p := BrainHoldFile()
	if p == "" {
		return noop, "", nil
	}
	if h := s.BrainHolder(time.Now()); h != "" && h != id {
		return noop, h, nil // another needs-brain job holds or reserved it
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return noop, "", err
	}
	if err := os.WriteFile(p, []byte(id+"\n"), 0o644); err != nil {
		return noop, "", err
	}
	if b := s.BrainJobRunning(id); b != "" {
		return noop, b, nil
	}
	return func() {
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) == id {
			_ = os.Remove(p)
		}
	}, "", nil
}
