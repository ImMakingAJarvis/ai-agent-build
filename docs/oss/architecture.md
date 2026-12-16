# Target architecture (draft)

Draft for the OSS release (epic OSS, card osr-5-architecture). Input:
`docs/oss/inventory.md` (generated 2026-12-14 from 5f56c48) and the
plans in `docs/work-board/`.

## Goal

Jarvis is an operating system around the AI: an AI operating system that
starts on one home machine and grows into a small cluster. There is one
job queue, and a worker system that treats any amount of VRAM anywhere on
the network as slots — the 4090 box, the iGPU, the M1 Max, more later.
Bots take jobs from the queue (a voice session, a coding task, another
coding task) and run them in whatever slot fits. One scheduler (`resourced`
leases) hands out the slots; a new machine adds slots to the same
scheduler instead of starting a second system. New behaviour arrives as
plugins on the event bus — reflexes, not workers. Nothing gets a private
queue or a private scheduler. The architecture below keeps what already
earns its place on this machine, replaces what does not generalise, and
leaves out what is personal to this house.

## What survives

Every spec classed `core` in `docs/oss/inventory.md` (55), unchanged:

- agent-cloud — Runs sonnet/opus jobs from the job store next to agent-run, in its own checkout, when lanes are split.
- agent-run — The host loop that runs one queued job per round as a Claude Code session on the chosen driver.
- audio-transcribe-worker — Transcribes audio clips on the CPU with faster-whisper, alongside the brain.
- bench-worker — Runs llama-bench or live benchmarks on the iGPU or CPU and replies with the scores.
- board-cli — CLIs the agent uses on the boards — Plane item comment/state/done (queued in the board outbox), new epic projects, local…
- cap-echo — Fake capability that waits, writes an artifact and replies — proves the submit → yield → wake loop.
- capworker-remote — Runs a capability worker on another machine against this box's broker with a least-privilege user.
- dashboard — The JARVIS UI on :8080 — queue, jobs and live logs, machine panel, kanban, plans, plan-flow settings, secrets, benchmark…
- engine — The local brain — Strata serving Qwen4-35B-A3B (UD-IQ4_XS, MTP drafting) on the 4090; every local round, chat and voice …
- engine-igpu — Always-on small model (Qwen2.5-3B) on the Ryzen iGPU — chat/voice fallback, igpu rounds, jarvis-helper.
- engine-lan — LAN-facing gateway on :11440 that exposes the brain's OpenAI /v1/* API and an Ollama-shaped /api/* translation so off-bo…
- engine-voice — A second copy of the brain with a short context, started only for a voice call window.
- facts — One file of named values several services rely on, with retired old values.
- github-bridge — Receives GitHub webhook events and publishes them to the RabbitMQ events exchange for event-driven repo refreshes.
- grafana — The Home AI dashboards (GPU, CPU, disk, engine throughput, historical tokens, machine view).
- image-describe-worker — Describes images with a small VLM — Qwen3-VL-2B in spare VRAM, an 8B on the CPU when the GPU lease is refused.
- improve-loop — When the real queue drains, improve jobs inspect the system and UIs — UI fixes ship as PRs, system improvements become p…
- jarvis-deploy-apply — After a merge reaches the deploy tree, rebuild and restart exactly the services the change touches.
- jarvis-discord — How rounds and scripts talk to Nathan — notify, ask with buttons, image; jarvis-reply answers on the reserved chat slot.
- jarvis-impact — CLI that lists, from a branch's diff, the specs, shared facts and grep hits a change may have left stale.
- jarvis-jobs — The file-based job queue agent-run pulls from — add, next, run, yield, wake, finish, requeue, modes.
- jarvis-mq — The round's door into the event system — submit capabilities, listen/yield, results, mailboxes, sync call, queue tools.
- jarvis-repo-refresh — Every 5 minutes, keeps each shared mainline mirror in /var/lib/jarvis/repos current.
- jarvis-stack — Oneshot that runs docker compose up -d for the whole stack at boot.
- jarvis-users — The multi-user store — one JSON file of user records (owner/member, per-user bot) and the CLI to list, show, add and edi…
- jarvis-watchdog — Host failsafe — restarts a dead brain, iGPU, broker or worker, watches agent.log for round deaths, escalates to Discord.…
- jarvis-worktree — Shared mainline store — one bare mirror per repo plus a git worktree per worker instance.
- livekit — LiveKit SFU (signaling + media) for the LiveKit voice plan — the room server the voice agent and the browser connect to.
- livekit-agent — Thin livekit-agents worker for the LiveKit voice plan — joins the room, runs silero VAD + multilingual turn detection, a…
- livekit-proxy — Caddy terminating TLS on :7443 with the self-signed voice cert and reverse-proxying to the livekit server, so the HTTPS …
- llm-small-worker — Batch sub-tasks (summarise, classify, extract) on Qwen2.5-7B — spare VRAM when available, CPU otherwise.
- loopd — The event-loop agent runtime daemon — serves the runtime API and runs the scheduler loop for jobs with driver loop; drai…
- memory — Local vector search over job specs, transcripts, the queue, repo docs, notes and kanban comments.
- memory-reindex — Re-scans every memory source every 15 minutes.
- node-exporter — Host CPU, RAM and disk metrics for Prometheus.
- nvidia-exporter — GPU metrics (nvidia-smi wrapper) for Prometheus and the dashboard's VRAM numbers.
- plan-verify — Live check of the plan_epic path — runs a planning job against the real registry and the real engines with stub delivery…
- plane-bridge — Turns Plane board changes (webhooks + catch-up sync) into planetask events on the events exchange; syncs plan/model/run …
- plane-sync — Consumes plane.sync — its own durable copy of the loop.events fan-out — and writes the loop's task lifecycle to Plane.
- prometheus — Scrapes the engines, workers, exporters, switchboard, resourced and token ledger; 180-day retention.
- rabbitmq — AMQP broker for every queue (worker, location, cap.*, flow.*, mailboxes, cadence, events, dead letters) plus MQTT for Ho…
- redis — Live job output streams and the NoBrakes mode flags; also the !fixnow resume context.
- repo-refresh-listener — Consumes GitHub pull_request merge events from RabbitMQ and triggers jarvis-repo-refresh.
- resourced — VRAM/RAM lease broker for the capability workers and the controller that swaps the brain out for photos, voice calls and…
- review-queues — CPU-only cloud reviewers (sonnet, opus, fable) on the review.<model> queues, and the five-minute check that revives miss…
- sched-audit — On each weekly tick, queues one background agent job that audits the notes and instruction files.
- sched-tick — The cron — fires one sched.<cadence>.tick event at each hourly/daily/weekly/monthly boundary.
- superagent — A plan→act→verify agent loop on the local brain, usable as a job driver.
- switchboard — Owns the listeners that wake a parked job when its result lands on a flow queue; forward and notify actions too.
- task-runner — Executes Ready Plane cards from the location queues — worktree, loopd runtime task or capability call, acceptance check,…
- think-timers — Keeps the think queue topped up while idle and sends an 08:00 digest of overnight think notes.
- token-ledger — Folds the engines' resetting token counters into an all-time total for Grafana's historical token panels.
- voicechat — NVIDIA NemotronLabs VoiceChat 11B (full-duplex speech-to-speech with tool calling), the optional voice-call engine; runs…
- wake-queue — Publishes wake-word events as high-priority voice jobs on RabbitMQ (optional, not running today).
- worker — Consumes the raw RabbitMQ worker queues (voice/fix/image/coding/background) and runs plan_epic planning jobs.

