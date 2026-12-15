// Package mcpserver is a minimal Model Context Protocol server: a
// hand-rolled JSON-RPC 2.0 dispatcher over a list of tools, served over
// plain HTTP POST. It knows nothing about jobs, queues or any other
// subsystem — it just exposes []Tool and speaks the protocol subset a
// stateless tool endpoint needs: initialize, ping, tools/list,
// tools/call, plus notifications (accepted, no reply).
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// JSON-RPC 2.0 error codes used by this server.
const (
	ErrCodeParse          = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
)

// maxBody is the request body cap (1 MiB).
const maxBody = 1 << 20

// protocolVersion is the MCP revision this server answers with when the
// client asks for a version we do not know.
const protocolVersion = "2025-06-18"

// Tool is one tool the server exposes. Handler receives the decoded
// arguments object of a tools/call and returns a text result. A non-nil
// error (or a panic) becomes a normal result with isError set, so tool
// failures read as text to the model instead of protocol errors.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any // JSON Schema object
	Handler     func(ctx context.Context, args map[string]any) (string, error)
}

// Server is a named set of tools served over HTTP. The zero Server is
// usable; Name and Version appear in the initialize response.
type Server struct {
	Name    string
	Version string
	Tools   []Tool
}

// rpcRequest is an inbound JSON-RPC 2.0 request object. ID is kept raw
// so it can be echoed back verbatim (string, number or null); a nil ID
// marks a notification.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcResponse is an outbound JSON-RPC 2.0 response. A nil ID marshals as
// null, which is what errors with no parseable request id must carry.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// toolResult is the tools/call result payload, success or isError.
type toolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ServeHTTP handles POSTed JSON-RPC requests. Only POST is accepted;
// anything else gets 405 with an Allow: POST header.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		// Body over the cap or unreadable: a parse error, id unknown.
		s.writeRPCError(w, nil, ErrCodeParse, "parse error: body unreadable or over 1 MiB")
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		// An array body is valid JSON but not a single request object:
		// Invalid Request rather than Parse error.
		var arr []json.RawMessage
		if json.Unmarshal(body, &arr) == nil {
			s.writeRPCError(w, nil, ErrCodeInvalidRequest, "invalid request: expected a single JSON-RPC object")
			return
		}
		s.writeRPCError(w, nil, ErrCodeParse, "parse error")
		return
	}

	if len(req.ID) == 0 {
		if req.Method == "" {
			s.writeRPCError(w, nil, ErrCodeInvalidRequest, "invalid request: no method")
			return
		}
		// Notification: has a method, no id. Accepted, no reply body.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		return
	}

	writeJSON(w, http.StatusOK, s.dispatch(r.Context(), &req))
}

// dispatch runs one request that carries an id and returns its response.
func (s *Server) dispatch(ctx context.Context, req *rpcRequest) *rpcResponse {
	var (
		result any
		rpcErr *rpcError
	)
	switch req.Method {
	case "initialize":
		result = s.initialize(req.Params)
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = s.listTools()
	case "tools/call":
		result, rpcErr = s.callTool(ctx, req.Params)
	default:
		rpcErr = &rpcError{Code: ErrCodeMethodNotFound, Message: "method not found: " + req.Method}
	}
	if rpcErr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

// initialize answers the handshake, echoing the client's requested
// protocol version when it is one this server knows, else its own.
func (s *Server) initialize(params json.RawMessage) map[string]any {
	version := protocolVersion
	if len(params) > 0 {
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(params, &p) == nil {
			switch p.ProtocolVersion {
			case "2025-06-18", "2025-03-26":
				version = p.ProtocolVersion
			}
		}
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
	}
}

// listTools returns the tool catalog.
func (s *Server) listTools() map[string]any {
	tools := make([]map[string]any, 0, len(s.Tools))
	for _, t := range s.Tools {
		tools = append(tools, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.InputSchema,
		})
	}
	return map[string]any{"tools": tools}
}

// callTool runs one tool. Unknown tool or bad params → JSON-RPC
// -32602. A handler error or panic → a successful result with isError
// set and the message as text content, per the MCP spec.
func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if len(params) == 0 || json.Unmarshal(params, &p) != nil || p.Name == "" {
		return nil, &rpcError{Code: ErrCodeInvalidParams, Message: "invalid params: tools/call needs {name, arguments}"}
	}

	var tool *Tool
	for i := range s.Tools {
		if s.Tools[i].Name == p.Name {
			tool = &s.Tools[i]
			break
		}
	}
	if tool == nil {
		return nil, &rpcError{Code: ErrCodeInvalidParams, Message: "unknown tool: " + p.Name}
	}

	args := p.Arguments
	if args == nil {
		args = map[string]any{}
	}

	text, herr := s.run(tool, ctx, args)
	if herr != nil {
		return toolResult{
			Content: []toolContent{{Type: "text", Text: herr.Error()}},
			IsError: true,
		}, nil
	}
	return toolResult{Content: []toolContent{{Type: "text", Text: text}}}, nil
}

// run invokes the handler, converting a panic into an error so a broken
// tool cannot take the server down or escape as a 500.
func (s *Server) run(tool *Tool, ctx context.Context, args map[string]any) (text string, herr error) {
	if tool.Handler == nil {
		return "", fmt.Errorf("tool %q has no handler", tool.Name)
	}
	defer func() {
		if v := recover(); v != nil {
			herr = fmt.Errorf("tool %q panicked: %v", tool.Name, v)
		}
	}()
	return tool.Handler(ctx, args)
}

func (s *Server) writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	writeJSON(w, http.StatusOK, &rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: msg},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}