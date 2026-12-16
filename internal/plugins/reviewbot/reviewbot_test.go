package reviewbot

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// fakeRequester records the RequestReviewMode calls (the fake the
// plan's fixture table asks for: the success path asserts it was
// called once with the parsed PR, in bot mode).
type fakeRequester struct {
	calls []reviewCall
	jobID string // what RequestReviewMode returns as the job id
	held  bool
	err   error
}

type reviewCall struct {
	pr       int
	branch   string
	reviewer string
	plane    string
	head     string
	mode     string
}

func (f *fakeRequester) RequestReviewMode(_ context.Context, pr int, branch, reviewer, planeItem, head, mode string) (string, bool, error) {
	f.calls = append(f.calls, reviewCall{pr, branch, reviewer, planeItem, head, mode})
	return f.jobID, f.held, f.err
}

// fakeEnv is the plugin.Env test double: values resolve through the
// manifest defaults, Notify messages are recorded, and the log goes to
// a buffer so the one-skip-line rule is assertable.
type fakeEnv struct {
	values   plugin.Values
	notified []string
	logs     *bytes.Buffer
	// store, when set, is where Enqueue and Job go: the real store
	// semantics (Ingest is idempotent on the id, Get misses with
	// os.ErrNotExist), which is what the review-loop tests assert.
	store *agentjob.Store
}

func (f *fakeEnv) Values() plugin.Values                      { return f.values }
func (f *fakeEnv) Publish(context.Context, queue.Event) error { return nil }
func (f *fakeEnv) Enqueue(sp agentjob.Spec) (bool, error) {
	if f.store == nil {
		return false, nil
	}
	return f.store.Ingest(sp)
}
func (f *fakeEnv) Job(id string) (agentjob.Job, error) {
	if f.store == nil {
		return agentjob.Job{}, os.ErrNotExist
	}
	return f.store.Get(id)
}
func (f *fakeEnv) Wake(string, string) error         { return nil }
func (f *fakeEnv) BoardComment(string, string) error { return nil }
func (f *fakeEnv) Notify(_ context.Context, text string) error {
	f.notified = append(f.notified, text)
	return nil
}
func (f *fakeEnv) Redis() *redis.Client { return nil }
func (f *fakeEnv) Log() *slog.Logger {
	return slog.New(slog.NewTextHandler(f.logs, nil))
}

func newEnv(t *testing.T, stored map[string]any) (*fakeEnv, *Plugin) {
	t.Helper()
	f := &fakeEnv{
		values: plugin.Resolve((*Plugin)(nil).Manifest(), stored),
		logs:   &bytes.Buffer{},
	}
	p := &Plugin{stateDir: t.TempDir(), request: &fakeRequester{jobID: "job-1"}}
	return f, p
}

// prBody builds one github.pull_request webhook payload.
func prBody(number int, repo, author string, draft bool, headSHA, headRef, action string) []byte {
	return []byte(fmt.Sprintf(`{
	  "action": %q,
	  "number": %d,
	  "pull_request": {
	    "number": %d,
	    "title": "feat: a thing",
	    "html_url": "https://github.com/%s/pull/%d",
	    "draft": %v,
	    "merged": false,
	    "user": {"login": %q, "type": "User"},
	    "head": {"ref": %q, "sha": %q, "repo": {"full_name": %q}},
	    "base": {"ref": "main", "sha": "base0", "repo": {"full_name": %q}}
	  },
	  "repository": {"full_name": %q}
	}`, action, number, number, repo, number, draft, author, headRef, headSHA, repo, repo, repo))
}

func delivery(body []byte) plugin.Delivery {
	return plugin.Delivery{
		RoutingKey: "github.pull_request",
		Body:       body,
		MessageID:  "msg-1",
		Attempt:    1,
	}
}

func skipLines(t *testing.T, f *fakeEnv) []string {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(f.logs.String(), "\n") {
		if strings.Contains(l, "review-bot: skip") {
			lines = append(lines, l)
		}
	}
	return lines
}

