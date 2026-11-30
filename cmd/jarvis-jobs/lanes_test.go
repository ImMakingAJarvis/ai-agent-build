package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func laneStore(t *testing.T) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(up.Close)
	t.Setenv("JARVIS_BRAIN_URL", up.URL)
	t.Setenv("JARVIS_IGPU_URL", up.URL)
	t.Setenv("JARVIS_GAME_HOLD_FILE", filepath.Join(t.TempDir(), "game-hold"))
	t.Setenv("JARVIS_BRAIN_HOLD_FILE", filepath.Join(t.TempDir(), "brain-hold"))
	t.Setenv("JARVIS_CONF", t.TempDir())
	return s
}

func nextID(t *testing.T, s *agentjob.Store, lane string) string {
	t.Helper()
	j, err := nextRunnableLane(s, lane)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil {
		return ""
	}
	return j.ID
}

// Each lane sees only its own drivers; the default lane sees everything
// in queue order, as one agent-run always did.
func TestNextLaneFiltersByDriver(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "son", "sonnet", 30)
	seedWithDriver(t, s, "loc", "local", 20)
	seedWithDriver(t, s, "op", "opus", 10)
	seedWithDriver(t, s, "ig", "igpu", 5)

	if got := nextID(t, s, ""); got != "son" {
		t.Fatalf("default lane: got %q, want son (top of the queue)", got)
	}
	if got := nextID(t, s, laneLocal); got != "loc" {
		t.Fatalf("local lane: got %q, want loc", got)
	}
	if got := nextID(t, s, laneCloud); got != "son" {
		t.Fatalf("cloud lane: got %q, want son", got)
	}
	// With the local job claimed, the local lane falls through to igpu and
	// never offers a cloud job.
	if _, err := s.Claim("loc", "r", "local"); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneLocal); got != "ig" {
		t.Fatalf("local lane after claim: got %q, want ig", got)
	}
}

// A needs-brain cloud job waits while a local round runs; a plain cloud
// job does not.
func TestCloudLaneHoldsNeedsBrainWhileLocalRuns(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "bench", "sonnet", 30)
	seedWithDriver(t, s, "code", "sonnet", 20)
	seedWithDriver(t, s, "loc", "local", 10)
	if err := s.AddTag("bench", agentjob.TagNeedsBrain); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("loc", agentjob.State{Status: agentjob.Running, RanWith: "local", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneCloud); got != "code" {
		t.Fatalf("local round running: got %q, want code (bench stays ready)", got)
	}
	if _, held, _ := takeBrainHold(s, "bench", laneCloud); held != "loc" {
		t.Fatalf("takeBrainHold with a local round running: held %q, want loc", held)
	}
	if b, err := os.ReadFile(brainHoldFile()); err == nil {
		t.Fatalf("a refused hold must leave no marker, found %q", b)
	}
	if err := s.SetStatus("loc", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneCloud); got != "bench" {
		t.Fatalf("brain free: got %q, want bench", got)
	}
}

// While a needs-brain cloud round holds the brain, the local lane skips
// driver-local jobs (igpu still runs); a stale marker holds nothing.
func TestLocalLaneYieldsToBrainHold(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "bench", "sonnet", 30)
	seedWithDriver(t, s, "loc", "local", 20)
	seedWithDriver(t, s, "ig", "igpu", 10)
	if err := s.AddTag("bench", agentjob.TagNeedsBrain); err != nil {
		t.Fatal(err)
	}
	release, held, err := takeBrainHold(s, "bench", laneCloud)
	if err != nil || held != "" {
		t.Fatalf("takeBrainHold: held %q err %v", held, err)
	}
	// The marker counts only while its job runs.
	if got := nextID(t, s, laneLocal); got != "loc" {
		t.Fatalf("hold of a job that is not running: got %q, want loc", got)
	}
	if err := s.SetStatus("bench", agentjob.State{Status: agentjob.Running, RanWith: "sonnet", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneLocal); got != "ig" {
		t.Fatalf("brain held: got %q, want ig (loc stays ready)", got)
	}
	release()
	if got := nextID(t, s, laneLocal); got != "loc" {
		t.Fatalf("released: got %q, want loc", got)
	}
}

// The cloud lane polls its own signal files; agent-run's stay put.
func TestLaneSignalDir(t *testing.T) {
	conf := t.TempDir()
	t.Setenv("JARVIS_CONF", conf)
	if got := laneSignalDir(""); got != conf {
		t.Fatalf("default lane: %q", got)
	}
	if got := laneSignalDir(laneLocal); got != conf {
		t.Fatalf("local lane: %q", got)
	}
	if got := laneSignalDir(laneCloud); got != filepath.Join(conf, "lanes", "cloud") {
		t.Fatalf("cloud lane: %q", got)
	}
}
