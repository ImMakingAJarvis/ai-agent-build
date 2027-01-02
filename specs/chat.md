---
id: chat
name: Discord bot (jarvis-chat)
summary: Nathan's Discord face — daemon commands, brain replies, job enqueue, photo commands, replies routed to the worker.
group: face
kind: container
status: active
compose: [chat]
units: [jarvis-chat.service]
binaries: [cmd/jarvis-chat, scripts/install_chat.sh]
ports: ["— (Discord gateway, outbound)"]
docs: [docs/discord.md, docs/system-frame.md]
assumes: [users]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: discord
    why: "bot gateway and DMs"
  - to: engine
    why: "classify and chat replies (ENGINE_URL)"
  - to: engine-igpu
    why: "fallback replies while a job is running; !igpu probes its health"
  - to: loopd
    why: "hermes chat asks the runtime's POST /v1/chat first (LOOPD_URL), engine id_slot call as fallback (cards m5-5j, m5-5l)"
  - to: memory
    why: "RAG context for replies (MEMORY_URL)"
  - to: redis
    why: "NoBrakes mode flags (JARVIS_REDIS)"
  - to: rabbitmq
    why: "capability submits and result watcher"
  - to: art
    why: "!photocheck runs the art service directly"
  - to: jarvis-jobs
    why: "!build/!fix/!igpu/!opus/!photo enqueue into the agentjob store"
  - to: agent-run
    why: "!restart/!fixnow signal files; liveness check via pgrep"
  - to: postgres
    why: "persists conversation logs and DM state to the shared Postgres DB"
  - to: resourced
    why: "presence lease (kind=chat) naming the bot on the Machines page; fail-open when down"
---

## Purpose

The Discord daemon. Owner DMs are either daemon commands handled in code
(`!build`, `!fix`, `!fixnow`, `!igpu` — a job pinned to the igpu driver —,
`!opus`/`!opusfix` — a job pinned to the opus driver (cloud) —,
`!photo*`, `!automode`/`!auto_mode`,
`!fullauto`/`!full_auto`, `!keepgoing`, `!pause`, `!restart`,
`!restart-service`) or plain language sent to the brain with Hermes
actions (enqueue_job, set_automode, set_fullauto, submit_capability,
search_memory, check_status). A Discord reply to a bot message goes to the
running round's inbox with a 👍 and is never answered by the chatbot.
A DM carrying an image attachment (chat-1797063672-9eb1) is downloaded to
`~/.local/share/jarvis/chat-images/`, described synchronously through the
`image.describe` capability (`hermes.CallCapability` — the brain runs
VISION=off and cannot see the image itself), and the caption is injected
into the message before classification, so the owner waits for one answer.
`!build`/`!fix` with an attachment get the saved path appended to the job
body (the round re-analyzes it with `jarvis-mq call image.describe`).

