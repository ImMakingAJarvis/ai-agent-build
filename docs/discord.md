# Discord bot setup

The agent DMs you through a Discord bot: `jarvis-discord notify` sends a
message, `jarvis-discord ask` sends a question and waits for your answer.
The same code (`internal/chat`) becomes the Phase 7 bot later.

## One-time setup

1. Go to https://discord.com/developers/applications, click **New
   Application**, and name it (e.g. Jarvis).
2. **Bot** tab: click **Reset Token** and copy the token. That's
   `DISCORD_BOT_TOKEN`. Leave every Privileged Gateway Intent off; DMs
   don't need them.
3. Discord only lets a bot DM you if you share a server. Create a private
   server just for you (the **+** in the server list), then on the
   **OAuth2** tab tick the `bot` scope, open the generated URL, and add the
   bot to that server.
4. In Discord, open **User Settings → Advanced** and turn on **Developer
   Mode**. Then right-click your own name and choose **Copy User ID**.
   That's `DISCORD_OWNER_ID`. The bot ignores everyone else.

## Try it

```bash
export DISCORD_BOT_TOKEN=... DISCORD_OWNER_ID=...
go run ./cmd/jarvis-discord notify "hello from Jarvis"
go run ./cmd/jarvis-discord ask -choices "yes,no" "Does this work?"
```

`ask` prints whichever button you click, or whatever you type back. With
several questions open at once, use Discord's **Reply** on the question you
are answering; a plain message goes to the oldest open question. A ✅
reaction means your reply was received.

## Sending images to the bot

Attach a picture to a DM (png / jpeg / webp) and ask about it — the daemon
saves it under `~/.local/share/jarvis/chat-images/<date>/` and describes it
with the `image.describe` vision worker (the brain itself runs VISION=off
and cannot see images), then answers in one message. A `!build` or `!fix`
with an attachment gets the saved path in the job body, so the coding round
can analyze the picture itself (`jarvis-mq call image.describe --input-ref
<path>`) and build off it. If the describe step times out (90 s) you get an
apology and the message is answered text-only; the saved file stays for a
later round. Direct vision on the brain (an mmproj on Strata) is a possible
future change — it needs an engine restart window.

## Commands

The `jarvis-chat` daemon handles a few DM commands directly (no brain
involved):

- `!pause` — interrupt the running coding round and answer you first (the
  job is re-queued).
- `!restart` — kill the running round and re-queue its job so the agent run
  starts over in a fresh conversation. See docs/agent-run.md.
- `!restart-service` / `!restart-service now` — restart the agent-run
  *service* (defers until the current round ends unless `now`). Works when
  the service is down. See docs/agent-run.md.
- `!photo <prompt>` — generate a photo with the local art model.
- `!photoassist <prompt>` — photo with iterative prompt assistance.
- `!photocheck <prompt>` — generate, critique, improve the prompt, regenerate.
- `!photonow <prompt>` / `!photoassistnow <prompt>` — the "now" variants:
  top priority, preempting the running round (like `!fixnow`).

  **Attach an image to any of these** and the photo becomes the
  reference: the generation routes to the reference-capable model
  (FLUX.2 [klein]) and the result keeps the subject from the photo
  (e.g. a picture of you, sent with the message). See
  docs/art-model.md, "Reference photos".
- `!build <title…>` / `!fix <title…>` — queue a build/fix job.
- `!fixnow <title…>` — a fix that runs before anything else: interrupts the
  running round and queues the job at the top of the fix band. The cut-off
  job's context is saved (Redis, 24 h TTL) so it resumes right after the fix.
  It also cuts short any wait of the loop between rounds, and runs on the
  iGPU model when the brain is swapped out, held or down. The watchdog and
  agent-run trigger the same thing (`jarvis-jobs fixnow`) when the queue or a
  swap is stuck.
- `!igpu <task…>` — queue a task straight onto the **iGPU worker** (the
  small always-on model). The recovery command for when the 4090 brain is
  down or held for a game. See "`!igpu`" below.
