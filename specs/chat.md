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
  - to: home-assistant
    why: "!look/!watch fetch camera snapshots from HA's camera_proxy (HA_URL, ha-token secret)"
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

## Interfaces

- Discord gateway (one bot token, owner DMs only).
- Writes jobs into the agentjob store; writes
  `~/.config/jarvis/restart-signal` for `!restart`/`!fixnow`/`!photonow`.
- Camera (HERMES-2): `!cameras`, `!look <camera> [question]`,
  `!watch <camera> [every N s] <question>`, `!watch stop`, and plain
  "what do you see on camera front door". A snapshot comes from HA
  (`/api/camera_proxy/camera.*`), is downscaled, and goes to the Strata
  brain (Qwen4, vision) as an `image_url` on the chat slot. One watch at a
  time; it DMs only when the answer changes. Spec of the code:
  docs/hermes-camera.md.
- Publishes `image.describe` capability requests on `cap.image.describe`
  and waits for the Result on RabbitMQ's direct reply queue
  (`internal/hermes.CallCapability`, 90 s budget per DM).
- Logs every conversation to `notes/conversations/discord-<date>.md`.

## Configuration

- Compose env: `ENGINE_URL` (the Strata brain, `http://jarvis-engine:8080`),
  `ENGINE_AUTH_FILE` (its Bearer key — Strata gates /v1/*),
  `FALLBACK_ENGINE_URL`, `FALLBACK_MODEL`,
  `MEMORY_URL`, `JARVIS_REDIS`, `RABBITMQ_URL`, `ART_URL`,
  `ART_GALLERY_URL` (must be the LAN IP), `DASHBOARD_ADDR`, `JARVIS_CONF`.
- Brain key file mounted at `/opt/strata-key/strata-api-key` (host
  `/var/lib/jarvis/engine`, ro).
- `env_file: ~/.config/jarvis/agent.env`; bot token in `discord.env`.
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

Camera env: `HA_URL` (default `http://111.1.2.200`), `HA_TOKEN_FILE`
(`/run/secrets/ha-token`, the `ha-token` secret mounted read-only; else
`HA_TOKEN`), `CAMERA_WATCH_INTERVAL` (default 30 s, floor 5 s).
Add the token with `jarvis-secrets add ha-token`.

## Data

- Reads/writes the agentjob store and photo sidecars under
  `~/.local/share/jarvis`; reads PNGs from `/var/lib/jarvis/art` (ro).
- Saves DM image attachments to
  `~/.local/share/jarvis/chat-images/<UTC date>/<messageID>.<png|jpg|webp>`
  (extension sniffed from the bytes); the share dir is mounted in the
  image-describe workers and every agent round, so the path resolves
  everywhere.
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

Camera (from inside the container): `docker exec jarvis-chat /usr/local/bin/app -camera-check "!look front door"` runs the daemon handler and prints the reply. In Discord, DM
`!cameras`, then `!look front door` — an answer from the brain, and the
engine log shows an image request. A `!watch` must not slow a short chat
reply.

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
- Camera look/watch (HERMES-2): no `ha-token` secret or HA unreachable →
  "Home Assistant is not configured" / snapshot error reply; an
  `unavailable` camera is listed but cannot be read. Images only go to the
  Strata brain (the iGPU helper has no vision), so with the brain down a
  look fails rather than falling back.
