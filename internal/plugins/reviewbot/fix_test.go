package reviewbot

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// loopEnv is the review-loop fixture: a plugin wired to a temp job store
// and a temp reviewstate dir, so a changes_requested verdict can find
// the job that wrote the branch and the record the round counter lives
// on. maxRounds defaults to 3 (config/review.yaml's value).
type loopEnv struct {
	env     *fakeEnv
	p       *Plugin
	store   *agentjob.Store
	records string
}

func newLoopEnv(t *testing.T, stored map[string]any) *loopEnv {
	t.Helper()
	env := &fakeEnv{
		values: plugin.Resolve((*Plugin)(nil).Manifest(), stored),
		logs:   &bytes.Buffer{},
	}
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open job store: %v", err)
	}
	env.store = store
	records := t.TempDir()
	p := &Plugin{
		stateDir:    t.TempDir(),
		request:     &fakeRequester{jobID: "job-1"},
		store:       store,
		records:     records,
		maxRoundsFn: func() int { return 3 },
	}
	return &loopEnv{env: env, p: p, store: store, records: records}
}

// saveRecord writes the PR's review record.
func (l *loopEnv) saveRecord(t *testing.T, rec reviewstate.Record) {
	t.Helper()
	if err := reviewstate.Save(l.records, rec); err != nil {
		t.Fatal(err)
	}
}

// addJob puts a job in the queue with the branch and driver given.
func (l *loopEnv) addJob(t *testing.T, id, branch, driver string, created time.Time) {
	t.Helper()
	added, err := l.store.Ingest(agentjob.Spec{
		ID: id, Branch: branch, Driver: driver,
		Class: agentjob.ClassBuild, CreatedAt: created,
	})
	if err != nil || !added {
		t.Fatalf("ingest %s: added=%v err=%v", id, added, err)
	}
}

// reviewBody builds one github.pull_request_review webhook payload.
func reviewBody(number int, repo, reviewer, state, headSHA, headRef, author string) []byte {
	return []byte(fmt.Sprintf(`{
	  "action": "submitted",
	  "number": %d,
	  "pull_request": {
	    "number": %d,
	    "title": "feat: a thing",
	    "html_url": "https://github.com/%s/pull/%d",
	    "draft": false,
	    "merged": false,
	    "user": {"login": %q, "type": "User"},
	    "head": {"ref": %q, "sha": %q, "repo": {"full_name": %q}},
	    "base": {"ref": "main", "sha": "base0", "repo": {"full_name": %q}}
	  },
	  "repository": {"full_name": %q},
	  "review": {"state": %q, "user": {"login": %q}}
	}`, number, number, repo, number, author, headRef, headSHA, repo, repo, repo, state, reviewer))
}

func reviewDelivery(body []byte) plugin.Delivery {
	return plugin.Delivery{
		RoutingKey: "github.pull_request_review",
		Body:       body,
		MessageID:  "msg-review-1",
		Attempt:    1,
	}
}

func jobsOf(t *testing.T, store *agentjob.Store, prefix string) []agentjob.Job {
	t.Helper()
	jobs, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []agentjob.Job
	for _, j := range jobs {
		if strings.HasPrefix(j.ID, prefix) {
			out = append(out, j)
		}
	}
	return out
}

// TestChangesRequestedQueuesFixJob is the card's first fixture: a
// changes_requested review from the bot login on a branch whose author
// job ran on sonnet queues rvfix-<pr>-r<round> on that driver.
func TestChangesRequestedQueuesFixJob(t *testing.T) {
	const repo = "test/repo"
	body := reviewBody(12, repo, "jarvis-review-bot[bot]", "changes_requested", "sha-fix", "jarvis/thing", "nathan")

	for _, tc := range []struct {
		name       string
		fixDriver  string
		wantDriver string
	}{
		{"fix_driver same keeps the author's driver", "same", "sonnet"},
		{"fix_driver local always local", "local", "local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLoopEnv(t, map[string]any{
				"repos":      []string{repo},
				"fix_driver": tc.fixDriver,
			})
			l.saveRecord(t, reviewstate.Record{PR: 12, Branch: "jarvis/thing", Rounds: 1, LastReviewID: 99})
			l.addJob(t, "jobdb-3", "jarvis/thing", "sonnet", time.Now().UTC().Add(-time.Hour))
			l.addJob(t, "rvfix-11-r1", "jarvis/other", "opus", time.Now().UTC())

			if err := l.p.Handle(context.Background(), reviewDelivery(body), l.env); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			fixes := jobsOf(t, l.store, "rvfix-12-")
			if len(fixes) != 1 {
				t.Fatalf("rvfix jobs = %d (%v), want 1", len(fixes), fixes)
			}
			got := fixes[0]
			if got.ID != "rvfix-12-r1" {
				t.Errorf("job id = %q, want rvfix-12-r1", got.ID)
			}
			if got.Driver != tc.wantDriver {
				t.Errorf("driver = %q, want %q", got.Driver, tc.wantDriver)
			}
			if got.Branch != "jarvis/thing" {
				t.Errorf("branch = %q, want jarvis/thing", got.Branch)
			}
			if got.Class != agentjob.ClassBuild || got.Priority != 500 {
				t.Errorf("class/priority = %s/%d, want build/500", got.Class, got.Priority)
			}
			if !strings.Contains(got.Title, "fix review round 1") {
				t.Errorf("title = %q", got.Title)
			}
			for _, want := range []string{"PR #12", "jarvis/thing", "repos/test/repo/pulls/12/reviews/99", "Do not open a new PR"} {
				if !strings.Contains(got.Instructions, want) {
					t.Errorf("instructions do not mention %q:\n%s", want, got.Instructions)
				}
			}
			if l.env.notified != nil {
				t.Errorf("unexpected DMs: %v", l.env.notified)
			}
			if !strings.Contains(l.env.logs.String(), "changes requested → rvfix-12-r1") {
				t.Errorf("no changes-requested log line in %q", l.env.logs.String())
			}
		})
	}
}

