package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// ServerTool is one tool the MCP server role exposes (card m9-5f). Call
// receives the raw JSON arguments of the tools/call request and returns the
// tool's answer as text; an error answer becomes a CallResult with IsError
// set, not a JSON-RPC error.
type ServerTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	Call        func(ctx context.Context, args json.RawMessage) (string, error)
}

// Server is the MCP server role: an http.Handler that answers JSON-RPC 2.0
// MCP requests (initialize, tools/list, tools/call) over HTTP. loopd mounts
// it behind the same bearer-token guard as /v1; this type knows nothing of
// auth. Notifications are accepted and get no reply.
type Server struct {
	name    string
	version string
	tools   []ServerTool
}

// NewServer returns an MCP server advertising name and version and the
// given tools.
func NewServer(name, version string, tools ...ServerTool) *Server {
	return &Server{name: name, version: version, tools: tools}
}

// initializeResult is the result of the initialize request: the protocol
// version, an empty tools capability, and the server info.
type initializeResult struct {
	ProtocolVersion string     `json:"protocolVersion"`
	Capabilities    capsResult `json:"capabilities"`
	ServerInfo      infoResult `json:"serverInfo"`
}

type capsResult struct {
	Tools struct{} `json:"tools"`
}

type infoResult struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ServeHTTP answers POST /mcp-style JSON-RPC bodies and rejects every other
// method with 405.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		s.writeError(w, nil, ParseError, "read body: "+err.Error())
		return
	}
	req, err := DecodeRequest(body)
	if err != nil {
		s.writeError(w, nil, ParseError, "parse request: "+err.Error())
		return
	}

	// Notifications are accepted and get no reply — including ones with an
	// unknown method, which never see a response either.
	if req.IsNotification() {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	var resp Response
	switch req.Method {
	case "initialize":
		resp, err = req.Reply(initializeResult{
			ProtocolVersion: ProtocolVersion,
			ServerInfo:      infoResult{Name: s.name, Version: s.version},
		})
	case "tools/list":
		list := ToolsResult{Tools: make([]Tool, 0, len(s.tools))}
		for _, t := range s.tools {
			list.Tools = append(list.Tools, Tool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.InputSchema,
			})
		}
		resp, err = req.Reply(list)
	case "tools/call":
		resp, err = s.handleCall(w, req)
	default:
		resp, err = req.ReplyError(Error{
			Code:    MethodNotFound,
			Message: "method not found: " + req.Method,
		})
	}
	if err != nil {
		s.writeError(w, req.ID, InternalError, "encode response: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out, err := Encode(resp)
	if err != nil {
		s.writeError(w, req.ID, InternalError, "encode response: "+err.Error())
		return
	}
	_, _ = w.Write(out)
}

// handleCall runs one tools/call request. A tool-level failure is reported
// inside a successful CallResult (IsError true), not as a JSON-RPC error;
// only an unknown tool name or bad params is a protocol error.
func (s *Server) handleCall(_ http.ResponseWriter, req Request) (Response, error) {
	var params CallParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return req.ReplyError(Error{
				Code:    InvalidParams,
				Message: "invalid tools/call params: " + err.Error(),
			})
		}
	}
	var tool *ServerTool
	for i := range s.tools {
		if s.tools[i].Name == params.Name {
			tool = &s.tools[i]
			break
		}
	}
	if tool == nil || tool.Call == nil {
		return req.ReplyError(Error{
			Code:    InvalidParams,
			Message: "unknown tool: " + params.Name,
		})
	}
	answer, callErr := tool.Call(context.Background(), params.Arguments)
	result := CallResult{Content: []Content{{Type: "text", Text: answer}}}
	if callErr != nil {
		result.Content[0].Text = callErr.Error()
		result.IsError = true
	}
	return req.Reply(result)
}

// writeError answers a JSON-RPC error for a body that could not be handled
// as a request at all (parse failures), with a null ID.
func (s *Server) writeError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	if id == nil {
		id = json.RawMessage("null")
	}
	resp, err := Encode(Response{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &Error{Code: code, Message: msg},
	})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(resp)
}
