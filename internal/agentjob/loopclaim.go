// ClaimLoop and the dead-claimer rule (card ELR-111, M4.4a).
package agentjob

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// DriverLoop is the RanWith of a job claimed by the event-loop runtime
// (loopd). loopd runs in a container whose PID numbers mean nothing on
// the host, so a loop claim records PID 0 on purpose and is judged dead
// by the runtime lock, never by a PID.
const DriverLoop = "loop"

// ClaimLoop marks a ready job as claimed by the loop runtime. The claim
// goes through the write seam (card pgq-8): update holds the same flock on
// the job's lock file as Claim, so two ClaimLoops — or a Claim and a
// ClaimLoop — can never take the same job: the loser reads the winner's
// Claimed state under the lock and is refused. The `claimed` event names
// the loop runtime as the worker. The recorded PID is 0 on purpose: loopd
// runs in a container whose PID numbers mean nothing on the host, so the
// claim is judged dead by the runtime lock (claimDead), never by a PID.
//
// The db modes route to claimDB (card pgq-14): the same transaction, the
// same refusal when the job is not ready — plus the lease, which is what
// makes the claim recoverable at all from a container whose PID namespace
// the host cannot see.
func (s *Store) ClaimLoop(id, round string) (Job, error) {
	if s.readsDB() {
		return s.claimDB(id, round, DriverLoop, 0, 0, "", "loop", true)
	}
	j, err := s.update(id, Event{Kind: EventClaimed, Detail: map[string]any{
		"worker": Actor(),
	}}, func(j *Job) error {
		if j.Status != Ready {
			return fmt.Errorf("job %s is %s, not ready", id, j.Status)
		}
		j.State = State{Status: Claimed, RanWith: DriverLoop, Round: round, PID: 0,
			ClaimedAt: time.Now().UTC().Format(time.RFC3339)}
		return nil
	})
	if err != nil {
		return j, err
	}
	// Round-robin clock (plan pq-2): record the group's last claim time.
	// A failure is not fatal — the claim stands, the group's turn simply
	// stays where it was.
	_ = s.markServed(j, time.Now().UTC())
	return j, nil
}

// claimDead is the dead-claimer rule (M4.4a): has the owner of a
// claimed or running job gone, so its claim may be taken over? A loop
// claim (RanWith == DriverLoop) is dead when nobody holds
// <store>/loop.lock — the same file runtime/lock.Acquire takes and
// loopd holds for its whole life; the kernel releases the flock when
// loopd dies. alive(PID) is not consulted for these jobs: the loop's
// PID is 0 on purpose. Every other job keeps the PID rule unchanged.
func (s *Store) claimDead(j Job) bool {
	if j.RanWith == DriverLoop {
		return !s.loopLockHeld()
	}
	return !alive(j.PID)
}

// loopLockHeld probes <store>/loop.lock with a non-blocking exclusive
// flock: true while someone (loopd) holds the runtime lock. A probe
// that cannot open the file counts as held: never take over a claim on
// an error.
func (s *Store) loopLockHeld() bool {
	f, err := os.OpenFile(filepath.Join(s.dir, "loop.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return true
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		// EWOULDBLOCK: someone holds it. Any other error: assume held —
		// never take over a claim on a probe failure.
		return true
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
