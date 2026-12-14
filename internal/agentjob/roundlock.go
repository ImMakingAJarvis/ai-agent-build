package agentjob

// roundlock.go — the durable per-job lock a round holds for its whole life.
//
// Why this exists (2026-12-13, the cloud lane running one job three times):
// the only thing that kept two runners off the same job was the job's status
// field. Claim refuses a job that is not ready, and the store lock makes that
// read-modify-write atomic — but a status field is a convention, and any code
// path that writes Ready (a recovery sweep that misjudges the claimer, a
// requeue, a !restart) puts the job back in the queue while its round is still
// running. On 2026-12-13 fix-deploy-74643f6-4711440-1 was picked four times by
// three parallel cloud workers and four opus rounds ran it at once — three of
// them overlapping for sixteen minutes, sharing one per-job worktree, one
// state.json and one transcript. The bill and the interference both came from
// that.
//
// So a round now also takes an OS-level lock on <job>/round.lock and keeps it
// until the round ends. flock is held by the kernel and dropped when the owning
// process dies, so there is no stale-lock case to recover from and no PID to
// misjudge: a live round excludes every other round, whatever its status says.
//
// This is a SECOND lock file, not the one Claim uses. <job>/lock stays the short
// read-modify-write lock that Claim, recordSessionID, the approval path and
// ClaimLoops all take; a round would hold that one for twenty minutes and
// deadlock every one of them. The two are taken in a fixed order — round.lock
// first, then lock — and nothing takes lock before round.lock, so there is no
// lock-order inversion.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// roundLockName is the per-job file the round lock lives on.
const roundLockName = "round.lock"

// RoundLock is a held round lock. Release lets another round claim the job;
// it is idempotent and safe to defer. The zero value is not usable.
type RoundLock struct {
	f *os.File
}

// Release drops the lock. Calling it twice, or on a RoundLock whose claim
// failed, is a no-op.
func (l *RoundLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	l.f.Close()
	l.f = nil
}

// Held reports whether another process holds this job's round lock: true when
// the lock cannot be taken without blocking. A probe that cannot open the file
// reports false — never refuse work on a probe error.
func (s *Store) roundLocked(id string) bool {
	f, err := os.OpenFile(filepath.Join(s.JobDir(id), roundLockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
}

// RoundLocked reports whether job id is in flight in another round right now.
// The queue UI and the pickers use it to tell "queued" from "somebody is on
// it", without disturbing the lock.
func (s *Store) RoundLocked(id string) bool { return s.roundLocked(id) }

// takeRoundLock takes <job>/round.lock exclusively without blocking. The lock
// belongs to the caller for as long as it keeps the returned RoundLock.
func (s *Store) takeRoundLock(id string) (*RoundLock, error) {
	if err := os.MkdirAll(s.JobDir(id), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.JobDir(id), roundLockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("job %s is in flight in another round", id)
		}
		return nil, err
	}
	return &RoundLock{f: f}, nil
}

// ClaimHeld is Claim plus the durable round lock: it returns the lock the
// caller must hold (and Release) for as long as the round runs. A job another
// round is already working is refused even when its status says ready — that
// is the whole point. On any error the returned lock is nil and nothing is
// held.
func (s *Store) ClaimHeld(id, round, driver string, worker int) (Job, *RoundLock, error) {
	rl, err := s.takeRoundLock(id)
	if err != nil {
		return Job{}, nil, err
	}
	j, err := s.Claim(id, round, driver, worker)
	if err != nil {
		rl.Release()
		return j, nil, err
	}
	return j, rl, nil
}

// yieldedSince reports whether a job parked itself waiting (Store.Yield
// stamps WaitingSince) at or after the round started at startedAt — the
// one legitimate way, besides the round's own restart signal, for a live
// round's job to read ready when the round ends. Unparseable times report
// false: an unexplained ready is settled, never re-run.
func yieldedSince(waitingSince, startedAt string) bool {
	w, err := time.Parse(time.RFC3339, waitingSince)
	if err != nil {
		return false
	}
	s, err := time.Parse(time.RFC3339, startedAt)
	if err != nil {
		return false
	}
	return !w.Before(s)
}

// selfRequeueName marks a requeue the round asked for itself: the model
// (or a hook it ran, both carrying JARVIS_JOB_ID) handed the job to another
// driver with `jarvis-jobs requeue <its own id>` and ends the round
// (scripts/brain-guard-hook.sh). The finish honours it — the job stays
// ready — where it settles any other mid-round reset.
const selfRequeueName = "self-requeue"

// MarkSelfRequeue records that job id's own round requeued it.
func (s *Store) MarkSelfRequeue(id string) error {
	return os.WriteFile(filepath.Join(s.JobDir(id), selfRequeueName), nil, 0o644)
}

// takeSelfRequeue reports and clears the self-requeue marker.
func (s *Store) takeSelfRequeue(id string) bool {
	return os.Remove(filepath.Join(s.JobDir(id), selfRequeueName)) == nil
}
