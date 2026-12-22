// Package reviewbot is the PR review bot trigger (plg-12,
// docs/work-board/plugins-plan.md): every github.pull_request delivery
// goes through githubevent.Parse and then the opt-in filters — repo
// allow-list, author is not a bot, not a draft, not already reviewed
// (marker file), daily cap not exceeded (marker file) — and on a pass
// the review is requested in bot mode through the same request path
// the '!review' chat command makes (reviewrequest.RequestReviewMode,
// cmd/jarvis-chat/review.go). Every skip logs exactly one line with its
// reason; the live check reads those lines.
//
// The loop's other half (rvb-6) is the github.pull_request_review
// side: the review App's own verdict either queues the fix job that
// answers it (fix.go), waits for that job before the next round, or
// hands an approved PR to the owner.
//
// The plugin is opt-in (DefaultEnabled false) until Nathan switches it
// on at /settings. rb-plan-1 extends this package with the GitHub side
// (the review App, the changes-requested loop) and must not add a
// second trigger or queue.
package reviewbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/githubevent"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewcfg"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewrequest"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// ID is the plugin's manifest id: the queue plugin.review-bot, the
// settings key and the marker directory <data>/plugins/review-bot.
const ID = "review-bot"

// ReviewRequester is the review-request path the '!review' command
// makes: *reviewrequest.Service implements it, and the tests swap in a
// fake that records the call. The plugin always asks for bot mode
// (rvb-5): the mode rides on the queue message and the review record.
type ReviewRequester interface {
	RequestReviewMode(ctx context.Context, pr int, branch, reviewer, planeItem, head, mode string) (jobID string, held bool, err error)
}

// Plugin requests reviews for pull requests that pass every filter.
// Both fields are injection points for the tests; zero means default.
type Plugin struct {
	// stateDir holds the marker files (reviewed-<pr>, capped-<pr>,
	// count-<date>). Empty: <JARVIS_DATA_DIR or the agent data
	// dir>/plugins/review-bot, the same tree the host keeps its
	// bindings files in (specs/plugind.md).
	stateDir string
	// request is the review-request path. Nil: the real
	// reviewrequest.Service, built per delivery so a config reload is
	// picked up.
	request ReviewRequester
	// store reads the job queue to find the job that wrote a branch
	// (rvb-6). Nil: agentjob.Open(agentjob.DataDir()).
	store JobLister
	// records is the reviewstate directory the loop's records live in
	// (rvb-6). Empty: reviewstate.DefaultDir().
	records string
	// maxRoundsFn reads max_rounds from config/review.yaml (rvb-6):
	// at the cap the bot stops waking the author and DMs the owner.
	// Nil: the config is loaded per delivery.
	maxRoundsFn func() int
	// gh builds the GitHub client the hourly reconcile lists open PRs
	// through (rvb-7). Nil: reviewAppClient, which mints the review
	// App's token from $REVIEW_APP_CONF.
	gh ghFactory
}

// New returns the review-bot plugin instance.
func New() *Plugin { return &Plugin{} }

