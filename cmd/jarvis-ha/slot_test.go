package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ha"
)

// TestHAChatSendsIDSlot is the acceptance test for ELR-121 (m4-6c).
// cmd/jarvis-ha sends no chat: it reaches the engine only to read which
// model is loaded (ha.LoadedModel -> GET /v1/models, fallback GET
// /api/ps). This guard test pins down that fact — the poll makes no
// /v1/chat/completions request, so there is no id_slot to send. The card
// assumed a chat path; if one is ever added, it must pin with
// id_slot = models.ChatSlotFromEnv() (as in m4-6b) and this test must
// assert the pin.
func TestHAChatSendsIDSlot(t *testing.T) {
	var (
		mu         sync.Mutex
		chatHits   int
		otherPaths []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if r.URL.Path == "/v1/chat/completions" {
			chatHits++
		} else {
			otherPaths = append(otherPaths, r.URL.Path)
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"models":[{"name":"jarvis-brain"}]}`)
		case "/api/ps":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	model, err := ha.LoadedModel(srv.URL)
	if err != nil {
		t.Fatalf("LoadedModel: %v", err)
	}
	if model != "jarvis-brain" {
		t.Errorf("loaded model = %q, want %q", model, "jarvis-brain")
	}
	mu.Lock()
	defer mu.Unlock()
	if chatHits != 0 {
		t.Errorf("jarvis-ha sent %d /v1/chat/completions request(s), want 0 (no chat, so no id_slot)", chatHits)
	}
	if len(otherPaths) == 0 {
		t.Error("expected at least one engine poll")
	}
}
