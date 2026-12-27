// catchup.go: where the missed-DM catch-up (internal/chat/catchup.go) keeps
// its cursor, and how wide it looks back.
//
// One cursor per user, because each bot in the hub has its own owner and
// its own DM channel: replaying the owner's cursor for a member's bot would
// skip or resurrect the wrong messages.
package main

import (
	"os"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
)

// catchUpStateDir is the directory holding the cursor files. The default is
// under ~/.local/share/jarvis, which docker-compose.yml bind-mounts into the
// chat container — a cursor on any other path would not survive a container
// recreate, and every redeploy would then look like a first run and drop the
// DMs sent while the bot was coming back.
//
// JARVIS_CHAT_CATCHUP_DIR overrides it (for tests, or to move the state).
func catchUpStateDir() string {
	if d := os.Getenv("JARVIS_CHAT_CATCHUP_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "jarvis")
}

// catchUpStateFile is the cursor path for one user's bot. An empty directory
// (no home resolvable and no override) disables catch-up rather than writing
// to a relative path in the container's working directory.
func catchUpStateFile(userID string) string {
	dir := catchUpStateDir()
	if dir == "" || userID == "" {
		return ""
	}
	return filepath.Join(dir, "chat-catchup-"+userID+".json")
}

// catchUpWindow is how old a caught-up DM may be and still be run. Older ones
// are counted and reported on Discord, never executed: a DM from yesterday
// must not fire a !build now. JARVIS_CHAT_CATCHUP_WINDOW overrides it
// (Go duration syntax); unparseable or unset means the package default.
func catchUpWindow() time.Duration {
	if v := os.Getenv("JARVIS_CHAT_CATCHUP_WINDOW"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return chat.DefaultCatchUpWindow
}
