// review.go adds the review loop's dispatch (card l1-4-queue-review,
// L1.4): when a driver:loop task becomes done, the loop idempotently
// queues its review child — a fresh-context job, on another model when
// one is configured — whose verdict drives the loop. This card queues
// the child and bounds the rounds; settling the verdict, queueing the
// fix child and the owner DMs come with the later cards (L1.5+).
package loop

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// reviewEscalated is the loop event published when the round cap stops a
// task's review loop (card L1.4): the data carries the root task id and
// the reason. The watcher's owner DM comes with L1.5's escalate path.
const reviewEscalated = "review.escalated"

// reviewEscalatedReason is the reason the round-cap escalation carries.
const reviewEscalatedReason = "review_max_rounds reached"

// onJobDone is the done dispatch (card L1.4): a job whose spec is a
// review child goes to settleReview (the verdict settles the loop — a
// stub until L1.5 fills it); every other job goes to EnsureReview, which
// queues its review child. The callers are the tick's done branch (after
// the Checkpoint that wrote Done), acceptancePass (after its SetStatus)
// and Recover (for each recovered job whose status is Done — a restart
// between done and queue must not lose the review).
func (l *Loop) onJobDone(jobID string) error {
	j, err := l.deps.Store.Get(jobID)
	if err != nil {
		return err
	}
	if j.IsReview() {
		return l.settleReview(jobID)
	}
	return l.EnsureReview(jobID)
}

// settleReview settles a finished review child: it reads the child's
// VERDICT line and acts on it (approve leaves the task done,
// request_changes queues a fix child on the same worktree and branch,
// escalate stops the loop and DMs the owner). Card L1.4 leaves it a
// stub — L1.5 fills it; until then a done review child changes nothing.
func (l *Loop) settleReview(jobID string) error {
	return nil
}

// EnsureReview queues the review child of a done driver:loop task (card
// L1.4), idempotently:
//
//   - it skips unless the review loop is enabled (Config.ReviewEnabled),
//     the job is Done, its driver is loop, and it is not a review or fix
//     child itself (their done paths settle them — L1.5);
//   - it skips when any job tagged TagReview already carries the task as
//     its ParentID — a second call, a redelivered done, a restart
//     recovery all change nothing;
//   - it applies the round cap: when the number of jobs tagged TagReview
//     whose root is the task's root (an empty RootID means the job's own
//     id) is at least Config.ReviewMaxRounds, it does not queue and
//     publishes review.escalated with the root and the reason
//     "review_max_rounds reached";
//   - otherwise it Ingests the child — a fresh-context loop job tagged
//     TagReview on Config.ReviewModel, working in the parent's worktree
//     (no new worktree) — and Submits it so it ticks like any ready job.
func (l *Loop) EnsureReview(parentID string) error {
	if !l.deps.Config.ReviewEnabled {
		return nil
	}
	parent, err := l.deps.Store.Get(parentID)
	if err != nil {
		return err
	}
	// Only a done driver:loop task is reviewed, and never a review or
	// fix child itself.
	if parent.Status != agentjob.Done || parent.Driver != agentjob.DriverLoop ||
		parent.IsReview() || parent.IsReviewFix() {
		return nil
	}
	root := parent.RootID
	if root == "" {
		root = parentID
	}
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	rounds := 0
	for _, j := range jobs {
		if !j.IsReview() {
			continue
		}
		if j.ParentID == parentID {
			// A review child is already queued for this task.
			return nil
		}
		r := j.RootID
		if r == "" {
			r = j.ID
		}
		if r == root {
			rounds++
		}
	}
	if rounds >= l.deps.Config.ReviewMaxRounds {
		// The round cap: the loop stops here. The event goes to the
		// task's own id, outside any lock (the publishers it feeds must
		// not hold the loop's mutex).
		if l.deps.Publish != nil {
			l.deps.Publish(parentID, reviewEscalated, map[string]string{
				"root":   root,
				"reason": reviewEscalatedReason,
			})
		}
		return nil
	}
	childID, err := newReviewID()
	if err != nil {
		return err
	}
	sp := agentjob.Spec{
		ID:           childID,
		Title:        "review: " + parent.Spec.Title,
		Instructions: reviewInstructions(parent),
		Tags:         []string{agentjob.TagReview},
		Driver:       agentjob.DriverLoop,
		Class:        agentjob.ClassBuild,
		Source:       "review",
		ParentID:     parentID,
		RootID:       root,
		// The review works in the parent's worktree — no new worktree
		// (card L1.4) — so the workspace, branch and acceptance commands
		// are the parent's, and WantModel is the configured review model
		// (empty = the loop's own model).
		Workspace:  parent.Spec.Workspace,
		Branch:     parent.Spec.Branch,
		Acceptance: parent.Spec.Acceptance,
		WantModel:  l.deps.Config.ReviewModel,
		CreatedAt:  time.Now().UTC(),
	}
	if _, err := l.deps.Store.Ingest(sp); err != nil {
		return err
	}
	return l.Submit(childID)
}

// newReviewID builds a review child's id: "review-" plus 8 random hex
// chars (the random suffix keeps two children of the same task apart;
// the store refuses a duplicate id).
func newReviewID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("loop: review id: %w", err)
	}
	return "review-" + hex.EncodeToString(b[:]), nil
}

// reviewInstructions builds the review child's brief (card L1.4): the
// reviewed task's id, title, branch and acceptance commands, and what
// the reviewer must do — read the diff, run the acceptance, and end with
// the VERDICT line. The verdict protocol itself lives in the instruction
// file (runtime/instructions/review.md, card l1-3-reviewer-instructions;
// wired into the child's prompt by L1.7).
func reviewInstructions(parent agentjob.Job) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review the finished task %s (%q).\n\n", parent.ID, parent.Spec.Title)
	if parent.Spec.Branch != "" {
		fmt.Fprintf(&b, "Branch: %s\n", parent.Spec.Branch)
	}
	if len(parent.Spec.Acceptance) > 0 {
		fmt.Fprintf(&b, "Acceptance commands: %s\n", strings.Join(parent.Spec.Acceptance, " && "))
	}
	b.WriteString("\nWork in the task's workspace on its branch. Read the branch's diff, " +
		"run the acceptance commands and read their output, then judge the task. " +
		"Your final message must end with the verdict line — " +
		"`VERDICT: approve`, `VERDICT: request_changes` or `VERDICT: escalate` — " +
		"as the reviewer instruction file describes.\n")
	return b.String()
}
