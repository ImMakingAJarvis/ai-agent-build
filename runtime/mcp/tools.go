package mcp

import (
	"context"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// Adapter is the bridge that makes an external MCP server's tools appear
// as the runtime's own ops tools (card m9-5d): every tool the server
// advertises becomes one ops.Tool named prefix + "_" + the MCP tool name
// (collision-safe across servers), carrying the MCP tool's description and
// JSON Schema, class Normal. Run performs tools/call and maps the answer
// onto an ops.Result. The adapter only reports errors — a server that
// cannot be listed or called is for the caller (loopd) to log and skip.
type Adapter struct {
	prefix string
	caller ToolCaller
}

// NewAdapter returns an adapter that exposes caller's tools under prefix
// (loopd passes the configured server's name).
func NewAdapter(prefix string, caller ToolCaller) *Adapter {
	return &Adapter{prefix: prefix, caller: caller}
}

// Tools lists the server's advertised tools and wraps each one as an
// ops.Tool. A failure of tools/list is returned as an error; the caller
// decides how to log and skip the server.
func (a *Adapter) Tools(ctx context.Context) ([]ops.Tool, error) {
	advertised, err := a.caller.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	tools := make([]ops.Tool, 0, len(advertised))
	for _, mt := range advertised {
		tools = append(tools, &mcpTool{
			caller: a.caller,
			name:   mt.Name,
			spec: ops.Spec{
				Name:        a.prefix + "_" + mt.Name,
				Description: mt.Description,
				Schema:      mt.InputSchema,
				Class:       ops.Normal,
			},
		})
	}
	return tools, nil
}

// mcpTool is one advertised MCP tool wrapped as an ops tool. name is the
// tool's own MCP name (what tools/call needs); the prefixed name lives in
// the spec.
type mcpTool struct {
	caller ToolCaller
	name   string
	spec   ops.Spec
}

func (t *mcpTool) Spec() ops.Spec { return t.spec }

// Run invokes the MCP tool with the call's arguments and maps the answer:
// a normal result is done with the joined content text, an isError result
// is failed with that same text, and a transport or protocol error is
// failed with the error.
func (t *mcpTool) Run(ctx context.Context, c ops.Call, _ func()) ops.Result {
	args := c.Args
	if len(args) == 0 {
		args = nil
	}
	res, err := t.caller.CallTool(ctx, t.name, args)
	if err != nil {
		return ops.Result{Status: agentjob.OpFailed, Error: err.Error()}
	}
	text := joinContent(res.Content)
	if res.IsError {
		return ops.Result{Status: agentjob.OpFailed, Error: text}
	}
	return ops.Result{Status: agentjob.OpDone, Output: text}
}

// joinContent concatenates the text of a tools/call result's content
// items, one per line; items without text (a future non-text content
// type) contribute nothing.
func joinContent(items []Content) string {
	texts := make([]string, 0, len(items))
	for _, item := range items {
		if item.Text != "" {
			texts = append(texts, item.Text)
		}
	}
	return strings.Join(texts, "\n")
}