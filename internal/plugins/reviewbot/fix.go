package reviewbot

// The changes-requested leg of the review loop (rvb-6): when the review
// bot asks for changes on a PR, the plugin queues the job that fixes it.
// The job is a normal job on the one queue — id rvfix-<pr>-r<round>, so a
// re-delivered review event cannot queue a second one (Store.Ingest is
// idempotent on the id) — class build at priority 500, the same band
// reviewturn.AuthorJob uses, because it is the same kind of work: the PR
// author picking the review back up.
//
// The driver is the one that wrote the PR when the setting says so
// (fix_driver: same), so the model that knows the diff fixes it; with
// fix_driver: local, or when no author job is found for the branch, the
// local model takes it.

import (
	"fmt"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// fixJobPrefix marks the jobs this plugin queues for a review round. The
// author lookup skips them so a fix job is never mistaken for the job
// that opened the PR (a fix job carries the same branch).
const fixJobPrefix = "rvfix-"

// driverLocal is the fallback driver: the local model, the default
// driver of the queue (agentjob.Spec.Driver).
const driverLocal = "local"

// fixPriority is the band a fix job runs in: above ordinary builds,
// below every fix — the band reviewturn.AuthorJob uses.
const fixPriority = 500

// JobLister is the read side of the job store the author lookup uses.
// *agentjob.Store implements it; the tests pass a real store over a
// temp dir.
type JobLister interface {
	List() ([]agentjob.Job, error)
}

// FixJobID is the queue id of the fix job for PR pr's round r. One per
// round, so Ingest's idempotence makes a repeated review event a no-op.
func FixJobID(pr, round int) string {
	return fmt.Sprintf("%s%d-r%d", fixJobPrefix, pr, round)
}

// FixArgs is what a fix job needs: the PR, the round it answers, the
// branch to push to, the review to read and the driver that runs it.
type FixArgs struct {
	PR       int
	Round    int
	Branch   string
	Repo     string
	ReviewID int64
	Driver   string
}

// FixSpec builds the job spec. The instructions name the two gh calls
// that read the review and its comments, and forbid the two things a fix
// round must never do: open another PR and merge.
func FixSpec(a FixArgs) agentjob.Spec {
	reviewID := "the latest review on the PR"
	if a.ReviewID != 0 {
		reviewID = fmt.Sprintf("%d", a.ReviewID)
	}
	return agentjob.Spec{
		ID:        FixJobID(a.PR, a.Round),
		Title:     fmt.Sprintf("PR #%d: fix review round %d", a.PR, a.Round),
		Branch:    a.Branch,
		Driver:    a.Driver,
		Class:     agentjob.ClassBuild,
		Priority:  fixPriority,
		CreatedAt: time.Now().UTC(),
		Instructions: fmt.Sprintf(
			"The review bot requested changes on PR #%d (branch %s). "+
				"Read the review: `GH_TOKEN=$(ghapp-token) gh api repos/%s/pulls/%d/reviews/%s` "+
				"and its comments `GH_TOKEN=$(ghapp-token) gh api repos/%s/pulls/%d/reviews/%s/comments`. "+
				"Fix what is right, reply on the PR to anything you disagree with "+
				"(`gh pr comment %d --body ...`), run the card's checks, commit and push to %s. "+
				"Do not open a new PR and do not merge.",
			a.PR, a.Branch, a.Repo, a.PR, reviewID, a.Repo, a.PR, reviewID, a.PR, a.Branch),
	}
}

// NewestBranchJob returns the newest job in jobs that was cut on branch
// — the job that wrote the PR — ignoring the plugin's own fix jobs. The
// comparison is CreatedAt, newest first; a job with no CreatedAt sorts
// last. found is false when no job carries the branch.
func NewestBranchJob(jobs []agentjob.Job, branch string) (job agentjob.Job, found bool) {
	if branch == "" {
		return agentjob.Job{}, false
	}
	for _, j := range jobs {
		if j.Spec.Branch != branch || strings.HasPrefix(j.ID, fixJobPrefix) {
			continue
		}
		if !found || j.CreatedAt.After(job.CreatedAt) {
			job, found = j, true
		}
	}
	return job, found
}

// ResolveFixDriver picks who fixes the PR: the author's driver when
// mode is "same" and an author job was found, otherwise local. An empty
// author driver is local too (the queue default).
func ResolveFixDriver(mode string, author agentjob.Job, found bool) string {
	if mode == "same" && found && author.Driver != "" {
		return author.Driver
	}
	return driverLocal
}
