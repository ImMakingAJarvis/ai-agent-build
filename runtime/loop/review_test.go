// review_test.go covers card l1-4-queue-review (L1.4): when a
// driver:loop task becomes done, the loop idempotently queues its review
// child — the right fields, in the ready list; nothing when the loop is
// disabled or the task is a review/fix child itself; the round cap stops
// the loop with a review.escalated event; and Recover re-queues a review
// the restart would have lost.
//
// The bottom half covers card l1-5-verdict (L1.5): ParseVerdict reads
// the reviewer's VERDICT line, and settleReview acts on it — approve
// publishes review.result and nothing else, request_changes queues the
// fix child (below the cap) or escalates (at it), and a missing or
// invalid verdict escalates.
//
// The l1-6 section covers card l1-6-review-engine (L1.6): review children
// tick on the configured review engine when it is healthy, an unhealthy
// review engine falls back to the primary per tick, a build job never
// touches the review backend, and the review lease comes from the review
// slot manager.
//
// The l1-7 section covers card l1-7-review-instructions (L1.7): a review
// child's and a fix child's conversation opens with the reviewer's
// instruction text instead of the builder's, cached once per job like
// instrText; every other job is untouched.
//
// The l2-6 section covers card l2-6-hints (L2.6): a request_changes
// verdict appends the fix-memory records matching the reviewer's reason
// to the fix child's instructions as hints — never truth — after the
// reviewer section; no store, no match or nil memory appends nothing,
// and at most three records ride along.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/fixmem"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// reviewTaskID is the done driver:loop task the review tests queue a
// child for.
const reviewTaskID = "task-1"

// reviewSetup builds a loop over a fresh store with one done driver:loop
// task carrying a branch, a workspace and acceptance commands, the
// review loop enabled on a named review model.
func reviewSetup(t *testing.T) (*Loop, *agentjob.Store) {
	t.Helper()
	l, store, _ := newTickEnv(t, fake.New(1))
	l.deps.Config.ReviewEnabled = true
	l.deps.Config.ReviewModel = "review-model"
	if _, err := store.Ingest(agentjob.Spec{
		ID: reviewTaskID, Title: "build the widget", Instructions: "do it",
		Driver: "loop", Branch: "loop/task-1", Workspace: "/ws/task-1",
		Acceptance: []string{"go test ./...", "bash -n run.sh"},
	}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(reviewTaskID)
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Done
	if err := store.SetStatus(reviewTaskID, j.State); err != nil {
		t.Fatal(err)
	}
	return l, store
}

// reviewChildren returns every review-tagged job in the store.
func reviewChildren(t *testing.T, store *agentjob.Store) []agentjob.Job {
	t.Helper()
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []agentjob.Job
	for _, j := range jobs {
		if j.IsReview() {
			out = append(out, j)
		}
	}
	return out
}

// readyIDs copies the loop's ready list (the FIFO the tick takes from).
func readyIDs(l *Loop) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ready...)
}

// TestEnsureReviewQueuesChild: a done task gets one review child with
// the fields the card names — tag, driver, class, source, parent, root,
// workspace, branch, acceptance, want model, and a brief naming the
// reviewed task — and the child is in the ready list.
func TestEnsureReviewQueuesChild(t *testing.T) {
	l, store := reviewSetup(t)
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("EnsureReview: %v", err)
	}
	kids := reviewChildren(t, store)
	if len(kids) != 1 {
		t.Fatalf("review children = %d, want 1", len(kids))
	}
	c := kids[0]
	if !strings.HasPrefix(c.ID, "review-") || len(c.ID) != len("review-")+8 {
		t.Errorf("child id = %q, want \"review-\" + 8 hex chars", c.ID)
	}
	if c.Title != "review: build the widget" {
		t.Errorf("child title = %q, want %q", c.Title, "review: build the widget")
	}
	if c.Driver != agentjob.DriverLoop {
		t.Errorf("child driver = %q, want loop", c.Driver)
	}
	if c.Class != agentjob.ClassBuild {
		t.Errorf("child class = %q, want build", c.Class)
	}
	if c.Source != "review" {
		t.Errorf("child source = %q, want review", c.Source)
	}
	if c.ParentID != reviewTaskID {
		t.Errorf("child parent = %q, want %q", c.ParentID, reviewTaskID)
	}
	if c.RootID != reviewTaskID {
		t.Errorf("child root = %q, want %q (the parent's own id)", c.RootID, reviewTaskID)
	}
	if c.Workspace != "/ws/task-1" {
		t.Errorf("child workspace = %q, want the parent's /ws/task-1", c.Workspace)
	}
	if c.Branch != "loop/task-1" {
		t.Errorf("child branch = %q, want the parent's loop/task-1", c.Branch)
	}
	if want := []string{"go test ./...", "bash -n run.sh"}; !reflect.DeepEqual(c.Acceptance, want) {
		t.Errorf("child acceptance = %v, want %v", c.Acceptance, want)
	}
	if c.WantModel != "review-model" {
		t.Errorf("child want model = %q, want review-model", c.WantModel)
	}
	for _, want := range []string{reviewTaskID, "build the widget", "loop/task-1",
		"go test ./...", "bash -n run.sh", "VERDICT"} {
		if !strings.Contains(c.Instructions, want) {
			t.Errorf("child instructions missing %q:\n%s", want, c.Instructions)
		}
	}
	found := false
	for _, id := range readyIDs(l) {
		if id == c.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("child %s not in the ready list %v", c.ID, readyIDs(l))
	}
}

// TestEnsureReviewIdempotent: two calls queue one child, not two.
func TestEnsureReviewIdempotent(t *testing.T) {
	l, store := reviewSetup(t)
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("first EnsureReview: %v", err)
	}
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("second EnsureReview: %v", err)
	}
	if kids := reviewChildren(t, store); len(kids) != 1 {
		t.Fatalf("review children = %d, want 1", len(kids))
	}
	ready := 0
	for _, id := range readyIDs(l) {
		if strings.HasPrefix(id, "review-") {
			ready++
		}
	}
	if ready != 1 {
		t.Errorf("review ids in the ready list = %d, want 1", ready)
	}
}

