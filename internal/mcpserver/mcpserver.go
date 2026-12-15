// Package mcpserver implements a minimal Model Context Protocol (MCP)
// server over HTTP. It speaks JSON-RPC 2.0 for the subset of the protocol
// a stateless tool endpoint needs: initialize, ping, tools/list and
// tools/call. There is no SSE stream — only POST is accepted.
package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// protocolVersion is the MCP protocol revision this server implements.
const protocolVersion = "2025-06-18"

// Tool is a single tool exposed by the server. Handler receives the raw
// JSON arguments object from tools/call and returns a text result. A
// non-nil error is reported to the client as a tool-level error result
// (isError: true), not a JSON-RPC error.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any // JSON Schema object
	Handler     func(ctx context.Context, args json.RawMessage) (string, error)
}

// Server is a set of tools served over HTTP. The zero Server is usable;
// Name and Version appear in the initialize response.
type Server struct {
	Name    string
	Version string
	Tools   []Tool
}

// rpcRequest is an inbound JSON-RPC 2.0 request object.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// rpcError is the error member of a JSON-RPC response.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpcResponse is an outbound JSON-RPC 2.0 response object.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// ServeHTTP handles POSTed JSON-RPC requests. GET and any other method
// gets 405 (this server has no SSE stream).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0"})
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}

	resp := s.dispatch(r.Context(), &req)
	if resp == nil {
		// Notification: no response body, just 202 Accepted.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// dispatch runs one request. It returns nil for notifications (no id),
// which the caller answers with 202 and an empty body.
func (s *Server) dispatch(ctx context.Context, req *rpcRequest) *rpcResponse {
	if len(req.ID) == 0 {
		return nil
	}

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
		rpcErr = &rpcError{Code: -32601, Message: "method not found"}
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
		if err := json.Unmarshal(params, &p); err == nil {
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

// callTool runs one tool. Unknown tool → JSON-RPC -32602. Handler error
// → a successful result with isError set, per the MCP spec.
func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: -32602, Message: "invalid params"}
	}

	var found *Tool
	for i := range s.Tools {
		if s.Tools[i].Name == p.Name {
			found = &s.Tools[i]
			break
		}
	}
	if found == nil {
		return nil, &rpcError{Code: -32602, Message: "unknown tool: " + p.Name}
	}
	if found.Handler == nil {
		return nil, &rpcError{Code: -32602, Message: "tool has no handler: " + p.Name}
	}

	args := p.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	text, err := found.Handler(ctx, args)
	if err != nil {
		return toolResult{
			Content: []toolContent{{Type: "text", Text: err.Error()}},
			IsError: true,
		}, nil
	}
	return toolResult{Content: []toolContent{{Type: "text", Text: text}}}, nil
}

// toolResult is a tools/call result payload (success or isError).
type toolResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}