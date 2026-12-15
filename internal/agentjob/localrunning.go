// LocalRunning (card ELR-118, M4.5c): until M5 the loop runtime and
// agent-run share one engine slot (slot 0), so loopd must not schedule
// over a running local job.
package agentjob

import (
	"context"
	"time"
)

// LocalRunning reports whether a local job is live right now: a job with
// status claimed or running whose RanWith is "local" (started by
// agent-run on slot 0) and whose recorded PID is still alive — the same
// alive() rule Claim uses to recover dead claims, so a claimed/running
// local job whose PID is dead does not count.
//
// In the database modes a lease counts too (card
// agentjob-lease-reap-fence): a local job leased by another worker is
// live wherever it runs, and this process cannot see its PID. Someone
// else owning it is a reason to wait, not a reason to schedule over it.
func (s *Store) LocalRunning() bool {
	if s.localLeaseRunning() {
		return true
	}
	jobs, err := s.List()
	if err != nil {
		return false
	}
	for _, j := range jobs {
		if j.RanWith != "local" {
			continue
		}
		if j.Status != Claimed && j.Status != Running {
			continue
		}
		if alive(j.PID) {
			return true
		}
	}
	return false
}

// localLeaseRunning reports whether the database shows a local job
// claimed or running under a lease this process does not hold. It is a
// no-op in files mode (no leases there) and answers false on a probe
// failure — the PID walk below still gets its say, and a question that
// cannot be asked is not a reason to stop the slot.
func (s *Store) localLeaseRunning() bool {
	if !s.readsDB() {
		return false
	}
	pool, err := PoolFor(s)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var n int
	err = pool.QueryRow(ctx, `
		SELECT count(*) FROM jobs
		WHERE status IN ($1, $2)
		  AND spec->>'ran_with' = 'local'
		  AND lease_owner IS NOT NULL
		  AND lease_owner <> $3
		  AND (lease_until IS NULL
		       OR lease_until > now() - make_interval(secs => $4::double precision))`,
		Claimed, Running, WorkerID(), leaseRestartGrace.Seconds()).Scan(&n)
	if err != nil {
		s.logDBError("", "local-running-lease", err)
		return false
	}
	return n > 0
}
