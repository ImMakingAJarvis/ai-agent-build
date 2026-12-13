// Package reviewroute maps a reviewer id to the review queue that carries
// its jobs (Job 3 of docs/pr-review-build-plan.md). The mapping comes from
// the loaded review config (config/review.yaml), not a hard-coded list: the
// local reviewer is registered as `local`, and the live local model's
// registry id is accepted as an alias for it, so neither the config nor this
// package names a model that has since moved.
package reviewroute

import (
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewcfg"
)

// planner is an alias for opus: jarvis-review.sh already accepts it (the
// stronger planning review for docs/plan-only PRs), so the opus queue
// carries it.
const plannerAlias = "planner"

// Queue returns the review queue for the reviewer id, from the loaded
// review config. "planner" routes to the opus queue and the live local
// model's registry id (fact executor.local, config/facts.yaml) routes to
// the "local" reviewer, so neither names a model that has since moved. An
// id that is not a reviewer in the config returns an error that names the
// reviewer.
func Queue(reviewer string, cfg reviewcfg.Config) (string, error) {
	reviewer = strings.ToLower(strings.TrimSpace(reviewer))
	if reviewer == plannerAlias {
		reviewer = "opus"
	}
	if m, ok := facts.Default().Get("executor.local"); ok && reviewer == m {
		reviewer = "local"
	}
	r, ok := cfg.Reviewers[reviewer]
	if !ok {
		return "", fmt.Errorf("unknown reviewer %q: not in the review config", reviewer)
	}
	return r.Queue, nil
}
