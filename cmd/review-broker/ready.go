package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewcfg"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

const (
	StateReady         = "ready"
	StateReviewing     = "reviewing"
	StateWaitingCoder  = "waiting_coder"
	StateWaitingNathan = "waiting_nathan"
)

// GitHub is the part of the GitHub client needed to build a review queue.
type GitHub interface {
	ListOpenPRs(ctx context.Context) ([]ghreview.OpenPR, error)
	PRFiles(ctx context.Context, pr int) ([]string, error)
	CIState(ctx context.Context, sha string) (string, error)
}

// QueuePR describes one open pull request and why it is or is not ready.
type QueuePR struct {
	PR        int    `json:"pr"`
	Title     string `json:"title"`
	Round     int    `json:"round"`
	MaxRounds int    `json:"max_rounds"`
	State     string `json:"state"`
	Why       string `json:"why,omitempty"`
}

// roundsOnDisk returns the numeric review rounds below a PR's record dir.
// Missing or unreadable record dirs simply have no rounds.
func roundsOnDisk(share string, pr int) []int {
	entries, err := os.ReadDir(filepath.Join(share, "review", fmt.Sprintf("pr-%d", pr)))
	if err != nil {
		return nil
	}

	var rounds []int
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "round-") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), "round-"))
		if err != nil || n < 1 {
			continue
		}
		rounds = append(rounds, n)
	}
	sort.Ints(rounds)
	return rounds
}

// reviewedHead reports whether any recorded round already reviewed sha.
func reviewedHead(share string, pr int, sha string) bool {
	for _, round := range roundsOnDisk(share, pr) {
		req, err := reviewround.ReadRequest(reviewround.Dir(share, pr, round))
		if err == nil && req.HeadSHA == sha {
			return true
		}
	}
	return false
}

// lastRoundUnanswered reads the newest round and returns finding ids that
// have no fixed or rejected answer. A missing response is an empty response,
// so all findings in that round remain unanswered.
func lastRoundUnanswered(share string, pr int) (round int, unanswered []string) {
	rounds := roundsOnDisk(share, pr)
	if len(rounds) == 0 {
		return 0, nil
	}
	round = rounds[len(rounds)-1]
	dir := reviewround.Dir(share, pr, round)
	verdict, err := reviewround.ReadVerdict(dir)
	if err != nil {
		return round, nil
	}
	response, err := reviewround.ReadResponse(dir)
	if err != nil {
		response = reviewround.Response{}
	}

	ids := make([]string, 0, len(verdict.Comments))
	for _, comment := range verdict.Comments {
		if comment.ID != "" {
			ids = append(ids, comment.ID)
		}
	}
	return round, response.Unanswered(ids)
}

// States classifies every open PR in the order required by the review
// broker. PRs whose head was already reviewed, or whose CI is not successful,
// are omitted rather than given a row.
func States(ctx context.Context, gh GitHub, share string, cfg reviewcfg.Config, fixOpen func(pr int) bool) ([]QueuePR, error) {
	prs, err := gh.ListOpenPRs(ctx)
	if err != nil {
		return nil, err
	}

	rows := make([]QueuePR, 0, len(prs))
	for _, p := range prs {
		rounds := roundsOnDisk(share, p.Number)
		row := QueuePR{PR: p.Number, Title: p.Title, MaxRounds: cfg.MaxRounds}

		switch {
		case p.Draft:
			row.State = StateWaitingNathan
			row.Why = "draft"
		case p.Fork:
			row.State = StateWaitingNathan
			row.Why = "fork"
		case p.BaseRef != "main":
			row.State = StateWaitingNathan
			row.Why = "base is not main"
		case !cfg.AuthorAllowed(p.Author):
			row.State = StateWaitingNathan
			row.Why = "author is not in authors"
		case fixOpen != nil && fixOpen(p.Number):
			row.State = StateWaitingCoder
			row.Why = "fix job open"
		case len(rounds) >= cfg.MaxRounds:
			row.State = StateWaitingNathan
			row.Why = fmt.Sprintf("no agreement after %d rounds", len(rounds))
		case reviewedHead(share, p.Number, p.HeadSHA):
			continue
		default:
			round, unanswered := lastRoundUnanswered(share, p.Number)
			if len(unanswered) > 0 {
				row.Round = round
				row.State = StateWaitingCoder
				row.Why = fmt.Sprintf("waiting for the coder: %s unanswered", strings.Join(unanswered, ", "))
				break
			}

			ci, err := gh.CIState(ctx, p.HeadSHA)
			if err != nil {
				return nil, err
			}
			if ci != "success" {
				continue
			}
			row.State = StateReady
			row.Round = len(rounds) + 1
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// Ready returns only ready rows, ordered by pull request number.
func Ready(ctx context.Context, gh GitHub, share string, cfg reviewcfg.Config, fixOpen func(pr int) bool) ([]QueuePR, error) {
	rows, err := States(ctx, gh, share, cfg, fixOpen)
	if err != nil {
		return nil, err
	}

	ready := make([]QueuePR, 0, len(rows))
	for _, row := range rows {
		if row.State == StateReady {
			ready = append(ready, row)
		}
	}
	sort.Slice(ready, func(i, j int) bool { return ready[i].PR < ready[j].PR })
	return ready, nil
}