// Manifest declares the trigger: it listens on github.pull_request,
// github.pull_request_review and the hourly tick (rvb-7, the reconcile
// that catches a PR whose event was missed), off by default (the opt-in
// switch is Nathan's), and carries the repo allow-list, the reviewer,
// the daily cap, the DM chat id, the review bot's login, who fixes a PR
// after changes are requested, the authors and the required label.
func (*Plugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      ID,
		Name:    "Review bot",
		Summary: "opt-in trigger: ready PRs in the allow-listed repos request a review, capped per day",
		Listens: []string{githubevent.KeyPullRequest, githubevent.KeyPullRequestReview, HourlyRoutingKey},
		Settings: []plugin.Field{
			{
				Key:   "repos",
				Label: "Repos",
				Help:  "repo full names whose pull requests get a review request (the allow-list); an empty list reviews nothing",
				Type:  plugin.TypeStrings,
				Default: []string{
					"ImMakingAJarvis/ai-agent-build",
				},
			},
			{
				Key:     "reviewer",
				Label:   "Reviewer",
				Help:    "the reviewer queue the request lands on (config/review.yaml); local maps to sonnet until a local reviewer exists",
				Type:    plugin.TypeEnum,
				Default: "sonnet",
				Options: []string{"sonnet", "opus", "local"},
			},
			{
				Key:     "max_reviews_per_day",
				Label:   "Max reviews per day",
				Help:    "review requests allowed per UTC day; at the cap the bot DMs the owner once per PR and stops",
				Type:    plugin.TypeInt,
				Default: 5,
				Min:     1,
				Max:     50,
			},
			{
				Key:   "dm_chat_id",
				Label: "DM chat id",
				Help:  "Discord chat the cap DM targets; empty means the owner DM the host sends Notify to",
				Type:  plugin.TypeString,
			},
			{
				Key:     "bot_login",
				Label:   "Review bot login",
				Help:    "the GitHub login the review App posts its reviews as (the App's real login, <slug>[bot]); a review from anyone else is ignored",
				Type:    plugin.TypeString,
				Default: "jarvis-review-bot[bot]",
			},
			{
				Key:     "fix_driver",
				Label:   "Fix driver",
				Help:    "who fixes a PR after changes are requested: same — the driver that wrote the branch (local when no job is found on it), or local — always the local model",
				Type:    plugin.TypeEnum,
				Default: "same",
				Options: []string{"same", "local"},
			},
			{
				Key:   "authors",
				Label: "Authors",
				Help:  "logins the hourly reconcile reviews; an empty list reviews any author",
				Type:  plugin.TypeStrings,
				Default: []string{
					"Nathan219",
					"thisappismakingajarvis[bot]",
				},
			},
			{
				Key:   "require_label",
				Label: "Required label",
				Help:  "the hourly reconcile only reviews a PR carrying this label; empty means no label is needed",
				Type:  plugin.TypeString,
			},
		},
		DefaultEnabled: false,
		Concurrency:    plugin.DefaultConcurrency,
		Timeout:        plugin.DefaultTimeout,
	}
}

var _ plugin.Plugin = (*Plugin)(nil)

// Handle parses the delivery, applies the filters in order and requests
// the review on a pass. A delivery that does not parse is a skip (the
// parser says ErrNotPR for anything outside the pull_request family); a
// failing review request is an error, so the host retries it and then
// dead-letters it — a request that never landed is worth seeing.
func (p *Plugin) Handle(ctx context.Context, d plugin.Delivery, env plugin.Env) error {
	log := env.Log()
	// The hourly tick is the other trigger (rvb-7): it carries no
	// pull_request payload, so it is dispatched before the parser.
	if d.RoutingKey == HourlyRoutingKey {
		return p.reconcile(ctx, env)
	}
	pr, err := githubevent.Parse(d.RoutingKey, d.Body)
	if err != nil {
		skip(log, d, 0, "not a pull request event", err)
		return nil
	}
	// A review delivery is the other half of the loop (rvb-6): the
	// verdict decides whether the author is woken to fix the PR or the
	// owner is told it is approved.
	if pr.Event == "pull_request_review" {
		return p.handleReview(ctx, d, pr, env)
	}

	values := env.Values()
	repos, err := values.Strings("repos")
	if err != nil {
		return err
	}
	reviewer, err := values.String("reviewer")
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

	dir := p.markerDir()

	// The filters, in order; every miss logs one line and stops.
	if !slices.Contains(repos, pr.Repo) {
		skip(log, d, pr.Number, "repo not in allow-list", nil)
		return nil
	}
	if isBotAuthor(pr.Author) {
		skip(log, d, pr.Number, "bot author", nil)
		return nil
	}
	if pr.Draft {
		skip(log, d, pr.Number, "draft", nil)
		return nil
	}
	// Already reviewed at THIS head: the marker carries the SHA the
	// review was requested for, so a re-delivered event is a dup while a
	// push onto the branch (rvb-6's next round) is not.
	if head, ok := readMarker(dir, "reviewed-"+strconv.Itoa(pr.Number)); ok && head == pr.HeadSHA {
		skip(log, d, pr.Number, "already reviewed", nil)
		return nil
	}
	countFile := filepath.Join(dir, "count-"+time.Now().UTC().Format("2006-01-02"))
	count, err := readCount(countFile)
	if err != nil {
		return err
	}
	if maxPerDay > 0 && count >= maxPerDay {
		text := fmt.Sprintf("review-bot: PR #%d (%s) hit the daily review cap (%d) — no review requested.",
			pr.Number, pr.Title, maxPerDay)
		if err := dmOnce(ctx, env, log, dir, "capped-"+strconv.Itoa(pr.Number), text, pr.Number); err != nil {
			return err
		}
		skip(log, d, pr.Number, "daily cap reached", nil)
		return nil
	}

	// rvb-6: a push onto a PR the bot asked for changes on earns the
	// next round only once the fix job is done. Until then the author is
	// still working and the reviewer would look at a head in motion.
	if pr.Action == "synchronize" {
		ok, reason, err := p.nextRoundReady(env, pr)
		if err != nil {
			return err
		}
		if !ok {
			skip(log, d, pr.Number, reason, nil)
			return nil
		}
	}

	// A pass: the same call '!review' makes.
	req := p.request
	if req == nil {
		req, err = newReviewService()
		if err != nil {
			return fmt.Errorf("review-bot: build review service: %w", err)
		}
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
		// RequestReviewMode deduped: a review is already in flight at
		// this head.
		skip(log, d, pr.Number, "dup", nil)
		return nil
	}
	if err := bumpCount(countFile); err != nil {
		return err
	}
	log.Info("review-bot: requested",
		"pr", pr.Number, "reviewer", reviewer, "job", jobID, "held", held,
		"repo", pr.Repo, "head", pr.HeadSHA)
	return nil
}

