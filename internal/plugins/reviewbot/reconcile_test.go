package reviewbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// openPR is one entry of the fake GitHub listing.
type openPR struct {
	Number int
	Author string
	Draft  bool
	Fork   bool
	Labels []string
}

// githubListing serves /repos/<repo>/pulls with the given PRs and
// records how many times it was called.
func githubListing(t *testing.T, prs ...openPR) *httptest.Server {
	t.Helper()
	body, err := json.Marshal(func() []any {
		out := make([]any, 0, len(prs))
		for _, p := range prs {
			head := "o/r"
			if p.Fork {
				head = "someone/r"
			}
			labels := make([]any, 0, len(p.Labels))
			for _, l := range p.Labels {
				labels = append(labels, map[string]string{"name": l})
			}
			out = append(out, map[string]any{
				"number": p.Number,
				"draft":  p.Draft,
				"user":   map[string]string{"login": p.Author},
				"head": map[string]any{
					"sha":  fmt.Sprintf("sha%d", p.Number),
					"ref":  fmt.Sprintf("jarvis/pr-%d", p.Number),
					"repo": map[string]string{"full_name": head},
				},
				"base":   map[string]any{"repo": map[string]string{"full_name": "o/r"}},
				"labels": labels,
			})
		}
		return out
	}())
	if err != nil {
		t.Fatalf("marshal listing: %v", err)
	}
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasPrefix(r.URL.Path, "/repos/") || !strings.HasSuffix(r.URL.Path, "/pulls") {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		if calls == 0 {
			t.Error("the listing was never fetched")
		}
	})
	return srv
}

// reconcilePlugin is a plugin wired to a fake GitHub and a temp record
// dir; the request side is the recording fake newEnv already installs.
func reconcilePlugin(t *testing.T, srv *httptest.Server, stored map[string]any) (*fakeEnv, *Plugin) {
	t.Helper()
	env, p := newEnv(t, stored)
	p.records = t.TempDir()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open job store: %v", err)
	}
	env.store = store
	p.store = store
	p.gh = func(_ context.Context, repo string) (ghPRLister, error) {
		return ghreview.Client{Token: "t", APIBase: srv.URL, Repo: repo}, nil
	}
	return env, p
}

// skipReasons pulls the reason= field out of every reconcile skip line
// (slog quotes a value only when it holds a space).
func skipReasons(logs string) []string {
	var out []string
	for _, l := range strings.Split(logs, "\n") {
		if !strings.Contains(l, "review-bot: reconcile skip") {
			continue
		}
		_, rest, ok := strings.Cut(l, "reason=")
		if !ok {
			continue
		}
		if quoted, ok := strings.CutPrefix(rest, `"`); ok {
			field, _, _ := strings.Cut(quoted, `"`)
			out = append(out, field)
			continue
		}
		field, _, _ := strings.Cut(rest, " ")
		out = append(out, field)
	}
	return out
}