// TestEnsureReviewDisabled: with the review loop off, a done task queues
// nothing.
func TestEnsureReviewDisabled(t *testing.T) {
	l, store := reviewSetup(t)
	l.deps.Config.ReviewEnabled = false
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("EnsureReview: %v", err)
	}
	if kids := reviewChildren(t, store); len(kids) != 0 {
		t.Fatalf("review children = %d, want 0 with the loop disabled", len(kids))
	}
}

// TestEnsureReviewSkipsReviewAndFixJobs: a done review child or fix
// child queues nothing (their own done paths settle them — L1.5), and
// neither does a done job on another driver.
func TestEnsureReviewSkipsReviewAndFixJobs(t *testing.T) {
	l, store := reviewSetup(t)
	for _, spec := range []agentjob.Spec{
		{ID: "review-old", Title: "review: old", Driver: "loop",
			Tags: []string{agentjob.TagReview}},
		{ID: "fix-old", Title: "fix: old", Driver: "loop",
			Tags: []string{agentjob.TagReviewFix}},
		{ID: "sonnet-old", Title: "sonnet task", Driver: "sonnet"},
	} {
		if _, err := store.Ingest(spec); err != nil {
			t.Fatal(err)
		}
		j, err := store.Get(spec.ID)
		if err != nil {
			t.Fatal(err)
		}
		j.Status = agentjob.Done
		if err := store.SetStatus(spec.ID, j.State); err != nil {
			t.Fatal(err)
		}
		if err := l.EnsureReview(spec.ID); err != nil {
			t.Fatalf("EnsureReview(%s): %v", spec.ID, err)
		}
	}
	if kids := reviewChildren(t, store); len(kids) != 1 {
		// Only the pre-seeded review-old counts; no new child anywhere.
		t.Fatalf("review children = %d, want just the seeded review-old", len(kids))
	}
	for _, j := range reviewChildren(t, store) {
		if j.ID != "review-old" {
			t.Errorf("unexpected review child %s queued", j.ID)
		}
	}
}

// TestEnsureReviewRoundCapEscalates: with the cap at 1 and one review
// already run for the task's root, a second done does not queue — it
// publishes review.escalated with the root and the round-cap reason.
func TestEnsureReviewRoundCapEscalates(t *testing.T) {
	l, store := reviewSetup(t)
	l.deps.Config.ReviewMaxRounds = 1
	// A review child from an earlier round, same root, different parent.
	if _, err := store.Ingest(agentjob.Spec{
		ID: "review-round1", Title: "review: earlier", Driver: "loop",
		Tags: []string{agentjob.TagReview}, ParentID: "task-0", RootID: reviewTaskID,
	}); err != nil {
		t.Fatal(err)
	}
	rec := &pubRec{}
	l.deps.Publish = rec.Publish
	if err := l.EnsureReview(reviewTaskID); err != nil {
		t.Fatalf("EnsureReview: %v", err)
	}
	if kids := reviewChildren(t, store); len(kids) != 1 || kids[0].ID != "review-round1" {
		t.Fatalf("review children = %+v, want just review-round1 (no new child)", kids)
	}
	events := rec.all()
	found := false
	for _, e := range events {
		if e.typ == reviewEscalated && e.jobID == reviewTaskID {
			found = true
			if e.data["root"] != reviewTaskID {
				t.Errorf("escalated root = %q, want %q", e.data["root"], reviewTaskID)
			}
			if e.data["reason"] != "review_max_rounds reached" {
				t.Errorf("escalated reason = %q, want %q", e.data["reason"], "review_max_rounds reached")
			}
		}
	}
	if !found {
		t.Errorf("no %s event for %s in %+v", reviewEscalated, reviewTaskID, events)
	}
}

