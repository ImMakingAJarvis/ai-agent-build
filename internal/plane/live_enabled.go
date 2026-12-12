package plane

import (
	"os"
	"strings"
)

// LiveTestEnv is the environment variable that opts a test run into the
// live-board tests — the ones that create a scratch project on the real
// Plane workspace and delete it again.
const LiveTestEnv = "JARVIS_PLANE_LIVE"

// LiveEnabled reports whether the live-board tests may touch the real
// Plane board.
//
// They used to run on every `go test ./...`. The only skip condition was
// missing credentials, and FromEnv falls back to ~/.config/jarvis/agent.env
// — which carries them on this machine. So every round that ran the test
// gate created a scratch project on Plane, and any round killed before its
// t.Cleanup ran (a `go test` timeout, a job that ended mid-test) left that
// project behind. That is how ~70 p3_test_/p4_live_/p6b_test_ projects
// accumulated in the jarvis workspace (job chat-1796941674-cff3,
// 2026-12-12); cmd/plane-sweep removes them.
//
// The live tests stay — they are the acceptance path for the Plane client
// and the bridge — but they are opt-in now:
//
//	JARVIS_PLANE_LIVE=1 go test ./internal/plane/ ./internal/bridge/ \
//	    ./internal/planlabels/ ./cmd/jarvis-board/
//
// Only an affirmative value turns them on; anything else (including a
// stray "0") keeps the board untouched.
func LiveEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(LiveTestEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}