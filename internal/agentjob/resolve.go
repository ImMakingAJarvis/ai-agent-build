// resolve.go — the owner's way out of a stuck job (the dashboard's
// /waiting page): put it back in the queue, park it, kill it, revive it, or queue a job
// that works out what is wrong with it.
package agentjob

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Resolve actions.
const (
	ResolveRequeue = "requeue" // back to ready
	ResolvePark    = "park"    // held until requeued
	ResolveCancel  = "cancel"  // killed: skipped, does not run
	ResolveRevive  = "revive"  // a killed or failed job back to ready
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
	case ResolveRevive:
		kind = EventReleased
	default:
		return fmt.Errorf("agentjob: unknown action %q", action)
	}
	_, err := s.update(id, Event{Kind: kind}, func(j *Job) error {
		if j.Status != from {
			return ErrChanged
		}
		ok := Resolvable(*j)
		if action == ResolveRevive {
			ok = Revivable(*j)
		}
		if !ok {
			return fmt.Errorf("agentjob: job %s is %s, not something to resolve", id, j.Status)
		}
		switch action {
		case ResolveRequeue, ResolveRevive:
			j.State = State{Status: Ready}
			j.Held, j.HeldReason, j.DepBlock = false, "", ""
		case ResolvePark:
			j.Status, j.Held, j.HeldReason = Parked, true, "parked from the Waiting page"
			j.PID, j.Pin, j.DepBlock = 0, 0, ""
		case ResolveCancel:
			j.Status, j.PID, j.Held, j.DepBlock = Skipped, 0, false, ""
			j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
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

// Revivable reports whether a finished job can be brought back.
func Revivable(j Job) bool { return j.Status == Skipped || j.Status == Failed }

const unstickPrefix = "unstick-"

// Investigate queues a job that works out why id is stuck and fixes what
// it safely can. One at a time per job.
func (s *Store) Investigate(id string) (string, error) {
	j, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(id, unstickPrefix) {
		return "", fmt.Errorf("agentjob: %s is itself an investigation", id)
	}
	jobs, err := s.List()
	if err != nil {
		return "", err
	}
	prefix := unstickPrefix + id + "-"
	for _, o := range jobs {
		if strings.HasPrefix(o.ID, prefix) {
			switch o.Status {
			case Done, Failed, Skipped:
			default:
				return "", fmt.Errorf("agentjob: already being looked at by %s", o.ID)
			}
		}
	}
	helper := fmt.Sprintf("%s%d", prefix, time.Now().Unix())
	_, err = s.Ingest(Spec{
		ID: helper, Title: "Unstick: " + j.Title, Class: ClassFix, Driver: "local", Owner: j.Owner,
		Instructions: fmt.Sprintf(`The owner asked you to work out why job %[1]s is stuck and to resolve it.

Status: %[2]s. Error: %[3]q. Waiting on: %[4]v. Note: %[5]q. Parked because: %[6]q.
Its files are in %[7]s (job.json, state.json, messages and logs).

Find the cause from those files and the service logs, and fix what you
safely can: a bad input, a missing result, a step that can be redone.
Do not merge, deploy, delete data or restart services. If only the owner
can decide, ask with jarvis-jobs ask. Finish with a short plain report:
the cause, what you changed, and whether job %[1]s should be requeued,
revived or killed.`, id, j.Status, j.Error, j.WaitOn, j.WaitNote, j.HeldReason+j.DepBlock, s.JobDir(id)),
	})
	return helper, err
}
