package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxEngineRequestBody = 8 << 20

// Engine is the review-only proxy to the planner engine. The upstream never
// comes from the request: query strings and headers cannot select a server.
type Engine struct {
	Upstream  string
	StateFile string
	HTTP      *http.Client
}

// serving reports whether the planner has declared that it is serving reviews.
func (e Engine) serving() bool {
	raw, err := os.ReadFile(e.StateFile)
	if err != nil {
		return false
	}
	var state struct {
		Serving string `json:"serving"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return false
	}
	return state.Serving == "reviews"
}

// ServeHTTP allows only the two review routes and checks that gate before any
// upstream request is made.
func (e Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !e.serving() {
		writeEngineError(w, http.StatusServiceUnavailable, "reviewer is not serving")
		return
	}

	allowed := (r.Method == http.MethodGet && r.URL.Path == "/health") ||
		(r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions")
	if !allowed {
		writeEngineError(w, http.StatusForbidden, "not allowed")
		return
	}

	var body io.Reader
	if r.Method == http.MethodPost {
		var raw []byte
		var err error
		if r.Body != nil {
			raw, err = io.ReadAll(io.LimitReader(r.Body, maxEngineRequestBody))
		}
		if err != nil {
			writeEngineError(w, http.StatusBadRequest, "bad request")
			return
		}
		body = bytes.NewReader(raw)
	}

	upstreamURL := strings.TrimRight(e.Upstream, "/") + r.URL.Path
	req, err := http.NewRequestWithContext(r.Context(), r.Method, upstreamURL, body)
	if err != nil {
		writeEngineError(w, http.StatusBadGateway, "engine unreachable")
		return
	}
	if r.Method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}

	client := e.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		writeEngineError(w, http.StatusBadGateway, "engine unreachable")
		return
	}
	defer resp.Body.Close()

	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// Listen serves Engine on a unix socket and closes the listener on cancellation.
func (e Engine) Listen(ctx context.Context, socketPath string) error {
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o755); err != nil {
		return err
	}
	if err := os.Remove(socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(socketPath, 0o666); err != nil {
		_ = listener.Close()
		return err
	}

	server := &http.Server{Handler: e}
	serveResult := make(chan error, 1)
	go func() {
		serveResult <- server.Serve(listener)
	}()

	select {
	case <-ctx.Done():
		closeErr := listener.Close()
		serveErr := <-serveResult
		if closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			return closeErr
		}
		if serveErr != nil && !errors.Is(serveErr, net.ErrClosed) && !errors.Is(serveErr, http.ErrServerClosed) {
			return serveErr
		}
		return nil
	case err := <-serveResult:
		return err
	}
}

func writeEngineError(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// The requested file set contains the reusable handler, not process wiring.
// Keep the cmd package buildable until a command entrypoint is supplied.
func main() {}
