package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// fakeServer is the config entry for testdata/fake-mcp-server.sh, run
// through bash so the test does not depend on the executable bit.
func fakeServer(t *testing.T) config.MCPServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake MCP server is a bash script")
	}
	_, thisFile, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(thisFile), "testdata", "fake-mcp-server.sh")
	return config.MCPServer{
		Name:    "fake",
		Command: "bash",
		Args:    []string{script},
		Env:     []string{"FAKE_MCP=1"},
	}
}

// newFakeClient starts the fake server and hands back a caller that is
// closed when the test ends.
func newFakeClient(t *testing.T) ToolCaller {
	t.Helper()
	c, err := NewStdioClient(fakeServer(t))
	if err != nil {
		t.Fatalf("NewStdioClient: %v", err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return c
}

func TestStdioHandshake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	c := newFakeClient(t)
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("ListTools returned %d tools, want 2: %+v", len(tools), tools)
	}
	byName := map[string]Tool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	echo, ok := byName["echo"]
	if !ok {
		t.Fatalf("tools/list missing the echo tool: %+v", tools)
	}
	if echo.Description == "" {
		t.Error("echo tool has no description")
	}
	if len(echo.InputSchema) == 0 || !strings.Contains(string(echo.InputSchema), `"msg"`) {
		t.Errorf("echo tool inputSchema is not the advertised schema: %s", echo.InputSchema)
	}
	if _, ok := byName["failing"]; !ok {
		t.Errorf("tools/list missing the failing tool: %+v", tools)
	}
}

func TestStdioCall(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	c := newFakeClient(t)

	args := json.RawMessage(`{"msg":"hello"}`)
	res, err := c.CallTool(ctx, "echo", args)
	if err != nil {
		t.Fatalf("CallTool(echo): %v", err)
	}
	if res.IsError {
		t.Errorf("echo call came back isError: %+v", res)
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("echo call content is not one text item: %+v", res.Content)
	}
	want := "echo args: " + string(args)
	if res.Content[0].Text != want {
		t.Errorf("echo text = %q, want %q", res.Content[0].Text, want)
	}

	errRes, err := c.CallTool(ctx, "failing", nil)
	if err != nil {
		t.Fatalf("CallTool(failing): a tool isError answer must be a result, not an error: %v", err)
	}
	if !errRes.IsError {
		t.Errorf("failing call did not set isError: %+v", errRes)
	}
}