// TestRecoverQueuesMissingReview: a done job whose review child never
// got queued (the process died between done and queue) gets its child
// from Recover.
func TestRecoverQueuesMissingReview(t *testing.T) {
	l, store := reviewSetup(t)
	if err := l.Recover([]string{reviewTaskID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	kids := reviewChildren(t, store)
	if len(kids) != 1 {
		t.Fatalf("review children = %d, want 1 after Recover", len(kids))
	}
	if kids[0].ParentID != reviewTaskID {
		t.Errorf("child parent = %q, want %q", kids[0].ParentID, reviewTaskID)
	}
	found := false
	for _, id := range readyIDs(l) {
		if id == kids[0].ID {
			found = true
		}
	}
	if !found {
		t.Errorf("child %s not in the ready list %v", kids[0].ID, readyIDs(l))
	}
}

// ---------------------------------------------------------------------------
// Card l1-5-verdict (L1.5): the verdict is parsed and acted on.
// ---------------------------------------------------------------------------

// settleSetup builds a loop over reviewSetup's store plus one done review
// child ("review-1") of the done task, its final assistant message
// carrying finalText, and a pubRec recording the loop events.
func settleSetup(t *testing.T, finalText string) (*Loop, *agentjob.Store, *pubRec) {
	t.Helper()
	l, store := reviewSetup(t)
	if _, err := store.Ingest(agentjob.Spec{
		ID: "review-1", Title: "review: build the widget", Driver: "loop",
		Tags: []string{agentjob.TagReview}, ParentID: reviewTaskID, RootID: reviewTaskID,
	}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get("review-1")
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Done
	if err := store.SetStatus("review-1", j.State); err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(assistantContent{Content: finalText})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMessages("review-1",
		agentjob.LoopMessage{Role: "assistant", Content: content}); err != nil {
		t.Fatal(err)
	}
	rec := &pubRec{}
	l.deps.Publish = rec.Publish
	return l, store, rec
}

// fixChildren returns every fix-tagged job in the store.
func fixChildren(t *testing.T, store *agentjob.Store) []agentjob.Job {
	t.Helper()
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []agentjob.Job
	for _, j := range jobs {
		if j.IsReviewFix() {
			out = append(out, j)
		}
	}
	return out
}

// eventsOfType filters a pubRec's events by type.
func eventsOfType(rec *pubRec, typ string) []pubEvent {
	var out []pubEvent
	for _, e := range rec.all() {
		if e.typ == typ {
			out = append(out, e)
		}
	}
	return out
}

// TestParseVerdictApprove: the VERDICT line alone parses to approve with
// an empty reason.
func TestParseVerdictApprove(t *testing.T) {
	v, ok := ParseVerdict("The diff is clean and the acceptance passed.\nVERDICT: approve\n")
	if !ok {
		t.Fatal("ParseVerdict: ok = false, want true")
	}
	if v.Kind != "approve" {
		t.Errorf("kind = %q, want approve", v.Kind)
	}
	if v.Reason != "" {
		t.Errorf("reason = %q, want empty", v.Reason)
	}
}

// TestParseVerdictRequestChanges: the kind lowercases and the lines
// after the verdict line are the reason, joined and trimmed.
func TestParseVerdictRequestChanges(t *testing.T) {
	v, ok := ParseVerdict("Done reviewing.\nVERDICT: Request_Changes\nThe widget test fails;\nfix the nil check.\n")
	if !ok {
		t.Fatal("ParseVerdict: ok = false, want true")
	}
	if v.Kind != "request_changes" {
		t.Errorf("kind = %q, want request_changes", v.Kind)
	}
	if want := "The widget test fails;\nfix the nil check."; v.Reason != want {
		t.Errorf("reason = %q, want %q", v.Reason, want)
	}
}

// TestParseVerdictEscalate: escalate parses, and a reason over 500 chars
// is clipped to 500.
func TestParseVerdictEscalate(t *testing.T) {
	v, ok := ParseVerdict("VERDICT: escalate\nI cannot judge without the owner's answer.")
	if !ok {
		t.Fatal("ParseVerdict: ok = false, want true")
	}
	if v.Kind != "escalate" {
		t.Errorf("kind = %q, want escalate", v.Kind)
	}
	if v.Reason != "I cannot judge without the owner's answer." {
		t.Errorf("reason = %q", v.Reason)
	}
	long := strings.Repeat("x", 600)
	v2, ok := ParseVerdict("VERDICT: escalate\n" + long)
	if !ok {
		t.Fatal("ParseVerdict(long): ok = false, want true")
	}
	if n := len([]rune(v2.Reason)); n != 500 {
		t.Errorf("clipped reason = %d chars, want 500", n)
	}
}

// TestParseVerdictLastLineWins: when the message carries several VERDICT
// lines, the last one is the verdict; the lines after it are the reason.
func TestParseVerdictLastLineWins(t *testing.T) {
	v, ok := ParseVerdict("VERDICT: escalate\nfirst thought\nVERDICT: approve\nfinal note")
	if !ok {
		t.Fatal("ParseVerdict: ok = false, want true")
	}
	if v.Kind != "approve" {
		t.Errorf("kind = %q, want approve (the last VERDICT line)", v.Kind)
	}
	if v.Reason != "final note" {
		t.Errorf("reason = %q, want %q", v.Reason, "final note")
	}
}

// TestParseVerdictMissing: no VERDICT line, or an unknown kind, is
// (Verdict{}, false).
func TestParseVerdictMissing(t *testing.T) {
	for _, in := range []string{
		"",
		"I finished reviewing but forgot the verdict line.",
		"VERDICT: maybe",
		"VERDICT:",
		"the verdict is: approve", // not a line starting with VERDICT:
	} {
		if v, ok := ParseVerdict(in); ok || v != (Verdict{}) {
			t.Errorf("ParseVerdict(%q) = %+v, %v; want empty verdict, false", in, v, ok)
		}
	}
}

// TestSettleApprovePublishesOnly: approve publishes review.result with
// parent, review, verdict and round — and nothing else: no fix child, no
// status change, the reviewed task stays done.
func TestSettleApprovePublishesOnly(t *testing.T) {
	l, store, rec := settleSetup(t, "LGTM.\nVERDICT: approve\n")
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	events := eventsOfType(rec, reviewResult)
	if len(events) != 1 {
		t.Fatalf("review.result events = %d, want 1 (%+v)", len(events), rec.all())
	}
	e := events[0]
	if e.jobID != "review-1" {
		t.Errorf("event job = %q, want review-1", e.jobID)
	}
	for key, want := range map[string]string{
		"parent": reviewTaskID, "review": "review-1",
		"verdict": "approve", "round": "1",
	} {
		if e.data[key] != want {
			t.Errorf("event data %s = %q, want %q", key, e.data[key], want)
		}
	}
	if _, ok := e.data["fix"]; ok {
		t.Errorf("approve event carries a fix id: %q", e.data["fix"])
	}
	if n := len(fixChildren(t, store)); n != 0 {
		t.Errorf("fix children = %d, want 0 on approve", n)
	}
	if n := len(eventsOfType(rec, reviewEscalated)); n != 0 {
		t.Errorf("escalated events = %d, want 0 on approve", n)
	}
	j, err := store.Get(reviewTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Errorf("reviewed task status = %q, want done", j.Status)
	}
}

// TestSettleRequestChangesQueuesFix: round 1 of a cap of 2 — the fix
// child carries the card's fields (the reviewed task's instructions plus
// the reviewer's reason, its worktree and branch) and is in the ready
// list; review.result carries the fix id.
func TestSettleRequestChangesQueuesFix(t *testing.T) {
	l, store, rec := settleSetup(t,
		"VERDICT: request_changes\nThe widget test fails; fix the nil check.")
	l.deps.Config.ReviewMaxRounds = 2
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	fixes := fixChildren(t, store)
	if len(fixes) != 1 {
		t.Fatalf("fix children = %d, want 1", len(fixes))
	}
	f := fixes[0]
	if !strings.HasPrefix(f.ID, "fix-") || len(f.ID) != len("fix-")+8 {
		t.Errorf("fix id = %q, want \"fix-\" + 8 hex chars", f.ID)
	}
	if f.Title != "fix: build the widget (round 1)" {
		t.Errorf("fix title = %q", f.Title)
	}
	if f.Driver != agentjob.DriverLoop || f.Class != agentjob.ClassBuild || f.Source != "review" {
		t.Errorf("fix driver/class/source = %q/%q/%q, want loop/build/review",
			f.Driver, f.Class, f.Source)
	}
	if f.ParentID != reviewTaskID {
		t.Errorf("fix parent = %q, want %q (the review's parent)", f.ParentID, reviewTaskID)
	}
	if f.RootID != reviewTaskID {
		t.Errorf("fix root = %q, want %q", f.RootID, reviewTaskID)
	}
	if f.Workspace != "/ws/task-1" || f.Branch != "loop/task-1" {
		t.Errorf("fix workspace/branch = %q/%q, want the reviewed task's", f.Workspace, f.Branch)
	}
	if want := []string{"go test ./...", "bash -n run.sh"}; !reflect.DeepEqual(f.Acceptance, want) {
		t.Errorf("fix acceptance = %v, want %v", f.Acceptance, want)
	}
	for _, want := range []string{"do it", "The reviewer requested changes:",
		"The widget test fails; fix the nil check.",
		"Make these changes in this worktree and finish when the acceptance check passes."} {
		if !strings.Contains(f.Instructions, want) {
			t.Errorf("fix instructions missing %q:\n%s", want, f.Instructions)
		}
	}
	found := false
	for _, id := range readyIDs(l) {
		if id == f.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("fix child %s not in the ready list %v", f.ID, readyIDs(l))
	}
	events := eventsOfType(rec, reviewResult)
	if len(events) != 1 || events[0].data["verdict"] != "request_changes" ||
		events[0].data["fix"] != f.ID || events[0].data["round"] != "1" {
		t.Errorf("review.result events = %+v, want one request_changes with fix %s", events, f.ID)
	}
	if n := len(eventsOfType(rec, reviewEscalated)); n != 0 {
		t.Errorf("escalated events = %d, want 0 below the cap", n)
	}
}

// TestSettleRequestChangesAtCapEscalates: at the round cap a
// request_changes verdict takes the escalation path — no fix child, and
// a review.escalated event with the round-cap reason.
func TestSettleRequestChangesAtCapEscalates(t *testing.T) {
	l, store, rec := settleSetup(t, "VERDICT: request_changes\nFix the nil check.")
	l.deps.Config.ReviewMaxRounds = 1
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	if n := len(fixChildren(t, store)); n != 0 {
		t.Errorf("fix children = %d, want 0 at the cap", n)
	}
	events := eventsOfType(rec, reviewEscalated)
	if len(events) != 1 {
		t.Fatalf("review.escalated events = %d, want 1 (%+v)", len(events), rec.all())
	}
	e := events[0]
	if e.jobID != reviewTaskID {
		t.Errorf("event job = %q, want %q", e.jobID, reviewTaskID)
	}
	for key, want := range map[string]string{
		"root": reviewTaskID, "review": "review-1",
		"reason": "review_max_rounds reached",
	} {
		if e.data[key] != want {
			t.Errorf("event data %s = %q, want %q", key, e.data[key], want)
		}
	}
	if n := len(eventsOfType(rec, reviewResult)); n != 0 {
		t.Errorf("review.result events = %d, want 0 at the cap", n)
	}
}

// TestSettleMissingVerdictEscalates: a final message with no valid
// VERDICT line escalates with the missing-verdict reason and queues no
// fix child.
func TestSettleMissingVerdictEscalates(t *testing.T) {
	l, store, rec := settleSetup(t, "I looked at the diff but I am not sure how to judge it.")
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	if n := len(fixChildren(t, store)); n != 0 {
		t.Errorf("fix children = %d, want 0 on a missing verdict", n)
	}
	events := eventsOfType(rec, reviewEscalated)
	if len(events) != 1 {
		t.Fatalf("review.escalated events = %d, want 1 (%+v)", len(events), rec.all())
	}
	e := events[0]
	if e.data["root"] != reviewTaskID || e.data["review"] != "review-1" {
		t.Errorf("event data = %+v, want root %q and review review-1", e.data, reviewTaskID)
	}
	if want := "no valid VERDICT line in the reviewer's final message"; e.data["reason"] != want {
		t.Errorf("reason = %q, want %q", e.data["reason"], want)
	}
	if n := len(eventsOfType(rec, reviewResult)); n != 0 {
		t.Errorf("review.result events = %d, want 0 on a missing verdict", n)
	}
}

// ---- card l1-6-review-engine: the review backend ----

// l16Env builds a loop over a fresh store with a primary backend and a
// review backend (card l1-6): two fake engines, each with its own slot
// manager, ReviewEngine/ReviewSlots set on the Deps. The fake engines
// key a conversation on the first user message's content, so a job's
// instructions double as its script key.
func l16Env(t *testing.T) (*Loop, *agentjob.Store, *fake.Engine, *fake.Engine, *slot.Manager, *slot.Manager) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	jobs := func() *gateJobs { return &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}} }
	mainEng, revEng := fake.New(2), fake.New(2)
	mainSlots := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens}, mainEng, jobs())
	revSlots := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens}, revEng, jobs())
	l := New(Deps{
		Engine:       mainEng,
		Slots:        mainSlots,
		Registry:     ops.NewRegistry(),
		Store:        store,
		Config:       cfg,
		Now:          time.Now,
		ReviewEngine: revEng,
		ReviewSlots:  revSlots,
	})
	return l, store, mainEng, revEng, mainSlots, revSlots
}

