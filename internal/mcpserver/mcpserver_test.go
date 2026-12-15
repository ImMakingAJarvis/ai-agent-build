package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// --- test helpers -----------------------------------------------------

// testServer is the two-tool server every case below drives: alpha
// succeeds, boom fails with a handler error.
func testServer() *Server {
	return &Server{
		Name:    "test-server",
		Version: "1.2.3-test",
		Tools: []Tool{
			{
				Name:        "alpha",
				Description: "the alpha tool",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"q": map[string]any{"type": "string"}},
				},
				Handler: func(ctx context.Context, args map[string]any) (string, error) {
					return "alpha ok", nil
				},
			},
			{
				Name:        "boom",
				Description: "the boom tool",
				InputSchema: map[string]any{"type": "object"},
				Handler: func(ctx context.Context, args map[string]any) (string, error) {
					return "", errors.New("boom failed")
				},
			},
		},
	}
}

// post sends one body to the server and returns the recorded response.
func post(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// respEnv is the test's own view of an outbound response; it is
// deliberately not the server's rpcResponse type so the assertions
// check the wire shape, not the implementation's structs.
type respEnv struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeEnv(t *testing.T, rec *httptest.ResponseRecorder) respEnv {
	t.Helper()
	var env respEnv
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response body %q: %v", rec.Body.String(), err)
	}
	return env
}

// toolResultView is the test's view of a tools/call result payload.
type toolResultView struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError *bool `json:"isError"`
}

func decodeResult(t *testing.T, env respEnv) toolResultView {
	t.Helper()
	var tr toolResultView
	if err := json.Unmarshal(env.Result, &tr); err != nil {
		t.Fatalf("decode result %q: %v", string(env.Result), err)
	}
	return tr
}

// --- initialize -------------------------------------------------------

func TestInitializeEcho(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"initialize",`+
		`"params":{"protocolVersion":"2025-03-26"}}`)
	env := decodeEnv(t, rec)
	if env.Error != nil {
		t.Fatalf("unexpected error: %+v", env.Error)
	}
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *map[string]any `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.ProtocolVersion != "2025-03-26" {
		t.Errorf("protocolVersion = %q, want echoed 2025-03-26", res.ProtocolVersion)
	}
	if res.Capabilities.Tools == nil {
		t.Error("capabilities.tools missing from result")
	}
	if res.ServerInfo.Name != "test-server" || res.ServerInfo.Version != "1.2.3-test" {
		t.Errorf("serverInfo = %+v, want name test-server version 1.2.3-test", res.ServerInfo)
	}
}

func TestInitializeFallback(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":"initialize",`+
		`"params":{"protocolVersion":"2024-11-05"}}`)
	env := decodeEnv(t, rec)
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.ProtocolVersion != "2025-06-18" {
		t.Errorf("protocolVersion = %q, want fallback 2025-06-18", res.ProtocolVersion)
	}
}

// --- tools/list -------------------------------------------------------

func TestToolsList(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	env := decodeEnv(t, rec)
	var res struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(res.Tools) != 2 {
		t.Fatalf("tools/list returned %d tools, want exactly 2: %+v", len(res.Tools), res.Tools)
	}
	byName := map[string]struct {
		Description string
		InputSchema map[string]any
	}{}
	for _, tl := range res.Tools {
		byName[tl.Name] = struct {
			Description string
			InputSchema map[string]any
		}{tl.Description, tl.InputSchema}
	}
	alpha, ok := byName["alpha"]
	if !ok {
		t.Fatalf("alpha missing from tools/list: %+v", res.Tools)
	}
	if alpha.Description != "the alpha tool" {
		t.Errorf("alpha description = %q", alpha.Description)
	}
	if alpha.InputSchema["type"] != "object" {
		t.Errorf("alpha inputSchema = %v, want type object", alpha.InputSchema)
	}
	boom, ok := byName["boom"]
	if !ok {
		t.Fatalf("boom missing from tools/list: %+v", res.Tools)
	}
	if boom.Description != "the boom tool" {
		t.Errorf("boom description = %q", boom.Description)
	}
	if boom.InputSchema["type"] != "object" {
		t.Errorf("boom inputSchema = %v, want type object", boom.InputSchema)
	}
}

// --- tools/call -------------------------------------------------------

