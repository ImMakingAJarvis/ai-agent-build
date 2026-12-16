package agentjob

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func brainStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("JARVIS_BRAIN_HOLD_FILE", filepath.Join(t.TempDir(), "brain-hold"))
	return newStore(t)
}

// A reservation (holder still ready) expires after BrainReserveTTL; a
// holder that is running holds regardless of age; a finished one never.
func TestBrainHolderReservationExpires(t *testing.T) {
	s := brainStore(t)
	ingest(t, s, Spec{ID: "b", Driver: "sonnet"})
	if _, busy, err := s.TakeBrainHold("b"); err != nil || busy != "" {
		t.Fatalf("take: busy %q err %v", busy, err)
	}
	now := time.Now()
	if h := s.BrainHolder(now); h != "b" {
		t.Fatalf("fresh reservation: %q", h)
	}
	if h := s.BrainHolder(now.Add(BrainReserveTTL + time.Second)); h != "" {
		t.Fatalf("stale reservation still holds: %q", h)
	}
	if err := s.SetStatus("b", State{Status: Running, RanWith: "sonnet", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if h := s.BrainHolder(now.Add(time.Hour)); h != "b" {
		t.Fatalf("running holder: %q", h)
	}
	if err := s.SetStatus("b", State{Status: Done}); err != nil {
		t.Fatal(err)
	}
	if h := s.BrainHolder(now); h != "" {
		t.Fatalf("finished holder still holds: %q", h)
	}
}

// Off-brain drivers are ignored; a loop job counts only while it ticks.
func TestBrainJobRunningKinds(t *testing.T) {
	s := brainStore(t)
	for id, ran := range map[string]string{"son": "sonnet", "ig": "igpu", "ph": "photo"} {
		ingest(t, s, Spec{ID: id})
		if err := s.SetStatus(id, State{Status: Running, RanWith: ran}); err != nil {
			t.Fatal(err)
		}
	}
	if b := s.BrainJobRunning(""); b != "" {
		t.Fatalf("off-brain rounds counted: %q", b)
	}
	ingest(t, s, Spec{ID: "lp"})
	if err := s.SetStatus("lp", State{Status: Claimed, RanWith: "loop"}); err != nil {
		t.Fatal(err)
	}
	if b := s.BrainJobRunning(""); b != "" {
		t.Fatalf("idle loop claim counted: %q", b)
	}
	if err := s.SetStatus("lp", State{Status: Running, RanWith: "loop"}); err != nil {
		t.Fatal(err)
	}
	if b := s.BrainJobRunning(""); b != "lp" {
		t.Fatalf("ticking loop job: %q", b)
	}
}

// A second needs-brain job cannot take over a live hold.
func TestTakeBrainHoldRespectsOtherHolder(t *testing.T) {
	s := brainStore(t)
	ingest(t, s, Spec{ID: "a"})
	ingest(t, s, Spec{ID: "b"})
	if _, busy, _ := s.TakeBrainHold("a"); busy != "" {
		t.Fatalf("a: %q", busy)
	}
	if _, busy, _ := s.TakeBrainHold("b"); busy != "a" {
		t.Fatalf("b took a's reservation: busy %q", busy)
	}
}
