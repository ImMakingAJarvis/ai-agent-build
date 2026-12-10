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

// TestWorkerChatSendsIDSlot is the acceptance test for ELR-120: the
// worker's brain chat — its planning path, the planworker engine that
// newPlanHandler builds per registry endpoint — must send
// id_slot = CHAT_SLOT_ID.
func TestWorkerChatSendsIDSlot(t *testing.T) {
	var gotIDSlot any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotIDSlot = body["id_slot"]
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
	if gotIDSlot != float64(3) {
		t.Errorf("id_slot = %v, want 3 (CHAT_SLOT_ID)", gotIDSlot)
	}
}
