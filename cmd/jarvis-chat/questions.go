// Jobs' questions: this daemon posts each one to the owner's DM, feeds a
// Discord reply back to the job that asked, and marks the message once the
// question is answered (here or on the dashboard) or dropped.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

const (
	questionPoll = 5 * time.Second
	questionMax  = 1500 // one Discord message, so a reply always finds the header
)

// messenger is the part of chat.Discord the question loop uses.
type messenger interface {
	Send(ctx context.Context, text string) (string, error)
	Edit(ctx context.Context, msgID, text string) error
}

func questionStore() (*agentjob.Store, error) { return agentjob.Open(agentjob.DataDir()) }

// answerFromDiscord is the reply handler: the answer goes to the asking
// job and nowhere else.
func answerFromDiscord(owner string) func(qid, text string) (string, string) {
	return func(qid, text string) (string, string) {
		st, err := questionStore()
		if err != nil {
			log.Printf("jarvis-chat: answer %s: %v", qid, err)
			return "⚠️", "I could not save that answer. Try again, or answer on the Waiting page."
		}
		q, err := st.Question(qid)
		if err == nil && users.Resolve(q.Owner) != users.Resolve(owner) {
			return "⚠️", "That question belongs to another user."
		}
		if _, err := st.AnswerQuestion(qid, text, "discord"); err != nil {
			if errors.Is(err, agentjob.ErrNotOpen) {
				return "⚠️", qid + " is not waiting for an answer any more; your reply was not sent to any job."
			}
			log.Printf("jarvis-chat: answer %s: %v", qid, err)
			return "⚠️", "I could not deliver that answer to " + q.Job + "."
		}
		return "✅", ""
	}
}

func questionText(q agentjob.Question, head string) string {
	text := q.Text
	if len(text) > questionMax {
		text = strings.ToValidUTF8(text[:questionMax], "") + "… (full text on the Waiting page)"
	}
	return fmt.Sprintf("%s — %s\n**%s** (`%s`)\n\n%s", head, map[bool]string{true: "a job is waiting for you", false: "no reply needed now"}[strings.HasPrefix(head, "🔴")], q.Title, q.Job, text)
}

// syncQuestions does one pass: post new questions, mark finished ones.
func syncQuestions(ctx context.Context, st *agentjob.Store, botFor func(owner string) messenger) {
	qs, err := st.Questions()
	if err != nil {
		log.Printf("jarvis-chat: questions: %v", err)
		return
	}
	for _, q := range qs {
		if q.Marked {
			continue
		}
		bot := botFor(q.Owner)
		if bot == nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		switch {
		case st.IsOpen(q):
			if q.MsgID == "" {
				page := strings.TrimRight(os.Getenv("DASHBOARD_URL"), "/") + "/waiting"
				how := "\n\n↩️ Use Discord's **Reply** on this message, or answer at " + page
				if list := q.PRList(); list != "" {
					how += "\n🔀 Or just merge " + list + ": the job then carries on by itself."
				}
				id, err := bot.Send(cctx, questionText(q, "🔴 **NEEDS-REPLY "+q.ID+"**")+how)
				if err != nil {
					log.Printf("jarvis-chat: ask %s: %v", q.ID, err)
					break
				}
				saveQuestion(st, q.ID, func(q *agentjob.Question) { q.MsgID = id })
			}
		default:
			head, tail := "⚪ **CLOSED "+q.ID+"**", ""
			if q.AnsweredAt != "" {
				head, tail = "✅ **ANSWERED "+q.ID+"**", "\n\n> "+q.Answer
				// The notes are how the chat learns of it afterwards.
				logConversation(q.Owner, "["+q.ID+" answered via "+q.Via+"] "+q.Answer,
					"(delivered to job "+q.Job+" only; it asked: "+q.Text+")")
			}
			if q.MsgID != "" {
				text := questionText(q, head) + tail
				if len(text) > 1900 {
					text = strings.ToValidUTF8(text[:1900], "") + "…"
				}
				if err := bot.Edit(cctx, q.MsgID, text); err != nil {
					log.Printf("jarvis-chat: mark %s: %v", q.ID, err)
				}
			}
			saveQuestion(st, q.ID, func(q *agentjob.Question) { q.Marked = true })
		}
		cancel()
	}
}

func saveQuestion(st *agentjob.Store, qid string, change func(*agentjob.Question)) {
	if err := st.UpdateQuestion(qid, func(q *agentjob.Question) error { change(q); return nil }); err != nil {
		log.Printf("jarvis-chat: question %s: %v", qid, err)
	}
}

// watchQuestions runs syncQuestions until ctx ends.
func watchQuestions(ctx context.Context, botFor func(owner string) messenger) {
	for {
		if st, err := questionStore(); err != nil {
			log.Printf("jarvis-chat: questions: %v", err)
		} else {
			syncQuestions(ctx, st, botFor)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(questionPoll):
		}
	}
}
