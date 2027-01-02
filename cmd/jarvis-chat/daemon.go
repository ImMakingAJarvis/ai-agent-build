package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// daemonHandler builds the OnMessage hook for one bot client, bound to the
// user record u it belongs to (mu-5, docs/multi-user.md §4). Every message
// this bot handles carries u's id as owner: jobs enqueued from it, chat
// history, and memory scoping all follow the record, so N users can talk to
// N bots through this one process. Owner-only commands are refused for
// members, and messages to the brain are rate limited per user.
func daemonHandler(d *chat.Discord, deps *botDeps, u users.User) func(chat.Incoming) {
	agent := deps.agentFor(u)
	confDir := deps.confDir
	photoSvc := deps.photoSvc
	voice := deps.voice
	return func(in chat.Incoming) {
		// mu-5: stamp the owner from the bound record. Empty resolves to
		// the default owner, so a pre-mu-5 caller leaves this unset
		// harmlessly.
		in.Owner = users.Resolve(u.ID)
		in.OwnerRole = u.Role

		// Commands and rate-limited messages return before handleMessage.
		// The gateway receipt hook normally logs them; this fallback keeps
		// direct handler consumers from losing them. Chat-bound messages are
		// recorded by handleMessage before classification can fail.
		chatHandled := false
		defer func() {
			if !chatHandled {
				logAuditIncoming(in.Owner, in.Content)
			}
		}()

		// One bad message must not take the process down (docs/multi-user.md
		// §4: handlers run under recover, logging the user id).
		defer func() {
			if r := recover(); r != nil {
				log.Printf("jarvis-chat: handler panic for user %s: %v\n%s", in.Owner, r, debug.Stack())
			}
		}()

		// Members get chat, !build/!fix, !photo* — not the owner's switchboard.
		if u.Role != users.RoleOwner && ownerOnlyCommand(in.Content) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = d.Notify(ctx, "That command is owner only.")
			cancel()
			return
		}

		// !igpu queues a job for the iGPU worker (igpu.go). It is the
		// recovery path for a dead or held 4090 brain, so it is the
		// one command handled even while a checkpoint question is
		// open: with the brain down the loop is usually parked on
		// exactly such a question. agent-run recognizes the same
		// text as a command, not as instructions for its round.
		if handleIGPU(d, in) {
			return
		}

		// !opus / !opusfix queue a job for the Opus worker (opus.go):
		// the owner picked the model when they sent it, so the job
		// goes straight into the store, tagged opus-direct. Like
		// !igpu it needs no local engine and no model call, so it is
		// handled even while a checkpoint question is open; agent-run
		// dispatches the tagged job on Opus without asking again.
		if handleOpus(d, in) {
			return
		}

		// Skip while a checkpoint question is open.
		if _, err := os.Stat(confDir + "/ask-open"); err == nil {
			return
		}

		content := strings.TrimSpace(in.Content)
		if content == "" && in.AttachmentURL == "" {
			return // nothing to do: no text and no image
		}
		in.Content = content

		// !pause is a special command: write the pause-signal file so
		// agent-run can interrupt the current job, even when jarvis-chat
		// is active (and the Discord watcher is not running).
		if content == "!pause" {
			_ = os.WriteFile(confDir+"/pause-signal", []byte("!pause"), 0o644)
			return
		}

		// !restart is a special command: write the restart-signal file
		// so the running job's signal watcher kills the round and
		// re-queues the job — the agent run restarts on a fresh
		// conversation. Only useful while a round is running; between
		// rounds the file is cleared before the next round starts.
		if content == "!restart" {
			_ = os.WriteFile(confDir+"/restart-signal", []byte("!restart"), 0o644)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = d.Notify(ctx, "Restarting the agent run: killing the current round and putting its job back in the queue.")
			cancel()
			return
		}

		// !restart-service restarts the agent-run *service* itself,
		// not just the current round: it runs the agent-run-restart
		// helper, which defers the restart until the running round
		// ends (or takes it now with "now"), and starts the service
		// when it is down.
		if content == "!restart-service" || content == "!restart-service now" {
			var helperArgs []string
			if content == "!restart-service now" {
				helperArgs = append(helperArgs, "--now")
			}
			hctx, hcancel := context.WithTimeout(context.Background(), 60*time.Second)
			out, herr := exec.CommandContext(hctx, "/usr/local/bin/agent-run-restart", helperArgs...).CombinedOutput()
			hcancel()
			msg := strings.TrimSpace(string(out))
			if herr != nil {
				msg = "agent-run restart failed: " + msg
			}
			if msg == "" {
				msg = "agent-run restart failed with no output"
			}
			nctx, ncancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = d.Notify(nctx, msg)
			ncancel()
			return
		}

		// !automode on / off sets or clears the NoBrakes auto_mode
		// flag in Redis (owner-only: this hook fires only for the
		// owner DM, same as !pause / !restart).
		if _, _, isAutoMode := cutAutoMode(content); isAutoMode {
			handleAutoMode(d, agentjob.StreamAddr(), content)
			return
		}

		// !fullauto on <reviewer> / off sets or clears the NoBrakes
		// full-auto flag in Redis (storing the reviewer when on):
		// when on, the agent-run loop runs the next ready job
		// immediately at any time of day (owner-only, same as
		// !automode).
		if _, _, _, isFullAuto := cutFullAuto(content); isFullAuto {
			handleFullAuto(d, agentjob.StreamAddr(), content)
			return
		}

		// !keepgoing on / off sets or clears the NoBrakes keep-going
		// flag in Redis: when on, a failed auto job notifies the
		// owner without pausing autonomous execution (owner-only,
		// same as !automode / !fullauto).
		if _, _, isKeepGoing := cutKeepGoing(content); isKeepGoing {
			handleKeepGoing(d, agentjob.StreamAddr(), content)
			return
		}

		// !review <pr> <reviewer> requests a PR review (the job
		// lands on the reviewer's queue; a held Fable review is
		// released with !review-release <pr>) — Job 5 of
		// docs/pr-review-build-plan.md (owner-only, same as the
		// NoBrakes commands above).
		if handleReview(d, content) {
			return
		}

		// !photo / !photoassist / !photocheck generate a photo
		// with the local art model (prompt expanded by the
		// thinking mind) and send it back as an attachment.
		if mode, size, prompt, ok := cutPhotoCmd(content); ok {
			handlePhoto(d, photoSvc, in, confDir, mode, size, prompt)
			return
		}

		if kind, rest, ok := cutBuildFix(content); ok {
			title, body := titleAndBody(rest)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if title == "" {
				_ = d.Notify(ctx, "Need a title after !build / !fix.")
				return
			}
			// An attached screenshot/picture rides along with the
			// job: save it where the round (and the vision workers)
			// can read it, and tell the round how to see it — the
			// brain itself has no vision.
			if in.AttachmentURL != "" {
				if p, aerr := saveImageAttachment(in.AttachmentURL, in.MessageID); aerr != nil {
					log.Printf("jarvis-chat: %s image attachment: %v", kind, aerr)
				} else {
					body += fmt.Sprintf("\n\nThe owner attached an image on Discord, saved at %s. The brain has no vision (engine VISION=off): analyze it with `jarvis-mq call image.describe --input-ref %s` before acting on this job.", p, p)
				}
			}
			if kind == "fixnow" {
				// Stop whatever is running and do this fix first: queue
				// it at the top of the fix band, then write the
				// !fixnow restart signal so the running round is cut off
				// and its context saved for the re-run (fixnow.go).
				id, err := enqueueFromChat(in, agentjob.ClassFix, title, body, fixNowJobPriority, agentjob.TagFixNow)
				if err != nil {
					_ = d.Notify(ctx, "Could not enqueue: "+err.Error())
					return
				}
				preemptRound(confDir, agentjob.FixNowSignal)
				_ = d.Notify(ctx, fixNowConfirm(id))
				return
			}
			class := agentjob.ClassBuild
			if kind == "fix" {
				class = agentjob.ClassFix
			}
			id, err := enqueueFromChat(in, class, title, body, chatJobPriority)
			if err != nil {
				_ = d.Notify(ctx, "Could not enqueue: "+err.Error())
				return
			}
			_ = d.Notify(ctx, enqueueConfirm(id, title))
			return
		}

		// mu-5 §4: rate-limit brain-bound messages per user —
		// one notice per minute, then the message is dropped.
		if ok, notice := deps.limiter.allow(in.Owner); !ok {
			if notice {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_ = d.Notify(ctx, rateLimitNotice)
				cancel()
			}
			return
		}

		chatHandled = true
		handleMessage(d, agent, voice, deps.mem, in, deps.history)
	}
}