- `!opus <task…>` / `!opusfix <task…>` — queue a task straight onto the
  **Opus worker** (the claude binary pinned to the Opus model, cloud).
  `!opusfix` goes to the top of the fix band, level with `!fixnow`.
  See "`!opus`" below.
- `!automode on` / `!automode off` — NoBrakes nightly switch (auto-enqueue
  of nightly jobs). If the loop is stopped when you turn it on, the reply
  says so. See docs/nobrakes/redis.md.
- `!fullauto on` / `!fullauto off` — NoBrakes full-auto switch (run every
  ready job immediately). Turning it on also starts the agent-run loop if
  it is stopped, so it takes effect right away. See docs/nobrakes/redis.md.
- `!keepgoing on` / `!keepgoing off` — NoBrakes keep-going switch (a failed
  auto job notifies without pausing autonomous execution). See
  docs/nobrakes/redis.md.
- `!review <pr> <reviewer>` / `!review-release <pr>` — request a review of
  an open PR (`!review 268 sonnet`) or release a held Fable review.
  See docs/review-bot.md.

The NoBrakes switches also answer to the underscored spellings
(`!auto_mode`, `!full_auto`, `!keep_going`).

The full reference — daemon commands, plain-language (Hermes) actions,
checkpoint buttons, access levels — is in docs/system-frame.md §3.

## `!opus` / `!opusfix` — a task for the Opus worker

```
!opusfix the dashboard /logs page 500s after a swap window; find the cause and fix it
!opus refactor the reel ingest into its own package
```

`!opus <task>` queues the task as an agent job with the **opus** spec
driver: a round run by the `claude` binary pinned to the Opus model
(`internal/agentjob/run.go`, `ModelFor("opus")`). It needs
`ANTHROPIC_API_KEY` in the daemon environment — the reply warns when it
is missing (the queue does not gate cloud jobs on the key; the round
would just fail).

What happens:

1. Owner-only, no model call to parse it, straight into the agentjob
   store — like `!igpu` it is handled even while a checkpoint question
   is open, and `agent-run` recognizes `!opus…` typed at its question
   as a command, not instructions (docs/agent-run.md).
2. `!opus` stores class `build`, priority 80 (ordinary chat band);
   `!opusfix` stores class `fix`, priority 1000 — the top of the fix
   band, level with `!fixnow`, no queue of its own. Both carry the tag
   `opus-direct`, so the supervised loop dispatches them on Opus
   without asking "Who runs it?"; full auto honors the spec driver on
   its own.
3. It does not interrupt a running round — it runs after it. While
   `~/.config/jarvis/no-cloud` exists, an opus dispatch is remapped to
   local with a Discord note, like every cloud driver.
4. The result reports the way every job does: the round's DM summary
   and the loop's end-of-round note.

## `!igpu` — a task for the iGPU worker

```
!igpu run `jarvis-swap status` and tell me what it prints
!igpu run `jarvis-swap in`, then `docker ps --filter name=jarvis-engine` and send me the output
```

