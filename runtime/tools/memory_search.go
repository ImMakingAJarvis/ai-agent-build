// memory_search (ELR-134, M4.9e): a loop task searches the vector
// graph the way a Claude Code round does — a semantic query over the
// job logs, the queue, the repo docs and the notes, answered by the
// memory service's /search. Each hit is returned as
// "<source> <path> (score)" plus the first 400 characters of its text,
// and the whole result passes the Redactor before it is stored, so a
// hit that quotes a secret never reaches the message log. A memory
// service that is down, slow past the 10 s bound, or erroring is a
// failed result with a one-line error — never a panic or a hang.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

const (
	// defaultMemoryURL is the memory service under its compose
	// container name: loopd runs in a container, where 127.0.0.1 is
	// the container's own loopback.
	defaultMemoryURL = "http://jarvis-memory:8101"
	// memorySearchTimeout bounds the whole request (connect through
	// body read).
	memorySearchTimeout = 10 * time.Second
	// memoryHitPreview is how many characters of a hit's text the
	// result carries.
	memoryHitPreview = 400
	// defaultHits / maxHits are k's default and clamp.
	defaultHits = 5
	maxHits     = 10
	// memoryMaxBody caps how much of the /search body is read.
	memoryMaxBody = 1 << 20
)

// memorySearchClient is the fallback for a MemorySearch that carries
// no Client of its own.
var memorySearchClient = &http.Client{Timeout: memorySearchTimeout}

// MemorySearch searches the vector graph (the memory service) as the
// memory_search tool.
type MemorySearch struct {
	// URL of the memory service; empty means the MEMORY_URL env, then
	// defaultMemoryURL.
	URL string
	// Client for the request; nil means the 10 s default.
	Client *http.Client
	// Redactor for the result text; nil is a no-op.
	Redactor *redact.Redactor
}

func (MemorySearch) Spec() ops.Spec {
	return ops.Spec{
		Name: "memory_search",
		Description: "semantic search over the vector graph (job logs, queue, repo " +
			"docs, notes): each hit as source, path, score and a 400-char excerpt",
		Schema: schema(map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "the semantic query",
			},
			"k": map[string]any{
				"type":        "integer",
				"description": "how many hits to fetch (default 5, max 10)",
			},
			"source": map[string]any{
				"type":        "string",
				"enum":        []string{"job", "jobs", "repo-doc", "queue"},
				"description": "restrict to one source (optional)",
			},
		}, "query"),
		Class:      ops.Quick,
		ExpectFast: true,
	}
}

func (m MemorySearch) Run(ctx context.Context, c ops.Call, progress func()) ops.Result {
	var a struct {
		Query  string `json:"query"`
		K      int    `json:"k"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return fail(fmt.Errorf("memory_search args: %w", err))
	}
	a.Query = strings.TrimSpace(a.Query)
	if a.Query == "" {
		return fail(errors.New("memory_search needs a query"))
	}
	k := a.K
	if k <= 0 {
		k = defaultHits
	}
	if k > maxHits {
		k = maxHits
	}

	reqBody := map[string]any{"query": a.Query, "k": k}
	if a.Source != "" {
		reqBody["source"] = a.Source
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return fail(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url()+"/search", bytes.NewReader(body))
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := m.Client
	if client == nil {
		client = memorySearchClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fail(fmt.Errorf("memory_search: %v", err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, memoryMaxBody))
	if err != nil {
		return fail(fmt.Errorf("memory_search: %v", err))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fail(fmt.Errorf("memory_search: HTTP %d", resp.StatusCode))
	}
	var out struct {
		Results []memoryHit `json:"results"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return fail(fmt.Errorf("memory_search: bad response: %v", err))
	}
	progress()
	return done(m.Redactor.Apply(formatHits(out.Results)))
}

// url resolves the service URL: the field, then the MEMORY_URL env,
// then the compose-name default.
func (m MemorySearch) url() string {
	u := strings.TrimSpace(m.URL)
	if u == "" {
		u = strings.TrimSpace(os.Getenv("MEMORY_URL"))
	}
	if u == "" {
		u = defaultMemoryURL
	}
	return strings.TrimRight(u, "/")
}

// memoryHit is one search result from the memory service's /search.
type memoryHit struct {
	Source string  `json:"source"`
	Path   string  `json:"path"`
	Score  float64 `json:"score"`
	Text   string  `json:"text"`
}

// formatHits renders the result: per hit, "<source> <path> (score)" on
// one line and the first memoryHitPreview characters of its text on
// the next; "no matches" when the service found nothing.
func formatHits(hits []memoryHit) string {
	if len(hits) == 0 {
		return "no matches"
	}
	var b strings.Builder
	for i, h := range hits {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%s %s (%s)\n", h.Source, h.Path, strconv.FormatFloat(h.Score, 'f', 3, 64))
		b.WriteString(hitPreview(h.Text))
	}
	return b.String()
}

// hitPreview is the first memoryHitPreview characters (runes) of s.
func hitPreview(s string) string {
	r := []rune(s)
	if len(r) > memoryHitPreview {
		return string(r[:memoryHitPreview])
	}
	return s
}
