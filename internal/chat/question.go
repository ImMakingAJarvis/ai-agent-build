package chat

import (
	"context"
	"regexp"

	"github.com/bwmarrin/discordgo"
)

// A job's question is one bot message with this header. NEEDS-REPLY is the
// search term for everything still waiting; an answered or closed one
// drops it but keeps the id, so a late reply is still recognised.
var questionHeader = regexp.MustCompile(`^(?:🔴|✅|⚪) \*\*(?:NEEDS-REPLY|ANSWERED|CLOSED) (q-[0-9a-f]{8})\*\*`)

// QuestionID returns the question a message carries, or "".
func QuestionID(content string) string {
	if m := questionHeader.FindStringSubmatch(content); m != nil {
		return m[1]
	}
	return ""
}

// OnAnswer sets the handler for a Discord reply to a question message. It
// returns the emoji to react with and, optionally, a line to send back.
func (d *Discord) OnAnswer(fn func(qid, text string) (reaction, note string)) {
	d.mu.Lock()
	d.answerHook = fn
	d.mu.Unlock()
}

// Send sends one message and returns its id.
func (d *Discord) Send(ctx context.Context, text string) (string, error) {
	msg, err := d.s.ChannelMessageSend(d.dmID, text, discordgo.WithContext(ctx))
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

// Edit replaces the text of a message this bot sent.
func (d *Discord) Edit(ctx context.Context, msgID, text string) error {
	_, err := d.s.ChannelMessageEdit(d.dmID, msgID, text, discordgo.WithContext(ctx))
	return err
}

// routeAnswer handles a reply to a question message and reports whether m
// was one. Such a reply belongs to the asking job alone: it is never an
// answer to a pending Ask, inbox mail or chat. A process with no handler
// (jarvis-discord) leaves it to jarvis-chat.
func (d *Discord) routeAnswer(s *discordgo.Session, m *discordgo.MessageCreate) bool {
	ref := m.MessageReference
	if ref == nil || ref.MessageID == "" {
		return false
	}
	refMsg := m.ReferencedMessage
	if refMsg == nil {
		ctx, cancel := context.WithTimeout(context.Background(), replyFetchTimeout)
		defer cancel()
		var err error
		if refMsg, err = s.ChannelMessage(m.ChannelID, ref.MessageID, discordgo.WithContext(ctx)); err != nil {
			return false
		}
	}
	if refMsg.Author == nil || !refMsg.Author.Bot {
		return false
	}
	qid := QuestionID(refMsg.Content)
	if qid == "" {
		return false
	}
	d.mu.Lock()
	hook := d.answerHook
	d.mu.Unlock()
	if hook == nil {
		return true
	}
	reaction, note := hook(qid, m.Content)
	s.MessageReactionAdd(m.ChannelID, m.ID, reaction)
	if note != "" {
		s.ChannelMessageSend(m.ChannelID, note)
	}
	return true
}