## What is replaced

- File job store → Postgres. The file-based queue (`jarvis-jobs`, `agentjob.Store`) is replaced underneath by a Postgres store; the job operations and their permission rules stay in one package (`internal/jobops`) so the CLI, dashboard and MCP all keep calling the same layer. The card named `docs/work-board/jobs-db-plan.md` (epic JDB, `pgq-*` cards) for this migration is not present in `docs/work-board/`; the Postgres seam is documented in [jobs-mcp-plan.md](docs/work-board/jobs-mcp-plan.md) (which carries the JDB/`pgq-*` references), so that is the real file linked here as the substitution.
- Hand-rolled listeners → plugins. The per-service webhook consumers and wake listeners are replaced by plugins on the event bus — code that waits for an event and reacts, enabled per install: [plugins-plan.md](docs/work-board/plugins-plan.md).
- Per-machine scripts → nodes. Machine-specific setup and capacity scripts are replaced by registered cluster nodes that add slots to the one scheduler through resourced leases — first instance the M1 Max MacBook: [mac-node-plan.md](docs/work-board/mac-node-plan.md).
- DeepSeek super agent trial. The dsh harness as one more job driver is not committed architecture — it stays an open question (see below), planned in [deepseek-superagent-plan.md](docs/work-board/deepseek-superagent-plan.md).