// tick runs one sched.hourly.tick delivery through Handle.
func tick(t *testing.T, p *Plugin, env *fakeEnv) {
	t.Helper()
	if err := p.Handle(context.Background(), plugin.Delivery{
		RoutingKey: HourlyRoutingKey,
		Body:       []byte(`{"cadence":"hourly"}`),
		MessageID:  "tick-1",
		Attempt:    1,
	}, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
}

func requested(t *testing.T, env *fakeEnv, p *Plugin) []int {
	t.Helper()
	f := p.request.(*fakeRequester)
	var prs []int
	for _, c := range f.calls {
		if c.mode != "bot" {
			t.Errorf("request for PR %d had mode %q, want bot", c.pr, c.mode)
		}
		prs = append(prs, c.pr)
	}
	return prs
}

func reconcileLog(t *testing.T, env *fakeEnv) string {
	t.Helper()
	for _, l := range strings.Split(env.logs.String(), "\n") {
		if strings.Contains(l, "review-bot: reconcile:") {
			return l
		}
	}
	t.Fatalf("no reconcile summary line in:\n%s", env.logs.String())
	return ""
}

// TestReconcileFivePRs is the card's check: five open PRs — one draft,
// one fork, one already reviewed at its head — leave two eligible, so
// two requests go out and the summary counts them.
func TestReconcileFivePRs(t *testing.T) {
	const repo = "ImMakingAJarvis/ai-agent-build"
	srv := githubListing(t,
		openPR{Number: 1, Author: "Nathan219"},
		openPR{Number: 2, Author: "Nathan219", Draft: true},
		openPR{Number: 3, Author: "Nathan219", Fork: true},
		openPR{Number: 4, Author: "Nathan219"},
		openPR{Number: 5, Author: "Nathan219"},
	)
	env, p := reconcilePlugin(t, srv, map[string]any{"repos": []string{repo}})

	// PR 4 was already reviewed at the head GitHub is listing now.
	if err := reviewstate.Save(p.records, reviewstate.Record{
		PR: 4, LastReviewedSHA: "sha4",
	}); err != nil {
		t.Fatalf("save record: %v", err)
	}

	tick(t, p, env)

	got := requested(t, env, p)
	if len(got) != 2 || got[0] != 1 || got[1] != 5 {
		t.Errorf("requested = %v, want [1 5]", got)
	}
	if line := reconcileLog(t, env); !strings.Contains(line, "5 open, 2 requested, 3 skipped") {
		t.Errorf("summary = %q, want it to say 5 open, 2 requested, 3 skipped", line)
	}
	// The reviewed marker is written for each request, so a webhook
	// that arrives later at the same head does not ask twice.
	for _, n := range []int{1, 5} {
		if head, ok := readMarker(p.stateDir, fmt.Sprintf("reviewed-%d", n)); !ok || head != fmt.Sprintf("sha%d", n) {
			t.Errorf("marker reviewed-%d = %q (found %v)", n, head, ok)
		}
	}
}

// TestReconcileTickCap is the flood cap: six eligible PRs ask for three,
// and the rest are logged as waiting for the next tick.
func TestReconcileTickCap(t *testing.T) {
	const repo = "ImMakingAJarvis/ai-agent-build"
	var prs []openPR
	for i := 1; i <= 6; i++ {
		prs = append(prs, openPR{Number: i, Author: "Nathan219"})
	}
	env, p := reconcilePlugin(t, githubListing(t, prs...), map[string]any{"repos": []string{repo}})

	tick(t, p, env)

	if got := requested(t, env, p); len(got) != MaxReconcileRequests {
		t.Errorf("requested %d PRs %v, want %d", len(got), got, MaxReconcileRequests)
	}
	if line := reconcileLog(t, env); !strings.Contains(line, "6 open, 3 requested, 3 skipped") {
		t.Errorf("summary = %q, want 6 open, 3 requested, 3 skipped", line)
	}
	if !strings.Contains(env.logs.String(), `reason="tick cap"`) {
		t.Errorf("no tick-cap skip logged:\n%s", env.logs.String())
	}
}

// TestReconcileFilters covers the gates the event path applies, read
// from the settings: author allow-list and the required label.
func TestReconcileFilters(t *testing.T) {
	const repo = "ImMakingAJarvis/ai-agent-build"
	cases := []struct {
		name    string
		stored  map[string]any
		pr      openPR
		wantReq bool
		reason  string
	}{
		{
			name:   "author allow-list",
			stored: map[string]any{"repos": []string{repo}},
			pr:     openPR{Number: 7, Author: "someone-else"},
			reason: "author",
		},
		{
			name:    "author in the list",
			stored:  map[string]any{"repos": []string{repo}},
			pr:      openPR{Number: 7, Author: "Nathan219"},
			wantReq: true,
		},
		{
			name: "label required and missing",
			stored: map[string]any{
				"repos": []string{repo}, "require_label": "review-me",
			},
			pr:     openPR{Number: 7, Author: "Nathan219", Labels: []string{"bug"}},
			reason: "label",
		},
		{
			name: "label required and present",
			stored: map[string]any{
				"repos": []string{repo}, "require_label": "review-me",
			},
			pr:      openPR{Number: 7, Author: "Nathan219", Labels: []string{"bug", "review-me"}},
			wantReq: true,
		},
		{
			name:    "empty authors lets anyone through",
			stored:  map[string]any{"repos": []string{repo}, "authors": []string{}},
			pr:      openPR{Number: 7, Author: "anyone"},
			wantReq: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, p := reconcilePlugin(t, githubListing(t, tc.pr), tc.stored)
			tick(t, p, env)
			if tc.wantReq {
				if got := requested(t, env, p); len(got) != 1 || got[0] != tc.pr.Number {
					t.Errorf("requested = %v, want [%d]", got, tc.pr.Number)
				}
				return
			}
			if got := requested(t, env, p); len(got) != 0 {
				t.Errorf("requested %v, want none", got)
			}
			if !slices.Contains(skipReasons(env.logs.String()), tc.reason) {
				t.Errorf("no %q skip logged:\n%s", tc.reason, env.logs.String())
			}
		})
	}
}

