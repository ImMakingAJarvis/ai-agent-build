package plane

import (
	"os"
	"testing"
)

// TestLiveEnabled: the live-board tests must stay OFF unless the run
// explicitly opts in. A default `go test ./...` on this machine finds
// PLANE_URL/PLANE_API_KEY in ~/.config/jarvis/agent.env, so without this
// gate every test run created a scratch project on the real board.
func TestLiveEnabled(t *testing.T) {
	t.Setenv(LiveTestEnv, "")
	if LiveEnabled() {
		t.Errorf("LiveEnabled() with %s unset/empty = true, want false", LiveTestEnv)
	}
	os.Unsetenv(LiveTestEnv)
	if LiveEnabled() {
		t.Errorf("LiveEnabled() with %s unset = true, want false", LiveTestEnv)
	}

	for _, v := range []string{"1", "true", "TRUE", "True", "yes", "on", " 1 "} {
		t.Setenv(LiveTestEnv, v)
		if !LiveEnabled() {
			t.Errorf("LiveEnabled() with %s=%q = false, want true", LiveTestEnv, v)
		}
	}

	// A stray non-affirmative value must not turn the board on.
	for _, v := range []string{"0", "false", "no", "off", "maybe", "enabled", "-"} {
		t.Setenv(LiveTestEnv, v)
		if LiveEnabled() {
			t.Errorf("LiveEnabled() with %s=%q = true, want false", LiveTestEnv, v)
		}
	}
}

// TestLiveTestEnvName pins the variable name: it is documented in
// specs/board-cli.md and used by hand to run the live tests.
func TestLiveTestEnvName(t *testing.T) {
	if LiveTestEnv != "JARVIS_PLANE_LIVE" {
		t.Errorf("LiveTestEnv = %q, want JARVIS_PLANE_LIVE", LiveTestEnv)
	}
}