// l16ReviewSpec is the review child a l1-6 test ticks: review-tagged,
// driver loop, and a want-model the registry does not know (the review
// backend wins over the device resolution regardless).
func l16ReviewSpec(id, instr string) agentjob.Spec {
	return agentjob.Spec{
		ID: id, Title: "review: the widget", Instructions: instr,
		Tags: []string{agentjob.TagReview}, Driver: agentjob.DriverLoop,
		Workspace: "/ws/" + id, WantModel: "review-model",
	}
}

// downReviewEngine wraps a fake engine whose Health always fails — the
// configured review engine that is down (card l1-6's fallback).
type downReviewEngine struct {
	*fake.Engine
}

func (downReviewEngine) Health(context.Context) error {
	return errors.New("review engine: unhealthy")
}

// TestReviewJobUsesReviewEngine: a review-tagged job ticks on the review
// backend — the review fake engine records the Chat call and the primary
// fake records none — and the job completes on the review engine's reply.
func TestReviewJobUsesReviewEngine(t *testing.T) {
	l, store, mainEng, revEng, _, _ := l16Env(t)
	const instr = "review the widget diff"
	if _, err := store.Ingest(l16ReviewSpec("review-1", instr)); err != nil {
		t.Fatal(err)
	}
	revEng.Script(instr, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "VERDICT: approve"},
		PromptTokens: 50, OutputTokens: 5,
	})
	if err := l.tick(context.Background(), "review-1"); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if uses := revEng.Timeline(); len(uses) != 1 || uses[0].Key != instr {
		t.Errorf("review engine timeline = %+v, want exactly the review chat", uses)
	}
	if uses := mainEng.Timeline(); len(uses) != 0 {
		t.Errorf("primary engine timeline = %+v, want no calls", uses)
	}
	j, err := store.Get("review-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Errorf("review job status = %q, want done", j.Status)
	}
}

