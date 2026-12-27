// Package main is the review worker (Job 6 of docs/pr-review-build-plan.md):
// it consumes one cloud review queue (review.sonnet, review.opus or
// review.fable) and, per message, checks the pull request branch out in a
// throwaway worktree, runs the Go gate (go test ./... and go vet ./...), and —
// only if the gate passes — runs the cloud reviewer (the claude binary pinned
// to the reviewer's model, exactly the way internal/agentjob's defaultCommand
// builds the sonnet/opus command).
//
// The local queue (review.local) IS consumed here for the local reviewer:
// the model is served by the planner engine on the GPU side only inside a
// planning window, so this worker stays CPU-only, waits for the window
// (window.go) and never opens one; the model gets no shell, no web tool,
// no credential and no network.
//
// Every message is acknowledged, not retried, on the outcomes the spec calls
// "done": a good review, a failed gate, a held Fable record, and a poison
// message with no PR number. A returned error or a recovered panic is the only
// path to a nack, and it nacks without requeue so a bad message cannot loop.
package main

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghapp"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewlocal"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewverdict"
)

// gateOutputLimit caps the gate's combined output stored on a Result (Job 6b:
// trim to 4000 bytes).
const (
	gateOutputLimit    = 4000
	localContextTokens = 131072 // the planner engine serves the reviewer with -c 131072
)

// Bot mode (rvb-4): the review worker runs the reviewer read-only and posts
// its verdict itself with the review App's token, so the model never sees a
// GitHub token.
const (
	// botMode is the value of the queue message's "mode" payload that
	// selects the read-only path. rvb-5 adds the field to the request; a
	// message without it (every message today) keeps the old path.
	botMode = "bot"
	// gateVerdictLimit trims the gate output quoted in a failed-gate verdict.
	gateVerdictLimit = 3000
	// disabledPushURL is what the worktree's push URL becomes in bot mode.
	disabledPushURL = "DISABLED-review-bot-is-read-only"
	// defaultRepoSlug is the repository the bot reviews when
	// $REVIEW_REPO_SLUG does not name one.
	defaultRepoSlug = "ImMakingAJarvis/ai-agent-build"
)

// IsLocal reports whether queueName is the local reviewer's queue.
func IsLocal(queueName string) bool { return queueName == queue.ReviewLocalQueue }

// Delivery is one message from the review queue plus its acknowledgement
// actions. Ack settles it (it will not be redelivered); Nack rejects it
// without requeue (it does not go back to the head of the queue).
type Delivery struct {
	Body []byte
	Ack  func()
	Nack func()
}

// Source delivers review messages one at a time (prefetch 1, manual ack):
// the handler is called with each Delivery, and the next message is not
// delivered until the handler's Delivery is acked or nacked. Consume returns
// when the queue/channel closes. In production it wraps an AMQP channel; in
// tests a fake implements it.
type Source interface {
	Consume(handler func(Delivery)) error
}

// GateResult is the outcome of the gate in a worktree.
type GateResult struct {
	Pass bool
	Step string // "test" or "vet" — the failing step when Pass is false
	Out  string // combined output of the gate steps (untrimmed)
}

// Result is what one review message produced. It is logged for now; a later
// job publishes it back to the Plane item.
type Result struct {
	PR         int
	Branch     string
	PlaneItem  string
	Worktree   string
	GatePassed bool
	GateFailed bool
	GateStep   string
	GateOutput string // combined gate output, trimmed to gateOutputLimit
	Reviewed   bool
	ClaudeOut  string
	Poison     bool // body had no PR number; acked, not retried
	Held       bool // Fable record was held; acked without reviewing
	Parked     bool // the planning window was closed; the message is left unsettled for the broker to redeliver

	// Bot mode (rvb-4):
	Mode       string // the message's mode payload ("bot" or "")
	Verdict    string // the parsed verdict (approve, changes_requested, comment)
	Posted     bool   // the review was posted to GitHub
	ReviewID   int64  // the id GitHub gave the posted review
	Failed     bool   // the bot could not parse a verdict out of the review
	PostFailed bool   // posting the review to GitHub failed
}

