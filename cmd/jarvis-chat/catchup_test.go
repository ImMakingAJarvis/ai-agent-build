package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
)

// TestCatchUpStateFileIsPerUser: each bot in the hub has its own owner and
// its own DM channel, so each gets its own cursor.
func TestCatchUpStateFileIsPerUser(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_CHAT_CATCHUP_DIR", dir)

	a := catchUpStateFile("111")
	b := catchUpStateFile("222")
	if a == b {
		t.Fatalf("two users share the cursor %q", a)
	}
	if want := filepath.Join(dir, "chat-catchup-111.json"); a != want {
		t.Fatalf("cursor = %q, want %q", a, want)
	}
	if got := catchUpStateFile(""); got != "" {
		t.Fatalf("an empty user id gave %q, want no cursor (catch-up off)", got)
	}
}

// TestCatchUpWindow: the env var overrides the six-hour default, and a value
// that cannot be parsed leaves the default in place.
func TestCatchUpWindow(t *testing.T) {
	os.Unsetenv("JARVIS_CHAT_CATCHUP_WINDOW")
	if got := catchUpWindow(); got != chat.DefaultCatchUpWindow {
		t.Fatalf("default window = %v, want %v", got, chat.DefaultCatchUpWindow)
	}
	t.Setenv("JARVIS_CHAT_CATCHUP_WINDOW", "90m")
	if got := catchUpWindow(); got != 90*time.Minute {
		t.Fatalf("window = %v, want 90m", got)
	}
	t.Setenv("JARVIS_CHAT_CATCHUP_WINDOW", "nonsense")
	if got := catchUpWindow(); got != chat.DefaultCatchUpWindow {
		t.Fatalf("unparseable window = %v, want the default", got)
	}
}