package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
)

// TestWorkerPlanChatIsUncapped: the worker's planning path — the engine
// newPlanHandler builds per registry endpoint — must send a long-form
// completion: no max_tokens cap (a PLAN.md is not a chat reply) and no
// llama.cpp slot pin (the brain is Strata, which serves its own scheduler).
func TestWorkerPlanChatIsUncapped(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"planned"}}]}`)
	}))
	defer srv.Close()

	t.Setenv("CHAT_SLOT_ID", "3")
	// The same engine newPlanHandler builds for a :11434 endpoint
	// (mapEngineEndpoint -> ENGINE_URL/OLLAMA_URL, then
	// planworker.NewClientEngine).
	e := planworker.NewClientEngine(srv.URL)
	out, err := e.Chat(context.Background(), "jarvis-brain",
		[]models.ChatMessage{{Role: "user", Content: "plan it"}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if out != "planned" {
		t.Errorf("reply = %q, want %q", out, "planned")
	}
	if _, ok := body["max_tokens"]; ok {
		t.Errorf("max_tokens = %v, want none (a plan is not capped)", body["max_tokens"])
	}
	if _, ok := body["id_slot"]; ok {
		t.Errorf("id_slot = %v, want none", body["id_slot"])
	}
}
