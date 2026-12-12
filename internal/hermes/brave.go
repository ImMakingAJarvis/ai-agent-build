// Brave web search backend for the web_search builtin (job
// chat-1796887801-645f, 2026-12-09): the owner added a Brave Search API
// key to the dashboard secret store; this file resolves it and queries the
// Brave web endpoint so chat gets real web results instead of only the
// DuckDuckGo instant-answer API.
package hermes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
)

// BraveSecretName is the dashboard secret that holds the Brave Search API
// key (write-only store at ~/.local/share/jarvis/secrets, one file per
// secret; the host CLI reads it with `jarvis-secrets get Brave-API-key`).
const BraveSecretName = "Brave-API-key"

// braveSearchURL is the Brave web search endpoint. A package variable so
// tests can point it at an httptest server.
var braveSearchURL = "https://api.search.brave.com/res/v1/web/search"

// BraveAPIKey resolves the Brave Search API key. First match wins:
//
//  1. the BRAVE_API_KEY environment variable (agent.env feeds chat and the
//     workers, so a mirror of the secret lands there);
//  2. the dashboard secret store (~/.local/share/jarvis/secrets/Brave-API-key,
//     mounted into the chat and worker containers; HOME=/home/agent inside
//     them, so this is the same file the host CLI reads).
//
// An empty result means "no key configured" — callers fall back (the
// web_search builtin drops to DuckDuckGo + Wikipedia). The key is never
// logged and never written anywhere by this package.
func BraveAPIKey() string {
	if k := strings.TrimSpace(os.Getenv("BRAVE_API_KEY")); k != "" {
		return k
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	store, err := secrets.Open(filepath.Join(home, ".local", "share", "jarvis"))
	if err != nil {
		return ""
	}
	key, err := store.Get(BraveSecretName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(key)
}

// htmlTagRe matches the <strong>/<em> highlight tags Brave wraps matched
// terms in; they are noise to the model, so results are stripped of them.
var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

// braveResponse is the slice of the Brave /res/v1/web/search payload the
// builtin uses. Brave returns 200 with an empty web.results when nothing
// matched; 422 on a malformed query; 401 on a bad key.
type braveResponse struct {
	Web struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
			Age         string `json:"age"`
		} `json:"results"`
	} `json:"web"`
}

// SearchBrave queries the Brave web search API and formats the top hits the
// same way the DuckDuckGo path does (title/source links + truncated
// snippets) so the model sees one consistent shape. An empty string with a
// nil error means "no results" — the caller may fall back.
func SearchBrave(ctx context.Context, query, apiKey string) (string, error) {
	if apiKey == "" {
		return "", fmt.Errorf("brave: no API key")
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(callCtx, "GET", braveSearchURL, nil)
	if err != nil {
		return "", err
	}
	q := req.URL.Query()
	q.Set("q", query)
	q.Set("count", "5")
	req.URL.RawQuery = q.Encode()
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("brave: HTTP %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(body)), 200))
	}

	var br braveResponse
	if err := json.Unmarshal(body, &br); err != nil {
		return "", fmt.Errorf("brave: parse: %w", err)
	}

	var out []string
	for i, r := range br.Web.Results {
		if i >= 5 {
			break
		}
		if r.Title == "" && r.URL == "" {
			continue
		}
		line := htmlTagRe.ReplaceAllString(r.Title, "")
		if line == "" {
			line = r.URL
		}
		out = append(out, fmt.Sprintf("[%s](%s)", strings.TrimSpace(line), r.URL))
		if r.Description != "" {
			out = append(out, truncate(htmlTagRe.ReplaceAllString(r.Description, ""), 300))
		}
		if r.Age != "" {
			out = append(out, "(published "+r.Age+")")
		}
	}
	if len(out) == 0 {
		return "", nil
	}
	return strings.Join(out, "\n"), nil
}
