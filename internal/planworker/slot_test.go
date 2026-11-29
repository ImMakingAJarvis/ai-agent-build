package planworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
)

// TestPlanworkerChatSendsIDSlot is the acceptance test for ELR-120:
// ClientEngine.Chat, the adapter every local-engine planning call goes
// through, must pin the request to the chat slot named by CHAT_SLOT_ID.
func TestPlanworkerChatSendsIDSlot(t *testing.T) {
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

	t.Setenv("CHAT_SLOT_ID", "5")
	e := NewClientEngine(srv.URL)
	if _, err := e.Chat(context.Background(), "m",
		[]models.ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if gotIDSlot != float64(5) {
		t.Errorf("id_slot = %v, want 5 (CHAT_SLOT_ID)", gotIDSlot)
	}

	// Without CHAT_SLOT_ID the pin falls back to the default chat slot 1.
	t.Setenv("CHAT_SLOT_ID", "")
	if _, err := e.Chat(context.Background(), "m",
		[]models.ChatMessage{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatalf("Chat (default slot): %v", err)
	}
	if gotIDSlot != float64(1) {
		t.Errorf("id_slot = %v, want 1 (default chat slot)", gotIDSlot)
	}
}
