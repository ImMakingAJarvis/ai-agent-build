// repo_map (ELR-1, M8.6d, card m8-6d): the model maps its own
// workspace — the compact ranked summary of its files, top-level
// symbols and signatures, cut to a token budget and served by the
// injected repomap Mapper, so a second call at the same commit costs
// nothing. The root is the call's Workspace; an empty workspace, bad
// args or a failed map is a failed result, never a panic.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/repomap"
)

// RepoMap is the repo_map tool: the ranked map of the call's workspace,
// rendered and cached per commit by the injected Mapper.
type RepoMap struct {
	Mapper *repomap.Mapper
}

func (t RepoMap) Spec() ops.Spec {
	return ops.Spec{
		Name:        "repo_map",
		Description: "Compact ranked map of the workspace: files, top-level symbols and signatures; cached per commit",
		Schema: schema(map[string]any{
			"paths": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "keep only the files under these relative path prefixes (optional)",
			},
			"budget_tokens": map[string]any{
				"type":        "integer",
				"description": "token budget for the map (optional; default the mapper's)",
			},
		}),
		Class:      ops.Normal,
		ExpectFast: true,
	}
}

func (t RepoMap) Run(ctx context.Context, c ops.Call, progress func()) ops.Result {
	var a struct {
		Paths        []string `json:"paths"`
		BudgetTokens int      `json:"budget_tokens"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return fail(fmt.Errorf("repo_map args: %w", err))
	}
	root := c.Workspace
	if root == "" {
		return fail(errors.New("repo_map: no workspace"))
	}
	if t.Mapper == nil {
		return fail(errors.New("repo_map: no mapper"))
	}
	text, err := t.Mapper.Map(ctx, root, a.Paths, a.BudgetTokens)
	if err != nil {
		return fail(fmt.Errorf("repo_map: %w", err))
	}
	progress()
	return done(text)
}
