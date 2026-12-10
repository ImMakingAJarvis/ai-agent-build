// review.go adds the review loop's dispatch (card l1-4-queue-review,
// L1.4): when a driver:loop task becomes done, the loop idempotently
// queues its review child — a fresh-context job, on another model when
// one is configured — whose verdict drives the loop. Card
// l1-5-verdict (L1.5) fills the settle half: ParseVerdict reads the
// child's VERDICT line and settleReview acts on it — approve closes the
// loop, request_changes queues the fix child, escalate (or the round
// cap) stops it. The owner DMs come with L1.9.
package loop

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/fixmem"
)

// reviewEscalated is the loop event published when the round cap stops a
// task's review loop (card L1.4): the data carries the root task id and
// the reason. The watcher's owner DM comes with L1.5's escalate path.
const reviewEscalated = "review.escalated"

// reviewEscalatedReason is the reason the round-cap escalation carries.
const reviewEscalatedReason = "review_max_rounds reached"

// reviewResult is the loop event published when a review child's verdict
// has been settled (card L1.5): the data carries the reviewed task's
// parent id, the review child's id, the verdict kind, the round number
// and — for a request_changes verdict — the fix child's id. Like the
// escalated event it runs outside l.mu: a nil Publish is a no-op.
const reviewResult = "review.result"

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

// Verdict is a parsed review verdict (card L1.5): Kind is one of
// "approve", "request_changes" or "escalate"; Reason is the text under
// the VERDICT line, trimmed and clipped to 500 chars.
type Verdict struct {
	Kind   string
	Reason string
}

// The three verdict kinds ParseVerdict accepts.
const (
	verdictApprove        = "approve"
	verdictRequestChanges = "request_changes"
	verdictEscalate       = "escalate"
)

// noVerdictReason is the reason a missing or invalid VERDICT line
// escalates with (card L1.5).
const noVerdictReason = "no valid VERDICT line in the reviewer's final message"

// maxVerdictReason is the reason's clip length, in chars (card L1.5).
const maxVerdictReason = 500

// maxFixSummaryRunes is how many runes of a fix child's summary a fix
// record keeps (card l2-7-outcome), so a very long summary cannot swamp
// the store.
const maxFixSummaryRunes = 500

// ParseVerdict parses a review child's final message (card L1.5): the
// LAST line starting with "VERDICT:" (case-insensitive) carries the kind
// — approve, request_changes or escalate, trimmed and lowercased — and
// the lines after it are the reason, trimmed and clipped to 500 chars.
// A message with no such line, or with an unknown kind, is
// (Verdict{}, false): settleReview treats it as an escalation.
func ParseVerdict(final string) (Verdict, bool) {
	lines := strings.Split(final, "\n")
	idx, kind := -1, ""
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if len(t) >= len("VERDICT:") && strings.EqualFold(t[:len("VERDICT:")], "VERDICT:") {
			idx = i
			kind = strings.ToLower(strings.TrimSpace(t[len("VERDICT:"):]))
		}
	}
	if idx < 0 {
		return Verdict{}, false
	}
	switch kind {
	case verdictApprove, verdictRequestChanges, verdictEscalate:
	default:
		return Verdict{}, false
	}
	var reason string
	if idx+1 < len(lines) {
		reason = strings.TrimSpace(strings.Join(lines[idx+1:], "\n"))
	}
	if r := []rune(reason); len(r) > maxVerdictReason {
		reason = string(r[:maxVerdictReason])
	}
	return Verdict{Kind: kind, Reason: reason}, true
}