// TestReviewEngineUnhealthyFallsBack: the review engine's Health errors,
// so the review still runs — in its fresh context, on the same model —
// on the primary backend for this tick.
func TestReviewEngineUnhealthyFallsBack(t *testing.T) {
	l, store, mainEng, revEng, _, _ := l16Env(t)
	l.deps.ReviewEngine = downReviewEngine{revEng}
	const instr = "review the widget diff"
	if _, err := store.Ingest(l16ReviewSpec("review-1", instr)); err != nil {
		t.Fatal(err)
	}
	mainEng.Script(instr, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "VERDICT: approve"},
		PromptTokens: 50, OutputTokens: 5,
	})
	if err := l.tick(context.Background(), "review-1"); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if uses := mainEng.Timeline(); len(uses) != 1 || uses[0].Key != instr {
		t.Errorf("primary engine timeline = %+v, want the fallback review chat", uses)
	}
	if uses := revEng.Timeline(); len(uses) != 0 {
		t.Errorf("review engine timeline = %+v, want no calls when unhealthy", uses)
	}
	j, err := store.Get("review-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Errorf("review job status = %q, want done on the fallback", j.Status)
	}
}

// TestBuildJobNeverUsesReviewEngine: a job without a review tag ticks on
// the primary backend even with a healthy review engine configured — the
// review backend serves review children and nobody else.
func TestBuildJobNeverUsesReviewEngine(t *testing.T) {
	l, store, mainEng, revEng, _, _ := l16Env(t)
	const instr = "build the widget"
	if _, err := store.Ingest(agentjob.Spec{
		ID: "build-1", Title: "build the widget", Instructions: instr,
		Driver: agentjob.DriverLoop, Workspace: "/ws/build-1",
	}); err != nil {
		t.Fatal(err)
	}
	mainEng.Script(instr, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 40, OutputTokens: 4,
	})
	if err := l.tick(context.Background(), "build-1"); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if uses := mainEng.Timeline(); len(uses) != 1 || uses[0].Key != instr {
		t.Errorf("primary engine timeline = %+v, want the build chat", uses)
	}
	if uses := revEng.Timeline(); len(uses) != 0 {
		t.Errorf("review engine timeline = %+v, want no calls for a build job", uses)
	}
}

// TestReviewLeaseFromReviewSlots: the review tick's lease comes from
// ReviewSlots — after the tick the review slot manager holds the job warm
// and the primary manager never saw a holder for it.
func TestReviewLeaseFromReviewSlots(t *testing.T) {
	l, store, _, revEng, mainSlots, revSlots := l16Env(t)
	const instr = "review the widget diff"
	if _, err := store.Ingest(l16ReviewSpec("review-1", instr)); err != nil {
		t.Fatal(err)
	}
	revEng.Script(instr, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "VERDICT: approve"},
		PromptTokens: 50, OutputTokens: 5,
	})
	if err := l.tick(context.Background(), "review-1"); err != nil {
		t.Fatalf("tick: %v", err)
	}
	// The review manager kept the job's slot warm through the release;
	// the primary manager's slots are all cold.
	warm := revSlots.Warm()
	if len(warm) != 1 {
		t.Fatalf("review slots warm = %+v, want exactly one slot held by the review job", warm)
	}
	for _, jobID := range warm {
		if jobID != "review-1" {
			t.Errorf("review slot warm holder = %q, want review-1", jobID)
		}
	}
	if w := mainSlots.Warm(); len(w) != 0 {
		t.Errorf("primary slots warm = %+v, want none — the primary manager saw no holder", w)
	}
	for _, r := range mainSlots.Resident() {
		if r.Job != "" || r.Running {
			t.Errorf("primary slot %d = %+v, want no job and not running", r.Slot, r)
		}
	}
}

// ---- card l1-7-review-instructions: the reviewer's first system message ----

// l1-7 wires the reviewer's instruction text into the review child's (and
// the fix child's) prompt: the conversation opens with the reviewer's
// system text instead of the builder's.
const (
	l17ReviewText  = "REVIEWER RULES: judge the task, do not redo it."
	l17ReviewText2 = "REVIEWER RULES v2: judge harder."
	l17BuilderText = "BUILDER BRIEF: work in the workspace and finish."
)

// l17Env builds a loop over a recording engine with Deps.Instructions
// and Deps.ReviewInstructions wired to distinguishable texts: the
// builder's and the reviewer's.
func l17Env(t *testing.T) (*Loop, *agentjob.Store, *recEngine, *fake.Engine) {
	t.Helper()
	eng := fake.New(1)
	rec := &recEngine{Engine: eng}
	l, store, _ := newTickEnv(t, rec)
	l.deps.Instructions = func(string) (string, error) { return l17BuilderText, nil }
	l.deps.ReviewInstructions = func(string) (string, error) { return l17ReviewText, nil }
	return l, store, rec, eng
}

