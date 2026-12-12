// The shared approval path: turning an approved proposal into a queued
// planning job. Both the jarvis-improve CLI and the dashboard's
// /improvements page go through Schedule so the two cannot drift — the
// instructions, the job's class/tags/driver and the MarkScheduled write
// live here, not in each caller.
package improve

import (
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// Schedule enqueues the proposal's planning job (JobID(p.ID)) and marks the
// proposal scheduled. It expects the decision already recorded (the
// proposal is approved); a failed enqueue leaves it approved and the
// caller can retry with the same helper. Ingest is idempotent, so a retry
// after a half-done schedule does not duplicate the job.
func Schedule(jobs *agentjob.Store, s *Store, p Proposal) (string, error) {
	jid := JobID(p.ID)
	sp := agentjob.Spec{
		ID:              jid,
		Title:           "improve: plan " + p.Title,
		Instructions:    PlanInstructions(p, jid),
		Driver:          "local",
		Source:          "improve-approval",
		Class:           agentjob.ClassBuild,
		ReasoningEffort: queue.CanonicalEffort("medium", "coding"),
		Tags:            []string{"improve", "plan"},
	}
	if _, err := jobs.Ingest(sp); err != nil {
		return "", fmt.Errorf("enqueue planning job: %w", err)
	}
	if _, err := s.MarkScheduled(p.ID, jid); err != nil {
		return "", err
	}
	return jid, nil
}

// PlanInstructions builds the planning-job body for an approved proposal.
// The approval covers this work, so the body says so — the job must not
// re-ask.
func PlanInstructions(p Proposal, jid string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `This job comes from an approved improvement proposal
(docs/improve-loop.md). Nathan approved it — plan the work it describes
and drive it toward done.

Proposal %s — %s (area: %s)

Why:
%s

What to change:
%s

Do:
1. jarvis-improve show %s for the full record (note included).
2. Read the specs/docs for the affected services; verify the problem
   still exists on the live system before building anything.
3. Plan it: if it spans rounds, break it into phases and schedule the
   follow-up jobs (jarvis-jobs add) — the approval covers this work,
   do not re-ask.
4. Implement what fits this round under normal PR rules: branch,
   build/vet/test green, no notes/** commits, gh-pr-wait exit 0,
   Discord notify with the PR link.
5. jarvis-notes add done "improve plan %s: <outcome>" and write the
   conversation note.
6. jarvis-jobs finish %s 0
`, p.ID, p.Title, orDash(p.Area), p.Why, p.Proposal, p.ID, p.ID, jid)
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