// TestReconcileRecordGates covers the review-record side: settled, the
// round cap, and changes_requested with the fix job still running.
func TestReconcileRecordGates(t *testing.T) {
	const repo = "ImMakingAJarvis/ai-agent-build"
	cases := []struct {
		name string
		rec  reviewstate.Record
		max  int
		// fixJob, when set, is a queued rvfix job; fixDone says whether
		// the author has finished it.
		fixJob  string
		fixDone bool
		reason  string
	}{
		{name: "settled", rec: reviewstate.Record{PR: 9, SettledAt: "2026-12-15T00:00:00Z", LastReviewedSHA: "sha9"}, reason: "settled"},
		{name: "round cap", rec: reviewstate.Record{PR: 9, Rounds: 3, LastReviewedSHA: "old"}, max: 3, reason: "round cap"},
		{
			name:    "author working",
			rec:     reviewstate.Record{PR: 9, Rounds: 1, LastVerdict: "changes_requested", LastReviewedSHA: "old"},
			fixJob:  FixJobID(9, 1),
			fixDone: false,
			reason:  "author-working",
		},
		{
			name:    "fix job done earns the next round",
			rec:     reviewstate.Record{PR: 9, Rounds: 1, LastVerdict: "changes_requested", LastReviewedSHA: "old"},
			fixJob:  FixJobID(9, 1),
			fixDone: true,
		},
		{name: "stale review at an older head", rec: reviewstate.Record{PR: 9, LastReviewedSHA: "old"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, p := reconcilePlugin(t, githubListing(t, openPR{Number: 9, Author: "Nathan219"}),
				map[string]any{"repos": []string{repo}})
			if tc.max > 0 {
				p.maxRoundsFn = func() int { return tc.max }
			}
			if err := reviewstate.Save(p.records, tc.rec); err != nil {
				t.Fatalf("save record: %v", err)
			}
			if tc.fixJob != "" {
				if _, err := env.store.Ingest(agentjob.Spec{
					ID: tc.fixJob, Branch: "jarvis/pr-9", Driver: "local",
					Class: agentjob.ClassBuild, CreatedAt: time.Now().UTC(),
				}); err != nil {
					t.Fatalf("ingest fix job: %v", err)
				}
				if tc.fixDone {
					if err := env.store.SetStatus(tc.fixJob, agentjob.State{Status: agentjob.Done}); err != nil {
						t.Fatalf("mark fix job done: %v", err)
					}
				}
			}

			tick(t, p, env)

			if tc.reason == "" {
				if got := requested(t, env, p); len(got) != 1 {
					t.Fatalf("requested %v, want the next round", got)
				}
				return
			}
			if got := requested(t, env, p); len(got) != 0 {
				t.Errorf("requested %v, want none", got)
			}
			if !slices.Contains(skipReasons(env.logs.String()), tc.reason) {
				t.Errorf("no %q skip logged:\n%s", tc.reason, env.logs.String())
			}
		})
	}
}

// TestReconcileListError is the failure mode: GitHub unreachable is an
// error for the host to retry, not a silent no-op.
func TestReconcileListError(t *testing.T) {
	env, p := reconcilePlugin(t, httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
	})), map[string]any{"repos": []string{"o/r"}})

	err := p.Handle(context.Background(), plugin.Delivery{RoutingKey: HourlyRoutingKey}, env)
	if err == nil {
		t.Fatal("Handle returned nil for a failing listing, want an error")
	}
	if !strings.Contains(err.Error(), "list open PRs") {
		t.Errorf("err = %v, want it to name the listing", err)
	}
}

// TestReviewAppConfDir checks the conf directory the review App's token
// comes from: $REVIEW_APP_CONF, and the error when it has no env file.
func TestReviewAppConfDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	t.Setenv(ReviewAppConfEnv, missing)
	_, err := reviewAppClient(context.Background(), "o/r")
	if err == nil {
		t.Fatal("reviewAppClient with no conf dir returned nil, want an error")
	}
	if !strings.Contains(err.Error(), missing) {
		t.Errorf("err = %v, want it to name the conf dir %s", err, missing)
	}

	// A conf dir with an env file and no key fails later, on the key.
	dir := t.TempDir()
	t.Setenv(ReviewAppConfEnv, dir)
	if err := os.WriteFile(filepath.Join(dir, "env"), []byte("GHAPP_ID=1\nGHAPP_ORG=o\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reviewAppClient(context.Background(), "o/r"); err == nil {
		t.Error("reviewAppClient with no key.pem returned nil, want an error")
	}
}