// Worker consumes one review queue. The runners are function fields so tests
// can substitute a fake git (via PATH), a fake gate, and a fake claude; the
// defaults run the real commands.
type Worker struct {
	Queue   string // the review queue to consume
	Model   string // the reviewer id: sonnet, opus, or fable
	ModelID string // the resolved claude --model value (set by Setup)
	RepoDir string // the git repo the worktrees are created from
	BaseDir string // where the worktrees are created (never the live checkout)
	Dir     string // reviewstate dir (the held check)

	// Load reads the reviewstate record for a PR (defaults to
	// reviewstate.Load).
	Load func(dir string, pr int) (reviewstate.Record, error)
	// Save writes the record back (defaults to reviewstate.Save).
	Save func(dir string, r reviewstate.Record) error
	// Worktree checks out the branch in a new worktree and returns its path.
	Worktree func(pr int, branch string) (string, error)
	// Gate runs go test ./... and go vet ./... in dir.
	Gate func(dir string) GateResult
	// Claude runs the cloud reviewer with the resolved args and env.
	Claude func(args, env []string) (string, error)
	// Local runs the local reviewer; nil selects runLocalReview.
	Local func(ctx context.Context, wt string, pr int, branch string) (string, error)
	// Window reports whether the planning window is open; nil selects defaultWindow.
	Window func(ctx context.Context) bool
	// Engine is the planner engine URL; empty selects engineURL().
	Engine string
	// Wait is the sleep between window checks; zero selects windowPoll (30 s).
	Wait time.Duration

	// Bot mode (rvb-4) seams. All three default to the real thing and are
	// substituted in tests.
	// Git runs a git command in dir and returns its combined output.
	Git func(dir string, args ...string) (string, error)
	// Post submits one review to GitHub and returns its id.
	Post func(pr int, headSHA, event, body string, comments []ghreview.Comment) (int64, error)
	// PostPlane posts the short summary on the record's Plane item.
	PostPlane func(item, summary string) error
}

// Setup validates the required fields and resolves the reviewer model. The
// local queue uses the -model value as the planner engine's served name; cloud
// queues resolve a known claude reviewer alias.
func (w *Worker) Setup() error {
	if w.Queue == "" {
		return fmt.Errorf("review-worker: -queue is required")
	}
	if w.Model == "" {
		return fmt.Errorf("review-worker: -model is required")
	}
	if w.Model == "local" {
		return fmt.Errorf("review-worker: model local is not a reviewer id; name the local reviewer's full registry id, the entry under reviewers: in config/review.yaml on review.local")
	}
	if IsLocal(w.Queue) {
		w.ModelID = w.Model
	} else {
		m, err := reviewModel(w.Model)
		if err != nil {
			return err
		}
		w.ModelID = m
	}
	if w.BaseDir == "" {
		w.BaseDir = defaultBaseDir()
	}
	if w.RepoDir == "" {
		w.RepoDir = "."
	}
	return nil
}

// reviewModel resolves a cloud reviewer id to the claude --model value. Sonnet
// and Opus use agentjob.ModelFor (the same value defaultCommand uses); Fable is
// claude-fable-5-1 unless AGENT_FABLE_MODEL overrides it. The local alias is
// rejected here; Setup handles the local queue's served model name separately.
func reviewModel(reviewer string) (string, error) {
	switch reviewer {
	case "sonnet", "opus":
		return agentjob.ModelFor(reviewer), nil
	case "fable":
		if m := os.Getenv("AGENT_FABLE_MODEL"); m != "" {
			return m, nil
		}
		return "claude-fable-5-1", nil
	case "local":
		return "", fmt.Errorf("review-worker: model local is not a reviewer id; name the local reviewer's full registry id, the entry under reviewers: in config/review.yaml on review.local")
	default:
		return "", fmt.Errorf("review-worker: unknown reviewer %q", reviewer)
	}
}

// Run consumes the source, routing each Delivery through deliveryHandlerCtx.
func (w *Worker) Run(ctx context.Context, src Source) error {
	return src.Consume(func(d Delivery) { w.deliveryHandlerCtx(ctx, d) })
}

// deliveryHandler keeps the background-context wrapper for existing callers.
func (w *Worker) deliveryHandler(d Delivery) {
	w.deliveryHandlerCtx(context.Background(), d)
}

// deliveryHandlerCtx processes one Delivery and settles it: it acks when
// handleCtx returns nil (a good review, a failed gate, a held record, or a
// poison message) and nacks without requeue on a returned error or a recovered
// panic. A parked local review is left unsettled for broker redelivery.
func (w *Worker) deliveryHandlerCtx(ctx context.Context, d Delivery) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("review-worker: panic processing message: %v", r)
			d.Nack() // do not requeue
		}
	}()
	res, err := w.handleCtx(ctx, d.Body)
	if err != nil {
		log.Printf("review-worker: %v", err)
		d.Nack() // do not requeue
		return
	}
	if res.Parked {
		log.Printf("review-worker: PR %d parked until the planning window opens; the message stays on the queue", res.PR)
		return
	}
	d.Ack()
	w.logResult(res)
}

