package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewcfg"
)

func TestDecideMerge(t *testing.T) {
	const actor = "deepseek-v4.1-flash-1214-q2"
	good := func() MergeInput {
		return MergeInput{
			PR:            1,
			HeadSHA:       "head-sha",
			AuthorStamp:   "head-sha",
			ReviewerStamp: "head-sha",
			Actor:         actor,
			Allow:         []string{actor},
			CI:            "success",
			MainCI:        "success",
			Open:          true,
			Draft:         false,
			BaseRef:       "main",
			Mergeable:     true,
			Files:         []string{"cmd/x/y.go"},
			Protected:     reviewcfg.Config{}.Protected,
		}
	}

	got := DecideMerge(good())
	if !got.OK || len(got.Reasons) != 0 || got.WaitingForNathan {
		t.Fatalf("good input = %+v, want OK with no reasons", got)
	}

	blockers := []struct {
		name   string
		change func(*MergeInput)
		want   string
	}{
		{
			name: "reviewer stamp",
			change: func(in *MergeInput) {
				in.ReviewerStamp = "other"
			},
			want: "head",
		},
		{
			name: "author stamp",
			change: func(in *MergeInput) {
				in.AuthorStamp = "other"
			},
			want: "head",
		},
		{
			name: "CI pending",
			change: func(in *MergeInput) {
				in.CI = "pending"
			},
			want: "CI is pending at head-sha",
		},
		{
			name: "main CI failure",
			change: func(in *MergeInput) {
				in.MainCI = "failure"
			},
			want: "CI on main is failure",
		},
		{
			name: "closed PR",
			change: func(in *MergeInput) {
				in.Open = false
			},
			want: "PR is closed",
		},
		{
			name: "draft PR",
			change: func(in *MergeInput) {
				in.Draft = true
			},
			want: "PR is a draft",
		},
		{
			name: "wrong base",
			change: func(in *MergeInput) {
				in.BaseRef = "develop"
			},
			want: "base is develop, not main",
		},
		{
			name: "conflicts",
			change: func(in *MergeInput) {
				in.Mergeable = false
			},
			want: "PR has conflicts",
		},
	}
	for _, tc := range blockers {
		t.Run(tc.name, func(t *testing.T) {
			in := good()
			tc.change(&in)
			got := DecideMerge(in)
			if got.OK {
				t.Errorf("DecideMerge with %s = OK, want false", tc.name)
			}
			if got.WaitingForNathan {
				t.Errorf("DecideMerge with %s is waiting for Nathan, want a blocking reason", tc.name)
			}
			if reasons := strings.Join(got.Reasons, "\n"); !strings.Contains(reasons, tc.want) {
				t.Errorf("reasons %q do not contain %q", reasons, tc.want)
			}
		})
	}

	cfg, err := reviewcfg.Load("../../config/review.yaml")
	if err != nil {
		t.Fatalf("load config/review.yaml: %v", err)
	}

	in := good()
	in.Files = []string{"config/review.yaml"}
	in.Protected = cfg.Protected
	got = DecideMerge(in)
	if got.OK || !got.WaitingForNathan {
		t.Errorf("protected path = %+v, want OK false and WaitingForNathan true", got)
	}
	if reasons := strings.Join(got.Reasons, "\n"); !strings.Contains(reasons, "protected path: config/review.yaml") {
		t.Errorf("protected path reasons = %q", reasons)
	}

	in = good()
	in.Allow = nil
	got = DecideMerge(in)
	if got.OK || !got.WaitingForNathan {
		t.Errorf("nil allow = %+v, want OK false and WaitingForNathan true", got)
	}
	if reasons := strings.Join(got.Reasons, "\n"); !strings.Contains(reasons, "merge_allow") {
		t.Errorf("nil allow reasons = %q, want merge_allow", reasons)
	}

	in = good()
	in.Files = []string{"config/review.yaml"}
	in.Protected = cfg.Protected
	in.Allow = []string{}
	got = DecideMerge(in)
	if got.OK || !got.WaitingForNathan {
		t.Errorf("protected path with empty allow = %+v, want OK false and WaitingForNathan true", got)
	}

	in = good()
	in.Files = []string{"config/review.yaml"}
	in.Protected = cfg.Protected
	in.CI = "pending"
	got = DecideMerge(in)
	if got.OK || got.WaitingForNathan {
		t.Errorf("protected path with a blocker = %+v, want OK false and WaitingForNathan false", got)
	}
}