// settleReview settles a finished review child (card L1.5): it reads the
// child's last assistant message, parses its VERDICT line and acts on it.
//
//   - approve publishes review.result and nothing else — the reviewed
//     task stays done;
//   - request_changes, below the round cap, Ingests the fix child on the
//     reviewed task's worktree and branch — the reviewed task's original
//     instructions plus the reviewer's reason (redacted) — Submits it and
//     publishes review.result with the fix id. When the fix later
//     finishes, L1.4's done hook queues the next review round. At or
//     above the cap it takes the escalation path instead;
//   - escalate — or a missing or invalid VERDICT line, treated as
//     escalate — publishes review.escalated and stops the loop for the
//     root: no task status changes, and the owner is DM'd by L1.9.
//
// rounds is the number of jobs tagged TagReview whose root is the
// review's root (any status, this review included).
func (l *Loop) settleReview(reviewID string) error {
	review, err := l.deps.Store.Get(reviewID)
	if err != nil {
		return err
	}
	root := review.RootID
	if root == "" {
		root = review.ParentID
	}
	if root == "" {
		root = reviewID
	}
	// The job this review judged — a fix child when the loop is on a fix
	// round (card l2-7-outcome). noteFixOutcome records its outcome against
	// the fix memory; a failed fetch leaves it zero and the note is skipped
	// (the memory is a hint source, not a gate, and the review settles
	// either way).
	reviewed, _ := l.deps.Store.Get(review.ParentID)
	now := l.deps.Now()
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	rounds := 0
	for _, j := range jobs {
		if !j.IsReview() {
			continue
		}
		r := j.RootID
		if r == "" {
			r = j.ID
		}
		if r == root {
			rounds++
		}
	}
	v, ok := ParseVerdict(l.lastAssistantText(reviewID, review))
	if !ok {
		v = Verdict{Kind: verdictEscalate, Reason: noVerdictReason}
	}
	switch v.Kind {
	case verdictApprove:
		// The fix (when the reviewed job is one) worked: the record gains a
		// success and its confidence rises (card l2-7-outcome).
		l.noteFixOutcome(reviewed, true, now)
		l.publishReviewResult(review, v.Kind, rounds, "")
		return nil
	case verdictRequestChanges:
		// The fix round is sent back again: the attempt is recorded as not
		// worked, below or at the cap (card l2-7-outcome).
		l.noteFixOutcome(reviewed, false, now)
		if rounds >= l.deps.Config.ReviewMaxRounds {
			// The round cap: the loop stops here, as an escalate would.
			l.publishReviewEscalated(root, reviewID, reviewEscalatedReason)
			return nil
		}
		fixID, err := l.queueFixChild(review, root, v.Reason, rounds)
		if err != nil {
			return err
		}
		l.publishReviewResult(review, v.Kind, rounds, fixID)
		return nil
	default:
		// An escalation on a fix child records the attempt as not worked
		// (card l2-7-outcome); on anything else noteFixOutcome returns.
		l.noteFixOutcome(reviewed, false, now)
		l.publishReviewEscalated(root, reviewID, v.Reason)
		return nil
	}
}

// noteFixOutcome records the outcome of the reviewed job against the fix
// memory (card l2-7-outcome). reviewed is the job the settled review
// judged — a fix child when the loop is on a fix round. It returns without
// writing unless the reviewed job is a fix child and the loop carries a
// memory store: only a fix child's outcome feeds the memory. Otherwise the
// symptom is read back out of the fix child's instructions (fixmem.
// SymptomOf) — empty means the instructions carry no reviewer section and
// there is nothing to record — and normalized for matching; the fix is the
// reviewed job's summary, run through Redact when one is set and clipped to
// maxFixSummaryRunes runes. worked records the outcome on the record: true
// counts a success and raises the confidence, false records the attempt as
// not worked and lowers it. An error from the store is swallowed — the
// memory is a hint source, not a gate, and the review settles either way.
func (l *Loop) noteFixOutcome(reviewed agentjob.Job, worked bool, now time.Time) {
	if !reviewed.Spec.IsReviewFix() || l.deps.Memory == nil {
		return
	}
	symptom := fixmem.SymptomOf(reviewed.Spec.Instructions)
	if symptom == "" {
		return
	}
	fix := reviewed.State.Summary
	if l.deps.Redact != nil {
		fix = l.deps.Redact(fix)
	}
	if r := []rune(fix); len(r) > maxFixSummaryRunes {
		fix = string(r[:maxFixSummaryRunes])
	}
	_ = l.deps.Memory.NoteOutcome(fixmem.Normalize(symptom), fix, worked, now)
}