// handle runs one review message with a background context. It returns nil
// when the message is done with (acked) and an error when it should be
// rejected without requeue (nacked).
func (w *Worker) handle(body []byte) (Result, error) {
	return w.handleCtx(context.Background(), body)
}

// handleCtx runs one review message with the consumer's context.
func (w *Worker) handleCtx(ctx context.Context, body []byte) (Result, error) {
	var r Result
	m, err := queue.DecodeMessage(body)
	if err != nil {
		return r, fmt.Errorf("decode message: %w", err)
	}
	pr, ok := prFromMessage(m)
	if !ok {
		r.Poison = true
		log.Printf("review-worker: message %s has no PR number; acking (not retried)", m.ID)
		return r, nil
	}
	r.PR = pr
	rec, err := w.Load(w.Dir, pr)
	if err != nil {
		return r, fmt.Errorf("PR %d review record: %w", pr, err)
	}
	r.Branch = rec.Branch
	r.PlaneItem = rec.PlaneItem
	if rec.Held {
		r.Held = true
		log.Printf("review-worker: PR %d is held; acking without reviewing", pr)
		return r, nil
	}
	if IsLocal(w.Queue) {
		log.Printf("review-worker: PR %d waiting for the planning window", pr)
		if !w.waitWindow(ctx) {
			r.Parked = true
			return r, nil
		}
	}
	wt, err := w.Worktree(pr, rec.Branch)
	if err != nil {
		return r, fmt.Errorf("worktree for PR %d: %w", pr, err)
	}
	r.Worktree = wt
	r.Mode = m.Payload["mode"] // "" on every message until rvb-5 adds the field
	g := w.Gate(wt)
	r.GateOutput = trimTo(gateOutputLimit, g.Out)
	if r.Mode == botMode || IsLocal(w.Queue) {
		return w.botReview(ctx, r, rec, wt, g)
	}
	if !g.Pass {
		r.GateFailed = true
		r.GateStep = g.Step
		log.Printf("review-worker: PR %d gate %q failed; acking (failed review)", pr, g.Step)
		return r, nil
	}
	r.GatePassed = true
	args, env := w.claudeArgs(pr, rec.Branch, rec.PlaneItem)
	out, err := w.Claude(args, env)
	if err != nil {
		return r, fmt.Errorf("claude review of PR %d: %w", pr, err)
	}
	r.Reviewed = true
	r.ClaudeOut = trimTo(gateOutputLimit, out)
	return r, nil
}

// claudeArgs builds the cloud reviewer command the same way defaultCommand does
// for sonnet and opus: the claude binary (chosen by the caller), --model from
// ModelFor, --dangerously-skip-permissions, and -p with the review prompt. The
// environment never carries CUDA_VISIBLE_DEVICES (this worker takes no GPU).
func (w *Worker) claudeArgs(pr int, branch, planeItem string) ([]string, []string) {
	return w.commandFor(w.prompt(pr, branch, planeItem))
}

// commandFor builds the claude command for one prompt. The environment never
// carries CUDA_VISIBLE_DEVICES (this worker takes no GPU).
func (w *Worker) commandFor(prompt string) ([]string, []string) {
	args := []string{"--model", w.ModelID, "--dangerously-skip-permissions", "-p", prompt}
	env := make([]string, 0, len(os.Environ()))
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "CUDA_VISIBLE_DEVICES=") {
			continue // never hand the reviewer a GPU
		}
		env = append(env, e)
	}
	return args, env
}

