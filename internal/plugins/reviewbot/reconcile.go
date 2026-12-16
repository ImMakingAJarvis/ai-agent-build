// The hourly reconcile (rvb-7): the webhook is the fast path, and a PR
// whose event was missed — github-bridge down, the plugin disabled when
// it fired, a delivery dead-lettered — would sit unreviewed forever.
// On every sched.hourly.tick the plugin lists the open pull requests of
// each allow-listed repo and asks for the review of every one that the
// event path would have asked for. RequestReviewMode dedupes on the head
// SHA, so a repeat is harmless, and the tick asks for at most
// maxReconcileRequests of them so switching the bot on never floods the
// reviewers.
//
// The filters are the event path's, read from the same settings: not a
// draft, not a fork, the author in `authors`, the `require_label` label
// when that is set, the repo in `repos` (the reconcile lists those repos
// and no others).

package reviewbot

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghapp"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/sched"
)

// HourlyRoutingKey is the routing key the reconcile listens on: the tick
// cmd/sched-tick publishes on every hour boundary.
var HourlyRoutingKey = sched.RoutingKey(sched.Hourly)

// MaxReconcileRequests is how many review requests one tick makes. The
// rest wait for the next hour; turning the bot on with a backlog of open
// PRs must not dump twenty reviews on the reviewers at once.
const MaxReconcileRequests = 3

// ReviewAppConfEnv names the directory holding the review App's conf
// ($GHAPP_ID, $GHAPP_ORG, key.pem, token.cache). Empty means
// ~/.config/ghapp-review — the second App's conf dir (rvb, Nathan's
// step 5 of the plan), never the main App's ~/.config/ghapp.
const ReviewAppConfEnv = "REVIEW_APP_CONF"

// ghPRLister is the slice of *ghreview.Client the reconcile needs.
type ghPRLister interface {
	ListOpenPRs(ctx context.Context) ([]ghreview.OpenPR, error)
}

// ghFactory builds the GitHub client for one repo. Nil on the plugin:
// reviewAppClient, which mints the review App's installation token.
type ghFactory func(ctx context.Context, repo string) (ghPRLister, error)

// reconcileFilter is the setting set the reconcile gates a PR with.
type reconcileFilter struct {
	authors []string // empty: any author
	label   string   // empty: no label needed
}

// reason returns why pr is filtered out, or "" when it passes every
// gate. The order is the event path's: draft first, then the rest.
func (f reconcileFilter) reason(pr ghreview.OpenPR) string {
	switch {
	case pr.Draft:
		return "draft"
	case pr.Fork:
		return "fork"
	case len(f.authors) > 0 && !slices.Contains(f.authors, pr.Author):
		return "author"
	case f.label != "" && !slices.Contains(pr.Labels, f.label):
		return "label"
	}
	return ""
}

// reconcile is the sched.hourly.tick handler: list every allow-listed
// repo's open PRs and request the review of the ones the event path
// would have requested. It logs one line per tick.
func (p *Plugin) reconcile(ctx context.Context, env plugin.Env) error {
	log := env.Log()
	values := env.Values()
	repos, err := values.Strings("repos")
	if err != nil {
		return err
	}
	reviewer, err := values.String("reviewer")
	if err != nil {
		return err
	}
	authors, err := values.Strings("authors")
	if err != nil {
		return err
	}
	label, err := values.String("require_label")
	if err != nil {
		return err
	}
	maxPerDay, err := values.Int("max_reviews_per_day")
	if err != nil {
		return err
	}
	if _, err := values.String("dm_chat_id"); err != nil {
		return err
	}

	filter := reconcileFilter{authors: authors, label: label}
	dir := p.markerDir()
	countFile := filepath.Join(dir, "count-"+time.Now().UTC().Format("2006-01-02"))
	count, err := readCount(countFile)
	if err != nil {
		return err
	}

	open, requested := 0, 0
	for _, repo := range repos {
		prs, err := p.listOpenPRs(ctx, repo)
		if err != nil {
			return fmt.Errorf("review-bot: list open PRs in %s: %w", repo, err)
		}
		open += len(prs)
		for _, pr := range prs {
			// The two caps are the tick's own: past either, the rest of
			// the list waits for the next hour.
			if requested >= MaxReconcileRequests {
				reconcileSkip(log, repo, pr.Number, "tick cap", nil)
				continue
			}
			if maxPerDay > 0 && count+requested >= maxPerDay {
				reconcileSkip(log, repo, pr.Number, "daily cap reached", nil)
				continue
			}
			if reason := filter.reason(pr); reason != "" {
				reconcileSkip(log, repo, pr.Number, reason, nil)
				continue
			}
			ok, err := p.reconcileRecord(env, log, pr)
			if err != nil || !ok {
				if err != nil {
					return err
				}
				continue // reconcileRecord logged the reason
			}
			if err := p.requestReconciled(ctx, env, log, repo, pr, reviewer, dir, countFile); err != nil {
				return err
			}
			requested++
		}
	}

	log.Info(fmt.Sprintf("review-bot: reconcile: %d open, %d requested, %d skipped",
		open, requested, open-requested))
	return nil
}

