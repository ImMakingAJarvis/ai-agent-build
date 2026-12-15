// Package reviewsettle is the review-settle plugin (plg-11,
// docs/work-board/plugins-plan.md): it replaces cmd/review-sweep's merge
// listener. A PR merging into main counts as its review approval
// (Nathan, 2026-12-12): on each github.pull_request event the plugin runs
// the existing filter (reviewmerge.ShouldSettle, called as it stands) and,
// on a match, reviewmerge's Settler.Settle — which settles the PR's review
// record and wakes any author job parked on the PR's review corr, so a
// merge without a review response triggers exactly what the response
// would have.
//
// Handle parses the body with internal/githubevent.Parse, the same parser
// the review-bot trigger filters use. A parse error is returned to the
// host for retry (it dead-letters after MaxAttempts, not silently); an
// event that parses but is not a merge into main returns nil without
// logging noise.
package reviewsettle

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/githubevent"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewmerge"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// ID is the plugin's manifest id: the queue plugin.review-settle, the
// settings key and specs/plugin-review-settle.md.
const ID = "review-settle"

// Settler settles one merged PR. reviewmerge.Settler implements it; the
// test double counts calls.
type Settler interface {
	Settle(pr int) (reviewmerge.Outcome, error)
}

// Plugin turns merge events into review settles. It holds no state beyond
// the lazily built default settler (and the test hooks below).
type Plugin struct {
	// settle overrides the settler. nil builds the default on first use
	// (agentjob.Open(agentjob.DataDir()) + reviewstate.DefaultDir()), so
	// the registry can register the plugin without wiring the store.
	settle Settler
	// filter overrides the settle filter. nil calls
	// reviewmerge.ShouldSettle as it stands; the test double wraps the
	// real filter to count its calls.
	filter func(reviewmerge.Event) bool

	mu sync.Mutex
}

// New returns the review-settle plugin instance.
func New() *Plugin { return &Plugin{} }

// Manifest declares the plugin: it listens on github.pull_request only,
// defaults on (the behaviour runs today in review-sweep), and settles one
// delivery at a time in order. No settings: the old merge listener had no
// repo allow-list — it settled any repo's merge into main — and the
// manifest keeps that behaviour.
func (*Plugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      ID,
		Name:    "Review settle",
		Summary: "a merged PR settles its review record and wakes jobs parked on its review",
		// MaxAttempts is not a manifest field: the attempt budget is
		// queue.MaxAttempts (3, internal/queue/dlx.go), which the host
		// already enforces for every plugin delivery.
		Listens:        []string{githubevent.KeyPullRequest},
		DefaultEnabled: true,
		Concurrency:    plugin.DefaultConcurrency, // 1 — settles run in order
		Timeout:        plugin.DefaultTimeout,
	}
}

// Handle parses the delivery as a pull_request event, applies the settle
// filter and, on a merge into main, settles the PR. Anything that is not
// a merge into main returns nil silently. A parse error and a Settle
// failure are both returned: the host retries (x-attempts, up to
// queue.MaxAttempts) and dead-letters after that — the old listener
// rejected unparseable bodies with no retry, which lost them.
func (p *Plugin) Handle(ctx context.Context, d plugin.Delivery, env plugin.Env) error {
	pr, err := githubevent.Parse(d.RoutingKey, d.Body)
	if err != nil {
		return fmt.Errorf("review-settle: parse %s: %w", d.RoutingKey, err)
	}

	// The filter is reviewmerge.ShouldSettle over the reviewmerge.Event
	// shape it was written for; githubevent.PR carries the same fields.
	e := reviewmerge.Event{Action: pr.Action, Number: pr.Number}
	e.PullRequest.Merged = pr.Merged
	e.PullRequest.Base.Ref = pr.BaseRef
	if !p.shouldSettle(e) {
		return nil // not a merge into main: no noise
	}

	settle, err := p.settler()
	if err != nil {
		return err
	}
	out, err := settle.Settle(pr.Number)
	if err != nil {
		return fmt.Errorf("review-settle: settle PR %d: %w", pr.Number, err)
	}
	env.Log().Info("review-settle: PR merged — review settled",
		"pr", pr.Number,
		"record_settled", out.RecordSettled,
		"record_already", out.RecordAlready,
		"results", out.Results,
		"woken", out.Woken)
	return nil
}

// shouldSettle applies the filter — the injected double when the tests
// set one, reviewmerge.ShouldSettle as it stands otherwise.
func (p *Plugin) shouldSettle(e reviewmerge.Event) bool {
	if p.filter != nil {
		return p.filter(e)
	}
	return reviewmerge.ShouldSettle(e)
}

// settler returns the injected settler, or builds the default one on
// first use: the job store under agentjob.DataDir() and the review
// records under reviewstate.DefaultDir() — the same paths the old merge
// listener's process used (both honour JARVIS_DATA_DIR, which is what
// plugind's container gets).
func (p *Plugin) settler() (Settler, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.settle != nil {
		return p.settle, nil
	}
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return nil, fmt.Errorf("review-settle: open job store: %w", err)
	}
	p.settle = reviewmerge.Settler{
		Dir:   reviewstate.DefaultDir(),
		Store: store,
		Now:   time.Now,
	}
	return p.settle, nil
}

var _ plugin.Plugin = (*Plugin)(nil)