## What is left out

Every `personal` and `dead` id from `docs/oss/inventory.md`:

- art (personal) — Z-Image-Turbo text-to-image and FLUX.2 klein reference images on the 4090, plus the LAN photo gallery with a send form.
- bench (personal) — Picks the next art model — candidate models × fixed prompt set, blind swipe voting, per-model metrics (in progress).
- chat (personal) — Nathan's Discord face — daemon commands, brain replies, job enqueue, photo commands, replies routed to the worker.
- ha (personal) — Publishes Jarvis headline sensors (queue depth, current job, loaded model, API spend, GPU temp/power) to Home Assistant …
- image-gen-worker (personal) — Capability adapter over the art service — generates a photo inside a swap window and replies with the PNG path.
- jarvis-photo (personal) — Runs a photo-tagged job as code — forwards it to image.generate, DMs the image, writes the sent marker, queues any follo…
- jellyfin (personal) — Stock Jellyfin media server with NVENC — the day-1 Plex alternative for the Reel plan.
- moshi (personal) — Kyutai's full-duplex speech-to-speech model, the default voice-call engine; runs only in a voice swap window.
- sim-racetrack (personal) — The RAC sim's static page — a top-down B/W race track with an arrow-key car, a fake-camera "CAM" panel, and a logic-gate…
- voice (personal) — STT → brain → TTS pipeline, the browser voice chat and the Jarvis Chat PWA, the HA voice integration endpoint.
- jarvis-homeai (dead) — Presence-aware TTS announcements through Home Assistant; inert until HA_URL/HA_TOKEN are set and the binary is installed…
- kafka (dead) — KRaft single-node Kafka for the (halted 2026-12-12) RabbitMQ→Kafka shadow migration — the topic set that mirrors the AMQ…
- kshadow (dead) — Phase-1 dual-write mirror — binds "#" on the tasks and events exchanges and writes every AMQP delivery to the same-named…

## Configuration

One config file for the whole install — the keys it must carry:

- `owner` — the human this installation belongs to (name/handle used in notes, DMs and board comments).
- `discord.*` — the Discord wiring: bot id, guild id, owner id, and the channel ids (status/notify routes, the reserved chat slot).
- `plane.url` and `plane.org` — the work board instance and workspace the agent updates.
- `lan.addresses` — the box's LAN addresses; every link shown to the owner uses these, never localhost or 127.0.0.1.
- `models.paths` — where model files live on this install (brain GGUFs, iGPU model, capability models).
- `paths.home` — the Jarvis data home: state, job store data, notes, secrets and the deploy tree under it.

`config/models.yaml` and `config/facts.yaml` are the pattern to copy: a
registry plus shared facts, one file, no per-machine overrides. The model
registry is the single source of truth for the model selector, placement
and cost display — adding a model is a change to the file, not a code
change — and shared facts keep one named value several services rely on,
with old values retired in the same file. The single config file follows
the same shape: one committed file per install, values named not guessed,
retired entries kept, and no per-machine override layer.

## Open questions for Nathan

1. DeepSeek super agent trial: run the dsh harness as one more job driver (planned in `docs/work-board/deepseek-superagent-plan.md`), or leave it out of the release entirely?
2. Do the personal services (voice, chat, art/photo, the HA sensor publisher) come back as plugins for other installs, or stay out of the OSS release for good?
3. The RabbitMQ→Kafka shadow migration is halted (2026-12-12): remove the `kafka`/`kshadow` containers and the dead `jarvis-homeai` for good, or keep them for a later attempt?
4. What is the single config file called and where does it live — `config/jarvis.yaml` in the repo, or an install-path file like `/etc/jarvis/config.yaml`?
5. When does the M1 Max join as a cluster node — before the OSS release (so the cluster story ships with two nodes), or after?
6. Postgres job store (JDB, `pgq-*`): migrate before the public release, or ship the file store with the Postgres seam documented and the migration as the first upgrade?