// TestReviewPromptUsesReviewInstructions: the review child's and the fix
// child's conversation opens with the reviewer's instruction text — the
// fake engine's first system message is that text, not the builder's —
// and the text is cached once per job, so a provider change between
// prompts cannot alter a running review's prefix. A loop without
// ReviewInstructions runs review work with the normal instructions.
func TestReviewPromptUsesReviewInstructions(t *testing.T) {
	l, store, rec, eng := l17Env(t)
	const (
		reviewInstr = "review the widget diff"
		fixInstr    = "fix the widget per the review"
	)
	if _, err := store.Ingest(agentjob.Spec{
		ID: "review-p", Title: "review: the widget", Instructions: reviewInstr,
		Tags: []string{agentjob.TagReview}, Driver: agentjob.DriverLoop,
		Workspace: "/ws/review-p",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: "fix-p", Title: "fix: the widget", Instructions: fixInstr,
		Tags: []string{agentjob.TagReviewFix}, Driver: agentjob.DriverLoop,
		Workspace: "/ws/fix-p",
	}); err != nil {
		t.Fatal(err)
	}
	eng.Script(reviewInstr, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "VERDICT: approve"},
		PromptTokens: 50, OutputTokens: 5,
	})
	eng.Script(fixInstr, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "fixed"},
		PromptTokens: 40, OutputTokens: 4,
	})

	// The first prompt of the review job caches the reviewer's text.
	p1, err := l.prompt("review-p")
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if p1[0].Role != "system" || p1[0].Content != l17ReviewText {
		t.Fatalf("first message = %+v, want the reviewer's instruction text", p1[0])
	}

	// A provider change after that first prompt must not reach the
	// running review: the tick below still sends the cached v1 text.
	l.deps.ReviewInstructions = func(string) (string, error) { return l17ReviewText2, nil }

	if err := l.tick(context.Background(), "review-p"); err != nil {
		t.Fatalf("tick review: %v", err)
	}
	if err := l.tick(context.Background(), "fix-p"); err != nil {
		t.Fatalf("tick fix: %v", err)
	}

	reqs := rec.requests()
	if len(reqs) != 2 {
		t.Fatalf("chats = %d, want 2", len(reqs))
	}
	// The review child: the reviewer's text first (the cached v1), then
	// the fixed system message, then the job's instructions — and the
	// builder's text nowhere.
	rv := reqs[0].Messages
	if len(rv) < 3 {
		t.Fatalf("review prompt has %d messages, want at least 3", len(rv))
	}
	if rv[0].Role != "system" || rv[0].Content != l17ReviewText {
		t.Errorf("review child's first message = %+v, want the cached reviewer text", rv[0])
	}
	if rv[1].Role != "system" || rv[1].Content != systemPrompt {
		t.Errorf("review child's second message = %+v, want the fixed system prompt", rv[1])
	}
	if rv[2].Role != "user" || rv[2].Content != reviewInstr {
		t.Errorf("review child's third message = %+v, want the job's instructions", rv[2])
	}
	for i, m := range rv {
		if m.Content == l17BuilderText {
			t.Errorf("review child message %d carries the builder text, want the reviewer's", i)
		}
	}
	// The fix child opens with the reviewer's text too — its first prompt
	// runs after the provider change, so it caches and sends v2.
	fx := reqs[1].Messages
	if len(fx) < 3 {
		t.Fatalf("fix prompt has %d messages, want at least 3", len(fx))
	}
	if fx[0].Role != "system" || fx[0].Content != l17ReviewText2 {
		t.Errorf("fix child's first message = %+v, want the reviewer's text", fx[0])
	}

	// The nil case: a loop without ReviewInstructions runs the review
	// child with the normal instruction text.
	l2, store2, _ := newTickEnv(t, fake.New(1))
	l2.deps.Instructions = func(string) (string, error) { return l17BuilderText, nil }
	if _, err := store2.Ingest(agentjob.Spec{
		ID: "review-nil", Title: "review: the widget", Instructions: "review the nil case",
		Tags: []string{agentjob.TagReview}, Driver: agentjob.DriverLoop,
		Workspace: "/ws/review-nil",
	}); err != nil {
		t.Fatal(err)
	}
	msgs2, err := l2.prompt("review-nil")
	if err != nil {
		t.Fatalf("prompt (no ReviewInstructions): %v", err)
	}
	if msgs2[0].Role != "system" || msgs2[0].Content != l17BuilderText {
		t.Errorf("review child's first message without ReviewInstructions = %+v, want the normal instruction text", msgs2[0])
	}
}

// TestBuildPromptUnchanged: a job that is neither a review child nor a
// fix child is untouched by Deps.ReviewInstructions — with Instructions
// wired its prompt still opens with the builder's text, and a loop that
// wires only ReviewInstructions keeps the old shape (the fixed system
// message first).
func TestBuildPromptUnchanged(t *testing.T) {
	l, _, _, _ := l17Env(t)
	msgs, err := l.prompt(tickJobID)
	if err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if len(msgs) < 3 {
		t.Fatalf("prompt has %d messages, want at least 3", len(msgs))
	}
	if msgs[0].Role != "system" || msgs[0].Content != l17BuilderText {
		t.Errorf("build job's first message = %+v, want the builder text", msgs[0])
	}
	if msgs[1].Role != "system" || msgs[1].Content != systemPrompt {
		t.Errorf("build job's second message = %+v, want the fixed system prompt", msgs[1])
	}
	if msgs[2].Role != "user" || msgs[2].Content != tickInstructions {
		t.Errorf("build job's third message = %+v, want the job's instructions", msgs[2])
	}

	// A loop that wires only ReviewInstructions leaves the build job at
	// the old shape: no instruction text at all.
	l2, _, _ := newTickEnv(t, fake.New(1))
	l2.deps.ReviewInstructions = func(string) (string, error) { return l17ReviewText, nil }
	msgs2, err := l2.prompt(tickJobID)
	if err != nil {
		t.Fatalf("prompt (ReviewInstructions only): %v", err)
	}
	if msgs2[0].Role != "system" || msgs2[0].Content != systemPrompt {
		t.Errorf("build job's first message = %+v, want the fixed system prompt", msgs2[0])
	}
}

