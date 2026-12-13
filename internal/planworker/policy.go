package planworker

import (
	"fmt"
	"os"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

// ExecutorPolicy says which model runs a plan's tasks: the default (local)
// executor for everything, the cloud executor only for tasks tagged with one
// of CloudTags — tasks that need the local model as a tool (benchmarks,
// timing, self-tests), which it cannot do while it is running the task.
type ExecutorPolicy struct {
	DefaultExecutor string
	CloudExecutor   string
	CloudTags       []string
}

// DefaultExecutorPolicy is the policy when nothing overrides it: the local
// model (fact executor.local) on this box, Sonnet for tagged tasks.
// PLAN_DEFAULT_EXECUTOR, PLAN_CLOUD_EXECUTOR and PLAN_CLOUD_TAGS (comma
// separated) override it.
func DefaultExecutorPolicy() ExecutorPolicy {
	local, _ := facts.Default().Get("executor.local")
	p := ExecutorPolicy{
		DefaultExecutor: local,
		CloudExecutor:   "claude-sonnet-5-5",
		CloudTags:       []string{"needs-local-model", "benchmark", "timing", "self-test"},
	}
	if v := strings.TrimSpace(os.Getenv("PLAN_DEFAULT_EXECUTOR")); v != "" {
		p.DefaultExecutor = v
	}
	if v := strings.TrimSpace(os.Getenv("PLAN_CLOUD_EXECUTOR")); v != "" {
		p.CloudExecutor = v
	}
	if v := strings.TrimSpace(os.Getenv("PLAN_CLOUD_TAGS")); v != "" {
		p.CloudTags = nil
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				p.CloudTags = append(p.CloudTags, t)
			}
		}
	}
	return p
}

// Text is the policy as the decompose prompt's {{EXECUTOR_MODELS}} block.
func (p ExecutorPolicy) Text() string {
	return fmt.Sprintf("Use `%s` for every task. Use `%s` only for tasks whose `tags` include one of: %s — "+
		"tasks that need the local model as a tool (benchmarks, timing, self-tests), which it cannot do "+
		"while it is running the task.", p.DefaultExecutor, p.CloudExecutor, strings.Join(p.CloudTags, ", "))
}

// Resolve returns the executor the policy assigns to t: CloudExecutor when
// t carries a cloud tag, DefaultExecutor otherwise, whatever the model wrote.
func (p ExecutorPolicy) Resolve(t Task) string {
	for _, tag := range t.Tags {
		for _, c := range p.CloudTags {
			if strings.EqualFold(tag, c) {
				return p.CloudExecutor
			}
		}
	}
	return p.DefaultExecutor
}
