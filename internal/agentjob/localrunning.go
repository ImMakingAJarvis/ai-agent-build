// LocalRunning (card ELR-118, M4.5c): until M5 the loop runtime and
// agent-run share one engine slot (slot 0), so loopd must not schedule
// over a running local job.
package agentjob

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// LocalRunning reports whether a local job is live right now: a job with
// status claimed or running whose RanWith is "local" (started by
// agent-run on slot 0) and whose recorded PID is still alive — the same
// alive() rule Claim uses to recover dead claims, so a claimed/running
// local job whose PID is dead does not count.
//
// The db modes ask the lease instead (card pgq-14): loopd runs in a
// container where the host round's PID means nothing — the blind spot this
// fixes — so a local-driver job is live while its lease holds.
func (s *Store) LocalRunning() bool {
	if s.readsDB() {
		return s.localRunningDB()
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

// localRunningDB is the lease rule (card pgq-14): a local-driver job is
// live while its lease holds — claimed or running with lease_until in the
// future. A local claim with no lease (pre-switch) does not count, the
// same rule the reaper uses. A database failure answers false: loopd must
// not sit on the engine slot forever over a read it cannot make.
func (s *Store) localRunningDB() bool {
	pool, err := PoolFor(s)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbReadTimeout)
	defer cancel()
	var one int
	err = pool.QueryRow(ctx, `
		SELECT 1 FROM jobs
		WHERE state->>'ran_with' = 'local'
		  AND status IN ('claimed','running')
		  AND lease_until > now()
		LIMIT 1`).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	return err == nil
}
