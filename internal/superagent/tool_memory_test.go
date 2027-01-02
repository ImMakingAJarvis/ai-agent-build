package superagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMemoryToolPlugin(t *testing.T) {
	tool := memoryTool{}

	t.Run("result", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{{"title": "t", "text": "body", "score": 0.5, "path": "p"}},
			})
		}))
		defer srv.Close()
		env := ToolEnv{Values: map[string]any{"memory_url": srv.URL}, HTTP: srv.Client()}
		obs, err := tool.Execute(context.Background(), env, map[string]any{"query": "x"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !strings.Contains(obs, "1. t (score 0.50, p)") {
			t.Fatalf("observation = %q", obs)
		}
	})

	t.Run("empty results", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}))
		defer srv.Close()
		env := ToolEnv{Values: map[string]any{"memory_url": srv.URL}, HTTP: srv.Client()}
		obs, err := tool.Execute(context.Background(), env, map[string]any{"query": "x"})
		if err != nil || obs != "(no results)" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
	})

	t.Run("disabled", func(t *testing.T) {
		requests := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests++
		}))
		defer srv.Close()
		env := ToolEnv{Values: map[string]any{"memory_url": ""}, HTTP: srv.Client()}
		obs, err := tool.Execute(context.Background(), env, map[string]any{"query": "x"})
		if err != nil || obs != "memory search is disabled" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		if requests != 0 {
			t.Fatalf("disabled tool made %d requests", requests)
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := srv.URL
		srv.Close()
		env := ToolEnv{Values: map[string]any{"memory_url": url}}
		obs, err := tool.Execute(context.Background(), env, map[string]any{"query": "x"})
		if err != nil || !strings.HasPrefix(obs, "memory service unreachable") {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
	})

	t.Run("clamps k", func(t *testing.T) {
		var gotK int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				K int `json:"k"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
			}
			gotK = body.K
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}))
		defer srv.Close()
		env := ToolEnv{Values: map[string]any{"memory_url": srv.URL}, HTTP: srv.Client()}
		obs, err := tool.Execute(context.Background(), env, map[string]any{"query": "x", "k": 99})
		if err != nil || obs != "(no results)" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		if gotK != 5 {
			t.Fatalf("server received k=%d, want 5", gotK)
		}
	})

	t.Run("enabled on the toolset", func(t *testing.T) {
		tl := testTools(t, t.TempDir())
		tl.EnableMemory("")
		obs, err := tl.Run(context.Background(), act("memory_search", map[string]any{"query": "x"}))
		if err != nil || obs != "memory search is disabled" {
			t.Fatalf("Run = %q, %v", obs, err)
		}
		if p := New(nil, tl).executorPrompt("g", Plan{}, nil); !strings.Contains(p, "- memory_search: ") {
			t.Fatalf("the prompt does not offer memory_search:\n%s", p)
		}
	})

	t.Run("manifest", func(t *testing.T) {
		manifest := tool.Manifest()
		if err := ValidateToolManifest(manifest); err != nil {
			t.Fatalf("ValidateToolManifest: %v", err)
		}
		if !manifest.DefaultEnabled || manifest.Write {
			t.Fatalf("manifest switches: default enabled=%v write=%v", manifest.DefaultEnabled, manifest.Write)
		}
	})
}