// reconcileRecord applies the review-record gates to one open PR and
// logs the reason when it must not be re-requested this tick. It is the
// event path's dedupe, read from the record rather than the marker:
//
//   - settled — the PR merged; nothing to review;
//   - the round cap (max_rounds in config/review.yaml) reached;
//   - the last bot review was posted at this very head;
//   - the last verdict was changes_requested and this round's rvfix job
//     is not done — the author is still working.
func (p *Plugin) reconcileRecord(env plugin.Env, log *slog.Logger, pr ghreview.OpenPR) (bool, error) {
	rec, err := p.loadRecord(pr.Number)
	if err != nil {
		return false, fmt.Errorf("review-bot: read review record for PR %d: %w", pr.Number, err)
	}
	reason := ""
	switch {
	case rec.SettledAt != "":
		reason = "settled"
	case p.atRoundCap(rec):
		reason = "round cap"
	case rec.LastReviewedSHA == pr.HeadSHA:
		reason = "already reviewed"
	}
	if reason == "" {
		if ok, why := p.roundReady(env, pr.Number, rec); !ok {
			reason = why
		}
	}
	if reason != "" {
		reconcileSkip(log, "", pr.Number, reason, nil)
		return false, nil
	}
	return true, nil
}

// atRoundCap reports whether the record has used up the review rounds
// config/review.yaml allows (max_rounds; the default when the config
// cannot be read).
func (p *Plugin) atRoundCap(rec reviewstate.Record) bool {
	max := p.maxRounds()
	return max > 0 && rec.Rounds >= max
}

// requestReconciled asks for the review in bot mode and records it the
// way the event path does, so a webhook that arrives later at the same
// head skips `already reviewed` instead of asking twice.
func (p *Plugin) requestReconciled(ctx context.Context, env plugin.Env, log *slog.Logger, repo string,
	pr ghreview.OpenPR, reviewer, dir, countFile string) error {
	req := p.request
	if req == nil {
		svc, err := newReviewService()
		if err != nil {
			return fmt.Errorf("review-bot: build review service: %w", err)
		}
		req = svc
	}
	jobID, held, err := req.RequestReviewMode(ctx, pr.Number, pr.HeadRef, reviewer, "", pr.HeadSHA, "bot")
	if err != nil {
		return fmt.Errorf("review-bot: request review for PR %d: %w", pr.Number, err)
	}
	if err := writeMarker(filepath.Join(dir, "reviewed-"+strconv.Itoa(pr.Number)),
		pr.HeadSHA+" "+time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if jobID == "" && !held {
		// RequestReviewMode deduped: a review is already in flight here.
		reconcileSkip(log, repo, pr.Number, "dup", nil)
		return nil
	}
	if err := bumpCount(countFile); err != nil {
		return err
	}
	log.Info("review-bot: reconcile requested",
		"pr", pr.Number, "repo", repo, "reviewer", reviewer,
		"job", jobID, "held", held, "head", pr.HeadSHA)
	return nil
}

// listOpenPRs lists one repo's open PRs through the review App.
func (p *Plugin) listOpenPRs(ctx context.Context, repo string) ([]ghreview.OpenPR, error) {
	build := p.gh
	if build == nil {
		build = reviewAppClient
	}
	client, err := build(ctx, repo)
	if err != nil {
		return nil, err
	}
	return client.ListOpenPRs(ctx)
}

// reviewAppClient builds the GitHub client for repo with the review
// App's installation token: ghapp.LoadConfig over $REVIEW_APP_CONF (or
// ~/.config/ghapp-review), then a token from that App's conf dir. The
// token and the JWT are never logged.
func reviewAppClient(ctx context.Context, repo string) (ghPRLister, error) {
	dir := os.Getenv(ReviewAppConfEnv)
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("review-bot: home dir: %w", err)
		}
		dir = filepath.Join(home, ".config", "ghapp-review")
	}
	cfg, err := ghapp.LoadConfig(dir)
	if err != nil {
		return nil, fmt.Errorf("review-bot: review app conf %s: %w", dir, err)
	}
	token, err := cfg.Token(ctx, http.DefaultClient)
	if err != nil {
		return nil, fmt.Errorf("review-bot: review app token: %w", err)
	}
	return ghreview.Client{Token: token, APIBase: cfg.APIBase, Repo: repo}, nil
}

// reconcileSkip logs the one line a filtered PR gets on the tick. It is
// the event path's skip line with the repo and no delivery: a tick has
// no message id to name.
func reconcileSkip(log *slog.Logger, repo string, pr int, reason string, err error) {
	args := []any{"reason", reason, "pr", pr}
	if repo != "" {
		args = append(args, "repo", repo)
	}
	if err != nil {
		args = append(args, "err", err)
	}
	log.Info("review-bot: reconcile skip", args...)
}