package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func testServer() *Server {
	return &Server{
		Name:    "test-mcp",
		Version: "1.2.3",
		Tools: []Tool{
			{
				Name:        "add",
				Description: "add two numbers",
				InputSchema: map[string]any{"type": "object"},
				Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
					var a struct {
						X int `json:"x"`
						Y int `json:"y"`
					}
					if err := json.Unmarshal(args, &a); err != nil {
						return "", err
					}
					return strconv.Itoa(a.X+a.Y), nil
				},
			},
			{
				Name:        "boom",
				Description: "always fails",
				Handler: func(ctx context.Context, args json.RawMessage) (string, error) {
					return "", errors.New("kaboom")
				},
			},
		},
	}
}

func post(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	return rec
}

type rpcResp struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Result  struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools map[string]any `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) rpcResp {
	t.Helper()
	var r rpcResp
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return r
}

func TestInitializeEchoesKnownVersion(t *testing.T) {
	s := testServer()
	rec := post(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q", ct)
	}
	r := decode(t, rec)
	if r.Result.ProtocolVersion != "2025-03-26" {
		t.Errorf("protocolVersion = %q, want 2025-03-26", r.Result.ProtocolVersion)
	}
	if r.Result.ServerInfo.Name != "test-mcp" || r.Result.ServerInfo.Version != "1.2.3" {
		t.Errorf("serverInfo = %+v", r.Result.ServerInfo)
	}
	if r.Result.Capabilities.Tools == nil {
		t.Error("capabilities.tools missing")
	}
}

func TestInitializeUnknownVersionFallsBack(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	r := decode(t, rec)
	if r.Result.ProtocolVersion != "2025-06-18" {
		t.Errorf("protocolVersion = %q, want 2025-06-18", r.Result.ProtocolVersion)
	}
}

func TestToolsList(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	r := decode(t, rec)
	if len(r.Result.Tools) != 2 {
		t.Fatalf("tools len = %d, want 2", len(r.Result.Tools))
	}
	if r.Result.Tools[0].Name != "add" || r.Result.Tools[1].Name != "boom" {
		t.Errorf("tool names = %q, %q", r.Result.Tools[0].Name, r.Result.Tools[1].Name)
	}
	if r.Result.Tools[0].InputSchema["type"] != "object" {
		t.Errorf("inputSchema = %v", r.Result.Tools[0].InputSchema)
	}
}

func TestToolsCallSuccess(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"add","arguments":{"x":2,"y":40}}}`)
	r := decode(t, rec)
	if r.Error != nil {
		t.Fatalf("error = %+v", r.Error)
	}
	if r.Result.IsError {
		t.Fatalf("isError = true, content = %+v", r.Result.Content)
	}
	if len(r.Result.Content) != 1 || r.Result.Content[0].Type != "text" || r.Result.Content[0].Text != "42" {
		t.Errorf("content = %+v", r.Result.Content)
	}
}

func TestToolsCallHandlerError(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"boom"}}`)
	r := decode(t, rec)
	if r.Error != nil {
		t.Fatalf("JSON-RPC error = %+v, want tool-level isError", r.Error)
	}
	if !r.Result.IsError {
		t.Fatal("isError = false, want true")
	}
	if len(r.Result.Content) != 1 || r.Result.Content[0].Text != "kaboom" {
		t.Errorf("content = %+v", r.Result.Content)
	}
}

func TestToolsCallUnknownTool(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope"}}`)
	r := decode(t, rec)
	if r.Error == nil || r.Error.Code != -32602 {
		t.Fatalf("error = %+v, want -32602", r.Error)
	}
}

func TestUnknownMethod(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":6,"method":"bogus/method"}`)
	r := decode(t, rec)
	if r.Error == nil || r.Error.Code != -32601 {
		t.Fatalf("error = %+v, want -32601", r.Error)
	}
}

func TestBadJSON(t *testing.T) {
	rec := post(t, testServer(), `{not json`)
	r := decode(t, rec)
	if r.Error == nil || r.Error.Code != -32700 {
		t.Fatalf("error = %+v, want -32700", r.Error)
	}
}

func TestNotification202(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want empty", rec.Body.String())
	}
}

func TestPing(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":7,"method":"ping"}`)
	r := decode(t, rec)
	if r.Error != nil {
		t.Fatalf("error = %+v", r.Error)
	}
	if !strings.Contains(rec.Body.String(), `"result":{}`) {
		t.Errorf("body = %q, want result {}", rec.Body.String())
	}
}

func TestGETRejected(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	testServer().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}