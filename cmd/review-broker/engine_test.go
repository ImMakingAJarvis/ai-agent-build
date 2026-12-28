package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewlocal"
)

type recordedEngineRequest struct {
	method   string
	path     string
	rawQuery string
	body     string
}

func TestEngineSocket(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	sock := filepath.Join(dir, "sock", "engine.sock")
	writeState := func(serving string) {
		t.Helper()
		raw := fmt.Sprintf(`{"serving":%q}`, serving)
		if err := os.WriteFile(state, []byte(raw), 0o600); err != nil {
			t.Fatalf("write state: %v", err)
		}
	}

	var mu sync.Mutex
	var requests []recordedEngineRequest
	evilRequests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, recordedEngineRequest{
			method: r.Method, path: r.URL.Path, rawQuery: r.URL.RawQuery, body: string(raw),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"ok":true}`)
	}))
	defer upstream.Close()

	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		evilRequests++
		mu.Unlock()
		_, _ = fmt.Fprint(w, `{"ok":true}`)
	}))
	defer evil.Close()

	writeState("reviews")
	engine := Engine{Upstream: upstream.URL, StateFile: state, HTTP: upstream.Client()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- engine.Listen(ctx, sock)
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Listen: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Listen did not stop after cancellation")
		}
	}()
	waitForEngineSocket(t, sock)
	client := reviewlocal.UnixHTTP(sock)
	client.Timeout = 5 * time.Second

	status, body := engineSocketRequest(t, client, http.MethodGet, "/health", nil, nil)
	if status != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("GET /health = %d %q, want 200 and upstream body", status, body)
	}
	assertLastEngineRequest(t, &mu, &requests, http.MethodGet, "/health", "")

	status, body = engineSocketRequest(t, client, http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`), nil)
	if status != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("POST /v1/chat/completions = %d %q, want 200 and upstream body", status, body)
	}
	assertLastEngineRequest(t, &mu, &requests, http.MethodPost, "/v1/chat/completions", `{"model":"m"}`)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/models"},
		{http.MethodPost, "/health"},
		{http.MethodPut, "/v1/chat/completions"},
		{http.MethodDelete, "/health"},
	} {
		before := engineRequestCount(&mu, &requests)
		status, body = engineSocketRequest(t, client, tc.method, tc.path, nil, nil)
		if status != http.StatusForbidden || body != "not allowed" {
			t.Errorf("%s %s = %d %q, want 403 not allowed", tc.method, tc.path, status, body)
		}
		if after := engineRequestCount(&mu, &requests); after != before {
			t.Errorf("%s %s reached upstream: request count %d -> %d", tc.method, tc.path, before, after)
		}
	}

	for _, serving := range []string{"plans", ""} {
		writeState(serving)
		for _, tc := range []struct {
			method string
			path   string
			body   io.Reader
		}{
			{http.MethodGet, "/health", nil},
			{http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`)},
		} {
			before := engineRequestCount(&mu, &requests)
			status, body = engineSocketRequest(t, client, tc.method, tc.path, tc.body, nil)
			if status != http.StatusServiceUnavailable || body != "reviewer is not serving" {
				t.Errorf("serving=%q %s %s = %d %q, want 503 reviewer is not serving", serving, tc.method, tc.path, status, body)
			}
			if after := engineRequestCount(&mu, &requests); after != before {
				t.Errorf("serving=%q %s %s reached upstream: request count %d -> %d", serving, tc.method, tc.path, before, after)
			}
		}
	}

	if err := os.Remove(state); err != nil {
		t.Fatalf("remove state: %v", err)
	}
	for _, tc := range []struct {
		method string
		path   string
		body   io.Reader
	}{
		{http.MethodGet, "/health", nil},
		{http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`)},
	} {
		before := engineRequestCount(&mu, &requests)
		status, body = engineSocketRequest(t, client, tc.method, tc.path, tc.body, nil)
		if status != http.StatusServiceUnavailable || body != "reviewer is not serving" {
			t.Errorf("missing state %s %s = %d %q, want 503 reviewer is not serving", tc.method, tc.path, status, body)
		}
		if after := engineRequestCount(&mu, &requests); after != before {
			t.Errorf("missing state %s %s reached upstream: request count %d -> %d", tc.method, tc.path, before, after)
		}
	}

	writeState("reviews")
	beforeEvil := 0
	mu.Lock()
	beforeEvil = evilRequests
	mu.Unlock()
	status, body = engineSocketRequest(t, client, http.MethodPost,
		"/v1/chat/completions?url=http://evil.example", strings.NewReader(`{"model":"m"}`),
		map[string]string{"X-Upstream": "http://evil.example"})
	if status != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("fixed-upstream POST = %d %q, want 200 and upstream body", status, body)
	}
	assertLastEngineRequest(t, &mu, &requests, http.MethodPost, "/v1/chat/completions", `{"model":"m"}`)
	mu.Lock()
	lastQuery := requests[len(requests)-1].rawQuery
	afterEvil := evilRequests
	mu.Unlock()
	if lastQuery != "" {
		t.Errorf("upstream received query %q, want none", lastQuery)
	}
	if afterEvil != beforeEvil {
		t.Errorf("request-selected upstream was contacted %d times", afterEvil-beforeEvil)
	}

	// An unreachable fixed upstream is reported as 502, not as a request-selected URL.
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closedClient := closed.Client()
	closed.Close()
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://engine/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	Engine{Upstream: closedURL, StateFile: state, HTTP: closedClient}.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadGateway || recorder.Body.String() != "engine unreachable" {
		t.Errorf("unreachable upstream = %d %q, want 502 engine unreachable", recorder.Code, recorder.Body.String())
	}
}

func waitForEngineSocket(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("unix socket %s did not become ready: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func engineSocketRequest(t *testing.T, client *http.Client, method, target string, body io.Reader, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, "http://engine"+target, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, string(raw)
}

func engineRequestCount(mu *sync.Mutex, requests *[]recordedEngineRequest) int {
	mu.Lock()
	defer mu.Unlock()
	return len(*requests)
}

func assertLastEngineRequest(t *testing.T, mu *sync.Mutex, requests *[]recordedEngineRequest, method, path, body string) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if len(*requests) == 0 {
		t.Fatal("upstream received no request")
	}
	got := (*requests)[len(*requests)-1]
	if got.method != method || got.path != path || got.body != body {
		t.Errorf("upstream request = %s %s body %q, want %s %s body %q", got.method, got.path, got.body, method, path, body)
	}
}
