package agentjob

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const testRepo = "ImMakingAJarvis/ai-agent-build"

func askRunning(t *testing.T, s *Store, id, text string, prs ...PRRef) Question {
	t.Helper()
	ingest(t, s, Spec{ID: id})
	if err := s.SetStatus(id, State{Status: Running, RanWith: "local"}); err != nil {
		t.Fatal(err)
	}
	q, err := s.Ask(id, text, "opened the PR", prs...)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func wantStatus(t *testing.T, s *Store, id, want string) {
	t.Helper()
	if j, err := s.Get(id); err != nil || j.Status != want {
		t.Fatalf("%s: %q %v, want %s", id, j.Status, err, want)
	}
}

func TestMergeSettlesTheQuestion(t *testing.T) {
	s := newStore(t)
	q := askRunning(t, s, "asker", "Please merge it?", PRRef{Repo: testRepo, Number: 972})
	other := askRunning(t, s, "other", "Which camera?")

	for _, miss := range []struct {
		repo string
		n    int
	}{{testRepo, 971}, {"someone/else", 972}} {
		if got, err := s.PRMerged(miss.repo, miss.n); err != nil || len(got) != 0 {
			t.Fatalf("%v settled %v %v", miss, got, err)
		}
	}
	wantStatus(t, s, "asker", Waiting)

	got, err := s.PRMerged(testRepo, 972)
	if err != nil || len(got) != 1 || got[0].ID != q.ID {
		t.Fatalf("settled %v %v", got, err)
	}
	wantStatus(t, s, "asker", Ready)
	wantStatus(t, s, "other", Waiting)
	if !s.IsOpen(other) {
		t.Fatal("the other job's question must stay open")
	}
	if b := s.answersBlock("asker"); !strings.Contains(b, "PR #972 merged") || strings.Contains(b, "Owner answered") {
		t.Fatalf("prompt: %q", b)
	}
	// The merge closed the reply trigger, and a redelivery does nothing.
	if _, err := s.AnswerQuestion(q.ID, "go", "discord"); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("reply after the merge: %v", err)
	}
	if got, err := s.PRMerged(testRepo, 972); err != nil || len(got) != 0 {
		t.Fatalf("redelivery settled %v %v", got, err)
	}
}

func TestReplyClosesTheMergeTrigger(t *testing.T) {
	s := newStore(t)
	q := askRunning(t, s, "asker", "Merge?", PRRef{Number: 5})
	if _, err := s.AnswerQuestion(q.ID, "go ahead without it", "discord"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PRMerged(testRepo, 5); err != nil || len(got) != 0 {
		t.Fatalf("merge after the reply settled %v %v", got, err)
	}
	if b := s.answersBlock("asker"); !strings.Contains(b, "go ahead without it") {
		t.Fatalf("prompt: %q", b)
	}
}

func TestEveryPRMustMerge(t *testing.T) {
	s := newStore(t)
	q := askRunning(t, s, "asker", "Merge both?", PRRef{Number: 5}, PRRef{Number: 6})
	if got, err := s.PRMerged(testRepo, 5); err != nil || len(got) != 0 {
		t.Fatalf("one of two settled %v %v", got, err)
	}
	wantStatus(t, s, "asker", Waiting)
	if q, _ = s.Question(q.ID); q.PRList() != "PR #6" {
		t.Fatalf("still waits for %q", q.PRList())
	}
	if got, err := s.PRMerged(testRepo, 6); err != nil || len(got) != 1 {
		t.Fatalf("settled %v %v", got, err)
	}
	wantStatus(t, s, "asker", Ready)
}

// A crash after the question was settled and before the wake must not leave
// the job parked: the redelivered event wakes it.
func TestMergeRedeliveryFinishesTheWake(t *testing.T) {
	s := newStore(t)
	q := askRunning(t, s, "asker", "Merge?", PRRef{Number: 5})
	if err := s.UpdateQuestion(q.ID, func(q *Question) error {
		q.PRs[0].Merged, q.Via, q.Answer, q.AnsweredAt = true, ViaMerge, "PR #5 merged.", q.AskedAt
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PRMerged(testRepo, 5); err != nil || len(got) != 1 {
		t.Fatalf("settled %v %v", got, err)
	}
	wantStatus(t, s, "asker", Ready)
}

func TestInferPRs(t *testing.T) {
	for text, want := range map[string][]PRRef{
		"PR #972 is still open and mergeable. Please review and merge it so I can install the fix from main and verify the next top-up tick?": {{Number: 972}},
		"Please merge PRs #5 and #6.":                              {{Number: 5}, {Number: 6}},
		"Merge https://github.com/" + testRepo + "/pull/7 (PR 7)?": {{Repo: testRepo, Number: 7}},
		"PR #920 is live. Hand this to Sonnet?":                    nil, // context, not a wait
		"Merge the two notes files?":                               nil,
	} {
		if got := InferPRs(text); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}
