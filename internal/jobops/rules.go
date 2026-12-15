package jobops

import (
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// paidDrivers are the drivers that spend Nathan's money on a cloud API for
// every round (docs/work-board/jobs-mcp-plan.md, "Paid drivers need the
// owner" — the cost guard after 2026-12-13, when rounds nobody asked for
// burned cloud tokens). Only an owner caller may put a job on one.
//
// agentjob has no IsPaidDriver; the tree's notion of "cloud" is laneOf in
// cmd/jarvis-jobs/lanes.go (sonnet and opus are the cloud lane) and the
// fixer ladder in internal/agentjob/run.go (local → haiku → sonnet → opus,
// PR #467). jobops owns this set, and paidErrorText names exactly it: when a
// paid driver is added there, it is added here too.
var paidDrivers = map[string]bool{"sonnet": true, "opus": true, "haiku": true}

// paidErrorText is the exact refusal a non-owner gets for a paid driver. It
// names the drivers in paidDrivers and the way round the rule: ask Nathan.
const paidErrorText = `paid drivers (sonnet, opus, haiku) need Nathan: ask with "jarvis-mq ask nathan"`

// isPaid reports whether driver spends money per round.
func isPaid(driver string) bool { return paidDrivers[driver] }

// deny is a refusal whose message is exactly msg and which unwraps to
// ErrForbidden, so a caller can tell "the rules said no" from "the store
// failed" with errors.Is without the refusal text gaining a "forbidden:"
// prefix it does not have in the plan.
type deny struct{ msg string }

func (d *deny) Error() string { return d.msg }
func (d *deny) Unwrap() error { return ErrForbidden }

// MayWrite reports whether a caller may change anything at all: an owner or
// an agent may, a reader never (card jmc-6).
//
// The dashboard's two non-job tools — the plan upload and the board comment
// — are not operations in the table above, so they ask this instead of
// re-implementing the role table. Everything that is about a job goes
// through Ops and gets the full check.
func MayWrite(c Caller) bool {
	switch c.Role {
	case RoleOwner, RoleAgent:
		return true
	}
	return false
}

// check is the whole permission table (card jmc-1):
//
//	op                          owner   agent                            reader
//	queue, show                 yes     yes                              yes
//	add                         yes     yes, driver must not be paid    no
//	message                     yes     yes                              no
//	requeue, skip, hold,        yes     only jobs the caller created,   no
//	release, stop                     and no paid driver on a requeue
//
// j is the job the operation is about, or nil when there is none yet (add).
// newDriver is the driver the caller wants the job on, or "" when it does
// not change it.
//
// An unknown role is refused: a zero-value Caller (Role "") is not an
// owner, and a caller whose identity never reached us gets no writes.
func check(c Caller, op string, j *agentjob.Job, newDriver string) error {
	switch c.Role {
	case RoleOwner:
		// Nathan, and Claude Code acting for him on his machine: every
		// operation, the paid drivers included.
		return nil

	case RoleAgent:
		switch op {
		case OpQueue, OpShow:
			return nil
		case OpAdd:
			if isPaid(newDriver) {
				return &deny{paidErrorText}
			}
			return nil
		case OpMessage:
			return nil
		case OpRequeue, OpSkip, OpHold, OpRelease, OpStop:
			if isPaid(newDriver) {
				return &deny{paidErrorText}
			}
			// "Only jobs they created": an agent with no identity matches
			// nothing, and a job with no recorded creator (everything from
			// before CreatedBy, and every path that has no caller) belongs
			// to nobody an agent may change.
			if c.ID == "" || j == nil || j.CreatedBy != c.ID {
				return &deny{fmt.Sprintf("agent %q may change only the jobs it created", c.ID)}
			}
			return nil
		}

	case RoleReader:
		switch op {
		case OpQueue, OpShow:
			return nil
		}
		return &deny{fmt.Sprintf("reader %q may only read the queue", c.ID)}
	}
	return &deny{fmt.Sprintf("unknown role %q may not run %q", c.Role, op)}
}
