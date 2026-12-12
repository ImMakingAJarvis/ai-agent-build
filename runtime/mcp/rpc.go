// Package mcp provides the shared JSON-RPC 2.0 + MCP codec used by both
// MCP roles in loopd: client (consuming an external MCP server's tools) and
// server (exposing loopd's own tools over HTTP). It is stdlib-only by design:
// both directions depend on it, so it must stay free of imports from
// elsewhere in the repo.
package mcp

import (
	"encoding/json"
	"fmt"
)

// ProtocolVersion is the MCP protocol version this codec speaks.
const ProtocolVersion = "2025-06-18"

// JSON-RPC 2.0 error codes.
const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
)

// Request is a JSON-RPC 2.0 request or notification. ID is kept as
// json.RawMessage so numeric and string IDs both survive untouched.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is a JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is a JSON-RPC 2.0 error object.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *Error) Error() string {
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// Tool is an MCP tool advertisement (tools/list entry).
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ToolsResult is the result of a tools/list call.
type ToolsResult struct {
	Tools []Tool `json:"tools"`
}

// CallParams are the params of a tools/call request.
type CallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Content is one item of a tools/call result's content list.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallResult is the result of a tools/call response.
type CallResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// Encode marshals v as compact JSON with a trailing newline — the framing
// both stdio transports and HTTP bodies expect.
func Encode(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// DecodeRequest parses a JSON-RPC request object from body.
func DecodeRequest(body []byte) (Request, error) {
	var r Request
	if err := json.Unmarshal(body, &r); err != nil {
		return Request{}, err
	}
	return r, nil
}

// IsNotification reports whether the request is a notification: a request
// with no ID (absent or null) never receives a reply.
func (r Request) IsNotification() bool {
	return len(r.ID) == 0 || string(r.ID) == "null"
}

// Reply builds the success response for a request. It returns an error if
// the result cannot be marshalled.
func (r Request) Reply(result any) (Response, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return Response{}, err
	}
	return Response{
		JSONRPC: "2.0",
		ID:      r.ID,
		Result:  raw,
	}, nil
}

// ReplyError builds the error response for a request, keeping the request's
// ID and the given error code.
func (r Request) ReplyError(err Error) (Response, error) {
	return Response{
		JSONRPC: "2.0",
		ID:      r.ID,
		Error:   &err,
	}, nil
}