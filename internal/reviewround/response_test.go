package reviewround

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestResponse(t *testing.T) {
	dir := t.TempDir()
	r := Response{PR: 42, Round: 2, HeadSHA: "abc123"}

	if err := r.Add(Answer{Finding: " F1 ", Outcome: " fixed ", Text: " fixed text "}); err != nil {
		t.Fatalf("Add(F1): %v", err)
	}
	if err := r.Add(Answer{Finding: "F2", Outcome: "rejected", Text: "rejected text"}); err != nil {
		t.Fatalf("Add(F2): %v", err)
	}
	if len(r.Answers) != 2 {
		t.Fatalf("answers = %d, want 2", len(r.Answers))
	}
	if r.Answers[0].Finding != "F1" || r.Answers[0].Outcome != "fixed" || r.Answers[0].Text != "fixed text" {
		t.Errorf("first answer was not normalized: %+v", r.Answers[0])
	}
	if r.Answers[0].At == "" {
		t.Error("first answer has no timestamp")
	} else if _, err := time.Parse(time.RFC3339, r.Answers[0].At); err != nil {
		t.Errorf("timestamp %q is not RFC3339: %v", r.Answers[0].At, err)
	}

	if err := WriteResponse(dir, r); err != nil {
		t.Fatalf("WriteResponse: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "response.json"))
	if err != nil {
		t.Fatalf("stat response.json: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Errorf("response.json mode = %o, want 0644", got)
	}

	got, err := ReadResponse(dir)
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}
	if !reflect.DeepEqual(got, r) {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", got, r)
	}
	if unanswered := got.Unanswered([]string{"F1", "F2", "F3"}); !reflect.DeepEqual(unanswered, []string{"F3"}) {
		t.Errorf("Unanswered = %v, want [F3]", unanswered)
	}

	if err := r.Add(Answer{Finding: "F1", Outcome: "fixed", Text: "replacement"}); err != nil {
		t.Fatalf("Add replacement: %v", err)
	}
	if len(r.Answers) != 2 {
		t.Errorf("answers after replacement = %d, want 2", len(r.Answers))
	}
	if r.Answers[0].Text != "replacement" {
		t.Errorf("replacement text = %q, want replacement", r.Answers[0].Text)
	}

	if err := r.Add(Answer{Finding: "F3", Outcome: "maybe", Text: "not valid"}); err == nil || err.Error() != `reviewround: outcome must be fixed or rejected, got "maybe"` {
		t.Errorf("invalid outcome error = %v", err)
	}
	if err := r.Add(Answer{Finding: " ", Outcome: "fixed"}); err == nil || err.Error() != "reviewround: finding is empty" {
		t.Errorf("empty finding error = %v", err)
	}

	if _, err := ReadResponse(t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadResponse missing file error = %v, want os.ErrNotExist", err)
	}
}