// queueFixChild ingests and submits the fix child for a request_changes
// verdict (card L1.5): id "fix-" plus 8 random hex chars, tagged
// TagReviewFix, titled "fix: <reviewed title> (round N)", instructed
// with the reviewed task's original instructions plus the reviewer's
// reason (redacted) and the closing instruction, on the reviewed task's
// worktree and branch, parented to the review's parent. When the loop
// carries a fix-memory store (card l2-6-hints), the best matching
// records append a hints section after the reviewer section. It returns
// the fix child's id once it is in the ready list.
func (l *Loop) queueFixChild(review agentjob.Job, root, reason string, round int) (string, error) {
	reviewed, err := l.deps.Store.Get(review.ParentID)
	if err != nil {
		return "", err
	}
	if l.deps.Redact != nil {
		reason = l.deps.Redact(reason)
	}
	fixID, err := newFixID()
	if err != nil {
		return "", err
	}
	sp := agentjob.Spec{
		ID:       fixID,
		Title:    fmt.Sprintf("fix: %s (round %d)", reviewed.Spec.Title, round),
		Instructions: fixInstructions(reviewed.Spec.Instructions, reason),
		Tags:         []string{agentjob.TagReviewFix},
		Driver:       agentjob.DriverLoop,
		Class:        agentjob.ClassBuild,
		Source:       "review",
		ParentID:     review.ParentID,
		RootID:       root,
		// The fix works in the reviewed task's worktree on its branch —
		// the same workspace, branch and acceptance commands (card L1.5).
		Workspace:  reviewed.Spec.Workspace,
		Branch:     reviewed.Spec.Branch,
		Acceptance: reviewed.Spec.Acceptance,
		CreatedAt:  time.Now().UTC(),
	}
	// Card l2-6-hints (L2.6): the fix-memory records that match the
	// reviewer's reason (the redacted one the reviewer section already
	// carries) ride along in the fix child's instructions, after the
	// reviewer section — as hints, never truth; the fix child verifies
	// each before relying on it. At most three records, best matches
	// first. No store, no records or no match: nothing is appended.
	if l.deps.Memory != nil {
		recs, err := l.deps.Memory.Load()
		if err != nil {
			return "", err
		}
		if hints := fixmem.Hints(fixmem.Match(recs, reason, 3)); hints != "" {
			sp.Instructions += "\n" + hints
		}
	}
	if _, err := l.deps.Store.Ingest(sp); err != nil {
		return "", err
	}
	if err := l.Submit(fixID); err != nil {
		return "", err
	}
	return fixID, nil
}

// newFixID builds a fix child's id: "fix-" plus 8 random hex chars
// (card L1.5), the same shape as a review child's.
func newFixID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("loop: fix id: %w", err)
	}
	return "fix-" + hex.EncodeToString(b[:]), nil
}

// fixInstructions builds the fix child's brief (card L1.5): the reviewed
// task's original instructions plus the section carrying the reviewer's
// requested changes (the reason, already redacted) and what the fix
// child must do.
func fixInstructions(original, reason string) string {
	var b strings.Builder
	b.WriteString(original)
	b.WriteString("\n\nThe reviewer requested changes:\n")
	b.WriteString(reason)
	b.WriteString("\nMake these changes in this worktree and finish when the acceptance check passes.\n")
	return b.String()
}

// publishReviewResult emits the review.result event (card L1.5): the
// reviewed task's parent, the review child, the verdict kind, the round
// number and — for request_changes — the fix child's id. A no-op when
// Publish is nil; it runs outside l.mu like the other loop events.
func (l *Loop) publishReviewResult(review agentjob.Job, verdict string, round int, fixID string) {
	if l.deps.Publish == nil {
		return
	}
	data := map[string]string{
		"parent":  review.ParentID,
		"review":  review.ID,
		"verdict": verdict,
		"round":   strconv.Itoa(round),
	}
	if fixID != "" {
		data["fix"] = fixID
	}
	l.deps.Publish(review.ID, reviewResult, data)
}

// publishReviewEscalated emits the review.escalated event for a settled
// verdict (card L1.5): the root task, the review child and the reason.
// A no-op when Publish is nil; it runs outside l.mu.
func (l *Loop) publishReviewEscalated(root, reviewID, reason string) {
	if l.deps.Publish == nil {
		return
	}
	l.deps.Publish(root, reviewEscalated, map[string]string{
		"root":   root,
		"review": reviewID,
		"reason": reason,
	})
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
