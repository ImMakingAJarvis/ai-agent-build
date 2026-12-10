package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/superagent"
)

// TestSuperagentChatSendsIDSlot is the acceptance test for ELR-121
// (m4-6c): superagent.OllamaModel.Chat must pin the request to the
// reserved chat slot named by CHAT_SLOT_ID (models.ChatSlotFromEnv).
func TestSuperagentChatSendsIDSlot(t *testing.T) {
	var gotIDSlot any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotIDSlot = body["id_slot"]
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()

	// The same model cmd/superagent/main.go builds (NewOllamaModel; the
	// pin lives in OllamaModel.Chat).
	m := superagent.NewOllamaModel(srv.URL, "jarvis-brain")
	t.Setenv("CHAT_SLOT_ID", "4")
	if _, err := m.Chat(context.Background(), []superagent.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if gotIDSlot != float64(4) {
		t.Errorf("id_slot = %v, want 4 (CHAT_SLOT_ID)", gotIDSlot)
	}

	// Without CHAT_SLOT_ID the pin falls back to the default chat slot 1.
	t.Setenv("CHAT_SLOT_ID", "")
	if _, err := m.Chat(context.Background(), []superagent.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("Chat (default slot): %v", err)
	}
	if gotIDSlot != float64(1) {
		t.Errorf("id_slot = %v, want 1 (default chat slot)", gotIDSlot)
	}
}
