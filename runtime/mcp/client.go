package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// ToolCaller is the client role of MCP (card m9-5c): one external MCP
// server's tools, however it is reached. The stdio implementation spawns a
// configured local server and speaks JSON-RPC over its stdin/stdout; the
// runtime wraps every advertised tool as an ops tool of its own.
type ToolCaller interface {
	// ListTools returns the tools the server advertises.
	ListTools(ctx context.Context) ([]Tool, error)
	// CallTool invokes the named tool with the given JSON arguments. A
	// tool-level failure comes back as a CallResult with IsError set; a
	// JSON-RPC error answer or a transport failure is an error.
	CallTool(ctx context.Context, name string, args json.RawMessage) (CallResult, error)
	// Close terminates the server process. It is safe to call more than once.
	Close() error
}

// stdioClient is a ToolCaller backed by one spawned MCP server process.
// One reader goroutine decodes newline-delimited JSON-RPC responses from
// the server's stdout and routes each answer to the request waiting on its
// id; requests and notifications are written to the server's stdin.
type stdioClient struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	cancel    context.CancelFunc
	closeOnce sync.Once

	// writeMu serialises whole-message writes to the server's stdin.
	writeMu sync.Mutex
	// mu guards nextID and pending.
	mu      sync.Mutex
	nextID  int
	pending map[string]chan *Response
}

// NewStdioClient spawns srv (Command with Args and the extra Env entries
// added to the current environment) and completes the MCP handshake: an
// initialize request, then the notifications/initialized notification. A
// server that cannot be spawned or that fails the handshake is reported as
// an error — the caller decides how to log and skip it.
func NewStdioClient(srv config.MCPServer) (ToolCaller, error) {
	if srv.Command == "" {
		return nil, fmt.Errorf("mcp: server %q: no command configured", srv.Name)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, srv.Command, srv.Args...)
	cmd.Env = append(os.Environ(), srv.Env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("mcp: server %q: stdin pipe: %w", srv.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("mcp: server %q: stdout pipe: %w", srv.Name, err)
	}
	// The server's stderr goes to /dev/null: it is not part of the
	// protocol, and a misbehaving server must not pollute loopd's logs
	// mid-round.
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("mcp: server %q: spawn %s: %w", srv.Name, srv.Command, err)
	}
	c := &stdioClient{
		cmd:     cmd,
		stdin:   stdin,
		cancel:  cancel,
		pending: make(map[string]chan *Response),
	}
	go c.readLoop(stdout)
	if err := c.handshake(); err != nil {
		c.Close()
		return nil, fmt.Errorf("mcp: server %q: %w", srv.Name, err)
	}
	return c, nil
}

// readLoop decodes every response line and delivers it to the waiting
// request; when the transport ends (the server exits or the pipe breaks) it
// fails everyone still waiting. Server-to-client requests and unparseable
// lines are ignored: this client never answers one.
func (c *stdioClient) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var resp Response
		if err := json.Unmarshal(line, &resp); err != nil {
			continue
		}
		c.mu.Lock()
		ch, ok := c.pending[string(resp.ID)]
		if ok {
			delete(c.pending, string(resp.ID))
		}
		c.mu.Unlock()
		if ok {
			ch <- &resp
		}
	}
	c.mu.Lock()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

// send writes one encoded message to the server's stdin.
func (c *stdioClient) send(body []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.stdin.Write(body)
	return err
}

// request sends a JSON-RPC request and waits for its answer. The returned
// result is the raw JSON of the result member; a JSON-RPC error answer is
// returned as the *Error itself. Cancelling ctx abandons the request.
func (c *stdioClient) request(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := strconv.Itoa(c.nextID)
	ch := make(chan *Response, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	body, err := Encode(Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(id),
		Method:  method,
		Params:  params,
	})
	if err != nil {
		c.forget(id)
		return nil, err
	}
	if err := c.send(body); err != nil {
		c.forget(id)
		return nil, fmt.Errorf("mcp: send %s: %w", method, err)
	}

	select {
	case resp := <-ch:
		if resp == nil {
			return nil, fmt.Errorf("mcp: server closed the connection (waiting for %s)", method)
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	case <-ctx.Done():
		c.forget(id)
		return nil, ctx.Err()
	}
}

// forget drops a pending request that will never be answered.
func (c *stdioClient) forget(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// notify sends a JSON-RPC notification: no id, no answer expected.
func (c *stdioClient) notify(method string, params json.RawMessage) error {
	body, err := Encode(Request{JSONRPC: "2.0", Method: method, Params: params})
	if err != nil {
		return err
	}
	return c.send(body)
}

// handshake runs the MCP connection setup: initialize, then the
// notifications/initialized notification.
func (c *stdioClient) handshake() error {
	params, err := json.Marshal(map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "loopd", "version": "0.1.0"},
	})
	if err != nil {
		return fmt.Errorf("initialize params: %w", err)
	}
	if _, err := c.request(context.Background(), "initialize", params); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if err := c.notify("notifications/initialized", nil); err != nil {
		return fmt.Errorf("notifications/initialized: %w", err)
	}
	return nil
}

// ListTools asks the server for its tool advertisements.
func (c *stdioClient) ListTools(ctx context.Context) ([]Tool, error) {
	result, err := c.request(ctx, "tools/list", nil)
	if err != nil {
		return nil, err
	}
	var tr ToolsResult
	if err := json.Unmarshal(result, &tr); err != nil {
		return nil, fmt.Errorf("mcp: tools/list result: %w", err)
	}
	return tr.Tools, nil
}

// CallTool invokes one tool. A tool answering isError comes back as a
// CallResult with IsError set — that is a result, not an error; a JSON-RPC
// error or a dead transport is an error.
func (c *stdioClient) CallTool(ctx context.Context, name string, args json.RawMessage) (CallResult, error) {
	params, err := json.Marshal(CallParams{Name: name, Arguments: args})
	if err != nil {
		return CallResult{}, err
	}
	result, err := c.request(ctx, "tools/call", params)
	if err != nil {
		return CallResult{}, err
	}
	var cr CallResult
	if len(result) > 0 {
		if err := json.Unmarshal(result, &cr); err != nil {
			return CallResult{}, fmt.Errorf("mcp: tools/call %s result: %w", name, err)
		}
	}
	return cr, nil
}

// Close terminates the server process: stdin is closed (a well-behaved
// server exits on EOF), the command context is cancelled (exec kills the
// process if it lingers) and Wait reaps it. The kill after cancel is the
// normal path, so Wait's error is not surfaced.
func (c *stdioClient) Close() error {
	c.closeOnce.Do(func() {
		c.stdin.Close()
		c.cancel()
		_ = c.cmd.Wait()
	})
	return nil
}
