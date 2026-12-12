package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// newFakeAdapter puts the fake server of card m9-5c behind an adapter
// named after the server, the way loopd will.
func newFakeAdapter(t *testing.T) *Adapter {
	t.Helper()
	return NewAdapter("fake", newFakeClient(t))
}

// toolsByName indexes the adapter's tools by their prefixed spec name.
func toolsByName(t *testing.T, a *Adapter, ctx context.Context) map[string]ops.Tool {
	t.Helper()
	tools, err := a.Tools(ctx)
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	byName := make(map[string]ops.Tool, len(tools))
	for _, tool := range tools {
		byName[tool.Spec().Name] = tool
	}
	return byName
}

func TestAdapterToolsCarryPrefixedNamesAndAdvertisedMetadata(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	byName := toolsByName(t, newFakeAdapter(t), ctx)
	if len(byName) != 2 {
		names := make([]string, 0, len(byName))
		for name := range byName {
			names = append(names, name)
		}
		t.Fatalf("adapter exposed %d tools, want 2: %v", len(byName), names)
	}

	echo, ok := byName["fake_echo"]
	if !ok {
		t.Fatalf("missing the prefixed echo tool: %v", byName)
	}
	spec := echo.Spec()
	if spec.Description != "Echoes the arguments back as text" {
		t.Errorf("echo description = %q, want the MCP advertisement's", spec.Description)
	}
	if len(spec.Schema) == 0 || !strings.Contains(string(spec.Schema), `"msg"`) {
		t.Errorf("echo schema is not the advertised schema: %s", spec.Schema)
	}
	if spec.Class != ops.Normal {
		t.Errorf("echo class = %q, want %q", spec.Class, ops.Normal)
	}
	if _, ok := byName["fake_failing"]; !ok {
		t.Errorf("missing the prefixed failing tool: %v", byName)
	}
}

func TestAdapterEchoRunReturnsDoneWithEchoedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	byName := toolsByName(t, newFakeAdapter(t), ctx)
	echo, ok := byName["fake_echo"]
	if !ok {
		t.Fatalf("missing the prefixed echo tool: %v", byName)
	}

	res := echo.Run(ctx, ops.Call{
		Name: "fake_echo",
		Args: json.RawMessage(`{"msg":"hello"}`),
	}, nil)
	if res.Status != agentjob.OpDone {
		t.Fatalf("echo run status = %q (error %q), want %q", res.Status, res.Error, agentjob.OpDone)
	}
	want := `echo args: {"msg":"hello"}`
	if res.Output != want {
		t.Errorf("echo run output = %q, want %q", res.Output, want)
	}
	if res.Error != "" {
		t.Errorf("echo run set an error on success: %q", res.Error)
	}
}

func TestAdapterErrorRunReturnsFailedWithToolText(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	byName := toolsByName(t, newFakeAdapter(t), ctx)
	failing, ok := byName["fake_failing"]
	if !ok {
		t.Fatalf("missing the prefixed failing tool: %v", byName)
	}

	res := failing.Run(ctx, ops.Call{Name: "fake_failing"}, nil)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("failing run status = %q, want %q", res.Status, agentjob.OpFailed)
	}
	want := "the failing tool always fails"
	if res.Error != want {
		t.Errorf("failing run error = %q, want %q", res.Error, want)
	}
	if res.Output != "" {
		t.Errorf("failing run put text in Output: %q", res.Output)
	}
}

// stubCaller answers CallTool with a fixed error, standing in for a dead
// transport.
type stubCaller struct {
	err error
}

func (s stubCaller) ListTools(ctx context.Context) ([]Tool, error) {
	return []Tool{{Name: "broken", Description: "always errors", InputSchema: json.RawMessage(`{}`)}}, nil
}

func (s stubCaller) CallTool(ctx context.Context, name string, args json.RawMessage) (CallResult, error) {
	return CallResult{}, s.err
}

func (s stubCaller) Close() error { return nil }

func TestAdapterTransportErrorReturnsFailed(t *testing.T) {
	ctx := context.Background()
	a := NewAdapter("stub", stubCaller{err: errors.New("mcp: server closed the connection")})
	tools, err := a.Tools(ctx)
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("adapter exposed %d tools, want 1", len(tools))
	}

	res := tools[0].Run(ctx, ops.Call{Name: tools[0].Spec().Name}, nil)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status = %q, want %q", res.Status, agentjob.OpFailed)
	}
	if res.Error != "mcp: server closed the connection" {
		t.Errorf("error = %q, want the transport error", res.Error)
	}
}