package agentjob

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestSetModelSuspendedRoundTrip (card M6.2b): set on marks the model
// suspended and writes the marker; set off clears it.
func TestSetModelSuspendedRoundTrip(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	if s.ModelSuspended("qwen3.8-27b") {
		t.Fatal("no model is suspended before SetModelSuspended(true)")
	}
	if err := s.SetModelSuspended("qwen3.8-27b", true); err != nil {
		t.Fatalf("set on: %v", err)
	}
	if !s.ModelSuspended("qwen3.8-27b") {
		t.Fatal("model must be suspended after set on")
	}
	// The marker is the RFC3339 UTC time it was set.
	b, err := os.ReadFile(filepath.Join(s.Dir(), "suspended-models", "qwen3.8-27b"))
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if got := string(b); got == "" {
		t.Fatal("marker content is empty; want the RFC3339 UTC time")
	}
	if err := s.SetModelSuspended("qwen3.8-27b", false); err != nil {
		t.Fatalf("set off: %v", err)
	}
	if s.ModelSuspended("qwen3.8-27b") {
		t.Fatal("model must not be suspended after set off")
	}
}

// TestModelSuspendedOffTwice (card M6.2b): clearing a marker that is
// already absent is not an error.
func TestModelSuspendedOffTwice(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	if err := s.SetModelSuspended("m", false); err != nil {
		t.Fatalf("set off on a missing marker: %v", err)
	}
	if err := s.SetModelSuspended("m", false); err != nil {
		t.Fatalf("set off twice: %v", err)
	}
}

// TestSuspendedModelsSorted (card M6.2b): the listing is sorted, and is
// never nil even when nothing is suspended.
func TestSuspendedModelsSorted(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	if got := s.SuspendedModels(); len(got) != 0 {
		t.Fatalf("SuspendedModels on an empty store = %v, want empty", got)
	}
	for _, m := range []string{"zeta", "alpha", "mid"} {
		if err := s.SetModelSuspended(m, true); err != nil {
			t.Fatalf("set on %s: %v", m, err)
		}
	}
	want := []string{"alpha", "mid", "zeta"}
	if got := s.SuspendedModels(); !reflect.DeepEqual(got, want) {
		t.Fatalf("SuspendedModels = %v, want %v", got, want)
	}
}

// TestModelSuspendedBadID (card M6.2b): a bad model id is refused by the
// setter and never reported suspended by the reader.
func TestModelSuspendedBadID(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	for _, bad := range []string{"../x", "", "a b"} {
		if err := s.SetModelSuspended(bad, true); err == nil {
			t.Fatalf("set on %q: expected an error, got nil", bad)
		}
		if s.ModelSuspended(bad) {
			t.Fatalf("ModelSuspended(%q) = true, want false", bad)
		}
	}
}

// TestModelSuspendedSurvivesNewStore (card M6.2b): the marker is on disk,
// so a second Store opened on the same directory still sees the model as
// suspended — a loopd restart does not forget it.
func TestModelSuspendedSurvivesNewStore(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	if err := s.SetModelSuspended("qwen3.8-27b", true); err != nil {
		t.Fatalf("set on: %v", err)
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	t.Cleanup(s2.Close)
	if !s2.ModelSuspended("qwen3.8-27b") {
		t.Fatal("a new Store on the same dir must still see the model suspended")
	}
	if got := s2.SuspendedModels(); !reflect.DeepEqual(got, []string{"qwen3.8-27b"}) {
		t.Fatalf("SuspendedModels on the new store = %v", got)
	}
}
