// resolve.go — the owner's way out of a stuck job (the dashboard's
// /waiting page): put it back in the queue, park it or cancel it.
package agentjob

import (
	"errors"
	"fmt"
)

// Resolve actions.
const (
	ResolveRequeue = "requeue" // back to ready
	ResolvePark    = "park"    // held until requeued
	ResolveCancel  = "cancel"  // skipped, never runs
)

// ErrChanged means the job moved on since the owner saw it.
var ErrChanged = errors.New("agentjob: job changed, reload")

// Resolve applies action to a job that is not doing any work: ready,
// waiting, parked, or claimed by loopd without being ticked. from is the
// status the caller saw; the check and the write happen under the job's
// lock, so a job that started in between is left alone. A running job is
// never touched here (stop it from its job page).
func (s *Store) Resolve(id, action, from string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	var kind string
	switch action {
	case ResolveRequeue:
		kind = EventReleased
	case ResolvePark:
		kind = EventHeld
	case ResolveCancel:
		kind = ""
	default:
		return fmt.Errorf("agentjob: unknown action %q", action)
	}
	_, err := s.update(id, Event{Kind: kind}, func(j *Job) error {
		if j.Status != from {
			return ErrChanged
		}
		if !Resolvable(*j) {
			return fmt.Errorf("agentjob: job %s is %s, not something to resolve", id, j.Status)
		}
		switch action {
		case ResolveRequeue:
			j.State = State{Status: Ready}
		case ResolvePark:
			j.Status, j.Held, j.HeldReason = Parked, true, "parked from the Waiting page"
			j.PID, j.Pin, j.DepBlock = 0, 0, ""
		case ResolveCancel:
			j.Status, j.PID, j.Held, j.DepBlock = Skipped, 0, false, ""
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, err = s.SweepDeps()
	return err
}

// Resolvable reports whether Resolve may act on the job.
func Resolvable(j Job) bool {
	switch j.Status {
	case Ready, Waiting, Parked:
		return true
	case Claimed:
		return j.RanWith == DriverLoop
	}
	return false
}
