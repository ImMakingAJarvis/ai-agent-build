package superagent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoopdToolPlugin(t *testing.T) {
	type recordedRequest struct {
		method        string
		path          string
		authorization string
		body          []byte
	}
	var requests []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, recordedRequest{
			method:        r.Method,
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			body:          body,
		})
		switch r.URL.Path {
		case "/healthz":
			w.Write([]byte("ok"))
		case "/v1/state":
			w.Write([]byte(`{"draining":false}`))
		case "/v1/tasks":
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"id":"task-1"}`))
		case "/v1/tasks/job-1/approvals":
			w.Write([]byte(`{"changed":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("test-token\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	env := ToolEnv{
		HTTP: srv.Client(),
		Values: map[string]any{
			"loopd_addr": srv.URL,
			"token_file": tokenPath,
		},
	}
	tool := loopdTool{}

	t.Run("health is unauthenticated", func(t *testing.T) {
		obs, err := tool.Execute(context.Background(), env, map[string]any{"op": "health"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(obs, "HTTP 200") || !strings.Contains(obs, "ok") {
			t.Fatalf("observation = %q", obs)
		}
		got := requests[len(requests)-1]
		if got.path != "/healthz" || got.authorization != "" {
			t.Fatalf("request = %+v", got)
		}
	})

	t.Run("state sends bearer token", func(t *testing.T) {
		obs, err := tool.Execute(context.Background(), env, map[string]any{"op": "state"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(obs, "HTTP 200") || !strings.Contains(obs, `"draining":false`) {
			t.Fatalf("observation = %q", obs)
		}
		got := requests[len(requests)-1]
		if got.path != "/v1/state" || got.authorization != "Bearer test-token" {
			t.Fatalf("request = %+v", got)
		}
	})

	t.Run("HTTP errors are observations", func(t *testing.T) {
		obs, err := tool.Execute(context.Background(), env, map[string]any{"op": "overview"})
		if err != nil {
			t.Fatalf("Execute returned an error for HTTP 404: %v", err)
		}
		if !strings.Contains(obs, "HTTP 404") || !strings.Contains(obs, "404 page not found") {
			t.Fatalf("observation = %q", obs)
		}
	})

	t.Run("create posts only supplied task fields", func(t *testing.T) {
		obs, err := tool.Execute(context.Background(), env, map[string]any{
			"op":           "create",
			"title":        "t",
			"instructions": "i",
			"acceptance":   []any{"go test ./..."},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(obs, "HTTP 201") || !strings.Contains(obs, `"id":"task-1"`) {
			t.Fatalf("observation = %q", obs)
		}
		got := requests[len(requests)-1]
		if got.method != http.MethodPost || got.path != "/v1/tasks" || got.authorization != "Bearer test-token" {
			t.Fatalf("request = %+v", got)
		}
		var payload map[string]any
		if err := json.Unmarshal(got.body, &payload); err != nil {
			t.Fatalf("decode create body: %v", err)
		}
		if payload["title"] != "t" || payload["instructions"] != "i" {
			t.Fatalf("payload = %+v", payload)
		}
		acceptance, ok := payload["acceptance"].([]any)
		if !ok || len(acceptance) != 1 || acceptance[0] != "go test ./..." {
			t.Fatalf("acceptance = %+v", payload["acceptance"])
		}
		if _, present := payload["branch"]; present {
			t.Fatalf("absent branch was sent: %+v", payload)
		}
	})

	t.Run("drain is rejected without a request", func(t *testing.T) {
		before := len(requests)
		_, err := tool.Execute(context.Background(), env, map[string]any{"op": "drain"})
		if err == nil || !strings.Contains(err.Error(), "loopd op must be health, state, overview, waiting, task, messages, create, comment, approve, deny or cancel") {
			t.Fatalf("error = %v", err)
		}
		if len(requests) != before {
			t.Fatal("drain reached the server")
		}
	})

	t.Run("missing token fails without a request", func(t *testing.T) {
		missingEnv := env
		missingEnv.Values = map[string]any{
			"loopd_addr": srv.URL,
			"token_file": filepath.Join(t.TempDir(), "missing-token"),
		}
		before := len(requests)
		_, err := tool.Execute(context.Background(), missingEnv, map[string]any{"op": "state"})
		want := "loopd: no bearer token at " + missingEnv.Values["token_file"].(string) + " (loopd.token_file)"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(requests) != before {
			t.Fatal("request was made without a token")
		}
	})

	t.Run("empty token fails without a request", func(t *testing.T) {
		emptyPath := filepath.Join(t.TempDir(), "empty-token")
		if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
			t.Fatalf("write empty token: %v", err)
		}
		emptyEnv := env
		emptyEnv.Values = map[string]any{
			"loopd_addr": srv.URL,
			"token_file": emptyPath,
		}
		before := len(requests)
		_, err := tool.Execute(context.Background(), emptyEnv, map[string]any{"op": "state"})
		want := "loopd: no bearer token at " + emptyPath + " (loopd.token_file)"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(requests) != before {
			t.Fatal("request was made with an empty token")
		}
	})

	t.Run("approve identifies the superagent round", func(t *testing.T) {
		approvalEnv := env
		approvalEnv.JobID = "round-1"
		obs, err := tool.Execute(context.Background(), approvalEnv, map[string]any{
			"op":          "approve",
			"id":          "job-1",
			"approval_id": "approval-1",
			"hash":        "hash-1",
			"note":        "looks good",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(obs, "HTTP 200") || !strings.Contains(obs, `"changed":true`) {
			t.Fatalf("observation = %q", obs)
		}
		got := requests[len(requests)-1]
		if got.method != http.MethodPost || got.path != "/v1/tasks/job-1/approvals" {
			t.Fatalf("request = %+v", got)
		}
		var payload map[string]any
		if err := json.Unmarshal(got.body, &payload); err != nil {
			t.Fatalf("decode approval body: %v", err)
		}
		if payload["decision"] != "approve" || payload["decided_by"] != "superagent:round-1" {
			t.Fatalf("payload = %+v", payload)
		}
	})

	t.Run("manifest is valid and writable", func(t *testing.T) {
		manifest := tool.Manifest()
		if err := ValidateToolManifest(manifest); err != nil {
			t.Fatalf("ValidateToolManifest: %v", err)
		}
		if !manifest.Write {
			t.Fatal("Manifest().Write = false")
		}
	})
}