func TestToolsCallOK(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":3,"method":"tools/call",`+
		`"params":{"name":"alpha","arguments":{"q":"hi"}}}`)
	env := decodeEnv(t, rec)
	if env.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", env.Error)
	}
	tr := decodeResult(t, env)
	if len(tr.Content) != 1 || tr.Content[0].Text != "alpha ok" {
		t.Fatalf("content = %+v, want one text item %q", tr.Content, "alpha ok")
	}
	if tr.IsError != nil {
		t.Errorf("isError = %v on a successful call, want absent", *tr.IsError)
	}
}

func TestToolsCallHandlerError(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":4,"method":"tools/call",`+
		`"params":{"name":"boom"}}`)
	env := decodeEnv(t, rec)
	if env.Error != nil {
		t.Fatalf("handler error must not surface as a JSON-RPC error: %+v", env.Error)
	}
	tr := decodeResult(t, env)
	if len(tr.Content) != 1 || tr.Content[0].Text != "boom failed" {
		t.Fatalf("content = %+v, want one text item %q", tr.Content, "boom failed")
	}
	if tr.IsError == nil || !*tr.IsError {
		t.Error("isError missing/false on a failed handler, want true")
	}
}

func TestToolsCallPanic(t *testing.T) {
	srv := &Server{
		Name:    "test-server",
		Version: "1.2.3-test",
		Tools: []Tool{{
			Name:    "crash",
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				panic("kaboom")
			},
		}},
	}
	rec := post(t, srv, `{"jsonrpc":"2.0","id":5,"method":"tools/call",`+
		`"params":{"name":"crash"}}`)
	env := decodeEnv(t, rec)
	if env.Error != nil {
		t.Fatalf("panic must not surface as a JSON-RPC error: %+v", env.Error)
	}
	tr := decodeResult(t, env)
	if tr.IsError == nil || !*tr.IsError {
		t.Fatal("isError missing/false after a panic, want true")
	}
	if len(tr.Content) != 1 || !strings.Contains(tr.Content[0].Text, "kaboom") {
		t.Errorf("content = %+v, want text mentioning the panic value", tr.Content)
	}
	// Reaching this line at all is the other half of the assertion:
	// the panic was recovered and the test process survived.
}

// --- protocol errors --------------------------------------------------

func TestUnknownMethod(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":6,"method":"no/such-method"}`)
	env := decodeEnv(t, rec)
	if env.Error == nil || env.Error.Code != ErrCodeMethodNotFound {
		t.Fatalf("error = %+v, want code %d", env.Error, ErrCodeMethodNotFound)
	}
}

func TestUnknownTool(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":7,"method":"tools/call",`+
		`"params":{"name":"ghost"}}`)
	env := decodeEnv(t, rec)
	if env.Error == nil || env.Error.Code != ErrCodeInvalidParams {
		t.Fatalf("error = %+v, want code %d", env.Error, ErrCodeInvalidParams)
	}
}

// --- notifications and bad input --------------------------------------

func TestNotification(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted {
		t.Errorf("status = %d, want 202 for a notification", rec.Code)
	}
	if body := rec.Body.String(); body != "" {
		t.Errorf("notification body = %q, want empty", body)
	}
}

func TestBadJSON(t *testing.T) {
	rec := post(t, testServer(), `{"jsonrpc":"2.0","id":8,"method":`)
	env := decodeEnv(t, rec)
	if env.Error == nil || env.Error.Code != ErrCodeParse {
		t.Fatalf("error = %+v, want code %d", env.Error, ErrCodeParse)
	}
	if string(env.ID) != "null" {
		t.Errorf("id = %s, want null when the request is unparseable", string(env.ID))
	}
}

func TestArrayBody(t *testing.T) {
	rec := post(t, testServer(), `[{"jsonrpc":"2.0","id":9,"method":"ping"}]`)
	env := decodeEnv(t, rec)
	if env.Error == nil || env.Error.Code != ErrCodeInvalidRequest {
		t.Fatalf("error = %+v, want code %d for an array body", env.Error, ErrCodeInvalidRequest)
	}
}

func TestGetIs405(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec := httptest.NewRecorder()
	testServer().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405 for GET", rec.Code)
	}
	if got := rec.Header().Get("Allow"); got != http.MethodPost {
		t.Errorf("Allow = %q, want POST", got)
	}
}