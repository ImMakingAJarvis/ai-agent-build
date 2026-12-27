package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func driverOf(t *testing.T, s *agentjob.Store, id string) string {
	t.Helper()
	var b bytes.Buffer
	if err := cmdDriver(s, &b, []string{id}); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(b.String())
}

func TestFixNowQueuesFirstAndSignals(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "other", "local", 500)
	if err := cmdFixNow(s, []string{"-id", "fx", "-title", "unstick"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("JARVIS_CONF"), "restart-signal"))
	if err != nil || string(b) != agentjob.FixNowSignal {
		t.Fatalf("signal = %q, %v", b, err)
	}
	if got := nextID(t, s, laneLocal); got != "fx" {
		t.Fatalf("next = %q, want fx", got)
	}
	if got := driverOf(t, s, "fx"); got != "local\tspec\tlocal" {
		t.Errorf("driver = %q, want the brain while it is up", got)
	}
}

// With the brain down or held, a !fixnow goes to the iGPU model; an ordinary
// brain job still waits.
func TestFixNowTakesTheIGPUWhenTheBrainIsOut(t *testing.T) {
	for name, block := range map[string]func(t *testing.T){
		"down": func(t *testing.T) { t.Setenv("JARVIS_BRAIN_URL", "http://127.0.0.1:1") },
		"game": func(t *testing.T) {
			if err := os.WriteFile(os.Getenv("JARVIS_GAME_HOLD_FILE"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := laneStore(t)
			block(t)
			seedWithDriver(t, s, "other", "local", 500)
			if got := nextID(t, s, laneLocal); got != "" {
				t.Fatalf("ordinary job offered while the brain is out: %q", got)
			}
			if err := cmdFixNow(s, []string{"-id", "fx", "-title", "unstick"}); err != nil {
				t.Fatal(err)
			}
			if got := nextID(t, s, laneLocal); got != "fx" {
				t.Fatalf("next = %q, want fx", got)
			}
			if got := driverOf(t, s, "fx"); got != "igpu\tengine-down\tlocal" {
				t.Errorf("driver = %q, want the iGPU", got)
			}
		})
	}
}
