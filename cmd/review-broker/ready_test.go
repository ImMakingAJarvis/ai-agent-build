package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewcfg"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewverdict"
)

type fakeReviewGitHub struct {
	prs     []ghreview.OpenPR
	ci      map[string]string
	listErr error
	ciErr   error
}

func (f fakeReviewGitHub) ListOpenPRs(context.Context) ([]ghreview.OpenPR, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.prs, nil
}

func (f fakeReviewGitHub) PRFiles(context.Context, int) ([]string, error) {
	return nil, nil
}

func (f fakeReviewGitHub) CIState(_ context.Context, sha string) (string, error) {
	if f.ciErr != nil {
		return "", f.ciErr
	}
	return f.ci[sha], nil
}

func cleanReviewPR() ghreview.OpenPR {
	return ghreview.OpenPR{
		Number:  7,
		Title:   "clean pull request",
		Author:  "thisappismakingajarvis[bot]",
		HeadSHA: "head-sha",
		BaseRef: "main",
	}
}

func reviewTestConfig() reviewcfg.Config {
	return reviewcfg.Config{
		MaxRounds: 3,
		Authors:   []string{"thisappismakingajarvis[bot]"},
	}
}

func noOpenFix(int) bool { return false }

func TestReady(t *testing.T) {
	t.Run("clean PR is ready", func(t *testing.T) {
		share := t.TempDir()
		p := cleanReviewPR()
		gh := fakeReviewGitHub{prs: []ghreview.OpenPR{p}, ci: map[string]string{p.HeadSHA: "success"}}
		rows, err := Ready(context.Background(), gh, share, reviewTestConfig(), noOpenFix)
		if err != nil {
			t.Fatalf("Ready: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("ready rows = %d, want 1", len(rows))
		}
		row := rows[0]
		if row.PR != p.Number || row.Title != p.Title || row.State != StateReady || row.Round != 1 || row.MaxRounds != 3 {
			t.Errorf("ready row = %+v", row)
		}
	})

	t.Run("ready rows are sorted", func(t *testing.T) {
		share := t.TempDir()
		first := cleanReviewPR()
		first.Number = 9
		first.HeadSHA = "head-9"
		second := cleanReviewPR()
		second.Number = 2
		second.HeadSHA = "head-2"
		gh := fakeReviewGitHub{
			prs: []ghreview.OpenPR{first, second},
			ci:  map[string]string{"head-9": "success", "head-2": "success"},
		}
		rows, err := Ready(context.Background(), gh, share, reviewTestConfig(), noOpenFix)
		if err != nil {
			t.Fatalf("Ready: %v", err)
		}
		if len(rows) != 2 || rows[0].PR != 2 || rows[1].PR != 9 {
			t.Errorf("ready order = %+v, want PR 2 then 9", rows)
		}
	})

	tests := []struct {
		name      string
		mutate    func(*ghreview.OpenPR)
		fixOpen   func(int) bool
		rounds    int
		ci        string
		setup     func(*testing.T, string, ghreview.OpenPR)
		wantState string
		wantWhy   string
	}{
		{
			name:      "draft",
			mutate:    func(p *ghreview.OpenPR) { p.Draft = true },
			ci:        "success",
			wantState: StateWaitingNathan,
			wantWhy:   "draft",
		},
		{
			name:      "fork",
			mutate:    func(p *ghreview.OpenPR) { p.Fork = true },
			ci:        "success",
			wantState: StateWaitingNathan,
			wantWhy:   "fork",
		},
		{
			name:      "base is not main",
			mutate:    func(p *ghreview.OpenPR) { p.BaseRef = "develop" },
			ci:        "success",
			wantState: StateWaitingNathan,
			wantWhy:   "base is not main",
		},
		{
			name:      "author is not allowed",
			mutate:    func(p *ghreview.OpenPR) { p.Author = "dependabot[bot]" },
			ci:        "success",
			wantState: StateWaitingNathan,
			wantWhy:   "author is not in authors",
		},
		{
			name:      "fix job open",
			fixOpen:   func(int) bool { return true },
			ci:        "success",
			wantState: StateWaitingCoder,
			wantWhy:   "fix job open",
		},
		{
			name:      "round cap",
			rounds:    3,
			ci:        "success",
			wantState: StateWaitingNathan,
			wantWhy:   "no agreement after 3 rounds",
		},
		{
			name: "unanswered finding",
			ci:   "success",
			setup: func(t *testing.T, share string, p ghreview.OpenPR) {
				t.Helper()
				dir := reviewround.Dir(share, p.Number, 1)
				verdict := reviewverdict.Verdict{
					Verdict: reviewverdict.ChangesRequested,
					Summary: "Please fix both findings.",
					Comments: []ghreview.Comment{
						{Path: "a.go", Line: 1, Body: "first", ID: "F1"},
						{Path: "b.go", Line: 2, Body: "second", ID: "F2"},
					},
				}
				if err := reviewround.WriteVerdict(dir, verdict); err != nil {
					t.Fatalf("WriteVerdict: %v", err)
				}
				response := reviewround.Response{
					PR: p.Number, Round: 1, HeadSHA: p.HeadSHA,
					Answers: []reviewround.Answer{{Finding: "F1", Outcome: "fixed", Text: "done"}},
				}
				if err := reviewround.WriteResponse(dir, response); err != nil {
					t.Fatalf("WriteResponse: %v", err)
				}
			},
			wantState: StateWaitingCoder,
			wantWhy:   "F2",
		},
		{
			name: "head already reviewed",
			ci:   "success",
			setup: func(t *testing.T, share string, p ghreview.OpenPR) {
				t.Helper()
				dir := reviewround.Dir(share, p.Number, 1)
				req := reviewround.Request{PR: p.Number, Round: 1, HeadSHA: p.HeadSHA}
				if err := reviewround.WriteRequest(dir, req); err != nil {
					t.Fatalf("WriteRequest: %v", err)
				}
			},
		},
		{
			name: "CI pending",
			ci:   "pending",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			share := t.TempDir()
			p := cleanReviewPR()
			if tt.mutate != nil {
				tt.mutate(&p)
			}
			for round := 1; round <= tt.rounds; round++ {
				if err := os.MkdirAll(reviewround.Dir(share, p.Number, round), 0o755); err != nil {
					t.Fatalf("make round %d: %v", round, err)
				}
			}
			if tt.setup != nil {
				tt.setup(t, share, p)
			}
			fixOpen := tt.fixOpen
			if fixOpen == nil {
				fixOpen = noOpenFix
			}
			gh := fakeReviewGitHub{prs: []ghreview.OpenPR{p}, ci: map[string]string{p.HeadSHA: tt.ci}}
			rows, err := Ready(context.Background(), gh, share, reviewTestConfig(), fixOpen)
			if err != nil {
				t.Fatalf("Ready: %v", err)
			}
			if len(rows) != 0 {
				t.Errorf("Ready returned %+v, want no ready rows", rows)
			}

			states, err := States(context.Background(), gh, share, reviewTestConfig(), fixOpen)
			if err != nil {
				t.Fatalf("States: %v", err)
			}
			if tt.wantState == "" {
				if len(states) != 0 {
					t.Errorf("States returned %+v, want the PR omitted", states)
				}
				return
			}
			if len(states) != 1 {
				t.Fatalf("States rows = %d, want 1", len(states))
			}
			if states[0].State != tt.wantState {
				t.Errorf("state = %q, want %q", states[0].State, tt.wantState)
			}
			if tt.wantWhy != "" && !strings.Contains(states[0].Why, tt.wantWhy) {
				t.Errorf("why = %q, want it to contain %q", states[0].Why, tt.wantWhy)
			}
		})
	}
}