// TestChangesRequestedTwiceQueuesOneJob: the id is per round, so a
// re-delivered review event cannot queue a second fix job.
func TestChangesRequestedTwiceQueuesOneJob(t *testing.T) {
	const repo = "test/repo"
	l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
	l.saveRecord(t, reviewstate.Record{PR: 12, Rounds: 1})
	l.addJob(t, "jobdb-3", "jarvis/thing", "sonnet", time.Now().UTC())
	body := reviewDelivery(reviewBody(12, repo, "jarvis-review-bot[bot]", "changes_requested", "sha-fix", "jarvis/thing", "nathan"))

	for i := 0; i < 2; i++ {
		if err := l.p.Handle(context.Background(), body, l.env); err != nil {
			t.Fatalf("Handle %d: %v", i, err)
		}
	}
	if got := jobsOf(t, l.store, "rvfix-"); len(got) != 1 {
		t.Errorf("rvfix jobs = %d (%v), want 1", len(got), got)
	}
}

// TestReviewFromAnotherUserSkips: a review that is not the review App's
// is ignored (skip not-bot), and the repo allow-list applies too.
func TestReviewFromAnotherUserSkips(t *testing.T) {
	const repo = "test/repo"
	cases := []struct {
		name     string
		reviewer string
		repo     string
	}{
		{"another user", "nathan", repo},
		{"another repo", "jarvis-review-bot[bot]", "other/repo"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
			l.saveRecord(t, reviewstate.Record{PR: 12, Rounds: 1})
			l.addJob(t, "jobdb-3", "jarvis/thing", "sonnet", time.Now().UTC())
			body := reviewBody(12, tc.repo, tc.reviewer, "changes_requested", "sha-fix", "jarvis/thing", "nathan")

			if err := l.p.Handle(context.Background(), reviewDelivery(body), l.env); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			lines := skipLines(t, l.env)
			if len(lines) != 1 || !strings.Contains(lines[0], "not-bot") {
				t.Errorf("skip lines = %v, want exactly one not-bot", lines)
			}
			if got := jobsOf(t, l.store, "rvfix-"); len(got) != 0 {
				t.Errorf("rvfix jobs queued: %v", got)
			}
		})
	}
}

// TestRoundCapDMsAndStops: at max_rounds the bot DMs the owner once and
// queues nothing more.
func TestRoundCapDMsAndStops(t *testing.T) {
	const repo = "test/repo"
	l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
	l.saveRecord(t, reviewstate.Record{PR: 12, Rounds: 3})
	l.addJob(t, "jobdb-3", "jarvis/thing", "sonnet", time.Now().UTC())
	body := reviewDelivery(reviewBody(12, repo, "jarvis-review-bot[bot]", "changes_requested", "sha-fix", "jarvis/thing", "nathan"))

	for i := 0; i < 2; i++ {
		if err := l.p.Handle(context.Background(), body, l.env); err != nil {
			t.Fatalf("Handle %d: %v", i, err)
		}
	}
	if len(l.env.notified) != 1 {
		t.Errorf("notified %d times (%v), want 1", len(l.env.notified), l.env.notified)
	}
	if got := jobsOf(t, l.store, "rvfix-"); len(got) != 0 {
		t.Errorf("rvfix jobs queued at the cap: %v", got)
	}
	if _, err := os.Stat(filepath.Join(l.p.stateDir, "roundcap-12")); err != nil {
		t.Errorf("round cap marker not written: %v", err)
	}
}