// botReview is the bot-mode path (rvb-4). The reviewer runs read-only — the
// worktree's push URL is disabled before anything else — and the worker posts
// the verdict itself with the review App's token, so the model never sees one.
// A failed gate is a verdict in its own right: the PR needs changes and the
// gate output is the evidence.
func (w *Worker) botReview(ctx context.Context, r Result, rec reviewstate.Record, wt string, g GateResult) (Result, error) {
	// Read-only, enforced before the reviewer runs.
	if _, err := w.git(wt, "remote", "set-url", "--push", "origin", disabledPushURL); err != nil {
		return r, fmt.Errorf("disable push for PR %d: %w", r.PR, err)
	}

	var v reviewverdict.Verdict
	if !g.Pass {
		r.GateFailed = true
		r.GateStep = g.Step
		log.Printf("review-worker: PR %d gate %q failed; posting a changes_requested verdict", r.PR, g.Step)
		v = reviewverdict.Verdict{
			Verdict: reviewverdict.ChangesRequested,
			Summary: fmt.Sprintf("The gate failed at step %s.\n\n```\n%s\n```",
				g.Step, trimTo(gateVerdictLimit, g.Out)),
		}
		return w.postBotVerdict(r, rec, v)
	}

	r.GatePassed = true
	out, err := w.runReviewer(ctx, r.PR, rec.Branch, wt)
	if err != nil {
		return r, fmt.Errorf("the reviewer for PR %d: %w", r.PR, err)
	}
	r.Reviewed = true
	r.ClaudeOut = trimTo(gateOutputLimit, out)

	// The reviewer is read-only: HEAD must still be the PR head and the
	// worktree clean. Anything it changed is thrown away, and the review
	// says so.
	dirty, err := w.worktreeChanged(wt, rec.Head)
	if err != nil {
		return r, fmt.Errorf("check the worktree of PR %d: %w", r.PR, err)
	}
	discarded := ""
	if dirty {
		if _, err := w.git(wt, "reset", "--hard", rec.Head); err != nil {
			return r, fmt.Errorf("reset the worktree of PR %d: %w", r.PR, err)
		}
		log.Printf("review-worker: PR %d reviewer changed files; reset to %s", r.PR, rec.Head)
		discarded = "(The reviewer tried to change files; those changes were discarded.) "
	}

	parsed, err := reviewverdict.Parse(out)
	if err != nil {
		r.Failed = true
		log.Printf("review-worker: PR %d: no verdict in the reviewer's output: %v", r.PR, err)
		return w.postBotVerdict(r, rec, reviewverdict.Verdict{
			Verdict: reviewverdict.Comment,
			Summary: discarded + "The review bot could not produce a verdict: " + err.Error(),
		})
	}
	parsed.Summary = discarded + parsed.Summary
	return w.postBotVerdict(r, rec, parsed)
}

// runReviewer runs either the local reviewer or the cloud bot reviewer.
func (w *Worker) runReviewer(ctx context.Context, pr int, branch, wt string) (string, error) {
	if IsLocal(w.Queue) {
		if w.Local != nil {
			return w.Local(ctx, wt, pr, branch)
		}
		return w.runLocalReview(ctx, wt, pr, branch)
	}
	args, env := w.commandFor(w.botPrompt(pr, branch))
	return w.Claude(args, env)
}

// runLocalReview gives the restricted reviewer a worktree-confined tool set
// and talks to the planner engine without any shell, web tool or credential.
func (w *Worker) runLocalReview(ctx context.Context, wt string, pr int, branch string) (string, error) {
	engine := w.Engine
	if engine == "" {
		engine = engineURL()
	}
	r := &reviewlocal.Runner{
		Worktree: wt,
		Base:     "origin/main",
		ReadOnly: true,
		Git:      w.Git,
		Gate: func(dir string) reviewlocal.GateResult {
			g := w.Gate(dir)
			return reviewlocal.GateResult{Pass: g.Pass, Step: g.Step, Out: g.Out}
		},
	}
	a := &reviewlocal.Agent{
		Model:         reviewlocal.Client{URL: engine, Model: w.ModelID},
		Tools:         r,
		ContextTokens: localContextTokens,
		Log:           log.Printf,
	}
	return a.Review(ctx, pr, branch)
}

