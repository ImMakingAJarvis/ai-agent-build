package fixmem

import (
	"strings"
	"testing"
	"time"
)

func TestHintsEmpty(t *testing.T) {
	if got := Hints(nil); got != "" {
		t.Errorf("Hints(nil) = %q, want empty string", got)
	}
	if got := Hints([]Record{}); got != "" {
		t.Errorf("Hints([]) = %q, want empty string", got)
	}
}

func TestHintsOneRecord(t *testing.T) {
	rec := Record{
		Symptom:    "build fails with undefined symbol",
		Fix:        "re-run go mod tidy",
		Confidence: 0.75,
	}
	got := Hints([]Record{rec})
	wantHeader := "Hints from past fixes (they are hints, not truth - verify each before relying on it):\n"
	if !strings.HasPrefix(got, wantHeader) {
		t.Errorf("Hints does not start with the header line:\n%s", got)
	}
	for _, want := range []string{
		"- build fails with undefined symbol\n",
		"  worked: re-run go mod tidy\n",
		"  confidence: 0.75\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Hints missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "did not work") {
		t.Errorf("record has no attempts, hints should not mention failures:\n%s", got)
	}
}

func TestHintsNoFixYet(t *testing.T) {
	now := time.Now()
	rec := Record{
		Symptom: "queue stalls",
		Attempts: []Attempt{
			{Fix: "attempt one", At: now},
			{Fix: "attempt two", At: now},
			{Fix: "attempt three", At: now},
			{Fix: "attempt four", At: now},
		},
		Confidence: 0.3,
	}
	got := Hints([]Record{rec})
	if !strings.Contains(got, "  worked: (none yet)\n") {
		t.Errorf("empty Fix should give '(none yet)':\n%s", got)
	}
	if !strings.Contains(got, "  did not work:\n") {
		t.Errorf("missing 'did not work:' line:\n%s", got)
	}
	// Only the last three attempts are listed.
	for _, want := range []string{"  - attempt two\n", "  - attempt three\n", "  - attempt four\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("Hints missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "attempt one") {
		t.Errorf("oldest attempt should be dropped, capped at three:\n%s", got)
	}
	if !strings.Contains(got, "  confidence: 0.30\n") {
		t.Errorf("confidence should have two decimals:\n%s", got)
	}
}

func TestSymptomOf(t *testing.T) {
	instructions := "Fix the build.\n" +
		"The reviewer requested changes:\n" +
		"The test harness never waits for\n" +
		"the child process, so tests race.\n" +
		"Make these changes:\n" +
		"- add a wait\n"
	got := SymptomOf(instructions)
	want := "The test harness never waits for\nthe child process, so tests race."
	if got != want {
		t.Errorf("SymptomOf = %q, want %q", got, want)
	}
	if got := SymptomOf("no section here at all"); got != "" {
		t.Errorf("SymptomOf without the section = %q, want empty string", got)
	}
}