**Multi-user (mu-5, docs/multi-user.md §4).** One process, N Discord
clients: every user in `~/.local/share/jarvis/users.json` whose record
carries `bot.secret` gets their own bot, the token read from the secrets
store (`~/.local/share/jarvis/secrets/<key>`) by key name — never stored
in users.json or the repo. The legacy `DISCORD_BOT_TOKEN` env bot keeps
running as `nathan` until Nathan's record carries a secret of its own
(the record wins when both exist). The hub (`cmd/jarvis-chat/bots.go`)
reconciles the running set against users.json on a 30s mtime poll and
SIGHUP; a record whose secret is missing is logged (`bot for <id>: secret
<name> not found`) and skipped, not fatal. Each message a bot handles
carries its user as owner: jobs enqueued from it are stamped with that
owner, chat history is kept per user, memory search is scoped per
docs/multi-user.md §6 (a member sees their own chunks + repo docs; the
owner role searches unscoped), and the conversation log tags everyone
but nathan as `[user:<id>]`. Members are refused the owner-only commands
(`!igpu`, `!opus*`, `!pause`, `!restart*`, `!automode`, `!fullauto`,
`!keepgoing`, `!review`, `!fixnow`) and rate limited to 10 brain-bound
messages a minute (one notice, then drops). Capability-result notices go
through the primary bot (nathan's, else the first running).

## Interfaces

- Discord gateway (one client per user with a `bot.secret` record, plus
  the legacy env bot as `nathan`; each DMs only its own user).
- Writes jobs into the agentjob store; writes
  `~/.config/jarvis/restart-signal` for `!restart`/`!fixnow`/`!photonow`.
- The fallback routing's "worker busy" signal reads the queue through the
  store itself (`Store.List`, `cmd/jarvis-chat/fallback.go` — `JOBS_DIR`
  or the default jobs root), not by globbing `jobs/*/state.json`
  (card pgq-8); a missing store reads as idle, never an error.
- Publishes `image.describe` capability requests on `cap.image.describe`
  and waits for the Result on RabbitMQ's direct reply queue
  (`internal/hermes.CallCapability`, 90 s budget per DM).
- The existing scoped memory RAG search also covers the memory service's
  `chat` source: owner-scoped Discord entries are available to the same
  brain prompt without another model call or a separate context dump.
- **Presence lease on resourced** (plan machines-view, card mv-6): one
  long-lived gpu lease taken at start (`cmd/jarvis-chat/lease.go`, holder
  `jarvis-chat`, 0 MB — chat runs on the engine's reserved chat slot, not
  a build slot), carrying `kind: "chat"` and `link` only when
  `JARVIS_CHAT_LINK` names a home for the bot (omitempty — no URL known,
  no key). Re-checked every 60 s (a resourced restart re-registers the
  bot; a lease a killed container left behind is adopted, and so is the
  bot's own request still waiting in the queue — never a second one),
  released on SIGTERM; resourced down or denying runs the bot without a lease.
- Logs every claimed owner DM to `notes/conversations/discord-<date>.md`.
  Ordinary chat messages and their produced assistant answers use the normal
  `Nathan:`/`Jarvis:` entries; commands, Ask answers and worker replies use
  `Audit` entries. The incoming chat message is written before classification,
  so failed turns are retained too. Audit entries are ignored by history
  replay and never become chatbot instructions.
- Replays those chat entries into per-user, role-aware history at startup and
  keeps the newest suffix containing at least `JARVIS_CHAT_HISTORY_TOKENS`
  content tokens (default 10,000). Token counts come from the primary engine's
  `/v1/tokenize`; the durable Markdown log remains unbounded.
- **Inline web lookup** (job chat-1796889014-fec6): when a DM asks for news
  or anything current — `looksLikeLookup` in `cmd/jarvis-chat/lookup.go` —
  the chat searches before the brain answers (`hermes.Lookup`, Brave →
  DuckDuckGo → Wikipedia), posts a "🔎 Looking up …" note, and puts the
  results in the system prompt. A lookup is answered in that round; it is
  never turned into a queued job. Questions that name our own machinery
  (queue, repo, service, "we") skip the search.
- **Grounding rule (2026-12-21, job chat-1797891326-cd5d).** Asked "How did
  the Mistral test go?", the brain answered with a benchmark that does not
  exist — "12% improvement in token efficiency",
  `internal-bench/results/mistral-20261221.txt` (no such directory anywhere
  on the box) — and then SCHEDULEd a worker job to act on the invented
  result. `voices.GroundingRule` (in `internal/voices`, carried by every
  registered voice) now states that the only machine facts the chat may use
  are the ones the daemon put in the prompt (status block, web results,
  memory-service hits), forbids quoting a number, percentage, path or
  benchmark it was not given, and forbids a SCHEDULE whose premise is
  invented. `go test ./internal/voices/` fails when a voice is registered
  without it.
- **Missed DMs are fetched back** (`internal/chat/catchup.go`). Discord does
  not queue gateway events for a bot that is down, so a DM Nathan sends while
  jarvis-chat is stopped or disconnected used to arrive nowhere. On startup —
  that is, on the gateway `READY` — and on every `RESUMED`, the bot pages the
  owner DM channel (`ChannelMessages` with `after`, page until empty), sorts
  oldest first and runs each message through the same handler a live
  `MESSAGE_CREATE` takes. Rules: only the owner's own messages (the bot's own
  DMs share the channel and would be replayed as instructions); one message ID
  handled once per process — live events and catch-up pages both go through
  `Discord.claim`, so the race between them drops the second arrival; messages
  older than the catch-up window are **not** executed, counted, and reported in
  a single DM ("N of them were older than 6h and were not run"); a fetch error
  is logged and the daemon carries on. A DM handled live advances the cursor
  too, so a reconnect does not page back over the week's traffic.
- **SCHEDULE blocks never reach the owner.** The brain's job-scheduling
  block is parsed out of the reply (`parseSchedule` in
  `cmd/jarvis-chat/schedule.go`) and replaced by a "Queued agent job <id> —
  <title>" note. A block written without its `SCHEDULE:` header — a bare
  `title:` / `instructions:` pair, which the brain has emitted — is
  recognised too and stripped, so its scaffolding is never pasted back at
  the owner. Prose in front of the block stays.

## Configuration

- Compose env: `ENGINE_URL` (the Strata brain, `http://jarvis-engine:8080`),
  `ENGINE_AUTH_FILE` (its Bearer key — Strata gates /v1/*),
  `FALLBACK_ENGINE_URL`, `FALLBACK_MODEL`,
  `MEMORY_URL`, `JARVIS_REDIS`, `RABBITMQ_URL`, `ART_URL`,
  `ART_GALLERY_URL` (must be the LAN IP), `DASHBOARD_ADDR`, `JARVIS_CONF`.
- `JARVIS_NOTES_DIR` — conversation-log directory; unset defaults to the
  mounted `<home>/ai-agent-build/notes/conversations`, explicitly empty
  disables durable logging (in-memory history still works).
- `JARVIS_CHAT_HISTORY_TOKENS` — positive rolling history minimum in engine
  tokens; unset or invalid defaults to 10,000. It does not truncate the log.
- Brain key file mounted at `/opt/strata-key/strata-api-key` (host
  `/var/lib/jarvis/engine`, ro).
- `env_file: ~/.config/jarvis/agent.env`; bot token in `discord.env`
  (legacy bot, run as `nathan` until his record carries a `bot.secret`).
- Per-user bots (mu-5): users.json at `~/.local/share/jarvis/users.json`
  (`JARVIS_USERS_FILE` overrides), bot tokens read by key name from the
  secrets store `~/.local/share/jarvis/secrets/` — the share dir is
  already mounted in the container, no compose change.
- `LOOPD_URL` (compose: `http://jarvis-loopd:9110`) and
  `LOOPD_TOKEN_FILE` (compose: `/run/secrets/loopd-token`, bind-mounted
  ro from `~/.local/share/jarvis/secrets/loopd-token`): `withRuntime`
  points the hermes clients at the loop runtime, so the bot's chat asks
  `POST /v1/chat` first at chat priority; any failure falls back to the
  engine through the `id_slot` pin (`CHAT_SLOT_ID`, default 1)
  unchanged (cards m5-5j, m5-5l). Unset, the bot is engine-only.
- The loop-jobs switch (cutover, 2026-12-10): the marker file
  `$JARVIS_CONF/loop-jobs` (host `~/.config/jarvis/loop-jobs`, mounted
  into the container) flips `enqueueFromChat` from driver "local"
  (agent-run) to driver "loop" (loopd claims it via `Store.NextLoop`,
  cuts its worktree at claim, agent-run skips it). A switch, not a job:
  remove the file to roll back; agent-run stays up as the fallback.
  `enqueueConfirm` says which runtime takes the job.
- `BRAVE_API_KEY` (the `web_search` builtin, job chat-1796887801-645f):
  resolved env-first (`agent.env` mirrors the dashboard secret), then from
  the mounted secret store `~/.local/share/jarvis/secrets/Brave-API-key`.
  No key → the builtin falls back to DuckDuckGo + Wikipedia. The key is
  never logged, never printed by the daemon.
- `pid: host` + procps in the image so the agent-run liveness check sees
  host processes.
- **Missed-DM catch-up** (`JARVIS_CHAT_CATCHUP_DIR`,
  `JARVIS_CHAT_CATCHUP_WINDOW`). The cursor lives at
  `<dir>/chat-catchup-<userID>.json`, one per bot — each user has their own
  owner and DM channel. `<dir>` defaults to `~/.local/share/jarvis`, which is
  bind-mounted into the container, so the cursor survives a recreate; on any
  other path every redeploy would look like a first run and drop the DMs sent
  while the bot was coming back. `JARVIS_CHAT_CATCHUP_WINDOW` is a Go duration
  (default `6h`); an unparseable value falls back to the default. Catch-up is
  off unless a state path is configured, so the other `chat.NewDiscord`
  consumers (review-sweep, loopd, switchboard, plugind, jarvis-discord) keep
  notifying only and never replay DMs.

## Data

- Reads/writes the agentjob store and photo sidecars under
  `~/.local/share/jarvis`; reads PNGs from `/var/lib/jarvis/art` (ro).
- Saves DM image attachments to
  `~/.local/share/jarvis/chat-images/<UTC date>/<messageID>.<png|jpg|webp>`
  (extension sniffed from the bytes); the share dir is mounted in the
  image-describe workers and every agent round, so the path resolves
  everywhere.
- Conversation logs under `notes/conversations/` (mounted). Startup replay
  reads `discord-*.md`, skips `Audit` entries, and keeps chat history separate
  per owner: an untagged `Jarvis:` reply is the default owner's, unless it
  shares its timestamp with the user entry above it (the old combined
  format). `/v1/tokenize` supplies exact content-token counts; if it is
  unavailable, the history store falls back to a local estimate rather than
  failing the chat turn.
  The memory service indexes each chat entry as a `chat` document with
  `meta.owner` and `meta.role` (specs/memory.md); `Audit` entries are not
  indexed.
- **Catch-up cursor** `~/.local/share/jarvis/chat-catchup-<userID>.json`:
  `{"last_id":"<snowflake>","updated":"<RFC3339>"}`, the newest owner DM the
  bot has handled. Written atomically (temp file + `rename`, fsync'd) so a
  crash mid-write cannot leave a truncated file. The cursor only ever moves
  forward; a file that exists but cannot be parsed is logged and the pass is
  skipped — reading it as "no state" would replay the owner's whole history.

## Deploy

    docker compose build chat && docker compose up -d chat

`docker restart jarvis-chat` keeps the old image. `scripts/install_chat.sh`
also builds host `jarvis-chat`/`jarvis-discord` and keeps the host unit
**disabled** while the container runs — never run both (double replies,
double enqueues, 2026-10-28 PR #108).

## Verify live

    docker logs --tail 20 jarvis-chat          # "bot(s) listening"
    docker exec jarvis-chat pgrep -af '^bash /usr/local/bin/agent-run'

Then a real DM: a daemon command gets its confirmation, a plain question
gets a reply. After the memory deploy, this search from inside the memory
container must return recent Discord entries for the requested owner:

    docker exec jarvis-memory python3 -c 'import json,urllib.request; q={"query":"recent conversation","k":3,"source":"chat","owner":"nathan"}; r=urllib.request.Request("http://memory:8101/search",data=json.dumps(q).encode(),headers={"Content-Type":"application/json"}); print(json.load(urllib.request.urlopen(r)))'

The lookup path, end to end (it needs the owner's DM, so check it with him
or from the log):

    docker logs --tail 50 jarvis-chat | grep -i "web lookup"

A current-events DM should log no lookup failure, and the reply should come
back in the same round with a source named — not as a queued job and not as
a `title:` / `instructions:` block.

Brave web search (key + network path + parser from inside the container):

    docker exec jarvis-chat /usr/local/bin/app -brave-check "test query"

Exit 0 prints web results; exit 1 means no key (check `BRAVE_API_KEY` in
the container env or the secret-store mount) or the API call failed. The
diagnostic never prints the key.

Image DM (owner sends a picture to the bot): the reply describes the
image, and the file exists under
`docker exec jarvis-chat ls ~/.local/share/jarvis/chat-images/<date>/`.
The describe leg alone, from the host:

    jarvis-mq call image.describe --input-ref <path> --timeout 180s

Missed-DM catch-up (needs the owner to send a DM while the bot is down, so
check it from the log and the cursor file):

    docker exec jarvis-chat cat /home/agent/.local/share/jarvis/chat-catchup-*.json

The ID must be the snowflake of the newest owner DM the bot has handled, and
it must move forward after each DM. To exercise it: note the ID, send a DM
while the container is stopped (`docker compose stop chat`), start it again,
and confirm the DM was answered and the ID moved. With the bot stopped long
enough the DM is over the 6h window and the owner gets the "not run" notice
instead — that is the acceptance path, not a failure.

## Failure modes

Most of its breakages were host assumptions that do not hold in the
container:
- A user record whose `bot.secret` names a key that is not in the secrets
  store (mu-5): that user's bot does not start; the daemon logs
  `bot for <id>: secret <name> not found` and keeps every other bot up.
- `ENGINE_URL` not read → "brain stumbled" (2026-10-27, PR #92).
- No art mount → `!photo` generated but never posted (2026-10-28).
- No `JARVIS_REDIS` → mode flags unreachable (2026-11-04, PR #155).
- pgrep without procps/host PID → "agent-run is not running" lie
  (2026-11-05, PR #167).
- `check_status` shelled out to docker/journalctl → "engine status:
  unknown" (2026-11-17, PR #256). Hermes `enqueue_job` still reports
  success without a queue connection (noted in PR #256).
- Stale image turned `!fullauto on` into a job (2026-11-04).
- An image DM the brain "sees" itself → engine 500 "image input is not
  supported" (VISION=off, chat-1797063672-9eb1): the caption must come
  from the `image.describe` worker. A describe timeout (90 s) or a broker
  failure is announced on Discord and the message is still answered
  text-only; the saved file survives for a later round.
- Stale container after the Strata cutover (2026-12-09): a chat container
  created before ea3abf7 kept `ENGINE_URL=http://engine:11434`, and the
  `engine` DNS name stopped existing when engine_cutover started Strata
  with plain `docker run` → every LLM reply failed with
  `lookup engine ... server misbehaving` → "my brain stumbled". Fix is a
  redeploy (`docker compose build chat && docker compose up -d chat`)
  from a compose that sets `ENGINE_URL=http://jarvis-engine:8080` +
  `ENGINE_AUTH_FILE`; `docker restart` keeps the old env.
- **Catch-up cursor on a path that is not a volume.** Every container
  recreate then reads as a first run: the bot records the newest DM and runs
  nothing, so the DMs sent while it was down are dropped again. The default
  (`~/.local/share/jarvis`) is mounted; `JARVIS_CHAT_CATCHUP_DIR` pointing
  somewhere else is not.
- **Cursor moved to the wrong place by hand, or a truncated file.** A file
  that cannot be parsed is logged (`catch-up: catch-up state …`) and the pass
  is skipped rather than treated as "no state" — the bot keeps listening but
  never catches up until the file is removed. Deleting it is safe: the next
  pass records the newest DM and runs nothing.
- **Chat history without the memory notes mount.** If `memory` or
  `memory-reindex` lacks the read-only `notes/conversations` mount, the
  `chat` source stays empty; the in-memory recent window still works, but
  prior Discord entries are not served by RAG. Do not fix this by indexing
  Discord logs as unscoped `repo-doc` entries.
- **Role or owner drift in Discord logs.** Tagged member replies
  (`Jarvis[user:…]`) and audit entries (`Audit(user:…)`) must be parsed with
  their owner; otherwise member history can be hidden or assigned to
  Nathan. The indexer accepts both the legacy and tagged log formats.
- **Tokenize unavailable or log disabled.** `/v1/tokenize` failure falls back
  to an estimate for the in-memory window; it never drops the incoming DM.
  `JARVIS_NOTES_DIR=` disables durable replay, so a restart starts with an
  empty history until new chat messages arrive.
- **Audit entries must not become history.** Commands, Ask answers and worker
  replies are written with `Audit` headers and are skipped by replay. A malformed
  or truncated log line is ignored rather than being replayed as an instruction.

## Jobs' questions (NEEDS-REPLY)

A round that cannot go on runs `jarvis-jobs ask <id> "question" [--done
TEXT] [--pr N]...`: the job yields (status waiting, up to 14 days) and the question is
stored in `<data>/questions/<q-id>.json`. This daemon posts it as one DM
headed `🔴 **NEEDS-REPLY q-…**` — search Discord for `NEEDS-REPLY` to find
every open one. A Discord reply to it (or the answer box on the
dashboard's `/waiting` page) goes to the asking job only: never to a
pending `jarvis-discord ask`, the agent inbox or chat. The message is then
edited to `ANSWERED` (or `CLOSED` if the job moved on) and the exchange is
appended to the Discord conversation log. `DASHBOARD_URL` is the link in
the message. When the question waits for a PR (`--pr`, see
specs/jarvis-jobs.md) the message says so, and merging that PR settles the
question and marks the message exactly as a reply does. Replies to other bot messages still go to the agent inbox.
