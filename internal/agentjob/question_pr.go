// question_pr.go — the second trigger of a job's question. A question that
// is really "please merge PR #N" is settled by whichever comes first: the
// owner's reply (AnswerQuestion) or the merge itself (PRMerged). Both settle
// the same question file and the same wait, so either one closes both.
package agentjob

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ViaMerge is Question.Via when the merge settled it, not the owner.
const ViaMerge = "merge"

// PRRef is a pull request a question waits for. An empty Repo matches the
// number in any repo (GitHub could not be asked which one it is).
type PRRef struct {
	Repo   string `json:"repo,omitempty"` // owner/name
	Number int    `json:"number"`
	Merged bool   `json:"merged,omitempty"`
}

func (p PRRef) matches(repo string, number int) bool {
	return p.Number == number && (p.Repo == "" || strings.EqualFold(p.Repo, repo))
}

var (
	prURL    = regexp.MustCompile(`github\.com/([\w.-]+/[\w.-]+)/pull/(\d+)`)
	prNumber = regexp.MustCompile(`(?i)(?:\bPRs?\s*#?|\bpull requests?\s*#?|(?:^|[\s(,])#)(\d+)\b`)
	mergeAsk = regexp.MustCompile(`(?i)\bmerg(?:e|es|ed|ing|eable)\b`)
)

// ParsePRRef reads "972", "#972" or a pull request URL.
func ParsePRRef(s string) (PRRef, error) {
	s = strings.TrimSpace(s)
	if m := prURL.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[2])
		return PRRef{Repo: m[1], Number: n}, err
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
	if err != nil || n <= 0 {
		return PRRef{}, fmt.Errorf("agentjob: bad pull request %q (want a number or its URL)", s)
	}
	return PRRef{Number: n}, nil
}

// InferPRs finds the pull requests a question asks to have merged, for a
// round that did not name them. A question that never mentions merging
// yields none: a PR in it is context, not what the job waits for.
func InferPRs(text string) []PRRef {
	if !mergeAsk.MatchString(text) {
		return nil
	}
	var out []PRRef
	add := func(p PRRef) {
		if p.Number > 0 && !slices.ContainsFunc(out, func(o PRRef) bool { return o.Number == p.Number }) {
			out = append(out, p)
		}
	}
	for _, m := range prURL.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[2])
		add(PRRef{Repo: m[1], Number: n})
	}
	for _, m := range prNumber.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(m[1])
		add(PRRef{Number: n})
	}
	return out
}

// PRList names the pull requests the question still waits for, as
// "PR #1 and PR #2"; empty when it waits for a reply only.
func (q Question) PRList() string { return prList(q.PRs, true) }

func prList(prs []PRRef, openOnly bool) string {
	var names []string
	for _, p := range prs {
		if !openOnly || !p.Merged {
			names = append(names, "PR #"+strconv.Itoa(p.Number))
		}
	}
	return strings.Join(names, " and ")
}

// PRMerged tells every question waiting for this pull request that it is
// merged. A question whose last PR this was is settled and its job woken;
// those are returned. It is safe to repeat: a job whose question was settled
// but never woken (a crash in between) is woken by the next call.
func (s *Store) PRMerged(repo string, number int) ([]Question, error) {
	qs, err := s.Questions()
	if err != nil {
		return nil, err
	}
	var settled []Question
	var errs []error
	for _, q := range qs {
		if !slices.ContainsFunc(q.PRs, func(p PRRef) bool { return p.matches(repo, number) }) {
			continue
		}
		done, out := false, q
		err := s.UpdateQuestion(q.ID, func(q *Question) error {
			if !s.waitsOn(*q) {
				return nil // answered or dropped meanwhile
			}
			if q.AnsweredAt != "" {
				done, out = q.Via == ViaMerge, *q
				return nil
			}
			for i := range q.PRs {
				if q.PRs[i].matches(repo, number) {
					q.PRs[i].Merged = true
				}
			}
			if q.PRList() != "" {
				return nil // others still open
			}
			q.Answer = prList(q.PRs, false) + " merged."
			q.Via, q.AnsweredAt = ViaMerge, time.Now().UTC().Format(time.RFC3339)
			done, out = true, *q
			return nil
		})
		if err == nil && done {
			if err = s.wakeAsker(out); err == nil {
				settled = append(settled, out)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("question %s: %w", q.ID, err))
		}
	}
	return settled, errors.Join(errs...)
}
