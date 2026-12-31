package main

import (
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewturn"
)

// MergeInput is the dry-run input to the review broker's merge gate.
// Protected is reviewcfg.Config.Protected. CI and MainCI are GitHub CI
// states; Mergeable false means the pull request has conflicts.
type MergeInput struct {
	PR            int
	HeadSHA       string
	AuthorStamp   string
	ReviewerStamp string
	Actor         string
	Allow         []string
	CI            string
	MainCI        string
	Open          bool
	Draft         bool
	BaseRef       string
	Mergeable     bool
	Files         []string
	Protected     func(string) bool
}

// MergeDecision is the result of evaluating all five merge rules. Reasons
// contains blocking reasons and reasons asking Nathan; WaitingForNathan is
// true only when there are reasons and none of them blocks the merge.
type MergeDecision struct {
	OK               bool
	Reasons          []string
	WaitingForNathan bool
}

// DecideMerge evaluates the review turn, CI, pull-request state, and
// protected paths without changing the pull request or merging it.
func DecideMerge(in MergeInput) MergeDecision {
	turn := reviewturn.Decide(reviewstate.Record{
		Head:          in.HeadSHA,
		AuthorStamp:   in.AuthorStamp,
		ReviewerStamp: in.ReviewerStamp,
		Token:         in.Actor,
	}, in.Actor, in.Allow, false)

	reasons := []string{}
	hasBlocking := false
	switch turn.Kind {
	case reviewturn.Refuse:
		reasons = append(reasons, turn.Reason)
		hasBlocking = true
	case reviewturn.Ask:
		reasons = append(reasons, "approved, waiting for Nathan: "+turn.Reason)
	}

	if in.CI != "success" {
		reasons = append(reasons, fmt.Sprintf("CI is %s at %s", in.CI, in.HeadSHA))
		hasBlocking = true
	}
	if in.MainCI != "success" {
		reasons = append(reasons, fmt.Sprintf("CI on main is %s", in.MainCI))
		hasBlocking = true
	}
	if !in.Open {
		reasons = append(reasons, "PR is closed")
		hasBlocking = true
	}
	if in.Draft {
		reasons = append(reasons, "PR is a draft")
		hasBlocking = true
	}
	if in.BaseRef != "main" {
		reasons = append(reasons, fmt.Sprintf("base is %s, not main", in.BaseRef))
		hasBlocking = true
	}
	if !in.Mergeable {
		reasons = append(reasons, "PR has conflicts")
		hasBlocking = true
	}

	if in.Protected != nil {
		for _, file := range in.Files {
			if in.Protected(file) {
				reasons = append(reasons, fmt.Sprintf("protected path: %s", file))
			}
		}
	}

	return MergeDecision{
		OK:               len(reasons) == 0,
		Reasons:          reasons,
		WaitingForNathan: len(reasons) > 0 && !hasBlocking,
	}
}
