package fixmem

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "fixmem.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

// TestOpenAndLoadMissing (card l2-2-store): a fresh path is an empty store,
// not an error — Open makes the parent directory, Load returns (nil, nil).
func TestOpenAndLoadMissing(t *testing.T) {
	s := openStore(t)
	if _, err := os.Stat(filepath.Dir(s.path)); err != nil {
		t.Fatalf("parent dir not created: %v", err)
	}
	recs, err := s.Load()
	if err != nil {
		t.Fatalf("Load on missing file: %v", err)
	}
	if recs != nil {
		t.Fatalf("Load on missing file: got %v, want nil", recs)
	}
}

// TestSaveLoadRoundtrip: what Save writes, Load reads back unchanged; the
// file ends up mode 0600 and no temp file is left behind.
func TestSaveLoadRoundtrip(t *testing.T) {
	s := openStore(t)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	recs := []Record{
		{Symptom: "build fails", Fix: "pin the toolchain", Successes: 2,
			Fails: 1, Confidence: 0.8, UpdatedAt: now,
			Attempts: []Attempt{{Fix: "bump deps", At: now}}},
		{Symptom: "flaky test", Confidence: 0.5, UpdatedAt: now},
	}
	if err := s.Save(recs); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, recs) {
		t.Fatalf("roundtrip mismatch:\n got %+v\nwant %+v", got, recs)
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	if _, err := os.Stat(s.path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
}

// TestNoteOutcomeUp: a fresh record starts at 0.5; a worked fix takes it to
// 0.6, sets Fix and counts a success.
func TestNoteOutcomeUp(t *testing.T) {
	s := openStore(t)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := s.NoteOutcome("build fails", "pin the toolchain", true, now); err != nil {
		t.Fatalf("NoteOutcome: %v", err)
	}
	recs, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Symptom != "build fails" || r.Fix != "pin the toolchain" {
		t.Fatalf("record = %+v", r)
	}
	if r.Successes != 1 || r.Fails != 0 {
		t.Fatalf("successes/fails = %d/%d, want 1/0", r.Successes, r.Fails)
	}
	if math.Abs(r.Confidence-0.6) > 1e-9 {
		t.Fatalf("confidence = %v, want 0.6", r.Confidence)
	}
	if !r.UpdatedAt.Equal(now) {
		t.Fatalf("UpdatedAt = %v, want %v", r.UpdatedAt, now)
	}
}

// TestNoteOutcomeDown: a fresh record's first failure takes 0.5 down to
// 0.4, keeps the attempt, and leaves Fix empty.
func TestNoteOutcomeDown(t *testing.T) {
	s := openStore(t)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := s.NoteOutcome("flaky test", "rerun the suite", false, now); err != nil {
		t.Fatalf("NoteOutcome: %v", err)
	}
	recs, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	r := recs[0]
	if math.Abs(r.Confidence-0.4) > 1e-9 {
		t.Fatalf("confidence = %v, want 0.4", r.Confidence)
	}
	if r.Fails != 1 || r.Successes != 0 {
		t.Fatalf("fails/successes = %d/%d, want 1/0", r.Fails, r.Successes)
	}
	if r.Fix != "" {
		t.Fatalf("Fix = %q, want empty on a failure", r.Fix)
	}
	if len(r.Attempts) != 1 || r.Attempts[0].Fix != "rerun the suite" || !r.Attempts[0].At.Equal(now) {
		t.Fatalf("attempts = %+v", r.Attempts)
	}
}

// TestNoteOutcomeCaps: confidence never leaves [0, 1] — 1.0 stays 1.0 on a
// success, 0.0 stays 0.0 on a failure.
func TestNoteOutcomeCaps(t *testing.T) {
	s := openStore(t)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if err := s.Save([]Record{
		{Symptom: "maxed", Confidence: 1.0},
		{Symptom: "bottomed", Confidence: 0.0},
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.NoteOutcome("maxed", "fix a", true, now); err != nil {
		t.Fatalf("NoteOutcome maxed: %v", err)
	}
	if err := s.NoteOutcome("bottomed", "fix b", false, now); err != nil {
		t.Fatalf("NoteOutcome bottomed: %v", err)
	}
	recs, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	bySymptom := map[string]Record{}
	for _, r := range recs {
		bySymptom[r.Symptom] = r
	}
	if c := bySymptom["maxed"].Confidence; c != 1.0 {
		t.Fatalf("maxed confidence = %v, want 1.0", c)
	}
	if c := bySymptom["bottomed"].Confidence; c != 0.0 {
		t.Fatalf("bottomed confidence = %v, want 0.0", c)
	}
}

// TestAttemptCap: six failures keep the last five attempts — the oldest is
// dropped — while Fails still counts all six.
func TestAttemptCap(t *testing.T) {
	s := openStore(t)
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 6; i++ {
		fix := string(rune('a'+i-1)) + " fix"
		if err := s.NoteOutcome("stubborn", fix, false, base.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatalf("NoteOutcome %d: %v", i, err)
		}
	}
	recs, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Fails != 6 {
		t.Fatalf("Fails = %d, want 6", r.Fails)
	}
	if len(r.Attempts) != 5 {
		t.Fatalf("kept %d attempts, want 5", len(r.Attempts))
	}
	want := []string{"b fix", "c fix", "d fix", "e fix", "f fix"}
	for i, w := range want {
		if r.Attempts[i].Fix != w {
			t.Fatalf("attempt %d = %q, want %q (oldest dropped)", i, r.Attempts[i].Fix, w)
		}
	}
}