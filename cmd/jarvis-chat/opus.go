// The owner's direct line to the Opus worker: `!opus <task>` queues the
// task as an agent job pinned to the opus driver — a round run by the
// `claude` binary pinned to the Opus model (internal/agentjob/run.go,
// ModelFor("opus")). `!opusfix <task>` does the same at the top of the fix
// band, so it is the next thing the agent-run loop pulls once the current
// round ends ("fix goes to the top of the queue" — the fix band is the
// queue; the job needs no queue of its own).
//
// Both commands are parsed here with no model call and go straight into
// the agentjob store (the same path as !build / !fix / !igpu). A cloud
// round needs neither the 4090 brain nor the iGPU, so — like !igpu — they
// are handled even while a checkpoint question is open.
//
// Like every daemon command it is owner-only by construction: the chat
// layer fires the OnMessage hook only for the owner's DM
// (internal/chat/discord.go, DISCORD_OWNER_ID), so no other user's message
// can reach handleOpus.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// cutOpus recognizes the !opus and !opusfix commands and returns the task
// text after them. The command words are case-insensitive and need a word
// boundary — a space, a tab, a newline or the end of the message — so
// "!opusify this" stays an ordinary chat message. !opusfix is checked
// first: the two share a prefix, and the boundary test alone would keep
// "!opusfix x" from being read as "!opus" anyway, but checking the longer
// command first keeps that from ever depending on the shorter one.
func cutOpus(content string) (task string, isFix bool, ok bool) {
	for _, c := range []struct {
		cmd   string
		isFix bool
	}{
		{"!opusfix", true},
		{"!opus", false},
	} {
		if len(content) < len(c.cmd) || !strings.EqualFold(content[:len(c.cmd)], c.cmd) {
			continue
		}
		rest := content[len(c.cmd):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
			return "", false, false
		}
		return strings.TrimSpace(rest), c.isFix, true
	}
	return "", false, false
}

// opusTitle is the job title: the first line of the task, cut to 80 bytes
// on a rune boundary, behind an "opus:" / "opusfix:" label so the job is
// recognizable in the queue and at the checkpoint.
func opusTitle(task string, isFix bool) string {
	label := "opus: "
	if isFix {
		label = "opusfix: "
	}
	first, _, _ := strings.Cut(strings.TrimSpace(task), "\n")
	first = strings.TrimSpace(first)
	if len(first) > 80 {
		cut := 80
		for cut > 0 && !utf8.RuneStart(first[cut]) {
			cut--
		}
		first = strings.TrimSpace(first[:cut])
	}
	return label + first
}

// enqueueOpusJob stores the task as an agent job routed to the Opus
// worker: driver opus, tagged opus-direct. !opusfix goes to the fix band
// at fixNowJobPriority — the top of the queue, level with !fixnow,
// !photonow and !igpu; !opus goes to the build band at the ordinary
// chat priority. The task text itself is the instructions: the opus
// driver runs the full Claude Code harness in the repo, so unlike the
// small iGPU model it needs no operations brief wrapped around it.
func enqueueOpusJob(in chat.Incoming, task string, isFix bool) (id string, err error) {
	task = strings.TrimSpace(task)
	if task == "" {
		return "", fmt.Errorf("empty task")
	}
	class := agentjob.ClassBuild
	priority := chatJobPriority
	if isFix {
		class = agentjob.ClassFix
		priority = fixNowJobPriority
	}
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return "", err
	}
	id = newChatJobID()
	_, err = store.Ingest(agentjob.Spec{
		ID:               id,
		Owner:            users.Resolve(in.Owner),
		Title:            opusTitle(task, isFix),
		Instructions:     task,
		Driver:           "opus",
		Class:            class,
		Priority:         priority,
		Source:           "discord",
		DiscordChannelID: in.ChannelID,
		DiscordMessageID: in.MessageID,
		Tags:             []string{agentjob.TagOpusDirect},
	})
	return id, err
}

// opusAPIKeySet reports whether this daemon has the Anthropic API key the
// opus driver needs (the claude binary reads ANTHROPIC_API_KEY). The queue
// does not gate on it — a cloud engine always counts as up for
// `jarvis-jobs next` — so a missing key only surfaces as a failed round;
// warning at enqueue time saves the owner the wait.
func opusAPIKeySet() bool {
	return os.Getenv("ANTHROPIC_API_KEY") != ""
}

// opusConfirm is the owner reply to an !opus / !opusfix: the job id, where
// the job went, and anything that will keep it from running soon (the
// loop is stopped, or the API key the cloud driver needs is not set).
func opusConfirm(id string, isFix bool, loopUp bool) string {
	where := "the build band at ordinary priority"
	if isFix {
		where = "the top of the fix band, level with !fixnow"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Queued opus job %s in %s: the round runs the claude binary pinned to Opus.", id, where)
	if !opusAPIKeySet() {
		b.WriteString(" Warning: ANTHROPIC_API_KEY is not set in this daemon's environment, so the round cannot start until it is.")
	}
	if loopUp {
		b.WriteString(" agent-run is up; it picks this up after the current round ends — a running round is not interrupted.")
	} else {
		b.WriteString(" agent-run is not running, so it will wait — !restart-service starts the loop.")
	}
	b.WriteString(" The round reports the result here, or a short failure note.")
	return b.String()
}

// handleOpus runs the !opus / !opusfix commands and reports whether the
// message was one. A bare "!opus" is still the command (the owner clearly
// meant it), so it answers with usage instead of falling through to the
// brain.
func handleOpus(d sender, in chat.Incoming) bool {
	task, isFix, ok := cutOpus(strings.TrimSpace(in.Content))
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if task == "" {
		_ = d.Notify(ctx, "Need a task after !opus / !opusfix — e.g. !opusfix the dashboard /logs page 500s after a swap window; find the cause and fix it")
		return true
	}
	id, err := enqueueOpusJob(in, task, isFix)
	if err != nil {
		log.Printf("jarvis-chat: !opus enqueue: %v", err)
		_ = d.Notify(ctx, "Could not enqueue the opus job: "+err.Error())
		return true
	}
	_ = d.Notify(ctx, opusConfirm(id, isFix, agentRunUp()))
	return true
}
