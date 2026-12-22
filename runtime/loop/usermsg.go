package loop

import (
	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lifecycle"
)

// HandleUserMessage applies lifecycle rule 6 to one job (chat-first card
// C1, the loop half of "wait for Nathan"): a user message — typed into
// the task, posted through the API, or mirrored in from a Plane comment
// (card C4) — takes a job that is waiting on its user back to ready and
// submits it. The same shape as HandleApprovalDecided: load, transition,
// write the new state when it changed, submit when the new status is
// ready.
//
// Every other state is left alone and this returns nil, so a message
// that lands on a running job, a job waiting on an op/child/model, or a
// finished one changes nothing — calling it twice is safe, which matters
// because the same comment can reach the loop from the API and from the
// plane consumer.
func (l *Loop) HandleUserMessage(jobID string) error {
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	switch j.State.Status {
	case agentjob.Done, agentjob.Failed, agentjob.Parked:
		// The job left the queue; the message lapses with it.
		return nil
	}
	// The ladder the wake settles onto: rule 6 only fires for a user
	// wait, but the outcome still has to respect an op or a child that
	// opened while the job waited.
	open, err := l.openOps(jobID)
	if err != nil {
		return err
	}
	children, err := l.deps.Store.OpenChildren(jobID)
	if err != nil {
		return err
	}
	out := lifecycle.Transition(lifecycle.In{
		Status:       j.State.Status,
		WaitReason:   j.State.WaitReason,
		Event:        queue.EvUserMessage,
		OpenOps:      open,
		OpenChildren: children,
	})
	if !out.Changed {
		return nil // not a user wait (or already ready): nothing changes
	}
	st := j.State
	st.Status = out.Status
	st.WaitReason = out.WaitReason
	st.WaitingSince = "" // the wait is over
	st.Snapshot = nil    // it holds the pre-message conversation
	if err := l.deps.Store.SetStatus(jobID, st); err != nil {
		return err
	}
	if out.Status == agentjob.Ready {
		return l.Submit(jobID)
	}
	return nil
}