`!igpu <task>` queues the task as an agent job that runs on the **igpu
driver**: an `agent-local` round on the 4B helper on the Ryzen iGPU
(`jarvis-engine-igpu`, port 11435 — docs/local-brain.md, "The igpu
driver"). It is for getting the system back when the 4090 brain is not
there to do it: resourced is holding the GPU for a game (rightly or
wrongly), a swap window is stuck, the engine crashed. In that state
`!build` / `!fix` jobs wait (they are driver-local, and `jarvis-jobs next`
skips them while the brain is down or the game hold is set) and plain
chat cannot schedule anything.

What it does not depend on:

- **No model call to parse it** — `jarvis-chat` handles the command
  itself, like `!fix`.
- **No RabbitMQ hop** — the job goes straight into the agentjob store
  (`~/.local/share/jarvis/jobs/`), the same path as `!build` / `!fix`.
- **No brain, no game hold** — the job's spec driver is `igpu`.
  `jarvis-jobs next` gates an igpu job only on the iGPU engine's
  `/health`; the game-hold marker, the brain's health, `jarvis-swap`'s
  round guard and resourced's window rules all look at driver-local
  rounds only.
- **No open question in the way** — it is the one command handled while
  a checkpoint question is open (the loop is usually parked on one when
  the brain is down). `agent-run` recognizes `!igpu …` typed at its
  question as a command, not as instructions for the job it was asking
  about (docs/agent-run.md).

What happens:

1. Owner-only, like every DM command: only the `DISCORD_OWNER_ID` DM
   reaches the command handler.
2. The job is stored with driver `igpu`, class `fix`, priority 1000 (top
   of the fix band, level with `!fixnow`) and the tag `igpu-direct`. The
   reply gives the **job id**, says whether the agent-run loop is up, and
   warns if the iGPU engine is not answering `/health` (the job then
   waits for it).
3. It is the next job the loop takes. It does **not** interrupt a round
   that is already running — it runs after it. (A game hold has already
   cut any running local round; to cut a stuck one yourself, `!restart`.)
   Full auto runs it on its spec driver; the supervised loop sees the
   `igpu-direct` tag and runs it on the iGPU model without asking "Who
   runs it?".
4. The result comes back the way every job reports: 🦜 on your message
   when the round picks it up, then one DM from the round — `igpu job
   <id> done: …` or `igpu job <id> FAILED: …` — and the loop's own
   end-of-round summary (supervised) or failure notice (full auto).

What the worker can do, and the limits (as of 2026-11-19):

- It **is** a tool-using round: Claude Code on the iGPU model, with a
  shell, running as the `agent` user. It can run `jarvis-swap`,
  `docker`, `jarvis-jobs`, `systemctl status`, read logs. The same
  setup runs the manual swap-window bracket jobs (docs/brain-swap.md).
- It is a **4B model with a 64K context**. Give it literal commands
  ("run X, then Y, send me the output"), not a diagnosis to work out.
  "Figure out why the brain is down and fix it" is beyond it; it will
  more likely report a failure than repair anything. The job wrapper
  tells it to do exactly the task, try a failing command at most twice,
  and report — not to improvise.
- It runs as the `agent` user with the same rights as every agent
  round: docker, and passwordless sudo (bootstrap.sh). So a task like
  "run `sudo systemctl restart resourced`" works — and a 4B model
  holding that shell is the reason to keep tasks literal. Nothing new
  is granted: this is what an igpu-driver round already had.
- If resourced is holding the GPU for a game that **is** running, a
  brain the task restarts is stopped again by resourced's keepalive
  within a tick. `!igpu` gets around a hold that is wrong (nothing is
  actually using the GPU); it does not overrule one that is right.
- A failed round in full auto leaves `full_auto` on and notifies the
  owner; with keep-going off, only `auto_mode` is paused.
- If the iGPU engine itself is down, the job waits (the reply warns
  about it). `!igpu` cannot fix that one: start the engine on the box
  (`docker start jarvis-engine-igpu`).
- If the agent-run loop is stopped, the job waits too; the reply says
  so, and `!restart-service` starts the loop.

## Replying to a worker message

When a bot message (a job notification, a photo, …) is on screen and you use
Discord's **Reply** on it, the reply goes to the worker, not the chat:
`jarvis-chat` ignores it entirely (no chat answer, no job is scheduled from
it), drops it in the agent's inbox — the running round picks it up via the
owner-message hook, an idle agent at its next round start, with the bot
message quoted for context — and puts a 👍 on your message so you know the
worker read it. Replies to *your own* messages, and to `jarvis-discord ask`
questions (buttons / ✅), behave as before.

  The same switches work in plain language through the brain ("turn on
  full auto") — `set_automode` / `set_fullauto`, never via a queued job.

Instead of exporting variables, you can put the same `KEY=value` lines in
`~/.config/jarvis/discord.env` (bootstrap.sh writes this file for you).
Exit codes: 0 answered, 1 error, 3 `-timeout` passed with no answer.
