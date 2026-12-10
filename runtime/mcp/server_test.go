package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testServer() *Server {
	return NewServer("loopd-test", "v9.9",
		ServerTool{
			Name:        "echo",
			Description: "echoes its msg argument",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`),
			Call: func(_ context.Context, args json.RawMessage) (string, error) {
				var a struct{ Msg string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				return "echo: " + a.Msg, nil
			},
		},
		ServerTool{
			Name:        "boom",
			Description: "always fails",
			Call: func(_ context.Context, _ json.RawMessage) (string, error) {
				return "", errors.New("tool blew up")
			},
		},
	)
}

func postMCP(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func rpcBody(id, method, params string) string {
	if params == "" {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"` + method + `"}`
	}
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"` + method + `","params":` + params + `}`
}

func TestMCPServerInitialize(t *testing.T) {
	rec := postMCP(t, testServer(), rpcBody(`"init-1"`, "initialize", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if string(resp.ID) != `"init-1"` {
		t.Errorf("id = %s", resp.ID)
	}
	if resp.Error != nil {
		t.Fatalf("error = %+v", resp.Error)
	}
	var res initializeResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("decode result: %v (raw %s)", err, resp.Result)
	}
	if res.ProtocolVersion != ProtocolVersion {
		t.Errorf("protocolVersion = %q", res.ProtocolVersion)
	}
	if res.ServerInfo.Name != "loopd-test" || res.ServerInfo.Version != "v9.9" {
		t.Errorf("serverInfo = %+v", res.ServerInfo)
	}
	// The tools capability must be present (as an empty object).
	if !strings.Contains(string(resp.Result), `"tools":{}`) {
		t.Errorf("capabilities missing empty tools object: %s", resp.Result)
	}
}

func TestMCPServerToolsList(t *testing.T) {
	rec := postMCP(t, testServer(), rpcBody(`"list-1"`, "tools/list", ""))
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	var res ToolsResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(res.Tools) != 2 {
		t.Fatalf("tools = %d, want 2", len(res.Tools))
	}
	echo := res.Tools[0]
	if echo.Name != "echo" || echo.Description != "echoes its msg argument" {
		t.Errorf("tool[0] = %+v", echo)
	}
	if !strings.Contains(string(echo.InputSchema), `"msg"`) {
		t.Errorf("tool[0] inputSchema = %s", echo.InputSchema)
	}
}

func TestMCPServerToolsCall(t *testing.T) {
	params := `{"name":"echo","arguments":{"msg":"hello"}}`
	rec := postMCP(t, testServer(), rpcBody(`"call-1"`, "tools/call", params))
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("error = %+v", resp.Error)
	}
	var res CallResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.IsError {
		t.Errorf("isError = true, want false")
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" || res.Content[0].Text != "echo: hello" {
		t.Fatalf("content = %+v", res.Content)
	}

	// A failing tool answers IsError true inside a successful response.
	params = `{"name":"boom"}`
	rec = postMCP(t, testServer(), rpcBody(`"call-2"`, "tools/call", params))
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("tool failure must not be a protocol error: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if !res.IsError || len(res.Content) != 1 || res.Content[0].Text != "tool blew up" {
		t.Errorf("failure content = %+v", res.Content)
	}
}

func TestMCPServerUnknownTool(t *testing.T) {
	rec := postMCP(t, testServer(), rpcBody(`"call-3"`, "tools/call", `{"name":"nope"}`))
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error == nil {
		t.Fatalf("want error, got result %s", resp.Result)
	}
	if resp.Error.Code != InvalidParams {
		t.Errorf("code = %d, want %d", resp.Error.Code, InvalidParams)
	}
	if string(resp.ID) != `"call-3"` {
		t.Errorf("id = %s", resp.ID)
	}
}

func TestMCPServerUnknownMethod(t *testing.T) {
	rec := postMCP(t, testServer(), rpcBody(`"m-1"`, "bogus/method", ""))
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != MethodNotFound {
		t.Fatalf("want MethodNotFound, got %+v / %s", resp.Error, resp.Result)
	}
}

func TestMCPServerNotificationNoReply(t *testing.T) {
	rec := postMCP(t, testServer(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("notification got body %s", rec.Body)
	}
}

func TestMCPServerGETIs405(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec := httptest.NewRecorder()
	testServer().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", rec.Code)
	}
}
