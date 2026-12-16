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
// The plugin is opt-in (DefaultEnabled false) until Nathan switches it
// on at /settings. rb-plan-1 extends this package with the GitHub side
// (the review App, the changes-requested loop) and must not add a
// second trigger or queue.
package reviewbot

import (
	"context"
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
}

// New returns the review-bot plugin instance.
func New() *Plugin { return &Plugin{} }

// Manifest declares the trigger: it listens on github.pull_request,
// off by default (the opt-in switch is Nathan's), and carries the repo
// allow-list, the reviewer, the daily cap and the DM chat id.
func (*Plugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      ID,
		Name:    "Review bot",
		Summary: "opt-in trigger: ready PRs in the allow-listed repos request a review, capped per day",
		Listens: []string{githubevent.KeyPullRequest},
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
				Help:    "the reviewer queue the request lands on (config/review.yaml)",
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
	pr, err := githubevent.Parse(d.RoutingKey, d.Body)
	if err != nil {
		skip(log, d, 0, "not a pull request event", err)
		return nil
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

	dir := p.stateDir
	if dir == "" {
		dir = filepath.Join(agentjob.DataDir(), "plugins", ID)
	}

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
	if markerExists(dir, "reviewed-"+strconv.Itoa(pr.Number)) {
		skip(log, d, pr.Number, "already reviewed", nil)
		return nil
	}
	countFile := filepath.Join(dir, "count-"+time.Now().UTC().Format("2006-01-02"))
	count, err := readCount(countFile)
	if err != nil {
		return err
	}
	if maxPerDay > 0 && count >= maxPerDay {
		capped := filepath.Join(dir, "capped-"+strconv.Itoa(pr.Number))
		if !markerExists(dir, "capped-"+strconv.Itoa(pr.Number)) {
			// One DM per PR at the cap, remembered in the marker file.
			text := fmt.Sprintf("review-bot: PR #%d (%s) hit the daily review cap (%d) — no review requested.",
				pr.Number, pr.Title, maxPerDay)
			if err := env.Notify(ctx, text); err != nil {
				log.Error("review-bot: cap DM", "err", err, "pr", pr.Number)
			}
			if err := writeMarker(capped, time.Now().UTC().Format(time.RFC3339)); err != nil {
				return err
			}
		}
		skip(log, d, pr.Number, "daily cap reached", nil)
		return nil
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
