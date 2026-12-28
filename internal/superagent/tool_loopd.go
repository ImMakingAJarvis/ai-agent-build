package superagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
)

// loopdTool exposes loopd's HTTP API to a superagent round. It deliberately
// omits drain and model suspension: this tool reads state and acts on tasks
// without draining the daemon or suspending a model.
type loopdTool struct{}

// Manifest declares the loopd tool and its connection settings.
func (loopdTool) Manifest() ToolManifest {
	return ToolManifest{
		ID:      "loopd",
		Name:    "loopd runtime",
		Summary: "read loopd's state and act on its tasks through its plugin contract",
		Tool:    "loopd",
		Args:    `{"op":"health|state|overview|waiting|task|messages|create|comment|approve|deny|cancel","id":"...","title":"...","instructions":"...","acceptance":["..."],"depends_on":["..."],"branch":"...","text":"...","approval_id":"...","hash":"...","note":"...","then":"stop|pause|restart"}`,
		Settings: []plugin.Field{
			{
				Key:     "loopd_addr",
				Label:   "loopd address",
				Help:    "base URL of loopd's loopback listener",
				Type:    plugin.TypeString,
				Default: "http://127.0.0.1:9110",
			},
			{
				Key:     "token_file",
				Label:   "token file",
				Help:    "loopd.token_file — the 0600 bearer token",
				Type:    plugin.TypeString,
				Default: "/run/loopd/token",
			},
		},
		DefaultEnabled: false,
		Write:          true,
	}
}

// Execute performs one operation over loopd's HTTP contract. HTTP error
// responses are observations so the round can read loopd's error and adapt.
func (loopdTool) Execute(ctx context.Context, env ToolEnv, args map[string]any) (string, error) {
	op := argStr(args, "op", "")
	switch op {
	case "health", "state", "overview", "waiting", "task", "messages", "create", "comment", "approve", "deny", "cancel":
	default:
		return "", fmt.Errorf("loopd op must be health, state, overview, waiting, task, messages, create, comment, approve, deny or cancel (got %q)", op)
	}

	base := strings.TrimRight(loopdSetting(env.Values, "loopd_addr", "http://127.0.0.1:9110"), "/")
	id := url.PathEscape(argStr(args, "id", ""))
	method := http.MethodGet
	path := ""
	var body []byte

	switch op {
	case "health":
		path = "/healthz"
	case "state":
		path = "/v1/state"
	case "overview":
		path = "/v1/overview"
	case "waiting":
		path = "/v1/waiting"
	case "task":
		path = "/v1/tasks/" + id
	case "messages":
		path = "/v1/tasks/" + id + "/messages"
	case "create":
		method = http.MethodPost
		path = "/v1/tasks"
		payload := map[string]any{}
		for _, key := range []string{"title", "instructions", "branch", "workspace"} {
			if value, ok := args[key]; ok {
				payload[key] = value
			}
		}
		for _, key := range []string{"acceptance", "depends_on"} {
			if _, ok := args[key]; ok {
				payload[key] = argStrings(args, key)
			}
		}
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			return "", fmt.Errorf("loopd create: encode request: %w", err)
		}
	case "comment":
		method = http.MethodPost
		path = "/v1/tasks/" + id + "/messages"
		body, _ = json.Marshal(map[string]any{"text": argStr(args, "text", "")})
	case "approve", "deny":
		method = http.MethodPost
		path = "/v1/tasks/" + id + "/approvals"
		jobID := env.JobID
		if jobID == "" {
			jobID = os.Getenv("JARVIS_JOB_ID")
		}
		body, _ = json.Marshal(map[string]any{
			"approval_id": argStr(args, "approval_id", ""),
			"hash":        argStr(args, "hash", ""),
			"decision":    op,
			"note":        argStr(args, "note", ""),
			"decided_by":  "superagent:" + jobID,
		})
	case "cancel":
		method = http.MethodPost
		path = "/v1/tasks/" + id + "/cancel"
		if then := argStr(args, "then", ""); then != "" {
			body, _ = json.Marshal(map[string]any{"then": then})
		}
	}

	var token string
	if op != "health" {
		var err error
		token, err = loopdBearerToken(env)
		if err != nil {
			return "", err
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("loopd %s: build request: %w", op, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if op != "health" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := env.HTTP
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("loopd %s: request: %w", op, err)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxOutput+1))
	if err != nil {
		return "", fmt.Errorf("loopd %s: read response: %w", op, err)
	}
	return fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, truncate(string(responseBody), maxOutput)), nil
}

// loopdSetting resolves a string setting, falling back to the manifest
// default when the value is absent, empty or not a string.
func loopdSetting(values map[string]any, key, fallback string) string {
	if value, ok := values[key].(string); ok && value != "" {
		return value
	}
	return fallback
}

// loopdBearerToken reads the daemon's token immediately before an
// authenticated request. Missing and empty tokens fail before any request is
// made, so a bad setting cannot produce an unauthenticated call.
func loopdBearerToken(env ToolEnv) (string, error) {
	path := loopdSetting(env.Values, "token_file", "/run/loopd/token")
	contents, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("loopd: no bearer token at %s (loopd.token_file)", path)
	}
	token := strings.TrimSpace(string(contents))
	if token == "" {
		return "", fmt.Errorf("loopd: no bearer token at %s (loopd.token_file)", path)
	}
	return token, nil
}

var _ ToolPlugin = loopdTool{}