// handleReview acts on one github.pull_request_review delivery
// (rvb-6). Only the review App's own reviews count: a review from
// anyone else, or on a repo outside the allow-list, is skipped not-bot.
// A changes_requested verdict queues the fix job; an approval DMs the
// owner once per head; a comment changes nothing.
func (p *Plugin) handleReview(ctx context.Context, d plugin.Delivery, pr githubevent.PR, env plugin.Env) error {
	log := env.Log()
	values := env.Values()
	botLogin, err := values.String("bot_login")
	if err != nil {
		return err
	}
	repos, err := values.Strings("repos")
	if err != nil {
		return err
	}
	if pr.Reviewer != botLogin || !slices.Contains(repos, pr.Repo) {
		skip(log, d, pr.Number, "not-bot", nil)
		return nil
	}
	dir := p.markerDir()
	switch pr.ReviewState {
	case "changes_requested":
		return p.changesRequested(ctx, d, pr, env, dir)
	case "approved":
		return p.approved(ctx, pr, env, dir)
	default:
		// commented (and dismissed) is not a verdict: the review has
		// nothing for the loop to act on.
		return nil
	}
}

// changesRequested queues the job that fixes PR pr's branch, or DMs the
// owner when the record has already used up max_rounds.
func (p *Plugin) changesRequested(ctx context.Context, d plugin.Delivery, pr githubevent.PR, env plugin.Env, dir string) error {
	log := env.Log()
	rec, err := p.loadRecord(pr.Number)
	if err != nil {
		return fmt.Errorf("review-bot: read review record for PR %d: %w", pr.Number, err)
	}
	if max := p.maxRounds(); max > 0 && rec.Rounds >= max {
		text := fmt.Sprintf("review-bot: PR #%d used up its review rounds (%d of %d) — the bot is stopping; merging is yours or it is not merged.",
			pr.Number, rec.Rounds, max)
		if err := dmOnce(ctx, env, log, dir, "roundcap-"+strconv.Itoa(pr.Number), text, pr.Number); err != nil {
			return err
		}
		skip(log, d, pr.Number, "round cap reached", nil)
		return nil
	}

	fixDriver, err := env.Values().String("fix_driver")
	if err != nil {
		return err
	}
	author, found, err := p.branchJob(pr.HeadRef)
	if err != nil {
		return fmt.Errorf("review-bot: look up the author of PR %d: %w", pr.Number, err)
	}
	driver := ResolveFixDriver(fixDriver, author, found)
	spec := FixSpec(FixArgs{
		PR:       pr.Number,
		Round:    rec.Rounds,
		Branch:   pr.HeadRef,
		Repo:     pr.Repo,
		ReviewID: rec.LastReviewID,
		Driver:   driver,
	})
	added, err := env.Enqueue(spec)
	if err != nil {
		return fmt.Errorf("review-bot: enqueue fix job for PR %d: %w", pr.Number, err)
	}
	if !added {
		// The id is per round: this round's fix job is already queued.
		skip(log, d, pr.Number, "fix job queued", nil)
		return nil
	}
	log.Info(fmt.Sprintf("review-bot: #%d changes requested → %s (%s)", pr.Number, spec.ID, driver),
		"pr", pr.Number, "job", spec.ID, "driver", driver,
		"branch", pr.HeadRef, "round", rec.Rounds)
	return nil
}

