package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
)

// TestChatSendsIDSlot is the acceptance test for ELR-121 (m4-6c): the
// Discord bot's hermes agent is built with ChatSlot set from
// models.ChatSlotFromEnv() (cmd/jarvis-chat/main.go, hermes_runner.go), so
// its chat calls must send id_slot = CHAT_SLOT_ID.
func TestChatSendsIDSlot(t *testing.T) {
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

	t.Setenv("CHAT_SLOT_ID", "7")
	// The same construction main.go / hermes_runner.go do: hermes.New with
	// ChatSlot from models.ChatSlotFromEnv, a real models.Client.
	agent := hermes.New(hermes.Config{Model: "jarvis-brain", ChatSlot: models.ChatSlotFromEnv()})
	agent.SetOllamaClient(models.NewClientWithBase(srv.URL))
	if _, err := agent.Chat(context.Background(), "system", nil, "hi"); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if gotIDSlot != float64(7) {
		t.Errorf("id_slot = %v, want 7 (CHAT_SLOT_ID)", gotIDSlot)
	}
}

// TestHermesChatSlotFromEnv pins the wiring the card asks for: the slot
// the hermes agent sends is exactly what models.ChatSlotFromEnv() reads —
// CHAT_SLOT_ID, default 1.
func TestHermesChatSlotFromEnv(t *testing.T) {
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

	// The bot reads the slot at startup and builds the agent with it.
	newAgent := func() *hermes.Agent {
		agent := hermes.New(hermes.Config{Model: "m", ChatSlot: models.ChatSlotFromEnv()})
		agent.SetOllamaClient(models.NewClientWithBase(srv.URL))
		return agent
	}

	t.Setenv("CHAT_SLOT_ID", "9")
	if _, err := newAgent().Chat(context.Background(), "system", nil, "hi"); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if want := float64(models.ChatSlotFromEnv()); gotIDSlot != want {
		t.Errorf("id_slot = %v, want %v (models.ChatSlotFromEnv)", gotIDSlot, want)
	}

	// Without CHAT_SLOT_ID the pin falls back to the default chat slot 1.
	t.Setenv("CHAT_SLOT_ID", "")
	if _, err := newAgent().Chat(context.Background(), "system", nil, "hi"); err != nil {
		t.Fatalf("Chat (default slot): %v", err)
	}
	if gotIDSlot != float64(1) {
		t.Errorf("id_slot = %v, want 1 (default chat slot)", gotIDSlot)
	}
}
