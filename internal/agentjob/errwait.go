package agentjob

import (
	"fmt"
	"time"
)

// TagErrorFix marks a fix job made by the error queue (internal/errq). A
// job with this tag never produces an error report itself: that is the
// loop guard against fixers failing into fixers.
const TagErrorFix = "error-fix"

// WaitErrorFixPrefix starts the WaitReason of a job parked on the error
// queue: "error-fix:<fix job id>".
const WaitErrorFixPrefix = "error-fix:"

// ParkWaiting puts a job into waiting with a free-text reason and a
// deadline (the error queue's park: the job is running its failing
// round, or has just failed, and now waits for its fixer). Unlike Yield
// it takes no result correlation ids and does not require a running job:
// done, skipped and already-waiting jobs are refused. WaitOn carries the
// reason as a never-recorded corr, so a stray timeout wake reads as a
// timeout.
func (s *Store) ParkWaiting(id, reason string, until time.Time, note string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	if until.IsZero() || !until.After(time.Now()) {
		return fmt.Errorf("agentjob: job %s needs a future wait deadline (every waiting job has one)", id)
	}
	_, err := s.update(id, Event{Kind: EventWaiting, Detail: map[string]any{"reason": reason}}, func(j *Job) error {
		switch j.Status {
		case Done, Skipped, Waiting:
			return fmt.Errorf("agentjob: job %s is %s, cannot park it", id, j.Status)
		}
		j.WaitOn = []string{reason}
		j.WaitUntil = &until
		j.Status = Waiting
		j.WaitReason = reason
		j.WaitingSince = time.Now().UTC().Format(time.RFC3339)
		j.WaitNote = note
		return nil
	})
	return err
}

// RepointWaiting moves a job waiting on reason from to reason to, with a
// new deadline: the error queue's ladder hands a waiter from a fixer that
// failed to the next one (internal/errq). A job that is not waiting on
// from — the owner moved it by hand — is refused.
func (s *Store) RepointWaiting(id, from, to string, until time.Time, note string) error {
	if until.IsZero() || !until.After(time.Now()) {
		return fmt.Errorf("agentjob: job %s needs a future wait deadline", id)
	}
	_, err := s.update(id, Event{Kind: EventWaiting,
		Detail: map[string]any{"reason": to, "from": from}}, func(j *Job) error {
		if j.Status != Waiting || j.WaitReason != from {
			return fmt.Errorf("agentjob: job %s is not waiting on %s", id, from)
		}
		j.WaitOn = []string{to}
		j.WaitUntil = &until
		j.WaitReason = to
		j.WaitNote = note
		return nil
	})
	return err
}

// Unpark returns a waiting job to ready without needing its WaitOn
// results (the error queue's wake: the fix is in, retry). A job that is
// not waiting is left alone and Unpark reports false.
func (s *Store) Unpark(id string) (bool, error) {
	wasWaiting := false
	_, err := s.update(id, Event{Kind: EventUnparked}, func(j *Job) error {
		if j.Status != Waiting {
			return ErrNoChange
		}
		wasWaiting = true
		j.Status = Ready
		j.WaitReason = ""
		j.Error = ""
		return nil
	})
	if err != nil {
		return false, err
	}
	return wasWaiting, nil
}
