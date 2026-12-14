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

// TestPlanworkerChatIsUncappedAndUnpinned: ClientEngine.Chat, the adapter
// every local-engine planning call goes through, must send a long-form
// completion — no max_tokens cap (ChatSlot's 1024 would truncate a PLAN.md)
// and no llama.cpp slot pin (the brain is Strata, which ignores id_slot).
func TestPlanworkerChatIsUncappedAndUnpinned(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"# plan"}}]}`)
	}))
	defer srv.Close()

	t.Setenv("CHAT_SLOT_ID", "5")
	e := NewClientEngine(srv.URL)
	got, err := e.Chat(context.Background(), "m",
		[]models.ChatMessage{{Role: "user", Content: "plan this"}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got != "# plan" {
		t.Errorf("Chat = %q, want the reply text", got)
	}
	if _, ok := body["max_tokens"]; ok {
		t.Errorf("max_tokens = %v, want none (a plan is not capped at the chat-reply size)", body["max_tokens"])
	}
	if _, ok := body["id_slot"]; ok {
		t.Errorf("id_slot = %v, want none (Strata serves its own scheduler)", body["id_slot"])
	}
	if _, ok := body["chat_template_kwargs"]; ok {
		t.Errorf("chat_template_kwargs = %v, want none (the planner thinks at its own effort)", body["chat_template_kwargs"])
	}
}

// TestPlanworkerChatRejectsEmptyContent: a model that spends the whole
// completion on reasoning answers with ""; that is a failed plan step, not
// an empty plan.
func TestPlanworkerChatRejectsEmptyContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"","reasoning_content":"thinking"}}]}`)
	}))
	defer srv.Close()

	e := NewClientEngine(srv.URL)
	if _, err := e.Chat(context.Background(), "m",
		[]models.ChatMessage{{Role: "user", Content: "plan this"}}); err == nil {
		t.Fatal("Chat with an empty reply succeeded, want an error")
	}
}