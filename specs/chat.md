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
depends_on:
  - to: discord
    why: "bot gateway and DMs"
  - to: engine
    why: "classify and chat replies (ENGINE_URL)"
  - to: engine-igpu
    why: "fallback replies while a job is running; !igpu probes its health"
  - to: memory
    why: "RAG context for replies (MEMORY_URL)"
  - to: redis
    why: "NoBrakes mode flags (JARVIS_REDIS)"
  - to: rabbitmq
    why: "capability submits and result watcher"
  - to: art
    why: "!photocheck runs the art service directly"
  - to: jarvis-jobs
    why: "!build/!fix/!igpu/!photo enqueue into the agentjob store"
  - to: agent-run
    why: "!restart/!fixnow signal files; liveness check via pgrep"
---

## Purpose

The Discord daemon. Owner DMs are either daemon commands handled in code
(`!build`, `!fix`, `!fixnow`, `!igpu` — a job pinned to the igpu driver —,
`!photo*`, `!automode`/`!auto_mode`,
`!fullauto`/`!full_auto`, `!keepgoing`, `!pause`, `!restart`,
`!restart-service`) or plain language sent to the brain with Hermes
actions (enqueue_job, set_automode, set_fullauto, submit_capability,
search_memory, check_status). A Discord reply to a bot message goes to the
running round's inbox with a 👍 and is never answered by the chatbot.

## Interfaces

- Discord gateway (one bot token, owner DMs only).
- Writes jobs into the agentjob store; writes
  `~/.config/jarvis/restart-signal` for `!restart`/`!fixnow`/`!photonow`.
- Logs every conversation to `notes/conversations/discord-<date>.md`.
- **Inline web lookup** (job chat-1796889014-fec6): when a DM asks for news
  or anything current — `looksLikeLookup` in `cmd/jarvis-chat/lookup.go` —
  the chat searches before the brain answers (`hermes.Lookup`, Brave →
  DuckDuckGo → Wikipedia), posts a "🔎 Looking up …" note, and puts the
  results in the system prompt. A lookup is answered in that round; it is
  never turned into a queued job. Questions that name our own machinery
  (queue, repo, service, "we") skip the search.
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
- Brain key file mounted at `/opt/strata-key/strata-api-key` (host
  `/var/lib/jarvis/engine`, ro).
- `env_file: ~/.config/jarvis/agent.env`; bot token in `discord.env`.
- `BRAVE_API_KEY` (the `web_search` builtin, job chat-1796887801-645f):
  resolved env-first (`agent.env` mirrors the dashboard secret), then from
  the mounted secret store `~/.local/share/jarvis/secrets/Brave-API-key`.
  No key → the builtin falls back to DuckDuckGo + Wikipedia. The key is
  never logged, never printed by the daemon.
- `pid: host` + procps in the image so the agent-run liveness check sees
  host processes.

## Data

- Reads/writes the agentjob store and photo sidecars under
  `~/.local/share/jarvis`; reads PNGs from `/var/lib/jarvis/art` (ro).
- Conversation logs under `notes/conversations/` (mounted).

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
gets a reply.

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

## Failure modes

Most of its breakages were host assumptions that do not hold in the
container:
- `ENGINE_URL` not read → "brain stumbled" (2026-10-27, PR #92).
- No art mount → `!photo` generated but never posted (2026-10-28).
- No `JARVIS_REDIS` → mode flags unreachable (2026-11-04, PR #155).
- pgrep without procps/host PID → "agent-run is not running" lie
  (2026-11-05, PR #167).
- `check_status` shelled out to docker/journalctl → "engine status:
  unknown" (2026-11-17, PR #256). Hermes `enqueue_job` still reports
  success without a queue connection (noted in PR #256).
- Stale image turned `!fullauto on` into a job (2026-11-04).
- Stale container after the Strata cutover (2026-12-09): a chat container
  created before ea3abf7 kept `ENGINE_URL=http://engine:11434`, and the
  `engine` DNS name stopped existing when engine_cutover started Strata
  with plain `docker run` → every LLM reply failed with
  `lookup engine ... server misbehaving` → "my brain stumbled". Fix is a
  redeploy (`docker compose build chat && docker compose up -d chat`)
  from a compose that sets `ENGINE_URL=http://jarvis-engine:8080` +
  `ENGINE_AUTH_FILE`; `docker restart` keeps the old env.