func TestManifest(t *testing.T) {
	m := New().Manifest()
	if err := plugin.ValidateManifest(m); err != nil {
		t.Fatalf("manifest does not validate: %v", err)
	}
	if m.ID != "review-bot" {
		t.Errorf("id = %q, want review-bot", m.ID)
	}
	if len(m.Listens) != 3 || m.Listens[0] != "github.pull_request" ||
		m.Listens[1] != "github.pull_request_review" || m.Listens[2] != "sched.hourly.tick" {
		t.Errorf("listens = %v, want [github.pull_request github.pull_request_review sched.hourly.tick]", m.Listens)
	}
	if m.DefaultEnabled {
		t.Error("defaultEnabled = true, want false (opt-in)")
	}
	keys := map[string]plugin.Field{}
	for _, f := range m.Settings {
		keys[f.Key] = f
	}
	for _, key := range []string{"repos", "reviewer", "max_reviews_per_day", "dm_chat_id", "bot_login", "fix_driver"} {
		if _, ok := keys[key]; !ok {
			t.Errorf("settings missing field %q", key)
		}
	}
	if keys["fix_driver"].Default != "same" || !slices.Equal(keys["fix_driver"].Options, []string{"same", "local"}) {
		t.Errorf("fix_driver = default %q options %v, want same / [same local]",
			keys["fix_driver"].Default, keys["fix_driver"].Options)
	}
	if keys["bot_login"].Default != "jarvis-review-bot[bot]" {
		t.Errorf("bot_login default = %q", keys["bot_login"].Default)
	}
	if keys["max_reviews_per_day"].Type != plugin.TypeInt {
		t.Errorf("max_reviews_per_day type = %q, want int", keys["max_reviews_per_day"].Type)
	}
	if keys["reviewer"].Type != plugin.TypeEnum {
		t.Errorf("reviewer type = %q, want enum", keys["reviewer"].Type)
	}
}

// TestHandleFilters is the fixture table: every filter branch skips with
// exactly one log line and no review request; the success path requests
// once with the parsed PR.
func TestHandleFilters(t *testing.T) {
	const (
		repo   = "test/repo"
		number = 42
		head   = "sha-abc"
		branch = "jarvis/thing"
	)
	stored := map[string]any{"repos": []string{repo}, "max_reviews_per_day": float64(3)}

	cases := []struct {
		name     string
		body     []byte
		setup    func(t *testing.T, dir string) // marker files pre-seeded
		wantReq  int
		reason   string // expected skip reason, "" when a request is expected
		notifies int
	}{
		{
			name:   "repo not in allow-list",
			body:   prBody(number, "other/repo", "nathan", false, head, branch, "ready_for_review"),
			reason: "repo not in allow-list",
		},
		{
			name:   "bot author",
			body:   prBody(number, repo, "thisappismakingajarvis[bot]", false, head, branch, "opened"),
			reason: "bot author",
		},
		{
			name:   "draft",
			body:   prBody(number, repo, "nathan", true, head, branch, "opened"),
			reason: "draft",
		},
		{
			name: "already reviewed",
			body: prBody(number, repo, "nathan", false, head, branch, "synchronize"),
			setup: func(t *testing.T, dir string) {
				t.Helper()
				if err := writeMarker(filepath.Join(dir, "reviewed-42"), "sha-abc"); err != nil {
					t.Fatal(err)
				}
			},
			reason: "already reviewed",
		},
		{
			name: "daily cap reached",
			body: prBody(number, repo, "nathan", false, head, branch, "ready_for_review"),
			setup: func(t *testing.T, dir string) {
				t.Helper()
				count := filepath.Join(dir, "count-"+time.Now().UTC().Format("2006-01-02"))
				if err := writeMarker(count, "3"); err != nil {
					t.Fatal(err)
				}
			},
			reason:   "daily cap reached",
			notifies: 1,
		},
		{
			name:    "success",
			body:    prBody(number, repo, "nathan", false, head, branch, "ready_for_review"),
			wantReq: 1,
		},
		{
			name:   "unparseable body",
			body:   []byte(`{"action":"opened"}`),
			reason: "not a pull request event",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, p := newEnv(t, stored)
			req := p.request.(*fakeRequester)
			if tc.setup != nil {
				tc.setup(t, p.stateDir)
			}
			if err := p.Handle(context.Background(), delivery(tc.body), env); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(req.calls) != tc.wantReq {
				t.Errorf("RequestReviewMode called %d times, want %d", len(req.calls), tc.wantReq)
			}
			lines := skipLines(t, env)
			if tc.reason != "" {
				if len(lines) != 1 {
					t.Fatalf("skip lines = %d (%v), want exactly 1", len(lines), lines)
				}
				if !strings.Contains(lines[0], tc.reason) {
					t.Errorf("skip line %q does not carry reason %q", lines[0], tc.reason)
				}
			} else if len(lines) != 0 {
				t.Errorf("unexpected skip lines: %v", lines)
			}
			if len(env.notified) != tc.notifies {
				t.Errorf("notified %d times (%v), want %d", len(env.notified), env.notified, tc.notifies)
			}
		})
	}
}