// approved tells the owner the review bot approved the PR, once per head
// (marker approved-<pr>-<sha>): a re-delivered approval at the same
// commit is not a second approval.
func (p *Plugin) approved(ctx context.Context, pr githubevent.PR, env plugin.Env, dir string) error {
	marker := fmt.Sprintf("approved-%d-%s", pr.Number, pr.HeadSHA)
	if markerExists(dir, marker) {
		// This head was already announced; a re-delivery is not a new
		// approval.
		return nil
	}
	rec, err := p.loadRecord(pr.Number)
	if err != nil {
		return fmt.Errorf("review-bot: read review record for PR %d: %w", pr.Number, err)
	}
	text := fmt.Sprintf("PR #%d approved by the review bot (round %d). Merging is yours.", pr.Number, rec.Rounds)
	return dmOnce(ctx, env, env.Log(), dir, marker, text, pr.Number)
}

// nextRoundReady reports whether a synchronize on pr may request the
// next review round (rvb-6). A PR the bot has not asked for changes on
// keeps plg-12's behaviour. On a PR whose last verdict was
// changes_requested the next round waits for the fix job
// rvfix-<pr>-r<round> to be done; until then the reason is
// author-working.
func (p *Plugin) nextRoundReady(env plugin.Env, pr githubevent.PR) (ok bool, reason string, err error) {
	rec, err := p.loadRecord(pr.Number)
	if err != nil {
		return false, "", fmt.Errorf("review-bot: read review record for PR %d: %w", pr.Number, err)
	}
	ok, reason = p.roundReady(env, pr.Number, rec)
	return ok, reason, nil
}

// roundReady is nextRoundReady's half that only needs the record, for
// callers that already hold it (the hourly reconcile, rvb-7).
func (p *Plugin) roundReady(env plugin.Env, prNumber int, rec reviewstate.Record) (ok bool, reason string) {
	if rec.LastVerdict != "changes_requested" {
		return true, ""
	}
	job, err := env.Job(FixJobID(prNumber, rec.Rounds))
	if err != nil || job.Status != agentjob.Done {
		return false, "author-working"
	}
	return true, ""
}

// dmOnce DMs the owner once per marker file: the message goes out only
// when the marker does not exist yet, and the marker is written either
// way so a delivery loop cannot spam the owner.
func dmOnce(ctx context.Context, env plugin.Env, log *slog.Logger, dir, marker, text string, pr int) error {
	if markerExists(dir, marker) {
		return nil
	}
	if err := env.Notify(ctx, text); err != nil {
		log.Error("review-bot: DM", "err", err, "pr", pr, "marker", marker)
	}
	return writeMarker(filepath.Join(dir, marker), time.Now().UTC().Format(time.RFC3339))
}

// markerDir is the plugin's marker directory: stateDir when set (the
// tests), otherwise <data>/plugins/review-bot.
func (p *Plugin) markerDir() string {
	if p.stateDir != "" {
		return p.stateDir
	}
	return filepath.Join(agentjob.DataDir(), "plugins", ID)
}

// loadRecord reads the PR's review record. A record that was never
// written is the zero record, not an error: the PR has not been through
// a bot review yet.
func (p *Plugin) loadRecord(pr int) (reviewstate.Record, error) {
	dir := p.records
	if dir == "" {
		dir = reviewstate.DefaultDir()
	}
	rec, err := reviewstate.Load(dir, pr)
	if errors.Is(err, os.ErrNotExist) {
		return reviewstate.Record{}, nil
	}
	return rec, err
}

