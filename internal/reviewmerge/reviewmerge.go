// Package reviewmerge treats a merged pull request as the review approval
// (Nathan, 2026-12-12): "merging the PR would also count as an approval,
// and should also continue/trigger whatever was supposed to trigger". When
// a PR merges while the review flow is still listening — with a review
// pending, a review in flight, or the author parked on the review corr —
// the merge itself is the verdict: the reviewstate record is settled (so
// the five-minute check never revives a merged PR) and every waiting job
// whose WaitOn names a review corr for that PR gets the corr recorded as a
// merge-as-approval result and is woken, exactly as a reviewer answer
// would wake it.
package reviewmerge

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// Event is the subset of a GitHub pull_request webhook the merge listener
// needs — the same shape cmd/repo-refresh-listener parses.
type Event struct {
	Action      string `json:"action"`
	Number      int    `json:"number"`
	PullRequest struct {
		Merged bool `json:"merged"`
		Base   struct {
			Ref string `json:"ref"`
		} `json:"base"`
	} `json:"pull_request"`
}

// ShouldSettle reports whether the event is a pull request merging into
// main: action closed, merged true, base main.
func ShouldSettle(e Event) bool {
	return e.Action == "closed" && e.PullRequest.Merged && e.PullRequest.Base.Ref == "main"
}

// CorrsFor returns the corr prefix a PR's review waits carry: review
// requests name their correlation ids rev-<pr>-<suffix>
// (scripts/jarvis-review.sh), so a merge for PR pr resolves every corr
// with this prefix and nothing else.
func CorrsFor(pr int) string {
	return fmt.Sprintf("rev-%d-", pr)
}

// ResultRef is what a merge-as-approval result records for the corr: the
// woken round reads it in its continuation to learn why it woke.
func ResultRef(pr int) string {
	return fmt.Sprintf("merge-as-approval: PR #%d merged (a merge counts as the review approval)", pr)
}

// Outcome is what Settle did for one PR.
type Outcome struct {
	// RecordSettled is true when a live review record existed and was
	// settled by this call; RecordAlready when it was already settled.
	RecordSettled bool
	RecordAlready bool
	// Results lists the "job corr" pairs recorded as merge-as-approval.
	Results []string
	// Woken lists the jobs Wake accepted (the others may still be parked
	// on a further corr, or were not waiting).
	Woken []string
}

// Settler settles merged PRs against the review records and the agent job
// store. Dir is the reviewstate dir (reviewstate.DefaultDir) and Store the
// agent job store; Now is pinned by tests.
type Settler struct {
	Dir   string
	Store *agentjob.Store
	Now   func() time.Time
}

// Settle applies "a merge counts as the approval" to PR pr:
//
//   - the reviewstate record for pr, if one exists and is live, is settled:
//     SettledAt is stamped, SettledBy says "merge", and the record is
//     saved — the five-minute check skips settled records, so a merged PR
//     is never revived;
//   - every waiting job in the store whose WaitOn names a corr with the
//     PR's prefix (rev-<pr>-…) gets that corr recorded (results sidecar +
//     continuation refs) and is woken. A wake that finds a further corr of
//     the job outstanding leaves it parked (ErrWaitOnUnmet) — the merge
//     resolves only its own corr.
//
// Settle is idempotent: a record already settled is not re-stamped,
// RecordResult replaces the same corr, and Wake of a job that is not
// waiting is a no-op. A PR with no record and no parked job settles
// nothing and is not an error.
func (s Settler) Settle(pr int) (Outcome, error) {
	var out Outcome
	if pr <= 0 {
		return out, fmt.Errorf("reviewmerge: bad PR number %d", pr)
	}

	rec, err := reviewstate.Load(s.Dir, pr)
	switch {
	case err == nil:
		if rec.SettledAt != "" {
			out.RecordAlready = true
		} else {
			rec.SettledAt = s.now().UTC().Format(time.RFC3339)
			rec.SettledBy = "merge"
			if err := reviewstate.Save(s.Dir, rec); err != nil {
				return out, err
			}
			out.RecordSettled = true
		}
	case !errors.Is(err, os.ErrNotExist):
		return out, err
	}

	prefix := CorrsFor(pr)
	if s.Store == nil {
		// Record-only settle: no agent job store wired.
		return out, nil
	}
	jobs, err := s.Store.List()
	if err != nil {
		return out, err
	}
	for _, j := range jobs {
		if j.Status != agentjob.Waiting {
			continue
		}
		for _, corr := range j.WaitOn {
			if !strings.HasPrefix(corr, prefix) {
				continue
			}
			ref := ResultRef(pr)
			if err := s.Store.RecordResult(j.ID, corr, ref); err != nil {
				return out, err
			}
			out.Results = append(out.Results, j.ID+" "+corr)
			if _, err := s.Store.Wake(j.ID, ref); err != nil {
				if errors.Is(err, agentjob.ErrWaitOnUnmet) {
					// A further corr of this job is still outstanding:
					// the job stays parked until the rest arrive (or
					// its deadline passes). The merge resolved its own.
					continue
				}
				return out, err
			}
			out.Woken = append(out.Woken, j.ID)
		}
	}
	return out, nil
}

func (s Settler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}