// TestSuccessRequestsParsedPR asserts the success path calls
// RequestReviewMode once with the parsed PR: number, head ref as the
// branch, the configured reviewer, no Plane item, the head SHA, and
// mode "bot" (rvb-5 — the plugin always asks for bot mode).
func TestSuccessRequestsParsedPR(t *testing.T) {
	env, p := newEnv(t, map[string]any{"repos": []string{"test/repo"}})
	req := p.request.(*fakeRequester)

	body := prBody(7, "test/repo", "nathan", false, "sha-xyz", "jarvis/feature", "ready_for_review")
	if err := p.Handle(context.Background(), delivery(body), env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(req.calls) != 1 {
		t.Fatalf("RequestReviewMode called %d times, want 1", len(req.calls))
	}
	got := req.calls[0]
	want := reviewCall{pr: 7, branch: "jarvis/feature", reviewer: "sonnet", plane: "", head: "sha-xyz", mode: "bot"}
	if got != want {
		t.Errorf("RequestReviewMode call = %+v, want %+v", got, want)
	}
	// The pass records the PR and bumps the daily count.
	if _, err := os.Stat(filepath.Join(p.stateDir, "reviewed-7")); err != nil {
		t.Errorf("reviewed marker not written: %v", err)
	}
	n, err := readCount(filepath.Join(p.stateDir, "count-"+time.Now().UTC().Format("2006-01-02")))
	if err != nil || n != 1 {
		t.Errorf("daily count = %d, err %v; want 1", n, err)
	}
	if !strings.Contains(env.logs.String(), "review-bot: requested") {
		t.Errorf("no requested log line in %q", env.logs.String())
	}
}

// TestCapDMSentOncePerPR: at the cap the owner is DM'd once and the
// capped marker stops a second DM for the same PR.
func TestCapDMSentOncePerPR(t *testing.T) {
	env, p := newEnv(t, map[string]any{
		"repos":               []string{"test/repo"},
		"max_reviews_per_day": float64(1),
	})
	count := filepath.Join(p.stateDir, "count-"+time.Now().UTC().Format("2006-01-02"))
	if err := writeMarker(count, "1"); err != nil {
		t.Fatal(err)
	}
	body := prBody(9, "test/repo", "nathan", false, "sha-q", "jarvis/x", "opened")

	for i := 0; i < 2; i++ {
		if err := p.Handle(context.Background(), delivery(body), env); err != nil {
			t.Fatalf("Handle %d: %v", i, err)
		}
	}
	if len(env.notified) != 1 {
		t.Errorf("notified %d times, want 1 (once per PR)", len(env.notified))
	}
	if len(env.notified) == 1 && !strings.Contains(env.notified[0], "#9") {
		t.Errorf("cap DM %q does not name the PR", env.notified[0])
	}
	if _, err := os.Stat(filepath.Join(p.stateDir, "capped-9")); err != nil {
		t.Errorf("capped marker not written: %v", err)
	}
	if req := p.request.(*fakeRequester); len(req.calls) != 0 {
		t.Errorf("RequestReviewMode called %d times at the cap, want 0", len(req.calls))
	}
}

// TestDupLogsSkipWithoutBumpingCount: an empty job id from
// RequestReviewMode means the review is already in flight at this
// head (the dedupe is unchanged by the mode).
func TestDupLogsSkipWithoutBumpingCount(t *testing.T) {
	env, p := newEnv(t, map[string]any{"repos": []string{"test/repo"}})
	p.request = &fakeRequester{jobID: "", held: false}

	body := prBody(11, "test/repo", "nathan", false, "sha-d", "jarvis/y", "synchronize")
	if err := p.Handle(context.Background(), delivery(body), env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	lines := skipLines(t, env)
	if len(lines) != 1 || !strings.Contains(lines[0], "dup") {
		t.Errorf("skip lines = %v, want exactly one dup", lines)
	}
	n, err := readCount(filepath.Join(p.stateDir, "count-"+time.Now().UTC().Format("2006-01-02")))
	if err != nil || n != 0 {
		t.Errorf("daily count = %d, err %v; want 0 (nothing new requested)", n, err)
	}
}