// testHintsHeader is the first line of the hints section fixmem.Hints
// builds; the l2-6 tests look for it verbatim (the constant itself is
// unexported in runtime/fixmem).
const testHintsHeader = "Hints from past fixes (they are hints, not truth - verify each before relying on it):"

// hintsSetup builds the settle environment for a request_changes verdict
// carrying reason, with a temp-file fixmem store (card l2-6-hints)
// seeded with recs on the loop's deps.
func hintsSetup(t *testing.T, reason string, recs ...fixmem.Record) (*Loop, *agentjob.Store) {
	t.Helper()
	l, store, _ := settleSetup(t, "VERDICT: request_changes\n"+reason)
	l.deps.Config.ReviewMaxRounds = 2
	fs, err := fixmem.Open(filepath.Join(t.TempDir(), "fixmem.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) > 0 {
		if err := fs.Save(recs); err != nil {
			t.Fatal(err)
		}
	}
	l.deps.Memory = fs
	return l, store
}

// settleAndFixInstructions runs settleReview and returns the one fix
// child's instructions.
func settleAndFixInstructions(t *testing.T, l *Loop, store *agentjob.Store) string {
	t.Helper()
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	fixes := fixChildren(t, store)
	if len(fixes) != 1 {
		t.Fatalf("fix children = %d, want 1", len(fixes))
	}
	return fixes[0].Instructions
}

// TestFixChildGetsMatchingHints: a record whose symptom overlaps the
// reviewer's reason rides into the fix child's instructions as a hint
// after the reviewer section — the header, the record's symptom line
// and the fix that worked (card l2-6-hints).
func TestFixChildGetsMatchingHints(t *testing.T) {
	reason := "The widget test fails with a nil pointer dereference; fix the nil check."
	rec := fixmem.Record{
		Symptom:    "widget test fails: nil pointer dereference in the nil check",
		Fix:        "guard the pointer before dereferencing in the widget loader",
		Confidence: 0.7,
		UpdatedAt:  time.Now().UTC(),
	}
	l, store := hintsSetup(t, reason, rec)
	instructions := settleAndFixInstructions(t, l, store)
	for _, want := range []string{
		testHintsHeader,
		"- widget test fails: nil pointer dereference in the nil check",
		"  worked: guard the pointer before dereferencing in the widget loader",
		"  confidence: 0.70",
	} {
		if !strings.Contains(instructions, want) {
			t.Errorf("fix instructions missing %q:\n%s", want, instructions)
		}
	}
	// The hints section comes after the reviewer section, not before.
	i := strings.Index(instructions, "The reviewer requested changes:")
	j := strings.Index(instructions, testHintsHeader)
	if i < 0 || j <= i {
		t.Errorf("hint header (%d) does not follow the reviewer section (%d)", j, i)
	}
}

// TestFixChildNoHintsWhenNothingMatches: records that share no tokens
// with the reviewer's reason stay out of the fix child's instructions —
// an empty hints section is never appended (card l2-6-hints).
func TestFixChildNoHintsWhenNothingMatches(t *testing.T) {
	rec := fixmem.Record{
		Symptom:    "database migration times out under heavy write load",
		Fix:        "batch the migration writes",
		Confidence: 0.5,
	}
	l, store := hintsSetup(t, "The widget test fails with a nil pointer; fix the nil check.", rec)
	instructions := settleAndFixInstructions(t, l, store)
	if strings.Contains(instructions, testHintsHeader) {
		t.Errorf("instructions carry a hints section although nothing matches:\n%s", instructions)
	}
	if strings.Contains(instructions, "batch the migration writes") {
		t.Errorf("instructions carry the unrelated record's fix:\n%s", instructions)
	}
}

// TestFixChildNoHintsWhenMemoryNil: with no fix-memory store on the
// loop, the fix child's instructions keep the L1.5 shape — no hints
// section, whatever the reason reads (card l2-6-hints).
func TestFixChildNoHintsWhenMemoryNil(t *testing.T) {
	l, store, _ := settleSetup(t, "VERDICT: request_changes\n"+
		"The widget test fails with a nil pointer; fix the nil check.")
	l.deps.Config.ReviewMaxRounds = 2
	if l.deps.Memory != nil {
		t.Fatal("precondition: deps.Memory starts nil on a settleSetup loop")
	}
	instructions := settleAndFixInstructions(t, l, store)
	if strings.Contains(instructions, testHintsHeader) {
		t.Errorf("instructions carry a hints section although the loop has no memory:\n%s", instructions)
	}
}

// TestFixChildHintsCappedAtThree: five matching records ride at most
// three at a time — Match's n bound shows as exactly three '- ' symptom
// lines in the hints section (card l2-6-hints).
func TestFixChildHintsCappedAtThree(t *testing.T) {
	var recs []fixmem.Record
	for _, variant := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		recs = append(recs, fixmem.Record{
			Symptom:    "widget test fails nil pointer check variant " + variant,
			Fix:        "fix variant " + variant,
			Confidence: 0.5,
		})
	}
	l, store := hintsSetup(t, "The widget test fails with a nil pointer; fix the nil check.", recs...)
	instructions := settleAndFixInstructions(t, l, store)
	if !strings.Contains(instructions, testHintsHeader) {
		t.Fatalf("instructions lack the hints section:\n%s", instructions)
	}
	symptomLines := 0
	for _, line := range strings.Split(instructions, "\n") {
		if strings.HasPrefix(line, "- ") {
			symptomLines++
		}
	}
	if symptomLines != 3 {
		t.Errorf("'- ' symptom lines = %d, want 3 (five records, capped at three):\n%s",
			symptomLines, instructions)
	}
}

// ---- card l2-7-outcome: the verdict feeds the fix memory ----

// outcomeSymptom is the reviewer-reason section the fix child's
// instructions carry in the l2-7 outcome tests; the records the tests
// assert on are keyed on its normalized form.
const outcomeSymptom = "widget test fails: nil pointer dereference in the nil check"

