package agentjob

import (
	"errors"
	"strings"
	"testing"
)

func TestAskAnswerReachesOnlyTheAskingJob(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"asker", "other"} {
		ingest(t, s, Spec{ID: id})
		if err := s.SetStatus(id, State{Status: Running, RanWith: "local"}); err != nil {
			t.Fatal(err)
		}
	}
	q, err := s.Ask("asker", "Which camera?", "looked at both")
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsOpen(q) {
		t.Fatal("question should be open")
	}
	if _, err := s.AnswerQuestion(q.ID, "the porch one", "discord"); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("asker")
	if err != nil || j.Status != Ready {
		t.Fatalf("asker: %q %v, want ready", j.Status, err)
	}
	if got := s.answersBlock("asker"); !strings.Contains(got, "the porch one") {
		t.Fatalf("answer missing from the asker's prompt: %q", got)
	}
	if got := s.answersBlock("other"); got != "" {
		t.Fatalf("another job saw the answer: %q", got)
	}
	if o, _ := s.Get("other"); o.Status != Running {
		t.Fatalf("other job touched: %q", o.Status)
	}
	if _, err := s.AnswerQuestion(q.ID, "again", "dashboard"); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("second answer: %v", err)
	}
}
