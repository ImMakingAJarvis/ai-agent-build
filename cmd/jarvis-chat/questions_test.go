package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
)

type fakeMessenger struct{ sent, edited []string }

func (f *fakeMessenger) Send(_ context.Context, text string) (string, error) {
	f.sent = append(f.sent, text)
	return "m1", nil
}

func (f *fakeMessenger) Edit(_ context.Context, _, text string) error {
	f.edited = append(f.edited, text)
	return nil
}

func TestQuestionIsPostedOnceAndMarkedAnswered(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	st, err := questionStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{ID: "j1", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("j1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	q, err := st.Ask("j1", "Which one?", "")
	if err != nil {
		t.Fatal(err)
	}
	bot := &fakeMessenger{}
	botFor := func(string) messenger { return bot }
	syncQuestions(context.Background(), st, botFor)
	syncQuestions(context.Background(), st, botFor)
	if len(bot.sent) != 1 || chat.QuestionID(bot.sent[0]) != q.ID {
		t.Fatalf("want one message carrying %s, got %q", q.ID, bot.sent)
	}
	if react, note := answerFromDiscord("")(q.ID, "the left one"); react != "✅" {
		t.Fatalf("answer: %s %s", react, note)
	}
	syncQuestions(context.Background(), st, botFor)
	syncQuestions(context.Background(), st, botFor)
	if len(bot.edited) != 1 || strings.Contains(bot.edited[0], "NEEDS-REPLY") || chat.QuestionID(bot.edited[0]) != q.ID {
		t.Fatalf("want one edit that drops the search term, got %q", bot.edited)
	}
}