// outcomeSetup builds the settle environment for a review whose parent is
// a fix child (card l2-7-outcome): a fix child "fix-1" whose instructions
// carry outcomeSymptom as the reviewer section and whose summary is
// summary, and a done review "review-1" answering with finalText. The
// loop's fix-memory store is a fresh temp file seeded with recs.
func outcomeSetup(t *testing.T, finalText, summary string, recs ...fixmem.Record) (*Loop, *agentjob.Store, *fixmem.Store) {
	t.Helper()
	l, store := reviewSetup(t)
	l.deps.Config.ReviewMaxRounds = 2
	instr := "do it\n\nThe reviewer requested changes:\n" + outcomeSymptom +
		"\nMake these changes in this worktree and finish when the acceptance check passes.\n"
	if _, err := store.Ingest(agentjob.Spec{
		ID: "fix-1", Title: "fix: the nil check", Instructions: instr,
		Tags: []string{agentjob.TagReviewFix}, Driver: "loop",
	}); err != nil {
		t.Fatal(err)
	}
	fj, err := store.Get("fix-1")
	if err != nil {
		t.Fatal(err)
	}
	fj.State.Summary = summary
	fj.Status = agentjob.Done
	if err := store.SetStatus("fix-1", fj.State); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: "review-1", Title: "review: the fix", Driver: "loop",
		Tags: []string{agentjob.TagReview}, ParentID: "fix-1", RootID: "fix-1",
	}); err != nil {
		t.Fatal(err)
	}
	rj, err := store.Get("review-1")
	if err != nil {
		t.Fatal(err)
	}
	rj.Status = agentjob.Done
	if err := store.SetStatus("review-1", rj.State); err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(assistantContent{Content: finalText})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMessages("review-1",
		agentjob.LoopMessage{Role: "assistant", Content: content}); err != nil {
		t.Fatal(err)
	}
	fs, err := fixmem.Open(filepath.Join(t.TempDir(), "fixmem.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) > 0 {
		if err := fs.Save(recs); err != nil {
			t.Fatal(err)
		}
	}
	l.deps.Memory = fs
	return l, store, fs
}

// outcomeRecord loads the store and returns the record for the symptom,
// failing the test when there is none.
func outcomeRecord(t *testing.T, fs *fixmem.Store, symptom string) fixmem.Record {
	t.Helper()
	recs, err := fs.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Symptom == symptom {
			return r
		}
	}
	t.Fatalf("no record for symptom %q (store has %d)", symptom, len(recs))
	return fixmem.Record{}
}

func TestApproveFixUpdatesMemory(t *testing.T) {
	summary := "guard the pointer before dereferencing in the widget loader"
	l, _, fs := outcomeSetup(t, "LGTM, the nil check is fixed.\nVERDICT: approve\n", summary)
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	r := outcomeRecord(t, fs, fixmem.Normalize(outcomeSymptom))
	if r.Fix != summary {
		t.Errorf("Fix = %q, want %q", r.Fix, summary)
	}
	if r.Successes != 1 || r.Fails != 0 {
		t.Errorf("successes/fails = %d/%d, want 1/0", r.Successes, r.Fails)
	}
	if math.Abs(r.Confidence-0.6) > 1e-9 {
		t.Errorf("confidence = %v, want 0.6", r.Confidence)
	}
}

func TestResentFixRecordsFailure(t *testing.T) {
	earlierFix := "the fix that worked the first time"
	l, _, fs := outcomeSetup(t,
		"VERDICT: request_changes\nThe nil check is still wrong; fix it again.",
		"a new summary that must not overwrite the earlier fix",
		fixmem.Record{Symptom: fixmem.Normalize(outcomeSymptom), Fix: earlierFix, Confidence: 0.5})
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	r := outcomeRecord(t, fs, fixmem.Normalize(outcomeSymptom))
	if r.Fails != 1 {
		t.Errorf("fails = %d, want 1", r.Fails)
	}
	if math.Abs(r.Confidence-0.4) > 1e-9 {
		t.Errorf("confidence = %v, want 0.4", r.Confidence)
	}
	if r.Fix != earlierFix {
		t.Errorf("Fix = %q, want the earlier fix %q kept", r.Fix, earlierFix)
	}
}

func TestEscalatedFixRecordsFailure(t *testing.T) {
	l, _, fs := outcomeSetup(t,
		"VERDICT: escalate\nI cannot tell what is wrong; escalating.",
		"a summary of the escalated fix attempt",
		fixmem.Record{Symptom: fixmem.Normalize(outcomeSymptom), Confidence: 0.5})
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	r := outcomeRecord(t, fs, fixmem.Normalize(outcomeSymptom))
	if r.Fails != 1 {
		t.Errorf("fails = %d, want 1", r.Fails)
	}
	if math.Abs(r.Confidence-0.4) > 1e-9 {
		t.Errorf("confidence = %v, want 0.4", r.Confidence)
	}
}

func TestOutcomeIgnoredForOrdinaryTasks(t *testing.T) {
	l, _, _ := settleSetup(t, "LGTM.\nVERDICT: approve\n")
	fs, err := fixmem.Open(filepath.Join(t.TempDir(), "fixmem.json"))
	if err != nil {
		t.Fatal(err)
	}
	l.deps.Memory = fs
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	recs, err := fs.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Errorf("records = %d, want 0 for an approve of an ordinary task", len(recs))
	}
}

func TestOutcomeRedactsAndClips(t *testing.T) {
	const secret = "sk-FAKE-secret-token-12345"
	summary := secret + strings.Repeat("x", 800-len([]rune(secret)))
	l, _, fs := outcomeSetup(t, "LGTM.\nVERDICT: approve\n", summary)
	l.deps.Redact = strings.NewReplacer(secret, "[REDACTED]").Replace
	if err := l.settleReview("review-1"); err != nil {
		t.Fatalf("settleReview: %v", err)
	}
	r := outcomeRecord(t, fs, fixmem.Normalize(outcomeSymptom))
	if strings.Contains(r.Fix, secret) {
		t.Errorf("stored Fix carries the secret: %q", r.Fix)
	}
	if !strings.Contains(r.Fix, "[REDACTED]") {
		t.Errorf("stored Fix lacks the redaction marker: %q", r.Fix)
	}
	if n := len([]rune(r.Fix)); n > 500 {
		t.Errorf("stored Fix = %d runes, want <= 500", n)
	}
}