// waitWindow waits for the planner controller to open the planning window.
// It never opens or closes the window itself.
func (w *Worker) waitWindow(ctx context.Context) bool {
	window := w.Window
	if window == nil {
		window = func(ctx context.Context) bool {
			return windowOpen(ctx, holdFile(), engineURL(), time.Now())
		}
	}
	wait := w.Wait
	if wait == 0 {
		wait = windowPoll
	}
	lastLog := time.Now()
	for {
		if window(ctx) {
			return true
		}
		if time.Since(lastLog) >= 5*time.Minute {
			log.Printf("review-worker: the planning window is still closed; the local review is waiting for it")
			lastLog = time.Now()
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
}

// postBotVerdict posts one verdict to GitHub with the review App's token,
// updates the record and mirrors the summary to the Plane item. A post that
// fails marks the result failed and leaves the record alone (the next round
// reviews and posts again); the message is still acked, because a retry
// would review the same commit.
func (w *Worker) postBotVerdict(r Result, rec reviewstate.Record, v reviewverdict.Verdict) (Result, error) {
	r.Verdict = v.Verdict
	body := v.Summary + "\n\n— review bot (" + w.Model + "), round " + strconv.Itoa(rec.Rounds+1)
	id, err := w.Post(r.PR, rec.Head, v.Event(), body, v.Comments)
	if err != nil {
		r.PostFailed = true
		log.Printf("review-worker: PR %d: could not post the %s review: %v", r.PR, v.Event(), err)
		return r, nil
	}
	r.Posted = true
	r.ReviewID = id
	log.Printf("review-worker: PR %d: posted %s review %d", r.PR, v.Event(), id)

	// The record keeps the history of the rounds.
	fresh, err := w.Load(w.Dir, r.PR)
	if err != nil {
		return r, fmt.Errorf("reload the record of PR %d: %w", r.PR, err)
	}
	fresh.Mode = botMode
	fresh.Rounds++
	fresh.LastVerdict = v.Verdict
	fresh.LastReviewedSHA = rec.Head
	fresh.LastReviewID = id
	fresh.ReviewerModel = w.Model
	if err := w.Save(w.Dir, fresh); err != nil {
		return r, fmt.Errorf("save the record of PR %d: %w", r.PR, err)
	}

	// The board keeps the history too. A Plane failure is logged, not
	// fatal: the review is already on the pull request.
	if rec.PlaneItem != "" {
		if err := w.PostPlane(rec.PlaneItem, oneLine(v.Summary)); err != nil {
			log.Printf("review-worker: PR %d: could not post to the Plane item %s: %v", r.PR, rec.PlaneItem, err)
		}
	}
	return r, nil
}

// botPrompt is the review-bot prompt: what to look at, how to read the diff,
// and that the worker posts the review — the model itself touches nothing.
func (w *Worker) botPrompt(pr int, branch string) string {
	return fmt.Sprintf("You are reviewing pull request #%d (branch %s) for "+
		"correctness, the card's acceptance check, missing tests and broken "+
		"specs. Read the diff with `git diff origin/main...HEAD`. "+
		"Do not edit, commit or push anything; your review is posted for you.\n\n%s",
		pr, branch, reviewverdict.Instructions)
}

// postReview is the default Post: it mints the review App's installation
// token and posts with ghreview. The token never reaches the reviewer model.
func (w *Worker) postReview(pr int, headSHA, event, body string, comments []ghreview.Comment) (int64, error) {
	conf, err := ghapp.LoadConfig(appConfDir())
	if err != nil {
		return 0, fmt.Errorf("load the review App config: %w", err)
	}
	ctx := context.Background()
	tok, err := conf.Token(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("mint the review App token: %w", err)
	}
	c := ghreview.Client{Token: tok, Repo: repoSlug(), APIBase: os.Getenv("REVIEW_GITHUB_API")}
	return c.PostReview(ctx, pr, headSHA, event, body, comments)
}

// postPlaneSummary is the default PostPlane: it posts the short summary on
// the record's Plane item (a display ref like "REV-4") so the board keeps
// the history of the rounds.
func (w *Worker) postPlaneSummary(item, summary string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := plane.FromEnv()
	if err != nil {
		return err
	}
	proj, itemID, err := plane.ResolveItemRef(ctx, c, "", item)
	if err != nil {
		return err
	}
	body := "<p><strong>" + html.EscapeString(w.Model) + ":</strong> " +
		html.EscapeString(summary) + "</p>"
	_, err = c.AddComment(ctx, proj.ID, itemID, body)
	return err
}

// appConfDir is the dir holding the review App's env and key.pem.
func appConfDir() string {
	if d := os.Getenv("REVIEW_APP_CONF"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".config", "ghapp-review")
}

// repoSlug is the repository the bot reviews.
func repoSlug() string {
	if s := os.Getenv("REVIEW_REPO_SLUG"); s != "" {
		return s
	}
	return defaultRepoSlug
}

// git runs a git command in dir through the Git seam (the fake in tests, the
// real git in production) and returns its combined output.
func (w *Worker) git(dir string, args ...string) (string, error) {
	if w.Git != nil {
		return w.Git(dir, args...)
	}
	return w.runGit(dir, args...)
}

// runGit runs a git command in dir and returns its combined output.
func (w *Worker) runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

// worktreeChanged reports whether the worktree has moved off head or carries
// uncommitted changes — the read-only reviewer is supposed to do neither.
func (w *Worker) worktreeChanged(dir, head string) (bool, error) {
	h, err := w.git(dir, "rev-parse", "HEAD")
	if err != nil {
		return false, err
	}
	status, err := w.git(dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(h) != head || strings.TrimSpace(status) != "", nil
}

// oneLine flattens s to a single line for the Plane comment, trimmed to 600
// characters so a long summary cannot swamp the item.
func oneLine(s string) string {
	line := strings.Join(strings.Fields(s), " ")
	if len(line) > 600 {
		line = line[:600] + "…"
	}
	return line
}

// prompt assembles the review prompt from the PR number, the branch, and the
// Plane item id. It tells the model to comment on Plane and, if it changes
// code, to commit on that branch and not open a new pull request. It does not
// tell it to merge.
func (w *Worker) prompt(pr int, branch, planeItem string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are reviewing pull request #%d (branch %q).", pr, branch)
	if planeItem != "" {
		fmt.Fprintf(&b, " Post your review as a comment on the Plane item %s.", planeItem)
	} else {
		b.WriteString(" Post your review as a comment on the Plane item for this pull request.")
	}
	b.WriteString(" If you change code, commit your changes on that same branch. Do not open a new pull request.")
	return b.String()
}

// makeWorktree is the default Worktree: it runs `git worktree add` from the
// repo (in production the store's bare mirror, J4), creating the worktree
// under BaseDir (never the live checkout). When the branch exists only as
// the mirror's refs/remotes/origin/<branch>, git creates the local tracking
// branch itself (DWIM) — the mirror carries no checkout of its own.
func (w *Worker) makeWorktree(pr int, branch string) (string, error) {
	path := filepath.Join(w.BaseDir, fmt.Sprintf("pr-%d", pr))
	cmd := exec.Command("git", "worktree", "add", path, branch)
	cmd.Dir = w.RepoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git worktree add: %w: %s", err, out)
	}
	return path, nil
}

// defaultGate is the default Gate: it runs `go test ./...` then `go vet ./...`
// in dir (the worktree, not the live checkout) and reports the first failure.
func (w *Worker) defaultGate(dir string) GateResult {
	testOut, err1 := w.capture(dir, "go", "test", "./...")
	if err1 != nil {
		return GateResult{Pass: false, Step: "test", Out: testOut}
	}
	vetOut, err2 := w.capture(dir, "go", "vet", "./...")
	if err2 != nil {
		return GateResult{Pass: false, Step: "vet", Out: testOut + vetOut}
	}
	return GateResult{Pass: true, Out: testOut + vetOut}
}

// capture runs one command in dir and returns its combined output and error.
func (w *Worker) capture(dir string, name string, args ...string) (string, error) {
	var b bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = &b
	cmd.Stderr = &b
	err := cmd.Run()
	return b.String(), err
}

// runClaude is the default Claude: it runs the claude binary with the resolved
// args and env and returns the combined output and error.
func (w *Worker) runClaude(args, env []string) (string, error) {
	cmd := exec.Command("claude", args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// prFromMessage extracts the PR number from a Job 4 message body. A missing or
// non-positive number means the message is a poison body (acked, not retried).
func prFromMessage(m queue.Message) (int, bool) {
	pr, err := strconv.Atoi(m.Payload["pr"])
	if err != nil || pr <= 0 {
		return 0, false
	}
	return pr, true
}

// trimTo shortens s to at most n bytes.
func trimTo(n int, s string) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// logResult records one review outcome.
func (w *Worker) logResult(r Result) {
	switch {
	case r.Poison:
		log.Printf("review-worker: poison message acked (no PR number)")
	case r.Held:
		log.Printf("review-worker: PR %d held; acked without reviewing", r.PR)
	case r.GateFailed:
		if r.Mode == botMode {
			log.Printf("review-worker: PR %d gate %q failed; bot review %d posted", r.PR, r.GateStep, r.ReviewID)
			return
		}
		log.Printf("review-worker: PR %d gate %q failed: %s", r.PR, r.GateStep, r.GateOutput)
	case r.Reviewed:
		log.Printf("review-worker: PR %d reviewed (branch %s): %s", r.PR, r.Branch, r.ClaudeOut)
	}
}