// defaultMaxRounds is config/review.yaml's max_rounds when the config
// cannot be read or leaves it unset.
const defaultMaxRounds = 3

// maxRounds is the number of review rounds a PR gets before the bot
// stops waking the author and hands the PR to the owner.
func (p *Plugin) maxRounds() int {
	if p.maxRoundsFn != nil {
		return p.maxRoundsFn()
	}
	cfg, err := loadReviewConfig()
	if err != nil || cfg.MaxRounds <= 0 {
		return defaultMaxRounds
	}
	return cfg.MaxRounds
}

// branchJob returns the job that wrote branch: the newest job in the
// queue cut on it, ignoring the plugin's own fix jobs.
func (p *Plugin) branchJob(branch string) (agentjob.Job, bool, error) {
	store := p.store
	if store == nil {
		var err error
		if store, err = agentjob.Open(agentjob.DataDir()); err != nil {
			return agentjob.Job{}, false, err
		}
	}
	jobs, err := store.List()
	if err != nil {
		return agentjob.Job{}, false, err
	}
	job, found := NewestBranchJob(jobs, branch)
	return job, found, nil
}

// readMarker returns the first field of a marker file (the head SHA the
// reviewed- marker was written for) and whether the file exists.
func readMarker(dir, name string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "", false
	}
	field, _, _ := strings.Cut(strings.TrimSpace(string(data)), " ")
	return field, true
}

// skip logs the one line every filtered delivery gets: the reason, the
// delivery's identity and, when there is one, the error.
func skip(log *slog.Logger, d plugin.Delivery, pr int, reason string, err error) {
	args := []any{"reason", reason, "routing_key", d.RoutingKey, "message_id", d.MessageID}
	if pr != 0 {
		args = append(args, "pr", pr)
	}
	if err != nil {
		args = append(args, "err", err)
	}
	log.Info("review-bot: skip", args...)
}

// isBotAuthor reports whether the PR author is a bot: GitHub bot
// accounts log in with the "[bot]" suffix (thisappismakingajarvis[bot],
// dependabot[bot], ...). An empty author is not a bot — the filters
// after it decide.
func isBotAuthor(author string) bool {
	return strings.HasSuffix(author, "[bot]")
}

func markerExists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

// writeMarker writes one marker file, creating the directory.
func writeMarker(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content+"\n"), 0o644)
}

// readCount reads the daily count file; a missing file is 0.
func readCount(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("review-bot: read %s: %w", path, err)
	}
	return n, nil
}

// bumpCount appends one to the daily count file.
func bumpCount(path string) error {
	n, err := readCount(path)
	if err != nil {
		return err
	}
	return writeMarker(path, strconv.Itoa(n+1))
}

// newReviewService builds the real sender side of a review request,
// wired exactly like '!review' (cmd/jarvis-chat/review.go
// newReviewService): the reviewstate dir, config/review.yaml and a
// queue publish over RABBITMQ_URL.
func newReviewService() (*reviewrequest.Service, error) {
	cfg, err := loadReviewConfig()
	if err != nil {
		return nil, err
	}
	return &reviewrequest.Service{
		Dir: reviewstate.DefaultDir(),
		Cfg: cfg,
		Publish: func(ctx context.Context, m queue.Message, q string) error {
			conn, err := queue.NewConn()
			if err != nil {
				return err
			}
			defer conn.Close()
			return conn.Publish(m, q)
		},
	}, nil
}

// loadReviewConfig reads the review config the same way the chat daemon
// does: $REVIEW_CONFIG (tests), then /config/review.yaml (the compose
// mount), then config/review.yaml (a checkout run from the repo root).
func loadReviewConfig() (reviewcfg.Config, error) {
	path := os.Getenv("REVIEW_CONFIG")
	if path == "" {
		if _, err := os.Stat("/config/review.yaml"); err == nil {
			path = "/config/review.yaml"
		} else {
			path = filepath.Join("config", "review.yaml")
		}
	}
	return reviewcfg.Load(path)
}
