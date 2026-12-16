// usermsg.go is the loop side of the user-message wake (card C1, epic
// Chat-first and async waits): POST /v1/tasks/{id}/messages already
// appended the message to the job's log and published "user.message";
// HandleUserMessage acts on that event. A job waiting on the user (an
// open question the model asked, WaitReason user) wakes back to ready —
// lifecycle.Transition rule 6 — and goes back onto the ready list so the
// next tick reads the new message. Every other state is unchanged: a job
// waiting on an operation, a child, the model or the approval, a ready
// or a finished job, is not touched. The shape follows
// HandleApprovalDecided: the store is the truth, the transition is the
// one pure function, and a repeated or unmatched event is a no-op nil.
package loop

import (
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lifecycle"
)

// HandleUserMessage acts on a user message the API appended to jobID's
// conversation (card C1): a job that was waiting on the user (Status
// waiting, WaitReason user) wakes to ready and is submitted back onto
// the ready list; any other state — including a job waiting on an
// operation — changes nothing (lifecycle.Transition leaves it and the
// Changed flag says so). A message for an unknown job is an error; an
// unmatched state is a no-op nil, and a repeated call is that same no-op
// (the wake already cleared the wait).
func (l *Loop) HandleUserMessage(jobID string) error {
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return fmt.Errorf("loop: user message for job %s: %w", jobID, err)
	}
	out := lifecycle.Transition(lifecycle.In{
		Status:     j.State.Status,
		WaitReason: j.State.WaitReason,
		Event:      queue.EvUserMessage,
	})
	if !out.Changed {
		// Not waiting on the user (or already woken): nothing changes.
		return nil
	}
	st := j.State
	st.Status = out.Status
	st.WaitReason = out.WaitReason
	st.WaitingSince = "" // the wait is over; nothing is being waited on
	st.Snapshot = nil    // the snapshot holds the pre-message conversation
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	// The wake put it back on the ready list: hand it to Submit so the
	// loop schedules a tick and publishes task.submitted.
	if out.Status == agentjob.Ready {
		// Drop a stale ready entry first (a requeue path may have left
		// one); the caller holds no lock here, so take it for the call.
		l.mu.Lock()
		l.removeReadyLocked(jobID)
		l.mu.Unlock()
		return l.Submit(jobID)
	}
	return nil
}
