package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

// Fetcher supplies the GitHub data needed to assemble a review round.
type Fetcher interface {
	PRFiles(ctx context.Context, pr int) ([]string, error)
	CIState(ctx context.Context, sha string) (string, error)
	Tarball(ctx context.Context, ref string, w io.Writer) error
	Compare(ctx context.Context, base, head string) ([]ghreview.FileDiff, error)
}

// Rounds identifies the shared round record and reviewer inbox directories.
type Rounds struct {
	Share string
	IO    string
}

// RoundInput describes the pull request head and round being prepared.
type RoundInput struct {
	PR        int
	Round     int
	MaxRounds int
	HeadSHA   string
	BaseSHA   string
	Title     string
	Body      string
}

// Prepare exports one round's complete reviewer inbox bundle.
func (r Rounds) Prepare(ctx context.Context, f Fetcher, in RoundInput) (reviewround.Request, error) {
	files, err := f.PRFiles(ctx, in.PR)
	if err != nil {
		return reviewround.Request{}, fmt.Errorf("review-broker: list PR files: %w", err)
	}

	ci, err := f.CIState(ctx, in.HeadSHA)
	if err != nil {
		return reviewround.Request{}, fmt.Errorf("review-broker: read CI state at %s: %w", in.HeadSHA, err)
	}
	if ci != "success" {
		return reviewround.Request{}, fmt.Errorf("review-broker: CI is not green at %s: %s", in.HeadSHA, ci)
	}

	var tree bytes.Buffer
	if err := f.Tarball(ctx, in.HeadSHA, &tree); err != nil {
		return reviewround.Request{}, fmt.Errorf("review-broker: download head tarball: %w", err)
	}

	change, err := f.Compare(ctx, in.BaseSHA, in.HeadSHA)
	if err != nil {
		return reviewround.Request{}, fmt.Errorf("review-broker: compare base and head: %w", err)
	}
	changePatch := []byte(ghreview.DiffText(change))

	var sincePatch []byte
	if in.Round > 1 {
		previous, err := reviewround.ReadRequest(reviewround.Dir(r.Share, in.PR, in.Round-1))
		if err != nil {
			return reviewround.Request{}, fmt.Errorf("review-broker: read previous round request: %w", err)
		}
		since, err := f.Compare(ctx, previous.HeadSHA, in.HeadSHA)
		if err != nil {
			return reviewround.Request{}, fmt.Errorf("review-broker: compare previous round: %w", err)
		}
		sincePatch = []byte(ghreview.DiffText(since))
	}

	var earlierRounds []int
	var earlier []reviewround.Earlier
	for round := 1; round < in.Round; round++ {
		dir := reviewround.Dir(r.Share, in.PR, round)
		verdict, err := os.ReadFile(filepath.Join(dir, "verdict.json"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return reviewround.Request{}, fmt.Errorf("review-broker: read round %d verdict: %w", round, err)
		}
		response, err := os.ReadFile(filepath.Join(dir, "response.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return reviewround.Request{}, fmt.Errorf("review-broker: read round %d response: %w", round, err)
		}
		earlierRounds = append(earlierRounds, round)
		earlier = append(earlier, reviewround.Earlier{
			Round:    round,
			Verdict:  verdict,
			Response: response,
		})
	}

	req := reviewround.Request{
		PR:        in.PR,
		Round:     in.Round,
		MaxRounds: in.MaxRounds,
		HeadSHA:   in.HeadSHA,
		BaseSHA:   in.BaseSHA,
		Title:     in.Title,
		Body:      in.Body,
		CI:        "success",
		Files:     files,
		Earlier:   earlierRounds,
	}
	dir := reviewround.Dir(r.Share, in.PR, in.Round)
	if err := reviewround.WriteRequest(dir, req); err != nil {
		return reviewround.Request{}, fmt.Errorf("review-broker: write request: %w", err)
	}
	bundle := reviewround.Bundle{
		Tree:        tree.Bytes(),
		ChangePatch: changePatch,
		SincePatch:  sincePatch,
		Request:     req,
		Earlier:     earlier,
	}
	if err := reviewround.WriteInbox(r.IO, in.PR, in.Round, bundle); err != nil {
		return reviewround.Request{}, fmt.Errorf("review-broker: write inbox: %w", err)
	}
	return req, nil
}

// Collect reads a reviewer's outbox, saves its verdict and proposal, and
// removes the consumed inbox and outbox directories.
func (r Rounds) Collect(pr, round int, changed []string) (reviewround.Outbox, error) {
	name := fmt.Sprintf("pr-%d-r%d", pr, round)
	inboxDir := filepath.Join(r.IO, name)
	outboxDir := filepath.Join(r.IO, "outbox", name)

	out, err := reviewround.ReadOutbox(outboxDir, changed)
	if err != nil {
		return reviewround.Outbox{}, err
	}

	original := make(map[string][]byte)
	for path := range out.Files {
		data, err := os.ReadFile(filepath.Join(inboxDir, "tree", filepath.FromSlash(path)))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				original[path] = nil
				continue
			}
			return out, fmt.Errorf("review-broker: read original %s: %w", path, err)
		}
		original[path] = data
	}
	patch := reviewround.ProposalPatch(original, out.Files)

	dir := reviewround.Dir(r.Share, pr, round)
	if err := reviewround.WriteVerdict(dir, out.Verdict); err != nil {
		return out, fmt.Errorf("review-broker: write verdict: %w", err)
	}
	if patch != nil {
		if err := reviewround.WriteProposal(dir, patch); err != nil {
			return out, fmt.Errorf("review-broker: write proposal: %w", err)
		}
	}
	if err := os.RemoveAll(inboxDir); err != nil {
		return out, fmt.Errorf("review-broker: remove inbox: %w", err)
	}
	if err := os.RemoveAll(outboxDir); err != nil {
		return out, fmt.Errorf("review-broker: remove outbox: %w", err)
	}
	return out, nil
}