// TestSynchronizeWaitsForTheFixJob: a push onto a PR the bot asked for
// changes on earns the next round only once the fix job is done.
func TestSynchronizeWaitsForTheFixJob(t *testing.T) {
	const repo = "test/repo"
	l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
	l.saveRecord(t, reviewstate.Record{PR: 12, Rounds: 1, LastVerdict: "changes_requested"})
	l.addJob(t, "jobdb-3", "jarvis/thing", "sonnet", time.Now().UTC())
	l.addJob(t, "rvfix-12-r1", "jarvis/thing", "local", time.Now().UTC())
	body := delivery(prBody(12, repo, "nathan", false, "sha-new", "jarvis/thing", "synchronize"))

	// The fix job is still ready: no review request, one author-working
	// skip.
	if err := l.p.Handle(context.Background(), body, l.env); err != nil {
		t.Fatalf("Handle while ready: %v", err)
	}
	if req := l.p.request.(*fakeRequester); len(req.calls) != 0 {
		t.Errorf("RequestReviewMode called %d times while the fix job is ready", len(req.calls))
	}
	lines := skipLines(t, l.env)
	if len(lines) != 1 || !strings.Contains(lines[0], "author-working") {
		t.Errorf("skip lines = %v, want exactly one author-working", lines)
	}

	// The fix job is done: the next round is requested.
	if err := l.store.SetStatus("rvfix-12-r1", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if err := l.p.Handle(context.Background(), body, l.env); err != nil {
		t.Fatalf("Handle after done: %v", err)
	}
	req := l.p.request.(*fakeRequester)
	if len(req.calls) != 1 {
		t.Fatalf("RequestReviewMode called %d times, want 1", len(req.calls))
	}
	if req.calls[0].pr != 12 || req.calls[0].head != "sha-new" || req.calls[0].mode != "bot" {
		t.Errorf("RequestReviewMode call = %+v", req.calls[0])
	}
}

// TestSynchronizeWithoutChangesRequestedIsUnchanged: a push on a PR the
// bot has not asked for changes on keeps plg-12's behaviour — the
// request goes out, no gate.
func TestSynchronizeWithoutChangesRequestedIsUnchanged(t *testing.T) {
	const repo = "test/repo"
	l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
	body := delivery(prBody(12, repo, "nathan", false, "sha-new", "jarvis/thing", "synchronize"))

	if err := l.p.Handle(context.Background(), body, l.env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if req := l.p.request.(*fakeRequester); len(req.calls) != 1 {
		t.Errorf("RequestReviewMode called %d times, want 1", len(req.calls))
	}
	if lines := skipLines(t, l.env); len(lines) != 0 {
		t.Errorf("unexpected skip lines: %v", lines)
	}
}

// TestApprovalDMsOncePerHead: the same approval delivered twice at one
// SHA DMs the owner once; a new head DMs again.
func TestApprovalDMsOncePerHead(t *testing.T) {
	const repo = "test/repo"
	l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
	l.saveRecord(t, reviewstate.Record{PR: 12, Rounds: 2})
	body := reviewDelivery(reviewBody(12, repo, "jarvis-review-bot[bot]", "approved", "sha-good", "jarvis/thing", "nathan"))

	for i := 0; i < 2; i++ {
		if err := l.p.Handle(context.Background(), body, l.env); err != nil {
			t.Fatalf("Handle %d: %v", i, err)
		}
	}
	if len(l.env.notified) != 1 {
		t.Fatalf("notified %d times (%v), want 1", len(l.env.notified), l.env.notified)
	}
	if !strings.Contains(l.env.notified[0], "PR #12 approved") || !strings.Contains(l.env.notified[0], "round 2") {
		t.Errorf("DM = %q", l.env.notified[0])
	}

	// A different head is a new approval.
	body2 := reviewDelivery(reviewBody(12, repo, "jarvis-review-bot[bot]", "approved", "sha-better", "jarvis/thing", "nathan"))
	if err := l.p.Handle(context.Background(), body2, l.env); err != nil {
		t.Fatalf("Handle new head: %v", err)
	}
	if len(l.env.notified) != 2 {
		t.Errorf("notified %d times after a new head, want 2", len(l.env.notified))
	}
}

// TestCommentedReviewDoesNothing: a comment is not a verdict.
func TestCommentedReviewDoesNothing(t *testing.T) {
	const repo = "test/repo"
	l := newLoopEnv(t, map[string]any{"repos": []string{repo}})
	body := reviewDelivery(reviewBody(12, repo, "jarvis-review-bot[bot]", "commented", "sha-x", "jarvis/thing", "nathan"))

	if err := l.p.Handle(context.Background(), body, l.env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := jobsOf(t, l.store, "rvfix-"); len(got) != 0 {
		t.Errorf("rvfix jobs queued: %v", got)
	}
	if l.env.notified != nil {
		t.Errorf("unexpected DMs: %v", l.env.notified)
	}
	if lines := skipLines(t, l.env); len(lines) != 0 {
		t.Errorf("unexpected skip lines: %v", lines)
	}
}
