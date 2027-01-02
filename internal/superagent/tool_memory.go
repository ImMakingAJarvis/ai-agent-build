package superagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
)

// memoryTool searches the local vector graph through the memory service.
type memoryTool struct{}

// Manifest declares the memory-search tool and its service URL setting.
func (memoryTool) Manifest() ToolManifest {
	return ToolManifest{
		ID:      "memory-search",
		Name:    "Memory search",
		Summary: "search the memory graph of past work",
		Tool:    "memory_search",
		Args:    `{"query": "...", "k": 5} — search the memory graph of past work`,
		Settings: []plugin.Field{{
			Key:     "memory_url",
			Label:   "Memory service URL",
			Help:    "jarvis-memory base URL; empty disables the tool",
			Type:    plugin.TypeString,
			Default: "http://localhost:8101",
		}},
		DefaultEnabled: true,
		Write:          false,
	}
}

// Execute searches the memory graph and renders the same bounded observation
// as the former built-in memory tool.
func (memoryTool) Execute(ctx context.Context, env ToolEnv, args map[string]any) (string, error) {
	query := argStr(args, "query", "")
	if query == "" {
		return "", fmt.Errorf("memory_search needs a query")
	}
	k := argInt(args, "k", 5)
	if k < 1 || k > 10 {
		k = 5
	}

	manifest := (memoryTool{}).Manifest()
	defaultURL := ""
	if len(manifest.Settings) > 0 {
		defaultURL, _ = manifest.Settings[0].Default.(string)
	}
	// An explicitly empty setting disables the tool; an absent or non-string
	// setting falls back to the manifest default.
	url := argStr(env.Values, "memory_url", defaultURL)
	if url == "" {
		return "memory search is disabled", nil
	}

	body, _ := json.Marshal(map[string]any{"query": query, "k": k})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/search", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("memory search: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := env.HTTP
	if client == nil {
		// Preserve the default transport while giving a nil client the same
		// 60-second bound as the built-in tool.
		client = &http.Client{Transport: http.DefaultClient.Transport, Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "memory service unreachable: " + err.Error(), nil
	}
	defer resp.Body.Close()

	var out struct {
		Results []struct {
			Title string  `json:"title"`
			Text  string  `json:"text"`
			Score float64 `json:"score"`
			Path  string  `json:"path"`
		} `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("decode memory search: %w", err)
	}
	if len(out.Results) == 0 {
		return "(no results)", nil
	}

	var sb strings.Builder
	for i, r := range out.Results {
		fmt.Fprintf(&sb, "%d. %s (score %.2f, %s)\n   %s\n", i+1, r.Title, r.Score, r.Path, truncate(strings.TrimSpace(r.Text), 240))
	}
	return truncate(sb.String(), maxOutput), nil
}

// EnableMemory registers the memory-search plugin with url ("" keeps the tool
// but disables the search). It holds the tool in place until cmd/superagent
// builds its plugins from settings.json.
func (t *Tools) EnableMemory(url string) {
	t.MemoryURL = url
	t.Plugins = append(t.Plugins, memoryTool{})
	if t.PluginValues == nil {
		t.PluginValues = map[string]map[string]any{}
	}
	t.PluginValues["memory_search"] = map[string]any{"memory_url": url}
}

var _ ToolPlugin = memoryTool{}
