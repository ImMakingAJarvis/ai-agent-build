package chat

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

func TestAuditHookSkipsOrdinaryChatMessage(t *testing.T) {
	d := newTestDiscord(t, t.TempDir(), &fakeTransport{})
	audits := 0
	d.cfg.AuditHook = func(inc Incoming) { audits++ }
	hooked := 0
	d.OnMessage(func(inc Incoming) {
		hooked++
		if inc.Content != "hello" {
			t.Errorf("message content = %q", inc.Content)
		}
	})
	d.onMessage(d.s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "21", ChannelID: testChannelID, Content: "hello",
		Author: &discordgo.User{ID: testOwnerID, Username: "test-owner"},
	}})
	if audits != 0 {
		t.Errorf("audit hook calls = %d, want 0 for a chat-bound message", audits)
	}
	if hooked != 1 {
		t.Errorf("message hook calls = %d, want 1", hooked)
	}
}

func TestAuditHookRunsBeforeWorkerReplyRouting(t *testing.T) {
	d := newTestDiscord(t, t.TempDir(), &fakeTransport{get: []byte(
		`{"id":"99","channel_id":"11","content":"worker answer","author":{"id":"9","username":"jarvis","bot":true}}`)})
	audits := 0
	d.cfg.AuditHook = func(inc Incoming) {
		audits++
		if inc.Content != "thanks" {
			t.Errorf("audit content = %q", inc.Content)
		}
	}
	d.OnMessage(func(inc Incoming) {
		t.Error("worker reply must not reach the chatbot message hook")
	})
	d.onMessage(d.s, &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "22", ChannelID: testChannelID, Content: "thanks",
		Author:           &discordgo.User{ID: testOwnerID, Username: "test-owner"},
		MessageReference: &discordgo.MessageReference{MessageID: "99"},
	}})
	if audits != 1 {
		t.Errorf("audit hook calls = %d, want 1", audits)
	}
}
