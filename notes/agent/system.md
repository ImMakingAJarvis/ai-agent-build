# system — durable facts about this machine / stack
# One fact per line: `- <UTC ts> <fact>`. Update when a fact changes.

- 2026-10-28T03:23Z Machine: Ubuntu 26.04.1 LTS, glibc 2.43, kernel 7.0.0-38-generic; RTX 4090 (24 GB), 128 GB RAM. Runs as user `agent` (passwordless sudo for system changes). (updated 2026-12: kernel is now 7.0.0-42-generic)
- 2026-10-28T03:23Z The stack is containerized with docker compose (PR #83): one `docker-compose.yml` at the repo root, started by a boot unit. Full service list + health checks in `docs/services.md`.
- 2026-10-28T03:23Z Local brain = llama.cpp server in the `jarvis-engine` container on `127.0.0.1:11434` (serves the `jarvis-brain` model). Model is Qwen3.8 27B Q4_K_M, 128K context, ~48 tok/s, ~18.5/24.5 GB VRAM (details: `docs/local-brain.md`). No separate coder model for now.
- 2026-10-28T03:23Z Jarvis Memory Service = `jarvis-memory` container on `127.0.0.1:8101`. Local vector DB (SQLite + all-MiniLM-L6-v2 ONNX). DB at `~/.local/share/jarvis/memory/memory.db`. Re-scan every 15 min (compose container `jarvis-memory-reindex`; was the `jarvis-memory-reindex.timer` unit). Sources: `job`, `jobs`, `kanban`, `queue`, `repo-doc`.
- 2026-10-28T03:23Z Dashboard = `jarvis-dashboard` on `0.0.0.0:8080` (`/api/pending`, `/logs`, drag&drop queue, job lists). Voice = `jarvis-voice` on `0.0.0.0:8100`. Discord chatbot = `jarvis-chat`.
- 2026-10-28T03:23Z Queue = RabbitMQ in `jarvis-rabbitmq` (AMQP 127.0.0.1:5672, MQTT 0.0.0.0:1883, management 127.0.0.1:15672). Monitoring: Prometheus 9090, Grafana 3000, nvidia/node exporters (3001/9100).
- 2026-10-28T03:23Z Agent data locations: job store `~/.local/share/jarvis/jobs/<id>/` (job.json, state.json, transcript.txt, output.txt); kanban `~/.local/share/jarvis/kanban/{epics,tasks}/`; current job `~/.config/jarvis/current-job`.
- 2026-10-28T03:23Z Home Assistant runs at `http://111.1.2.200/` (HA 2026.10 behind a reverse proxy on port 80; 8123 is NOT reachable from this box). Use the `homeassistant` MCP server for all HA work; REST fallback on `/api`. See the HA section of `~/.claude/CLAUDE.md`.
- 2026-10-28T03:23Z Git: repo `ImMakingAJarvis/ai-agent-build`. Work on `phase-<n>-<slug>` branches, never commit/push to main, open a PR. `gh` needs `GH_TOKEN=$(ghapp-token) gh ...` (the token expires hourly). Never commit secrets.
- 2026-10-28T03:23Z Gotcha — PRs: a job is not done while its PR conflicts with main. `gh pr view <n> --json mergeable` must say MERGEABLE. The usual conflict is `notes/conversations/agent-<date>.md` — keep ALL entries from both sides.
- 2026-10-28T03:23Z Gotcha — the brain engine's Docker image must match the host glibc (2.43); an image built against a different glibc will not run (hit in PR #83).
- 2026-10-28T03:23Z Gotcha — kill throwaway processes by recorded PID or by port, never `pkill -f <path>` (it also kills the live /opt deployment and the running shell).
- 2026-10-28T03:23Z Gotcha — the `sqlite3` CLI is not installed; query `memory.db` (and other SQLite files) with `python3 -c 'import sqlite3; ...'`.
- 2026-10-28T03:23Z Gotcha — HA MCP working endpoint is `/api/mcp` (streamable HTTP); the old `/api/mcp_server/sse` path 404s on this HA version.
- 2026-10-28T03:57Z FreeToken: /home/agent/ftvenv = 0.2.1 editable from /home/agent/freetoken (bench venv); /opt/freetoken-venv = old 0.1.1 still referenced by stopped jarvis-moe-engine.service (port 11435); bench profiles in ~/.cache/freetoken/benchbw/
- 2026-10-28T04:21Z jarvis-voice (docker) needs BOTH: port 8443 published AND ~/.config/jarvis/tls bind-mounted ro (uid 1001 == container user == cert owner) or voice_service.py falls back to plain HTTP :8100 and every browser mic is silently blocked. Cert SAN holds the box IP — rerun scripts/gen_voice_cert.sh after an IP change, then docker compose up -d voice.
- 2026-10-28T04:39Z In the docker stack, containerized Go services reach the brain via ENGINE_URL=http://engine:11434 (compose network), NEVER localhost:11434. models.NewClient() prefers ENGINE_URL then OLLAMA_URL then localhost — any new brain client must do the same or it dead-ends on localhost inside a container.
- 2026-10-28T05:06Z HA Assist-pipeline config is NOT exposed over REST/WS from the build box (/api/assist_pipeline -> 404, assist_pipeline/list -> unknown_command); STT/pipeline fixes need HA-box access (SSH/Supervisor). VPE satellite = assist_satellite.home_assistant_voice_09897c_assist_satellite; wake word 'Hey Jarvis'; 'Jarvis' pipeline -> jarvis_voice HTTP agent at 111.1.2.27:8100. HA logbook is in-memory and cleared on HA restart (no history add-on), so recent satellite state must be read from /api/states last_changed or captured history.
- 2026-10-28T05:36Z HA 'homeassistant' MCP server works from this box (GetLiveContext + device control) but exposes no stt entities and no STT/Assist-pipeline config; /api/assist_pipeline REST 404; WS assist_pipeline/* unknown_command (HA 2026.9.4)
- 2026-10-28T06:26Z Kanban (~/.local/share/jarvis/kanban/, internal/kanban, dashboard :8080 /api/kanban/*) had NO comment system as of 2026-10-27 (Task model had no comments field, no comment API/CLI) — SHIPPED 2026-11-12 (PR #247): store + dashboard API/UI + `jarvis-kanban comment`, comments in ~/.local/share/jarvis/kanban/comments/, indexed in the vector graph
- 2026-10-28T06:50Z Kanban board: dashboard :8080 has POST /api/kanban/epics {title,description} and POST /api/kanban/tasks {epic_id,title,content,priority,model}; the store is purely file-backed (~/.local/share/jarvis/kanban/) and auto-links epic task_ids in task-creation order, so direct JSON edits are safe
- 2026-10-28T07:19Z 7800X3D iGPU is live on this box: PCI 1002:164E (Raphael Mendocino, RDNA2), card0/renderD129, Vulkan device Vulkan1; agent user is in video+render groups; measured decode bandwidth ~27 GB/s (~45% of CPU, ~1/37 of 4090). Brain runs in the docker compose container jarvis-engine on the 4090 at port 11434 — the jarvis-engine systemd unit was removed 2026-11-06 (PR #184; the 'inactive by design' note is stale)
- 2026-10-28T10:21Z Dashboard plan upload: POST /api/plans (multipart file/title/class/priority) saves to <dataDir>/plans/plan-<slug>-<ts>/<file> (20MB cap, name sanitized) and ingests agent job with same id: class build, priority 10, source 'plan', effort high; GET /api/plans + /html/plans-section list plans with job status. Worker recipe: ids <plan-id>-N, priority descending from 30, -depends chains, one shared branch, kanban epic+tasks, Discord notify.
- 2026-10-28T20:11Z cmd/worker runs in the jarvis-stack compose as the jarvis-worker container; to verify it runs merged code, compare 'docker image inspect jarvis/worker:local' build time vs the PR merge time (container start time alone is not proof)
- 2026-10-28T20:30Z art port 8120 is LAN-bound (0.0.0.0) since 2026-10-28 — gallery http://111.1.2.27:8120 (GET / page, /img/<name>, /images w/ sidecar prompt/seed meta); GOTCHA: docker compose restart does NOT re-apply port bindings — use up -d to recreate
- 2026-10-28T21:00Z !restart (jarvis-chat) writes ~/.config/jarvis/restart-signal, consumed by the agentjob signalWatcher in jarvis-jobs run; agent-run clears a stale one before each round; go is at /usr/local/go/bin — run install scripts with sudo env PATH=$PATH
- 2026-10-28T23:01Z agent-run-restart helper (PR #102): transient agent-run-restart-later unit defers service restart until current-job clears; armed via jarvis-jobs restart or !restart-service; env overrides AGENT_RUN_UNIT/JARVIS_CONF for testing
- 2026-10-28T23:26Z jarvis-engine-igpu now enabled/always-on: Qwen2.5-3B on the iGPU, OpenAI chat on :11435 (loopback first, 0.0.0.0 since 2026-11-03), ask it via jarvis-helper (~13s prompt + ~13 tok/s); model swap = replace /opt/jarvis-igpu/models/jarvis-igpu.gguf + `docker compose restart engine-igpu` (compose container; was a host unit); context brief = scripts/jarvis-helper-context.md via install_helper.sh
- 2026-10-29T01:20Z redis:7 compose service (jarvis-redis, 127.0.0.1:6379, AOF) carries live job streams jarvis:job:<id> (MAXLEN 20k, 24h TTL); dashboard uses JARVIS_REDIS=redis://redis:6379 in-container; host runners default to 127.0.0.1:6379. Runner now outputs stream-json (transcript.txt is JSON lines; summaries show the result event text).
- 2026-10-29T03:46Z Dashboard runs in a docker container (image jarvis/jarvis-dashboard:local, compose service 'dashboard', :8080). The host systemd unit jarvis-dashboard cannot bind :8080 while the container is up — deploy with 'docker compose build dashboard && docker compose up -d dashboard' from the repo root, not by installing a host binary
- 2026-10-29T04:53Z jarvis-stack-status (scripts/, installed /usr/local/bin) = running containers + loaded models; engine discovery is dynamic from /proc llama-server cmdlines, cgroup attribution to container/unit; helper context HAS a repo source: scripts/jarvis-helper-context.md + scripts/install_helper.sh (both verified in scripts/ 2026-11-17; the 10-29 'missing' note was wrong)
- 2026-10-29T05:21Z Chat runs in Docker only; host jarvis-chat.service is a disabled fallback that install_chat.sh manages (starts it only when the chat container is down). Never run both — same bot token doubles every DM. agent-run's pause-watcher treats a running chat container as chat-running.
- 2026-10-29T07:59Z llama-bench in the /opt/jarvis-igpu/bin Vulkan build reports CPU prompt processing ~75× too high (3B pp512: 3674–3858 reported vs 45–49 real, measured via llama-server `prompt eval time`); CPU tg and GPU numbers are fine. 3B on this box: decode CPU 22.9 / iGPU 13.55 tok/s; prefill iGPU 116.7 / CPU 45–49 tok/s
- 2026-10-29T22:29Z Prometheus scrape targets pinned to container names (compose service aliases can vanish on container recreation); iGPU engine now --ctx-size 32768 (512MB VRAM, weights/KV in shared RAM, 3B prefill ~117 tok/s); igpu driver env IGPU_MODEL/IGPU_URL/IGPU_CONTEXT_TOKENS; Runner.Finish no-ops on ready jobs (!restart guard) - set state.json directly to close duplicates
- 2026-10-30T00:33Z jarvis-art (:8120) active model = Z-Image-Turbo (Tongyi-MAI 6B T2I DiT, ZImagePipeline, bf16, guidance_scale=0); API POST /generate takes only prompt/seed/size/steps — text-to-image only, NO reference-image/img2img input. img2img would need a different model (e.g. Z-Image-Edit) + service code changes (job chat-1793307525-a7df)
- 2026-10-30T03:44Z jarvis-bench (t2i bench harness, PR #117): compose service 'bench' reuses jarvis/art:local image; /health 200 active / 503 while /var/lib/jarvis/bench.disabled exists (self re-enables ~30s after rm); DB ~/.local/share/jarvis/bench/bench.db; imgs/weights /var/lib/jarvis/bench/{imgs,models}; deploy point /opt/jarvis-bench (scripts/install_bench.sh)
- 2026-10-30T07:07Z Grafana provisioned datasource URLs (access: proxy) resolve inside the jarvis-grafana container — must be compose service names (http://prometheus:9090), never localhost; same class as the pinned Prometheus scrape targets
- 2026-10-31T10:41Z Plane CE (2026 build, Caddy-fronted uvicorn) at http://111.1.2.222:8088 on NAS TempleOfTime (111.1.2.222): external API = /api/v1/ with X-Api-Key header (Authorization: Bearer 401s 'not provided' - verified in makeplane/plane source api/middleware/api_authentication.py); session API = /api/ (cookies); routes workspace-scoped /api/v1/workspaces/<slug>/projects/<id>/work-items|states|labels|members; no DNS name, no /api/schema. NAS: SMB guest disabled, NFS closed, no creds on AI box; Plane key at /home/agent/planekey.txt (Nathan's admin account, 42-char plane_api_ key)
- 2026-10-31T18:47Z Plane env lives in ~/.config/jarvis/agent.env: PLANE_URL=http://111.1.2.222:8088 (plane.nathan.homes has no DNS record as of 2026-10-31), PLANE_API_KEY = Nathan's admin account plane_api_ key; handoff file /home/agent/planekey.txt is 5 blank lines + the 42-char key on the last line
- 2026-11-01T01:44Z Plane (this NAS build): webhook management is session-API only at /api/workspaces/<slug>/webhooks/ (workspace-admin, no v1 routes); webhook body has NESTED state/labels objects and a "project" field (not bare ids/project_id) — verify signatures over the exact raw body; plane-bridge needs PLANE_BOT_EMAIL/PLANE_BOT_PASSWORD for its webhook session; project membership requires workspace membership (Nathan's admin invite is still pending in the Plane UI)
- 2026-11-01T03:09Z Old kanban board retired 2026-10-31: jarvis-dashboard.service stopped + disabled + /var/lib/jarvis/dashboard.disabled (it crash-looped because :8080 is held by t2i-bench docker). Work now lives in Plane project AAB: 8 epic-labeled items + 52 sub-items, each with a 'migrated-from: old-board epic=/task=<uuid>' marker in the description (cmd/board-migrate is idempotent on those markers; Plane rate-limits v1 writes -> 429 backoff built in). Old board data untouched on disk (~/.local/share/jarvis/kanban) - history migration still possible.
- 2026-11-01T04:40Z Plane (NAS) build role scheme: plain project member add grants viewer (role 5); role 20 = editor (can edit work items); role 10/30/40 and names viewer/editor/admin are rejected by the members serializer. Admin (nathan219) accepted the workspace invite, so bridge live test's human-edit half now runs.
- 2026-11-01T06:58Z Plane (self-hosted, :8088): deleting a parent work item cascade-deletes its children; client-side 429 retry lives in plane.Client.do/doList (30 s, <=10); project names reject . : + ( ) & - , @ ! # % * = ? ; ^ { } | (work-item names don't); new projects auto-create 5 default states
- 2026-11-01T09:05Z plane-epic create is the only Plane project-creation path; planeepic.EnsureProject resolves by name/identifier before creating so a re-run can't double a project. No ongoing task-sync script exists — task sub-items are made in the Plane UI now and by future Phase B4 (which must create them in the epic's project).
- 2026-11-01T09:27Z Port collision: jarvis-moe-engine (Qwen3.8 Flash Next, ft serve) and jarvis-engine-igpu both pin 11435 — only one can run at a time (moe unit stopped as of 10-26)
- 2026-11-01T10:20Z Plane rate-limits the shared bot API key (429, 30s pauses inside plane.Client): two concurrent v1 bursts (e.g. bridge startup catch-up + plan-label sync) push it over the limit. plane-bridge now runs the plan-label sync after the startup catch-up; live Plane tests across packages serialize via /tmp/jarvis-plane-live-test.lock (plane.AcquireLiveLock, stale 10min).
- 2026-11-01T21:19Z internal/fit: Live reads free VRAM via nvidia-smi --query-gpu=memory.free (MiB, emptiest GPU) and free RAM from /proc/meminfo MemAvailable (kB); Decision is free>=needed so exact-fit counts as fits; cloud models (0/0) always fit
- 2026-11-02T04:57Z placement: iGPU/cpu check ram_gb (iGPU shares system RAM); run: override must name the model's own home/fallback and be usable else Blocked, never re-routed; run: labels only for detected box locations, never run:cloud; Detect runs once at bridge start
- 2026-11-02T05:49Z AMQP gotcha: the main queue Consumer shares one channel, so its Qos(1,0) prefetch=1 is a single delivery slot across ALL four priority queues — parallel queues need a dedicated channel per consumer (Conn.NewChannel), which the A6 LocationWorkers use
- 2026-11-02T11:32Z RabbitMQ priority queues MUST be declared with the x-max-priority arg, NOT x-priority. A classic queue declared with x-priority is plain FIFO and silently drops the per-message priority property. Live queues: voice=10, coding=5, background=10 (x-max-priority). Re-declaring an existing durable queue with different args raises PRECONDITION_FAILED, so migrate (delete+recreate) before restarting the worker.
- 2026-11-02T18:59Z plan worker deployment (B2): compose mounts host config/ ro at /config in jarvis-worker (WORKER_MODELS_FILE=/config/models.yaml); ENGINE_URL/OLLAMA_URL override the registry's host-local endpoints for in-container use (registry endpoints are localhost:*); FrontEnd default jarvis-igpu.gguf (JARVIS_FRONTEND_MODEL to change); plan jobs are mutex-serialized (one big model in VRAM) and the worker resolves their agentjob store entries to done/failed since plane-bridge ingests them as ready
- 2026-11-02T21:12Z worker container: prompts/ mounted at /prompts and the repo read-only at /repo (WORKER_PROMPTS_DIR/WORKER_REPO_ROOT); planning pipeline loads prompts+schema at startup, a missing prompts dir disables the plan handler (plan jobs fall back to the agent-run loop); pipeline Reviewer is unset in prod until the cloud spend cap decision
- 2026-11-03T00:19Z Plane: commenting on a work item requires project membership with at least the editor role — a plain v1 member add grants viewer (role 5), which 403s on comment POST; add with role 20
- 2026-11-03T17:41Z Engine token/decode ground truth: jarvis-engine serves Prometheus /metrics (llamacpp:prompt_tokens_total, llamacpp:tokens_predicted_total, llamacpp:prompt_seconds_total, llamacpp:tokens_predicted_seconds_total, llamacpp:prompt_tokens_cached_total, gauges llamacpp:predicted_tokens_seconds/prompt_tokens_seconds) when started with --metrics; Prometheus job llama_engine scrapes jarvis-engine:11434. The worker's model_* counters only count its queue 'generate' jobs — all agent/chat traffic hits the engine directly (ANTHROPIC_BASE_URL=11434) and is invisible to the worker. PromQL gotcha: metric names with colons must be UNQUOTED (rate(llamacpp:x[5m])); a quoted name parses as a string constant on Prometheus 2.53.
- 2026-11-03T18:17Z iGPU engine (jarvis-engine-igpu) now binds 0.0.0.0:11435 (was loopback) so stack containers reach it via host.docker.internal — needed for the voice/chat busy fallback
- 2026-11-03T18:41Z jarvis-dashboard is back as a docker container serving the kanban API on :8080 (t2i-bench moved to 127.0.0.1:8121); POST /api/kanban/epics|tasks works. NAS TempleOfTime still has no SMB/NFS access from the AI box (SMB guest off, NFS closed) — blocks Reel job -1 (Jellyfin baseline needs the real library; job asks Nathan for a share+creds).
- 2026-11-03T20:08Z NoBrakes state lives in the stack redis (jarvis-redis): nobrakes:auto_mode on/off (fail-safe off) + nobrakes:nightly_flag = UTC date of last enqueued nightly window ("" = never); idempotency gate for task 5; Go store in internal/nobrakes
- 2026-11-03T21:29Z go-redis v9.23: Options.MaxRetries 0 means DEFAULT (3), -1 means none; its pool dial-retry log lines go through a global internal.Logger (no per-client logger, no Options.Logger field), so the only per-process lever is logging.Disable()/SetLogLevel — for a per-iteration probe, MaxRetries=-1 is the clean fix
- 2026-11-03T22:01Z NoBrakes control surface: !automode on/off in the jarvis-chat daemon (cmd/jarvis-chat/automode.go) is the owner's on/off for the nobrakes:auto_mode Redis flag; owner-only by construction (chat layer fires the hook only for the owner DM, like !pause/!restart). Docs: docs/nobrakes/redis.md.
- 2026-11-04T00:46Z full-auto deploy gotcha: the loop calls 'jarvis-jobs fullauto' each iteration; an installed jarvis-jobs older than PR #143 has no such subcommand, and the loop treats that as off (safe). After merging #143, deploy = rebuild+install jarvis-jobs, install_agent_run.sh, rebuild chat container for !fullauto.
- 2026-11-04T10:05Z superagent driver: /usr/local/bin/superagent runs queued jobs with driver=superagent (agentjob defaultCommand execs it); SUPERAGENT_MODEL pins the engine model (else LOCAL_MODEL→jarvis-brain); reboot mid-round re-queues the job, there is no conversation to resume
- 2026-11-04T17:46Z jarvis-board (Go, /usr/local/bin, root-owned — reinstall with go build + sudo install) now has 'state <item> <State> [msg]' and 'done <item> [msg]' subcommands; state names match case-insensitively
- 2026-11-04T17:57Z fullauto deploy done (resolves the 00:46Z gotcha): /usr/local/bin/jarvis-jobs + /usr/local/bin/agent-run now carry #143/#145/#146; the loop runs the next ready job unattended when nobrakes:full_auto=on (spec driver, -auto marker, idle-poll on empty queue) and asks otherwise. Chat compose service is 'chat' (container jarvis-chat): docker compose build chat && up -d chat. A mid-round 'agent-run-restart' (no --now) arms agent-run-restart-later, which restarts the unit once current-job clears
- 2026-11-04T18:54Z Jellyfin 12.x API: routes at root (no /api prefix), auth via 'Authorization: MediaBrowser Client=...,DeviceId=...,Token=...' header, libs via POST /Library/VirtualFolders?name=&collectionType=&paths=, HW accel in config/encoding.xml (HardwareAccelerationType=nvenc); creds in /home/agent/.config/jarvis/jellyfin.env. Drives: /mnt/ssd1t = 1TB ext4 (nvme0n1, agent:nathan), /mnt/windows = 2TB NTFS ro (nvme1n1p3, for NAS backup).
- 2026-11-04T20:01Z Steam: runs as nathan, client at /home/nathan/.local/share/Steam (Big Picture = steam://open/bigpicture, uimode=4); single library at .../Steam/steamapps (288G, 13 games) deleted 2026-11-04 (job chat-1793821235-c342) — client+config kept, libraryfolders.vdf intact, games re-download on demand. Kill it via pgrep -u nathan -f '<steam path>' + kill by PID (pkill -f would also match the agent's own shell).
- 2026-11-04T20:23Z Any container that dials the NoBrakes/job-stream Redis must set JARVIS_REDIS=redis://redis:6379 (compose service name): agentjob.StreamAddr() defaults to redis://127.0.0.1:6379, which inside a container is its own loopback, not the host — that silently broke !automode/!fullauto in jarvis-chat until 2026-11-04 (PR #155)
- 2026-11-04T20:34Z Spare NVMe drives: nvme0n1=1TB 980 PRO ext4 /mnt/ssd1t (agent:nathan), nvme1n1=2TB 990 PRO NTFS mounted ro at /mnt/windows (Grafana #153) and /mnt/win-backup (NAS backup); nvme2n1=system disk. Both spares SMART PASSED 2026-11-04; smartctl needed 'sudo apt install smartmontools' (was not installed).
- 2026-11-05T06:07Z plane-epic create: flags must come BEFORE the title (Go flag stops at the first positional); project name gets sanitized (dots/parens become spaces) but the epic item keeps the raw title
- 2026-11-05T09:28Z deployed /usr/local/bin/agent-run now matches repo (456 lines): checkpoint choices include Full auto/Auto mode/Keep going next to Local model/iGPU model/Sonnet/Super agent/Skip/Stop; running loop picks it up on next systemd restart — swap is safe mid-round because bash holds the parsed while-loop body in memory
- 2026-11-05T11:43Z jarvis-chat DM reply handling: onMessage fetches the MessageReference target (attachReply, 5s, fail-open) and withReplyContext prepends 'You are replying to <author>: <content>' to the chat turn only — Classify/RAG/history/log keep the owner's literal words
- 2026-11-05T14:57Z VRAM split on the 4090 (24.5GB): native jarvis-engine (122880-ctx work slot) holds ~16GB + duplicate Docker 'engine' container ~3GB, leaving ~2.4GB free; the art DiT needs a transient ~11.5GB burst, so a photo only completes when the brain KV is released (between rounds). 127.0.0.1:11434 was owned by the NATIVE engine at the time (the Docker engine's host port publish failed — port taken); the chat daemon uses engine:11434 inside compose. SUPERSEDED 2026-11-06/11: the native unit was removed (PR #184, the compose jarvis-engine is the only brain — see the 2026-11-08 lines) and photo windows are opened/closed by the resourced window controller (EVB-27, 2026-11-11), not by waiting for brain-KV release between rounds.
- 2026-11-05T16:33Z brain engine (llama.cpp :11434) has NO image support (no mmproj): any job whose agent Reads/views a .png/.jpg 500s with 'image input is not supported' — recurring, ~5 jobs hit it (e.g. chat-1793834731-6904, chat-1793743290-cc0a, chat-1793507525-fb6d, plan-jarvis-model-downloader-2/3). Fix = load an mmproj on the engine.
- 2026-11-05T21:53Z jarvis-watchdog.service (User=agent) is live: probes brain :11434 / iGPU :11435 / engine+rabbitmq+worker containers / agent-run 'failed' state; restarts dead ones, 3/hour cap then Discord escalation; 'jarvis-watchdog maintain <dur>' opens a TTL window that suppresses brain restarts (bench jobs must call it before stopping the engine); log: ~/.local/state/jarvis/watchdog.log; state: ~/.local/state/jarvis/watchdog/ (agent.log byte offset). Gotcha: llama.cpp brain needs minutes to load — an active-but-not-serving unit gets a 10-min grace before restart.
- 2026-11-05T21:53Z Known corruption case: 0-byte mqtt_retained_*.dets in the rabbitmq_data volume makes RabbitMQ crash-loop with 'not_a_dets_file' (took down jarvis-worker/jarvis-ha 28h on 2026-11-04). Fix: back up + remove the 0-byte dets, docker restart jarvis-rabbitmq (backup from that incident: /var/lib/jarvis/backups/rabbitmq-dets-20261105/). Watchdog escalates persistent rabbitmq crash loops with this pointer.
- 2026-11-05T21:53Z DUAL BRAIN DEPLOYMENT (unresolved, needs Nathan's call, doc §4): host 127.0.0.1:11434 is served by the systemd jarvis-engine unit since 23:18 Nov 4, while the compose jarvis-engine container is a zombie (Up, no network, ~3GB VRAM) so engine:11434 is unresolvable in-stack — worker model-info polls fail, chat/ha/voice LLM calls to engine:11434 fail (chat's iGPU fallback only triggers while a job is running, so Discord chat LLM is dark when the queue is idle). Options: A) compose container canonical (stop+mask unit, compose up -d engine when no round runs), or B) unit canonical (retire compose engine, containers use host.docker.internal:11434, unit binds 0.0.0.0). Watchdog escalates this state, never auto-heals it. RESOLVED 2026-11-08: option A — compose container canonical, host systemd unit removed (PR #184), zombie cleared; see the 2026-11-08T22:02Z entry. (Marked 2026-12-09, audit-2026-12-02 A1.)
- 2026-11-05T22:38Z docs/system-frame.md is the single frame doc for the whole stack (2026-11-05): check it first for 'what is connected to what'; it flags the live deviations (zombie engine container, wake-queue off, voice auth off) — keep it current when the stack changes
- 2026-11-06T02:20Z jarvis-swap installed at /usr/local/bin/jarvis-swap (status/out/in/handoff, log ~/.local/state/jarvis/swap.log); /usr/local/bin/jarvis-jobs rebuilt — 'next' is driver-aware (skips jobs whose engine's /health isn't 200, leaves them ready) and requeue takes -driver/-class/-priority (flags BEFORE the id). Photo swap window = two igpu-driver fix jobs (out/in) around the photo jobs; maintain deadline is the hard re-arm. Docs: docs/brain-swap.md + 'Brain swap' section of the agent CLAUDE.md (installed).
- 2026-11-06T03:30Z RabbitMQ image queue is live on the broker (durable, x-max-priority 10, bound image.#); worker+dashboard must be rebuilt from the branch to consume it — until then messages just accumulate
- 2026-11-06T04:48Z Every round prompt now starts with a MACHINE SNAPSHOT from jarvis-stack-status (containers, loaded engines+VRAM, host RAM/load/disk, agent-run/jarvis-watchdog/plane-bridge/task-runner states, job-queue counts, swap window). Treat it as current machine state; do not re-discover layout. gh-pr-wait <n> polls PR mergeability every 15s: exit 0=MERGEABLE, 1=CONFLICTING, 2=merged/closed, 3=timeout.
- 2026-11-06T08:46Z jarvis-mq: flow.* queues are on-demand (not in definitions.json); publish refuses unknown non-flow queues; delete refuses worker-owned queues; message ids mq-<unix>-<random> because worker reuses the id as agent-job id
- 2026-11-06T08:51Z flow.e2e-wake E2E payload's image=/var/lib/jarvis/art/out/e2e.png is synthetic test data — no such file; the E2E exercises queue plumbing, not artifact generation
- 2026-11-06T11:14Z RabbitMQ restart kills long-lived AMQP consumers silently: queue.Conn.IsClosed only reports our own Close — use Conn.Dead (amqp IsClosed) for dead-peer detection. plane-bridge now relays publishers (30s connect retry + watchConn Reconnect); task-runner LocationWorker re-subscribes on closed deliveries channel (reconnect+redeclare, 5s backoff, pause flag survives). Broker container restarts are not rare — the Nov 5 one stranded TST-3 for ~15h.
- 2026-11-06T15:25Z Photo window: the agent-run loop owned the swap bracket for photo-tagged jobs (between rounds) — SUPERSEDED 2026-11-11 by the resourced window controller (EVB-27: resourced 30s tick opens/closes the window via jarvis-swap out --for/in; the agent-run bracket was removed). Auto-close is gated on marker ~/.config/jarvis/photo-window (written on successful out) so manual windows without a photo batch are never touched; jarvis-jobs photo-ready lists the batch. Deployed 2026-11-06 with deferred service restart; old binary at /usr/local/bin/jarvis-jobs.bak-20261106
- 2026-11-06T15:33Z jarvis-jobs finish <id> <exit-code>: second arg is the agent exit code — 0 marks the job done, non-zero marks it failed. Pass 0 when finishing a successful job (2026-11-06: passed 1, job went failed, corrected with finish 0)
- 2026-11-06T17:38Z Jellyfin 12.x API (verified 2026-11-06): unwatch is DELETE /Users/{uid}/PlayedItems/{id} (POST ?isPlayed=false is a SILENT NO-OP in 12.x -> item stuck Played:true); play commands bind from the QUERY string (POST /Sessions/{sid}/Playing?playCommand=PlayNow, only PlayNow/PlayShuffle; the 4-segment Playing body report is a 400); mid-playback progress is attached to a REAL active session (a bare session-less POST to the 3-segment /Sessions/Playing/Progress returns 204 but marks the item played instead of persisting a mid-position). Reference: docs/reel/jellyfin-baseline.md.
- 2026-11-06T23:09Z host jarvis-photo installed at /usr/local/bin/jarvis-photo (scripts/install_photo.sh, atomic cp+mv); jarvis-chat container rebuilt to carry the enqueue code (docker compose build chat && up -d --force-recreate chat); photo jobs are photo-TAGGED (class is build/fix) so the window controller brackets the batch — key off the tag, not the class (was the agent-run photo-window watcher before EVB-27 moved it to resourced, 2026-11-11)
- 2026-11-06T23:47Z Dashboard queue API (PR #180): GET /api/queue bands = [photo, ...3 class bands]; the photo band is display-only (no drag, excluded from reorder exactly-once). POST /api/queue/edit {id,title,instructions} edits ready jobs only; for photo-tagged jobs the instructions field is written to the photos/<id>.prompt sidecar and job.json keeps its generic instructions. Store.Edit is ready-only.
- 2026-11-07T01:00Z Go 1.26: a bare {{template "name"}} call runs the called template with NIL data, not the current dot — pass . explicitly (text/template doc.go: 'executed with nil data'). Also html/template parses double braces inside HTML comments, which breaks the template — keep braces out of template comments. Verified on go1.26.2.
- 2026-11-07T01:13Z Go 1.26 (installed here: 1.26.2) changed text/html/template: a bare {{template "name"}} call now executes with NIL data, not the current dot — pass . explicitly ({{template "name" .}}) or the section renders empty. Also html/template parses double braces inside HTML comments, so keep them out of template comments.
- 2026-11-07T02:05Z Photo window can strand the brain: if photo jobs fail and the re-flip errors, the maintenance window stays open to its deadline. Fix: jarvis-swap in. 'jarvis-engine container exited' in the stack snapshot is the brain itself — the compose container is the only brain (the 'legacy container, not the brain' note is stale; see the 2026-11-08 lines).
- 2026-11-07T02:36Z jarvis-swap and jarvis-watchdog live in /usr/local/bin, installed from the repo (scripts/jarvis-swap, scripts/jarvis-watchdog — both verified in scripts/ 2026-11-17; the 'not the repo' note was wrong); both manage the brain via docker stop|start jarvis-engine — keep it that way
- 2026-11-07T03:02Z Open-PR mergeability: check each PR's baseRefName before fixing conflicts — PR177 (reel-gate1-decisions) targets phase-reel (stacked on PR #178), not main; merging main into it does nothing for its CONFLICTING state. Reel series PRs are stacked on phase-reel.
- 2026-11-07T04:00Z Repo Go files are NOT gofmt-clean under go1.26.2 (HEAD's queue.go/dashboard.go fail gofmt -l) — match each file's committed alignment, don't reformat whole files; gh on this box uses -F/--body-file, not --description-file
- 2026-11-07T11:34Z token-ledger container (jarvis-token-ledger:9102, compose) accumulates llamacpp token counters from brain 11434 + iGPU 11435 across restarts into ~/.local/share/jarvis/token-ledger/state.json, exposed as jarvis_tokens_total; Prometheus retention now 180d; grafana/dashboard.json is file-provisioned (grafana/ mounted RO, live-reloads in ~30s — no restart needed for dashboard edits); iGPU engine unit has --metrics
- 2026-11-08T02:41Z Append-only notes files can carry a trailing blank line after a bullet (left by earlier merges); union-merge scripts must strip trailing blanks INSIDE entries before keying or identical bullets dedupe-fail and duplicate. /tmp/prfix/resolve_merge.py does this in both modes (2026-11-08).
- 2026-11-08T03:06Z 2026-11-07: brain is the docker compose container jarvis-engine (:11434) ONLY — the host jarvis-engine systemd unit was removed 2026-11-06 (PR #184) and the repo's scripts/jarvis-swap is now reconciled to docker (was still the systemd version; reinstalling it would have resurrected 'systemctl start jarvis-engine'). Legacy ollama.service (old CPU-only helper, superseded by jarvis-engine-igpu) is disabled — no auto-start path to a systemd brain remains. Any note or script saying the brain is/should be a systemd unit is stale: brain stop/start is docker stop|start jarvis-engine (manual, without swap state: docker compose stop|start engine)
- 2026-11-08T05:54Z Editing /usr/local/bin/agent-run needs an agent-run restart to take effect: the running loop keeps its old script inode (replace by unlink+copy, not cp-over). Never restart agent-run during a round — KillMode=control-group kills in-flight rounds; schedule the restart after the round (e.g. one-shot service).
- 2026-11-08T07:18Z Dashboard machine panel reads: brain/igpu via /v1/models (igpu from container = host.docker.internal:11435 via host-gateway), art :8120 /health, VRAM from nvidia-exporter:3001 nvidia_gpu_mem_{used,total}_mb, swap state from $JARVIS_CONF/photo-window marker + swap.log '=== swap IN|OUT (' events (skip 'complete' lines)
- 2026-11-08T11:25Z job drivers: local (brain), igpu (3B helper), sonnet, opus, superagent — sonnet & opus run the paid claude API (claude --model sonnet|opus, pinned by AGENT_STAGE2_MODEL / AGENT_OPUS_MODEL); opus added 2026-11-08 (PR #194); local stays the default
- 2026-11-08T11:32Z Squash merges leave remote branches unmerged-in-git (git branch -r --no-merged shows 16 as of 2026-11-08); they are leftovers, not pending PRs — check PR state before assuming a branch has work
- 2026-11-08T13:24Z docker on this box: group names unresolvable in compose (group_add needs numeric GIDs, e.g. 44=video 990=render); /dev/dri for Vulkan containers needs devices: (a bind mount leaves nodes outside the cgroup device whitelist so open() is denied); compose restart does NOT apply changed env — use up -d to recreate. iGPU in-container is Vulkan0 (no NVIDIA ICD), on-host Vulkan1.
- 2026-11-08T13:50Z All owner-facing links must be reachable from the LAN (no localhost/127.0.0.1 — from another machine, localhost opens the viewer's own box): art gallery default is now http://111.1.2.27:8120 via internal/art DefaultGallery, loopback stays for local API clients (PR #200). All UI dates/times use moment and show the viewer's correct local timezone (Nathan 2026-11-08); the art gallery page now does (moment 2.30.1 CDN + toLocaleString fallback); dashboard panels still print UTC strings = follow-up under this rule
- 2026-11-03T19:19Z Kanban board (internal/kanban, :8080) is planning/tracking only — task priority is read solely by the dashboard, NOT the worker/agentjob scheduler. To change what runs next, enqueue into the agentjob run queue (jarvis-jobs add); it orders by band(fix>build>background) then priority desc then age, and Next() respects depends_on (a dep must be status done).
- 2026-11-08T15:02Z Worker runs as docker container jarvis-worker (jarvis/worker:local, built from the repo tree via 'docker compose build worker && docker compose up -d worker') — the host unit scripts/jarvis-worker.service is a legacy rollback path, not installed. Photo sidecars live in ~/.local/share/jarvis/photos/<id>.{prompt,sent,followup}; a Ready photo-tagged job in the real queue opens the swap window (watcher), so test photo enqueue only in a temp JARVIS_DATA_DIR.
- 2026-11-08T16:44Z Plane epic numbering: plane-epic create makes the epic item consume sequence 1 (EVB-1 = epic), so task cards start at EVB-2; each EVB job creates its own Plane card at start (Reel precedent). plane-epic flags must precede the positional title (Go flag parsing).
- 2026-11-08T16:54Z Plane comments API is project-scoped: /workspaces/jarvis/projects/<proj>/work-items/<item>/comments/ (workspace-scoped path 404s); list body is in comment_html. jarvis-board prefixed display ids (EVB-2) resolve the right project.
- 2026-11-08T17:15Z jarvis-swap + agent-run are /usr/local/bin copies installed by scripts/install_agent_run.sh (jarvis-swap added 2026-11-08); the jarvis-jobs binary is still installed by hand (go build + cp) — drift risk, no installer
- 2026-11-08T18:36Z plane-bridge ignores webhooks whose actor is its own bot (jarvis-bot2): cards created via the Plane API are picked up only by the 5-minute catch-up sync
- 2026-11-08T18:36Z git worktree gotchas (task-runner re-run path): 'git worktree add <path> <branch>' is fatal exit 128 if the path already exists (check 'worktree list --porcelain' first and reuse); os.RemoveAll of a worktree dir leaves its registration, so 'git branch -D' refuses until 'git worktree prune'
- 2026-11-08T18:36Z task-runner systemd unit has no WorkingDirectory, so the service cwd is /: any subprocess in task-runner must set cmd.Dir explicitly (acceptance checks ran in / until the 2026-11-08 fix)
- 2026-11-08T18:57Z EVB plan PLAN-event-driven-brain.md status table is stale for P0.2: all six Phase 0 branches merged before the plan snapshot (PR #162 phase-full-auto-cmds, #163 fix-reply-context, #164 fix-photo-gen, #165 fix-worker-failsafe, #166 docs-system-frame, #169 fix-image-queue). Later EVB jobs: verify merge status with git merge-base --is-ancestor <branch> origin/main, don't trust the plan table.
- 2026-11-08T22:02Z Zombie engine RESOLVED (job plan-event-driven-brain-1794016330-7, EVB-7): Nathan chose option A — compose container canonical (keep). It was already the deployed state since 2026-11-06 (PR #184 removed the host jarvis-engine unit; the compose jarvis-engine is the only brain, on-stack with the engine alias + 127.0.0.1:11434 mapped). Verified 2026-11-08: no jarvis-engine unit in systemd, engine:11434 answers in stack, Prometheus llama_engine target up. Docs updated: system-frame.md §1/§2/§3.2/§5.2/§8, local-brain.md. No config change needed — the deployed state already matched A.
- 2026-11-08T22:08Z EVB-7 branch audit (job plan-event-driven-brain-1794016330-7): `git branch -r --no-merged origin/main` = 13 branches, ALL test-merge clean against origin/main (2026-11-08). Deliberately left open: blue-square-11-08 (open PR #202); epics/TST-4 (TST E2E series epic branch — series complete at TST-5, only a 2-line marker note ahead of main, no PR); feat-dashboard-machine-panel-11-07 (squash-merge leftover, #192 merged 11-08, work in main); fix-brain-systemd-leftovers-11-07 (squash-merge leftover, #190 merged 11-08, work in main); fix-gallery-lan-url-11-08 (open PR #200); fix-igpu-container-11-08 (open PR #199); notes-automode-11-08 (open PR #203, notes-only); notes-conflict-prevention-11-08 (open PR #196, notes-PR policy); notes-only-11-08 (open PR #197, notes-only); phase-event-driven-brain (open PR #205 — EVB series in progress, the shared branch of plan-event-driven-brain); phase-pwa-mic-autostop (PR #79 closed unmerged, kept as record); phase-token-ledger (squash-merge leftover, #187 merged 11-07, work in main); photo-code-run-11-08 (open PR #201 — photo jobs run as code; deployed binary already from here)
- 2026-11-08T22:13Z jarvis-jobs requeue works on a RUNNING job: cmdRequeue unconditionally sets status Ready (cmd/jarvis-jobs/main.go), and Runner.finish() preserves a mid-round status change (Ready/Paused/Parked) instead of marking Done/Failed — so a brain round can requeue its own job before session end and it runs as the next round (EVB-7 photo-verification round, 2026-11-08)
- 2026-11-08T22:24Z Photo delivery evidence: jarvis-photo writes ~/.local/share/jarvis/photos/<job>.sent (UTC timestamp) only AFTER successful Discord delivery, and ClearSent at round start means a stale marker never counts; the generated PNG lives in the art service (gallery :8120), not in the photos dir — the .sent marker is the round-trip proof (verified EVB-7, 2026-11-08)
- 2026-11-08T23:06Z Art service (8120) is the single size resolver: numbers <=128 = aspect ratio (16x9 -> 1024x576), larger = explicit pixels capped at 1024, bad spec = 400. Photo jobs may carry a <id>.size sidecar next to <id>.prompt in ~/.local/share/jarvis/photos/; jarvis-photo reads it (missing = square default).
- 2026-11-08T23:50Z internal/queue now has the v2 capability envelope (plan §3.3): Message.Capability/CorrelationID/ReplyTo/WakeJob/ParentJob/Input/InputRefs/OutDir/Location/Resources/Deadline/Attempt/SchemaVersion(v) all omitempty; Result type (results by reference — artifact paths, never bytes); DoneMarker(outDir,corr) = <out_dir>/.done-<corr>. All publishes build their envelope via newPublishing(m,priority) which mirrors CorrelationID/ReplyTo onto the AMQP properties. See docs/event-driven.md 'Capability envelope (v2)'. Next: EVB-19 capworker SDK implements the marker check-then-write + capability worker loop.
- 2026-11-09T00:28Z events topic exchange (durable) is in rabbitmq/definitions.json and live on the broker since 2026-11-08 (EVB-9); lifecycle events (job.<cap>.<state>, agent.<job-id>.<state>, window.*, lease.*) are fire-and-forget with NO broker confirm — lost events acceptable; jarvis-mq event <key> [--source S --job-id J --data k=v] publishes, jarvis-mq tail <exchange> [pattern] [-n N] follows (temp auto-delete queue; -n 0 follows until Ctrl-C)
- 2026-11-09T01:25Z RabbitMQ gotchas (EVB-10): x-death arrives as a LIST OF amqp.Table entries {count,reason,exchange,queue,time as time.Time,routing-keys} on 3.13+ (classic builds send list-of-lists) — parse both; a 406 PRECONDITION_FAILED from a queue redeclare CLOSES THE CHANNEL — any follow-up (QueueInspect/delete/redeclare) needs a fresh channel; x-delivery-limit is NOT a valid queue argument, so the redelivery budget is a consumer convention (MaxAttempts + x-attempts header, nack-without-requeue as give-up); AMQP 0-9-1 exposes no way to read a queue's args back — probe by redeclaring (identical args = no-op success, different = 406); management-API message counts lag ~1-3s, don't trust an immediately-following read
- 2026-11-09T01:58Z jarvis-mq publish takes v2 flags (--capability/--correlation/--reply-to/--wake-job/--parent-job/--location/--out-dir/--input-ref; any one sets v=2) and creates cap.<capability> queues on demand; cap.* delete is refused
- 2026-11-09T02:34Z Plane EVB board numbering: card EVB-(n+1) = plan task EVB-n (EVB-1 is the epic itself) — plan task 12 = board EVB-13
- 2026-11-09T11:47Z Plane EVB board: card number = plan task number + 1 (card EVB-18 carries the 'EVB-17' task; earlier cards likewise) — resolve EVB items by title, not by the number in the job title
- 2026-11-10T01:15Z RabbitMQ: a bind-ok from queue.bind is not a routing barrier — the exchange's routing table catches up asynchronously, so a publish on another channel of the same connection racing concurrent binds of the same queue can come back NO_ROUTE (312) and be dropped; a synchronous (noWait=false) bind does NOT fix it. Publish only after the binding is settled (e.g. wait for consumers via queue.check), or use mandatory publish + return-retry. Found EVB-19, 2026-11-09.
- 2026-11-10T03:12Z Dory 1.0 4B GGUF (3.98B Q5_K_M, 256K ctx) is a 4-loop latent-recurrent GPT: 208 virtual layer passes/token, per-loop KV. Stock llama.cpp rejects the 'dory' arch — needs draft PR ggml-org/llama.cpp#30306 (branch dory-support). Build kept at /opt/jarvis-igpu/build-dory (+bin-dory), model at /opt/jarvis-igpu/models/dory-4b-q5_k_m.gguf; reproducible via install_igpu_engine.sh LLAMA_REPO/REF/SRC/BUILD/BIN overrides. It's a thinking model (reasoning_content before content).
- 2026-11-10T03:32Z GitHub mergeable state lags a push by a few seconds: gh-pr-wait right after a conflict-sweep push can still report the stale CONFLICTING — re-check the API mergeable_state (it was 'clean') before re-merging
- 2026-11-10T04:30Z !fixnow preemption context: a round cut off by !fixnow (vs a plain !restart) saves its transcript tail to a per-job Redis key jarvis:fixnow:ctx:<jobid> (24h TTL) and to transcript.preempted.txt in the job dir; Prompt() reads Redis at the start of every round and injects a RESUME block (consume-on-read, empty for novel jobs). Dead/disabled Redis is a no-op — the re-run starts cold.

- 2026-11-10T06:02Z EVB-20 (PR #221): image-gen-worker container (jarvis-image-gen-worker, compose) consumes cap.image.generate on the capworker SDK; jarvis-photo is now a thin forwarder (sidecars -> cap request, corr = job id, Result on flow.photo-<id> -> Discord delivery). Generated PNGs land under ~/.local/share/jarvis/artifacts/cap-image.generate/<corr>/; the worker's .done-<corr> marker makes re-runs re-reply, not regenerate.
- 2026-11-10T09:08Z capworker publishResult only declares flow.* reply queues — a bare --reply-to name publishes to the default exchange with no route: broker confirms, message silently dropped. Use --reply-to flow.<id> (EVB-21 E2E lost a Result this way)
- 2026-11-10T11:22Z GLM 5.3 flash GGUF at /home/agent/models/glm5.3-flash/UD-IQ2_XXS (unsloth, 95 GiB; IQ4_XS 146 GiB doesn't fit). ft needs ftvenv/bin on PATH for ninja.
- 2026-11-10T12:51Z ft serve + GLM 5.3 flash UD-IQ2_XXS: r=0.975 -> ~200 MiB free; first request needs >256 MiB free (KDA Triton autotune), r=0.985 OOMs at startup. ft serve workers are orphan 'spawn_main' python procs (PPID 1) that keep ~21 GB VRAM — kill by PID.
- 2026-11-10T13:39Z A compose-managed container keeps a stale engine URL (e.g. host.docker.internal:11435, unreachable since that host port binds 127.0.0.1 only) until it is recreated after a compose edit; the engine stays healthy so host-side probes miss it — jarvis-stack-status now flags engine-URL env drift vs 'docker compose config' (advisory, value-mismatch-only)
- 2026-11-11T09:36Z resourced is a host systemd service since 2026-11-11 (systemd/resourced.service, scripts/install_resourced.sh): listens on 172.17.0.1:9104 = docker bridge gateway (containers reach it via host.docker.internal + extra_hosts host-gateway; not 127.0.0.1, not 0.0.0.0 — the lease API stays off the LAN). The 30s window controller drives real swap windows via jarvis-swap out --for/in; caps=[image.generate]; MAX_WINDOW=2h MAX_BRAIN_WAIT=20m MIN_WINDOW=2m (plan §7.2 defaults, no Nathan answer). Inhibit: touch /var/lib/jarvis/resourced.disabled; log: ~/.local/state/jarvis/resourced.log.
- 2026-11-11T04:43Z Watchdog restarts the brain seconds after 'docker compose stop engine'; wrap benchmarks in 'jarvis-watchdog maintain 2h <reason>' then 'maintain off'.
- 2026-11-11T00:56Z HA 2026.10 camera access: /api/camera_proxy/<entity> accepts ONLY 'Authorization: Bearer' (query ?token= 403s for every token, endpoint-wide); it returns ONE snapshot per request, not a continuous MJPEG stream; ffmpeg cannot drive it (its Range header 400s) — curl-with-Bearer loop + image2 assembly works; /www/ is not served (404), so camera.record files on the HA host are unreachable from this box; WS auth schema accepts api_password (instance-level password, not the UI password — none provisioned here)
- 2026-11-11T02:45Z jarvis-go runtime image needed pciutils: placement.Detect probes the iGPU via lspci, which the slim image lacked, so in-container iGPU detection reported absent until pciutils was added (EVB-25, PR #233). Verified the Raphael iGPU is detected unprivileged in-container.
- 2026-11-11T03:56Z Cadence queues sched.{hourly,daily,weekly,monthly} (topic key sched.<c>.tick on the events exchange, DLX args) are fired by the sched-tick compose service (polls the clock, no catch-up/replay); sched-audit subscribes to sched.weekly and enqueues a weekly background agentjob (id audit-weekly-<week>) that is a brain round auditing all notes/files and writing notes/audits/audit-<date>.md. Docs: docs/scheduled-work.md.
- 2026-11-10T22:23Z plane-bridge binary at /usr/local/bin/plane-bridge must be rebuilt (go build ./cmd/plane-bridge) + systemctl restart when registry.go's Engines list changes — a stale binary rejects the whole models.yaml (unknown engine) and keeps the last good plan-label sync; no deploy script exists for it
- 2026-11-10T21:05Z brain engine :11434 (2026-11 llama.cpp build) 404s on ALL native /api/* endpoints (tags/version/show/generate) — it serves only the OpenAI-compatible /v1 surface (probes: /v1/models, /v1/completions with model 'local')
- 2026-11-12T10:49Z resourced measurement overlay: ~/.local/state/jarvis/cap-measurements.json (atomic JSON, cap@device key, survives restarts, DELETE /measured/<cap@device> to clear); lease budget = max(declared, measured); over=true → worker.<cap@device>.measured event + WARN in /home/agent/.local/state/jarvis/resourced.log (resourced logs to that file, not the journal — StandardOutput=append). REFRESH_INTERVAL=30s.
- 2026-11-12T11:35Z jarvis-jobs finish only transitions a running job; on a ready/waiting job it no-ops (rc=0, state unchanged). Close a ready job with 'jarvis-jobs skip <id>' (status: skipped). Also: a >128KB single shell arg (e.g. 400KB base64 avatar payload) hits 'Argument list too long' — write the JSON payload to a file and curl --data-binary @file.
- 2026-11-12T12:17Z HA 2026.9.4: tts.speech service REMOVED — generate TTS via POST /api/tts_get_url {engine_id: <tts entity id>, message, cache:false} → /api/tts_proxy/<token>.mp3; hassio integration exposes only addon start/stop/restart/stdin (no options service) → supervisor add-on options (e.g. Piper length_scale) need SSH/HA-box access; satellite voice path = VPE→Assist→jarvis_voice integration (drops edge-tts audio)→tts.piper speaks the text
- 2026-11-13T07:47Z jarvis-jobs finish keeps the job's current status when it is ready/paused/parked (Runner.finish switch) — to close a job the watcher requeued, run mark-running first, then finish <id> 0 (or skip for a parent that yielded)
- 2026-11-13T19:23Z scripts/jarvis-swap deploys SEPARATELY from install_resourced.sh (that script only installs the resourced binary + unit) — after editing scripts/jarvis-swap, cp it to /usr/local/bin/jarvis-swap too (hit this round: first keepalive ran the old script, 'unknown argument: --game')
- 2026-11-13T20:10Z Secrets: dashboard /secrets on :8080 (write-only, values never returned); one 0600 file per secret in ~/.local/share/jarvis/secrets/ (dir 0700); agent reads via 'jarvis-secrets get <name>' (scripts/jarvis-secrets); Go store internal/secrets
- 2026-11-13T21:49Z Deployed jarvis-chat predates EVB-32: it has no cap-results watcher, so capability Results on flow.hermes (durable) sit unanswered on Discord until the PR #253 binary is deployed; the throwaway harness /tmp/evb32/hermes-demo-bin (REST-only Discord, no gateway session) answered the demo
- 2026-11-13T23:14Z task-runner capability path (plan §3.7): a Ready card with capability: is submitted to cap.<capability> and awaited on flow.<card-id> via a CapabilityClient (no placement, no harness); ok → Done with the Result as a comment (summary + artifact refs, not the bytes — invariant 7), error/timeout/cancelled → Blocked with the reason; a re-triggered card purges its flow queue BEFORE publishing so a stale Result from a prior run can't be misread. NewPipeline now takes the capability catalog (config/capabilities.yaml; nil = the planner emits no capability cards)
- 2026-11-14T03:37Z Production dead queue holds a real backlog (~52 letters); ListDead default peeks 50 (the dashboard window) — DLX live tests now peek 500 (test-only, EVB-35). Plane CLI (jarvis-board) can hang for >2 min on a comment — the raw API (X-Api-Key header, workspace-scoped routes, comment_html body, Python+urllib for the key) responds in ms; use prefixed display ids with jarvis-board.
- 2026-11-14T05:53Z jarvis-jobs + jarvis-mq + jarvis-review rebuilt and installed from phase-event-driven-brain (2026-11-13, backups *.bak-20261113-evb36): the installed binaries predated EVB-35's tell --wake and EVB-36's MAILBOX prompt section. agent-run is a bash script that invokes jarvis-jobs from PATH per round, so new rounds pick up new binaries with no restart.
- 2026-11-16T01:35Z ANTHROPIC_API_KEY (agent.env line 1) is INVALID as of 2026-11-15: direct probe 401 invalid x-api-key. Every API-driver job (sonnet/opus) dies in ~3s on authentication_failed; ~60 had accumulated in the failed queue. Fix: rotate the key in agent.env + restart agent-run. Interim: jarvis-review --reviewer local (PR #254) runs the reviewer loop on a fresh local brain session. RESOLVED 2026-11-30: key rotated in agent.env, API drivers re-verified (done.md 2026-11-30; memory no-cloud-flag-sonnet-off). (Marked 2026-12-09, audit-2026-12-02 A2.)
- 2026-11-16T02:03Z jarvis-mq answer has no --body flag — the reviewer job template assumes one; long findings currently land in the subject line. Fix the template or the CLI before relying on the reviewer flow for long findings.
- 2026-11-16T08:02Z RabbitMQ permissions gotcha (EVB-37): a basic.publish through the default exchange checks write on 'amq.default' itself (not just the target queue); declaring a queue that does not exist yet checks read on it (re-declaring an existing one does not — masks the gap in probes against pre-existing queues). Live test: internal/queue TestRemoteUserPermissionsSuffice.
- 2026-11-16T10:55Z RabbitMQ direct reply-to (amq.rabbitmq.reply-to) is PER CHANNEL: the request must be published on the very channel that consumed the pseudo-queue (auto-ack). A publish from another channel on the same connection is rejected 'precondition_failed: fast reply consumer does not exist' asynchronously — Publish returns nil and the request silently never leaves (only visible in the broker log). Verified 2026-11-16 while fixing jarvis-mq call (EVB-38). Also: cap-echo image + /usr/local/bin/jarvis-mq rebuilt/reinstalled for that round's SDK/CLI change.
- 2026-11-16T12:26Z Satellite (assist_satellite.home_assistant_voice_09897c) TTS engine = tts.google_translate_en_com — confirmed 2026-11-16 by live broadcast bumping its last_used, Piper untouched. The Piper add-on (tts.piper) is installed on 111.1.2.200 but UNUSED by the satellite; its fast-tempo bug (needs length_scale~1.0) is irrelevant to the satellite voice. HA 2026.9.x exposes no hassio.addon_options service and no per-call tts_engine override (conversation.process: text/language/agent_id/conversation_id; assist_satellite.announce: message/media_id/preannounce*) — add-on options or pipeline TTS changes need SSH to the HA box or the HA UI.
- 2026-11-16T12:50Z [voice-tts-verify] Satellite TTS engine is tts.google_translate_en_com, NOT the Piper add-on (verified 2026-11-16 by controlled HassBroadcast: only the google entity's state moved). Piper add-on is not in the loop — its length_scale tempo is moot unless the satellite engine changes. Samples: notes/samples/tts-2026-11-16/
- 2026-11-18T05:20Z bench (t2i) asset layout: INPUT ref/i2i assets live in bench/imgs/ (repo) -> deployed to /opt/jarvis-bench/imgs by install_bench.sh; GENERATED outputs go to /var/lib/jarvis/bench/imgs (BENCH_IMG_DIR). Consistency prompts use repeats:4 (loader ignores it; runner reads it). prompts.yaml 'images:' filenames are relative to bench/imgs.
- 2026-11-18T13:06Z Dashboard has a /benchmarks page (internal/dashboard/moebench.go): static MoE report, fixed data transcribed from docs/moe-benchmark.md + docs/benchmarks/; TestMoeBenchPage pins the key figures
- 2026-11-18T17:21Z CTX Plane project = MoE 128K context suite (optimal cache size), epic CTX-1; GPU ladder points run on the igpu driver (local rounds never stop the brain); plane-epic requires flags BEFORE the title (Go flag pkg) despite its usage string
- 2026-11-18T17:54Z owner-message hook (scripts/owner-message-hook.sh) consumes on delivery: it rm -f's each inbox file on the running round's next hook fire, so an agent-queued jarvis-jobs message brief is eaten by its own round, never the next. Round-to-round handoffs go via the mailbox: jarvis-mq tell <identity> [--board REF] (igpu→igpu-helper, local→brain, sonnet→sonnet, opus→planner; each round's prompt peeks its identity inbox).
- 2026-11-18T18:12Z jarvis-voice image carries ffmpeg now (apt, docker/voice/Dockerfile) — the service shells out to it for webm/opus decode (ensure_wav) and 16kHz resampling (resample_with_ffmpeg); a base-image rebuild that drops it 500s every voice turn
- 2026-11-20T02:33Z Plane project REV (PR review queues): epic REV-1, cards REV-2..REV-43 seeded by go run ./cmd/rev-seed (idempotent, matches plan-task markers in descriptions); seeder lives on branch phase-pr-review-queues until plan job 13 opens the one PR
- 2026-11-20T12:56Z 2026-11-20: installed /usr/local/bin/jarvis-board was stale (no describe/assign/list/schedule); rebuilt from origin/main d32d9c1 + installed (backup jarvis-board.bak-20261120). plane-epic create: Go flag parser stops at first positional — pass --identifier BEFORE the title despite the usage line.
- 2026-11-20T14:43Z plane-bridge: PR #277's 409 tolerance only covers planlabels.syncProject; placement.Sync (model:/run: labels) still hard-fails on 409 — after the #277 deploy (11-20 06:14) the plan: loop stopped but a second loop appeared: 'placement: creating label model:qwen3.8-27b' 409 (existing id 1a56a09e) on project TST (d3dd1700-af6d-4c8f-9f55-20776d373752) every 15s, so 'plan label sync done' never prints and no project gets model:/run: labels. placement.Sync lists via the paginated ListLabels, so a name case/whitespace drift (409 check is case-insensitive, Go map is exact) is the leading suspect — full TST label dump pending.
- 2026-11-21T01:12Z GPU swap-window bench rounds must run -driver sonnet: the igpu driver's 3B model (32K ctx) fails round prompts with 'Prompt is too long' (moe-bench-200 2026-11-19, chat-1795017563-20e9 2026-11-19); all completed VRAM-sweep points ran on sonnet
- 2026-11-21T02:42Z context-guard hook (scripts/context-guard-hook.sh) measures the real prompt size before every tool call in job rounds; state ~/.local/state/jarvis/context-window.json read by jarvis-stack-status; CLAUDE_CODE_MAX_OUTPUT_TOKENS capped at 32768 (was 262144, the overflow vector); hard tier (85%) blocks Read/large Bash, never jarvis-*/Write/Edit; hook live for rounds from the first checkout after PR #282 merges
- 2026-11-21T12:24Z Grafana :3000 is now anonymous read-only (compose env GF_AUTH_ANONYMOUS_ENABLED=true, ORG_ROLE=Viewer, ORG_NAME='Main Org.'); editing still needs the admin login (admin/admin). Deployed 2026-11-21, PR #284.
- 2026-11-21T14:44Z reel CI: golangci-lint-action version latest = v1.64.8 (go1.24 build, not the v2.x GitHub release); its version check compares the binary's Go against the module's go directive, so reel/go.mod must stay at a <=1.24 directive (currently 1.24.0, the true minimum) or the lint step fails
- 2026-11-21T23:12Z Plane on 111.1.2.222: the work-item LIST returns the ref number as sequence_id (not sequence), and the bare /api/v1/projects/<id>/ route 404s — project sub-resources must be workspace-scoped /api/v1/workspaces/jarvis/projects/<id>/... . Gotcha cost a full retry-budget spin in create-ctx-items.py (fixed 2026-11-21, backup at create-ctx-items.py.bak-20261121)
- 2026-11-22T10:50Z kafka-go v0.4.51 WriteMessages fills the produced offset only on its internal batch copy, never the caller's Message — kq.Writer.Send reads the offset back as the partition's log end -1 (sole-producer invariant); guarded by TestLiveWriterSendOffsets
- 2026-11-22T10:50Z RabbitMQ mgmt API queue paths need the vhost URL-encoded (path.Join swallows the '/' vhost segment -> 404); kshadow admin uses url.PathEscape; the logical 'events' aggregate has no AMQP queue so parity shows CONSUMED '-' for it by design (60s backoff on the 404)
- 2026-11-23T00:36Z kshadow phase-2 dry-run gate window: 2026-11-23T00:06:54Z to ~2026-11-30; check with 'jarvis-kq parity' (exit 0 = green; dry-run section at the bottom); do NOT run full 'go test ./...' during the gate — the live tests publish to the live stack and contaminate it
- 2026-11-23T17:00Z iGPU 3B point jobs can close 'done' without executing their blocking script: the round narrates the command, ends end_turn (exit 0) and the loop records done — verify artifacts on disk (point dirs, JSONs, docs) before trusting any igpu-driver done (moe128k 6/6 false, 2026-11-23)
- 2026-11-24T01:12Z Plane shared bot key 429 window stays hot minutes after a burst (plane-epic create + bridge catch-up on the new project); multi-call jarvis-board commands (assign=6 v1 calls) can out-run the 2-min CLI context mid-30s-backoff — poll GET /api/v1/.../projects/ until 200, then fire the command
- 2026-11-24T11:32Z agent-run is a SERIAL loop (one round at a time): a ready iGPU/sonnet job cannot dispatch while a brain round holds the loop; with fullauto=off each next job gets a 'Who runs it?' Discord prompt before running
- 2026-11-24T12:07Z Discord from this box (2026-11-24): every REST PUT to discord.com 405s at the edge (no x-ratelimit headers; GET/POST pass; DNS clean) and the bot's DM channel is gone (existed 2026-11-22) — so ALL jarvis-discord commands die in NewDiscord and agent-run (fullauto=off) spins 5-min 'couldn't reach Discord' retries with nothing dispatching. Workaround: owner DMs the bot (recreates the channel user-side), bot can then reply via raw POST. Also: Plane 111.1.2.222:8088 TCP intermittently blackholes (worked 03:47, dead by 04:00) → jarvis-board hangs to context deadline.
- 2026-11-24T19:13Z Discord edge quirk: GET /users/@me/channels returns [] even though the bot's DM channel exists and accepts messages — verify jarvis-discord delivery via the channel's message list (GET /channels/<id>/messages), not the channel list (hit 2026-11-24 while fixing the sonnet key)
- 2026-11-25T03:15Z Basalt (jesdga95/basalt) is a Blackwell-only LLM inference engine: sm_120 (RTX 50 series) required as MAIN GPU; no AMD/iGPU, no Vulkan, no CPU-only mode (CPU is only the RAM expert tier under a Blackwell primary); Ada sm_89 only as peer in -DPEER_ADA builds (as of v0.5.7, 2026-11-23). Cannot run on this box (4090 sm_89 + Ryzen iGPU). Checkpoints are .basalt files (e.g. jesdga/Inkling-2-Mini-Basalt on HF).
- 2026-11-25T09:16Z ODO epic (Plane ODO): stalled at ODO-2 repo-scaffold (card Blocked; ImMakingAJarvis/odo does not exist) — all 24 ODO run_tasks dep-gate until the scaffold lands. Mechanics: the task-runner dep gate settles a dep-waiting run_task as Skipped (summary 'waiting on <deps>') while the Plane card stays Ready, so the dep finishing re-triggers it via webhook/catch-up.
- 2026-11-25T11:28Z Plane v1 API keys in agent.env now 401 (verified 2026-11-25) — drive Plane via the session API: GET /auth/get-csrf-token/, POST /auth/sign-in/ (form + X-CSRFToken), then /api/workspaces/jarvis/projects|…/issues; issues list has parent_id but no labels (workspace-scoped /labels/?project_id=), state_id filter is ignored, follow next_cursor while len<total_count
- 2026-11-26T03:51Z plane-bridge label-sync 409 retry loop (placement.go:262/275 unhandled 409) starves the Plane v1 API with RATE_LIMIT_EXCEEDED: jarvis-board state/done and jarvis-discord notify --item time out; workaround = direct v1 curl (X-Api-Key) in retry gaps, board link inlined in the Discord message
- 2026-11-26T12:18Z Discord bot DM sends 403 Forbidden as of 2026-11-26 ~04:20 (channel exists, send refused — bot likely lost its shared guild with the owner around 03:45); jarvis-discord notify silently no-ops (rc=0, nothing delivered); needs bot re-invite SUPERSEDED 2026-12-01: notify delivery confirmed working (Bot header; verified via raw DM API — 2026-11-29T09:21Z entry + memory discord-notify-delivery-verification). (Marked 2026-12-09, audit-2026-12-02 A3.)
- 2026-11-26T20:23Z jarvis-board and jarvis-discord --item hang (2-min ctx) while Plane 429-storms PLANE_API_KEY; raw v1 API with PLANE_ADMIN_API_KEY answers <1s — use it for board ops and verify by re-reading
- 2026-11-26T21:22Z jarvis-board / jarvis-discord CLIs have an internal deadline of ~120 s; on 2026-11-26 the Plane API was slow and both timed out even though the services answered curl — retry in the background with a long outer timeout before declaring a notify failed
- 2026-11-28T00:52Z A parked job's --wait-until wake can be lost: elr-bm-2-baseline sat in waiting 2 days (parked 11-25, timer 45m) until a local round requeued it — periodically check waiting jobs whose wait_until has passed (2026-11-27)
- 2026-11-28T02:44Z A P1 PASS moves every Backlog model:qwen3.8-27b ELR card to Ready; cards that already have a queued driver-local job (M4 sub-cards ELR-93..137, jobs elr-m4-*) must be skipped or they build twice. jarvis-discord notify --item hangs at 2 min during a Plane 429 storm; send without --item (link in text) and verify via the DM history.
- 2026-11-28T10:25Z jarvis-discord is a discordgo WS client (v0.29.0); bot ABotToBuildAJarvis's REST /users/@me/channels returns [] so API spot-checks of DM notifies are inconclusive — notify exit 0 + silence remains the delivery signal (ELR-102 round, 2026-11-28)
- 2026-11-28T23:31Z Plane on this box: comment POSTs need comment_html (this fork ignores comment → empty comment), route /api/v1/workspaces/jarvis/projects/{pid}/work-items/{id}/comments/; during 429 storms the jarvis-board/jarvis-discord Go CLIs hang while the admin-key v1 raw API answers; jarvis-discord notify --item also hangs (boardItemLink before send) — send via REST with a dedup check instead
- 2026-11-29T02:09Z Plane 429 storm workaround: jarvis-board / jarvis-jobs CLIs hang (context deadline exceeded); drive Plane via raw v1 API with X-Api-Key header (PLANE_ADMIN_API_KEY), list endpoints return a dict with results key, work-item path uses work-items/ (hyphen); jarvis-discord notify --item also hangs — send without --item and put the browse link in the body
- 2026-11-29T03:33Z jarvis-jobs yield always sets a wait deadline (default 2h) but the switchboard's timeout pass only fired it when a listener file existed (PR #304 fixed: scans all waiting jobs); a plain yield with no jarvis-mq listen parks until manually woken — wake stuck jobs with 'jarvis-jobs wake <id>'
- 2026-11-29T05:58Z Plane (111.1.2.222:8088) v1 API is a FastAPI app (uvicorn): auth is the X-Api-Key header with PLANE_API_KEY — Authorization: Token/Bearer 401s with 'Authentication credentials were not provided'. Documented in internal/plane/plane.go; rate limiter returns 429 (honor Retry-After) after bursts.
- 2026-11-29T08:23Z ELR-1 plan (docs/runtime/tasks.json on epics/ELR-1 + docs-elr-task-cards) tags 45/76 cards executor_model=claude-sonnet-5-5; card→job enqueues map that to driver:sonnet; the dispatch loop never chooses a driver itself (spec driver authoritative). 2026-11-29: Nathan confirmed deliberate tags stay sonnet
- 2026-11-29T09:21Z jarvis-discord notify delivery check: raw Discord API needs a User-Agent header (403 without); POST /users/@me/channels {recipients:[owner]} (idempotent) + GET /channels/<dm>/messages shows the sent message. GET /users/@me/channels can return an empty list; the jarvis-chat discord-<date>.md log lags 30+ min
- 2026-11-29T12:59Z The loop can re-dispatch a job whose round already finished (ELR-129 and ELR-130, 2026-11-29): the re-dispatched round re-verifies (fresh acceptance check + build/vet) and restores the card with jarvis-board done — the card procedure's step-1 'state In Progress' regresses a card that is already Done, so check the work before moving state.
- 2026-11-29T18:12Z loopd runs from the epic worktree so its compose network (epic-elr-1_default) is isolated from the main checkout: memory (MEMORY_URL=http://memory:8101) does not name-resolve from the container until epics/ELR-1 merges to main; notes writes still land on disk and the next reindex picks them up
- 2026-11-29T19:18Z jarvis-discord notify can hang (discordgo gateway stall; --item also hits Plane) and exit 1 'context deadline exceeded' — fallback: raw Discord REST with DISCORD_BOT_TOKEN/DISCORD_OWNER_ID from ~/.config/jarvis/discord.env (POST /users/@me/channels {recipient_id}, then POST /channels/{id}/messages), verify by re-read
- 2026-11-30T03:52Z Moshi (Kyutai) per plan docs/moshi-voice-plan.md: full-duplex S2S, 7B+Mimi, bf16 16-18 GB → voice swap window (brain out); /api/chat WS = \x00 handshake, \x01+opus(24kHz) both ways, \x02 monologue; readiness = GET / 200 (no /health); port 8124 host/8998 container; VOICE_CALL_ENGINE moshi|brain in ~/.config/jarvis/local.env; PyPI moshi==0.2.13 needs torch cu124 index
- 2026-11-30T21:56Z RabbitMQ mgmt API single-queue URL needs the vhost encoded: /api/queues/%2F/<name> (bare /api/queues/<name> 404s); worker consumer resubscribes on its own after a broker restart since PR #307
- 2026-12-01T16:33Z Sunshine = nathan's user systemd unit app-dev.lizardbyte.app.Sunshine.service (alias sunshine.service), ExecStart=/usr/bin/sunshine, WantedBy=graphical-session.target, Restart=on-failure. Restart: sudo systemctl --user -M nathan@ restart sunshine. Log: /home/nathan/.config/sunshine/sunshine.log. No system unit, no flatpak on host.
- 2026-12-01T17:30Z Plane key read owned by scripts/plane-key (last non-empty line of /home/agent/planekey.txt, trimmed; --check = GET /api/v1/users/me/ → 200). agent.env PLANE_API_KEY = 42-char bot key; planekey.txt = Nathan's admin key; both verified 200 on 2026-12-01. No repo/installed code reads planekey.txt directly. UPDATE 2026-12-09: PR #319 is still OPEN (branch fix-plane-key-read, mergedAt null) — scripts/plane-key is not on main yet; this pointer goes live when #319 merges.
- 2026-12-01T17:42Z [bench-1795925930-3230920-edit-small] S2 bench run bench-1795925930 is ORPHANED: its runner (started Nov 28 8:18 PM) died and the bench_runtime.sh EXIT trap deleted the workspace /tmp/bench-ws.5YDpQ3, so its results were never collected. Its 5 sibling jobs (slow-test, slow-command, multi-file, big-log, docs) are still 'ready' and point at that gone workspace — they will fail when dispatched. edit-small was solved by rebuilding the fixture at the exact path (Average: len(xs)+1 -> len(xs)). Owner should clear the stale siblings or re-run S2 fresh. RESOLVED 2026-12-09: all six S2 jobs (edit-small, slow-test, slow-command, multi-file, big-log, docs) show done in jarvis-jobs; no stale siblings remain. (audit-2026-12-02 A4.)
- 2026-12-01T17:55Z Discord API: bot token must be sent as 'Authorization: Bot <token>' — curl -u '<token>:' (Basic auth) gets 401 even with a valid token. jarvis-discord notify works (uses the Bot header); verify delivery via raw GET /users/@me/channels then /channels/{id}/messages (POST /users/@me/channels first if the list is empty).
- 2026-12-03T00:04Z Driver routing: the agent-run loop (full-auto) resolves a round's driver as job spec driver -> last-round driver ($CONF/driver) -> local. 'jarvis-jobs add' already defaults to local, so jobs run on Sonnet only when explicitly specced driver=sonnet. Re-spec a queued job with 'jarvis-jobs requeue -driver <d> <id>' (driver-only, no reorder; requeue forces status->ready, so for a PARKED job edit job.json's driver field directly to preserve the parked state). Cards whose body says 'stops the brain' / 'sonnet only' MUST stay on a non-local driver (local brain would self-kill mid-round, 2026-11-04 incident).
- 2026-12-03T15:46Z raw Discord API: Basic auth (-u token:) now 401s; use the 'Authorization: Bot <token>' header (2026-12-03, ELR-138 delivery check)
- 2026-12-03T15:46Z TestLiveB5ApprovalAndReplan (internal/bridge live test) fails in the Plane 429 storm: 'approval CheckItem queued 0 jobs, want 2' (twice on 2026-12-03); diff-independent — bridge never imports internal/resources; re-check once the storm settles
- 2026-12-05T03:12Z ELR-81 B4 (elr-bm-4-after-gate-b-v2) is sonnet-only — local round requeued it + orphaned B2 baseline (elr-bm-2-baseline) to sonnet, set ELR-81 Blocked; gate-b.md missing from all branches though gate-b job is 'done'; bench_runtime.sh lacks the 'loop' driver the card invokes (2026-12-04)
- 2026-12-05T05:42Z plane-epic create: flags BEFORE the title (Go flag parser stops at first positional); the epic item takes sequence 1 so tasks start at <ID>-2; jarvis-jobs add needs explicit -id (no positional id); job.json keys are reasoning_effort / depends_on
- 2026-12-05T06:06Z ELR epic: M5-M9 'parent' jobs are split-only (subcards in tasks.json, unbuilt); job-store 'done' != card done (v1 bm-6/bm-7 marked done while cards Blocked). B4/B5/B6/B7 (ELR-81..84) blocked until m6-5a..i etc. land on epics/ELR-1; bm-4/bm-5 result files on no ref. Verified 2026-12-04
- 2026-12-05T06:32Z agent-run dispatch bug (2026-12-04): the spec-driver extraction 'jarvis-jobs show <id> | sed -n s/^driver: //p' prints one line per driver: line in the show output; a job body embedding a stale header block (v2 jobs created by copying a prior show output) prints two, the regex falls through to $CONF/driver, and sonnet/opus-gated jobs silently run on the local brain. Workaround: strip the stale header from job.json (see elr-bm-6-after-m6-v2/job.json.stalehdr.bak). Permanent fix queued as job agent-run-driver-extract-fix (head -1 + agent-run-restart).
- 2026-12-05T20:56Z 2026-12-05: long-download/heavy-context jobs fail on the igpu driver (qwen4-pull died at 'prompt too long', 50K>32K); use the sonnet driver for 95GB-class pulls. QW4 chain (pull->bench q4km->bench q8->summary->switch) all sonnet; QW4-2..6 items created on the QW4 Plane project (project cf3bd20e-237c-4619-8b1e-a57f814e1a17, epic 58d92112-5c58-4edd-aa09-ffbac97ac74a)
- 2026-12-06T02:51Z qwen4-35b-a3b GGUFs now at /home/agent/models/qwen4-35b-a3b/{UD-Q4_K_M,Q8_0}/ (flat, verified byte-exact vs HF, arch qwen4exp); bench chain requeued 12-05, dep-gated q4km->q8->summary->switch
- 2026-12-07T07:30Z GNOME+Sunshine desktop holds ~2 GB of the 4090 permanently (sunshine ~394 MiB, gnome-remote-desktop ~463 MiB, nautilus/portal misc) — max free VRAM ~22.5 GB; VRAM gates must be delta-based, never absolute >23000 MiB
- 2026-12-07T17:23Z loopd runs in compose project ai-agent-build with config/runtime.yaml + repo .git mounted; /opt/jarvis-voice is a bind mount, copy code there to deploy voice
- 2026-12-07T21:25Z GitHub App (thisappismakingajarvis) can request PR reviewers (POST /pulls/{n}/requested_reviewers works, HTTP 201) but assignee writes are SILENTLY DROPPED (200/201, assignees:[]) for both the app token and the Actions token — missing fine-grained 'Assign pull requests' permission; owner chose reviewer requests over granting it (2026-12-07). Org member lists also look empty via the app token (no members:read) — owner IS a member.
- 2026-12-08T01:56Z loopd container runs in a private PID namespace (no pid:host in its compose service; chat has it) — Store.LocalRunning() (ELR-118 gate in Loop.Step) never sees agent-run's host PID and is always false, so the live loop claims ready loop jobs even during a live local round (found card m5-6r, 2026-12-08; gate FAIL 409). Fix candidate: pid:host for loopd. Also: docker cp into jarvis-loopd fails (read_only rootfs) — pipe scripts via docker exec -i bash < script.
- 2026-12-08T03:03Z ELR-1 m6-1g BLOCKED (2026-12-07): config/capabilities.yaml names worker models 'echo' (test cap) and 'zimage-turbo' (deferred to EVB-20..24 per repo comment) that have no config/models.yaml entries, so the registry/catalog pairing test TestCatalogModelsAreRegistryIDs (internal/catalog/registry_pairing_test.go) is red. Cloud-entry edits + the test are committed locally on branch elr-m6-1g (50b8f5b), NOT pushed (a red test would break the shared epic branch). Resolve by adding the two registry entries or scoping the test to exclude reserved/test ids. Card m6-1h (docs) depends on m6-1g.
- 2026-12-08T06:26Z /opt/jarvis-engine/bin/llama-server (the brain's pinned engine) registers qwen4exp — verified by strings 2026-12-07 (load_arch_tensors/graph/kpool/build_qkvz/build_hc_mix). Qwen4 35B-A3B can be loaded into the brain without a llama.cpp rebuild; the qwen4-35b-a3b-plan.md risk #1 (2026-12-04) is stale (PR #329).
- 2026-12-08T08:35Z jarvis-swap LOOPD_TOKEN_FILE default /run/loopd/token does not exist on the host (token: ~/.local/share/jarvis/secrets/loopd-token) — loopd_call soft-fails 'loopd not reachable', the brain stops without suspending the loop (M6.3 gate 2026-12-08)
- 2026-12-08T11:34Z [elr-m6-5e-box-devices] M6.5e (box devices) is blocked, not done: origin/epics/ELR-1 models.yaml has no qwen2.5-3b entry (the card's 'helper' device assignment has nothing to attach to) and m6-5a Validate requires a device on EVERY local entry once a devices section exists, but the card names devices only for the brain (the other 8 local entries run on :11436/:11510/:11520/CPU/tool paths). Gap + fix suggestion are commented on Plane ELR-58; an owner/planner call is needed before m6-5e can be built (and m6-5i-gate-live is dep-parked on it).
- 2026-12-08T15:29Z Go 1.26 toolchain: syscall package no longer defines Fadvise/POSIX_FADV_*; x/sys v0.49.0 has unix.Fadvise but no FADV constants (cgo inputs only) — define the advice constant locally per uapi/linux/fadvise.h
- 2026-12-08T17:07Z brain (jarvis-engine) recreated 2026-12-08 with /dev/shm/jarvis-slots -> /var/lib/jarvis/slots-ram (tmpfs) + --slot-save-path /var/lib/jarvis/slots-ram; main-checkout compose engine service updated to match epics/ELR-1; the durable disk copy of snapshots is loopd's job (/var/lib/jarvis/slots)
- 2026-12-08T19:09Z Strata (Niko1221) engine is a closed MoE arch set (KNOWN_ARCHS: qwen4exp, qwen35moe, inkling2, inkling2_loop, qwen3vl_moe, qwen3moe, bailing_moe_v3, hy_v4_flash); it CANNOT run our dense qwen35 Qwen3.8-27B brain GGUF (evaluated 2026-12-08, PR #330). The C++ strata::qwen35 engine is the Qwen3.6 MoE engine. Feasible speed follow-up: MTP speculative decoding on llama.cpp (--spec-type draft-mtp; nextn layer is in the GGUF) — needs a post-round engine restart + live tok/s verify.
- 2026-12-08T23:41Z agentjob Store.Ops breaks on a stray .full file in a job's ops/ dir (stalls the loopd loop)
- 2026-12-09T07:05Z Brain rounds send LOCAL_MODEL (~/.config/jarvis/local.env) as the model name in /v1/messages; engine_cutover rewrites it to Strata's model id on swap (old value kept in the marker .env) and rollback restores it — an engine swap that skips this breaks every round
- 2026-12-10T00:19Z Strata /metrics is Bearer-key gated (not keyless) and prints labelled vllm:* samples; containers reading the key need uid 1001 or the 0600 mount
- 2026-12-10T00:34Z qwen4-35b-a3b native context is 1M tokens (GGUF qwen4exp.context_length=1048576); the Strata brain serves 128K (CONTEXT=128k, --max-context 131072, kv-resident 32768 with KV streamed to pinned host RAM). Live jarvis-engine container is standalone (scripts/engine_cutover), not compose-managed yet — context changes need its recreation.
- 2026-12-10T01:17Z plane-bridge member sync is incremental (MemberSyncer, in-memory fingerprint): restart = one sweep then skips; BRIDGE_SYNC_MEMBERS=0 escape hatch; 55 leftover p4_live_* scratch projects in Plane workspace from TestLiveWebhookAndCatchUp cleanup failures (flake, unfixed)
- 2026-12-10T02:32Z loopd /ui/ is now session-gated: POST /ui/login with the loopd bearer token sets loopd_ui cookie (HttpOnly, Lax, Path=/ui/, ttl = loopd.session_hours default 12); X-Forwarded-For still 403; loopback and valid cookie pass; else 302 /ui/login (commit 97728d8)
- 2026-12-10T03:24Z M9.7 built-in chat (ELR-74): only m9-7a..f are on origin/epics/ELR-1 (session core runtime/chat, submit_task tool, instructions, /ui/chat page calling not-yet-served endpoints). m9-7d (session /v1/chat API), m9-7g (loopd wiring) and m9-7h (spec docs) are blocked on Nathan's route decision: POST /v1/chat is the m5-5g single-turn endpoint used by voice_service.py + jarvis-reply; options are replace it, add /v1/sessions, or revise the cards.
- 2026-12-10T06:07Z strata brain budget (2026-12-09): GPU flat-committed 23.0/24.0 GiB (~1.0 GiB free); host RAM: engine loads 39.5 GiB (expert arena 16.25 GiB cudaHostRegister-pinned, PLE table 10.7 GiB unlocked, K/V 0.70 GiB pinned per slot, --batch 2 sessions = 0.60 GiB VRAM); conversation spill ~1.2-1.3 GB/session on /mnt/ssd1t (no retention); MTP head 398 MiB + HC verify 0.34 GiB, acceptance 71-77%, decode 297-333 tok/s, prefill reads 2.5-7.1k tok/s with >93% prefix reuse; serves one request at a time (banner: --parallel 2 not used); specs/engine.md + CLAUDE.md stable facts stale for strata
- 2026-12-10T07:03Z Weekly-audit fix round: the main checkout (phase-reel-web) is 123 commits behind origin/main with uncommitted multi-round diffs; its docker-compose.yml engine service is the pre-cutover llama.cpp definition — 'docker compose up -d engine' from that tree would clobber the live Strata jarvis-engine container. origin/main's compose engine service matches live Strata (ghcr.io/niko1221/strata:0.2.29-cuda13). Until the checkout is refreshed safely, run compose ops and audit greps from a worktree at origin/main
- 2026-12-10T07:03Z Review-round conversation-note sections ran far past the ~30-line rule (agent-2026-12-05: 275 lines, -12-08: 302, -12-09: 456); history is not rewritten — tighten the practice: one short ## section per session, detail lives in the Plane item / job state
- 2026-12-10T07:47Z config/models.yaml brain entry (id qwen3.8-27b, ollama engine) is stale vs the live Strata qwen4-35b-a3b brain; Plane model:/plan: labels and Executor metadata resolve against that registry id — do not rename labels without a registry update
- 2026-12-10T07:53Z jarvis-engine container is manual (engine_cutover): no compose service alias, so 'engine' does not resolve from any container; reach it at http://jarvis-engine:8080 (internal 8080, host maps 11434->8080). Compose WIP lines with http://engine:11434 (worker/ha) are stale.
- 2026-12-10T08:03Z jarvis-chat deploy from a .wt-* worktree: bare 'docker compose up -d chat' makes project wt-chat-lookup and fails on the container-name clash with the live jarvis-chat (project ai-agent-build). Use 'docker compose -p ai-agent-build up -d --no-deps chat' (--no-deps is a subcommand flag of up, not of compose).
- 2026-12-10T08:37Z sunshine dies with nathan's graphical session (unit WantedBy=graphical-session.target, Restart=on-failure); auto-login only re-fires on gdm restart or reboot — sudo systemctl restart gdm restores streaming
- 2026-12-10T08:55Z Sunshine video fix (2026-12-10): NVENC can never initialize while the brain holds ~22.4GB (cuCtxCreate OOM at <1GB free VRAM); Sunshine session then loops 'InitializeEncoder failed: out of memory' and video dies. Fix: drop-in /home/nathan/.config/systemd/user/app-dev.lizardbyte.app.Sunshine.service.d/no-nvenc.conf with Environment=CUDA_VISIBLE_DEVICES= -> Sunshine skips nvenc, uses h264_vulkan encoder; verified streaming works from Nathan's Moonlight client.
- 2026-12-10T09:01Z cap.* queues can vanish from rabbitmq (4 were missing ~2026-11-22..12-10); capworker does NOT re-declare on its reconnect path — docker restart of the worker containers re-declares them; resourced's window tick holds on ANY missing cap queue, so one vanished queue blocks all photo/voice windows
- 2026-12-10T09:13Z Strata (jarvis-engine) listens on port 8080 INSIDE the compose network; the host's 127.0.0.1:11434 is the published mapping — container-to-container the brain URL is http://jarvis-engine:8080, :11434 there is connection refused (found 2026-12-10, specs/loopd.md Verify live)
- 2026-12-10T09:31Z ODO is built in its own repo ImMakingAJarvis/odo (2026-12-10); the GitHub App token cannot create org repos (403 Administration:org) — Nathan creates them via Discord ask; ai-agent-build's internal/config (Jarvis secrets) collides with the ODO plan's internal/config package
- 2026-12-10T09:41Z [chat-1796895496-92a6] ELR epic lives on epics/ELR-1 (400 commits ahead of main as of 2026-12-10); build cards M0-M9/L1-L3 all merged there; epic->main needs a reconcile round (conflicts: docker-compose.yml, docs/brain-swap.md, internal/models/ollama_client.go, internal/taskrunner/harness.go, scripts/jarvis-stack-status, scripts/voice_service.py, specs/chat.md). Remaining ELR work is verification (B2/B2b/B3) + Moshi (ELR-140/141).
- 2026-12-10T19:42Z jarvis-chat container deploys from a worktree need docker compose -p ai-agent-build (compose project defaults to the worktree dir name; container_name jarvis-chat is pinned → conflict without -p)
- 2026-12-10T20:10Z loopd image lacks jarvis-jobs/jarvis-mq/jarvis-secrets CLIs and git push; claim worktrees land in ~/.local/share/jarvis/workspaces (not /var/lib/jarvis/workspaces as spec says); loopd container: broker dials localhost (capability tools off), models.yaml not in image
- 2026-12-10T20:18Z shared-mainline design: bare mirror store /var/lib/jarvis/repos/<slug>.git + per-instance worktrees /var/lib/jarvis/trees/<slug>/<id> via jarvis-worktree (extends loopd runtime/workspace); refresher timer keeps mainlines current; root fs at 97% (34G free) — budget in docs/shared-mainline-workers.md
- 2026-12-10T20:27Z Verified 2026-12-10: only two models live — brain strata qwen4-35b-a3b-ud-iq4_xs (:11434) and iGPU Qwen2.5-3B jarvis-igpu.gguf (:11435); no qwen3-coder-next anywhere (ollama host daemon inactive)
- 2026-10-28T03:23Z Machine: Ubuntu 26.04.1 LTS, glibc 2.43, kernel 7.0.0-38-generic; RTX 4090 (24 GB), 128 GB RAM. Runs as user `agent` (passwordless sudo for system changes).
- 2026-11-05T21:53Z DUAL BRAIN DEPLOYMENT (unresolved, needs Nathan's call, doc §4): host 127.0.0.1:11434 is served by the systemd jarvis-engine unit since 23:18 Nov 4, while the compose jarvis-engine container is a zombie (Up, no network, ~3GB VRAM) so engine:11434 is unresolvable in-stack — worker model-info polls fail, chat/ha/voice LLM calls to engine:11434 fail (chat's iGPU fallback only triggers while a job is running, so Discord chat LLM is dark when the queue is idle). Options: A) compose container canonical (stop+mask unit, compose up -d engine when no round runs), or B) unit canonical (retire compose engine, containers use host.docker.internal:11434, unit binds 0.0.0.0). Watchdog escalates this state, never auto-heals it.

- 2026-11-16T01:35Z ANTHROPIC_API_KEY (agent.env line 1) is INVALID as of 2026-11-15: direct probe 401 invalid x-api-key. Every API-driver job (sonnet/opus) dies in ~3s on authentication_failed; ~60 had accumulated in the failed queue. Fix: rotate the key in agent.env + restart agent-run. Interim: jarvis-review --reviewer local (PR #254) runs the reviewer loop on a fresh local brain session.





- 2026-12-10T21:55Z agent-run rounds now run in per-job worktrees /var/lib/jarvis/trees/ai-agent-build/<job-id> (branch jarvis/<job-id>); kill switch JARVIS_NO_TREES=1; install_agent_run.sh now builds+installs jarvis-jobs atomically (needs go on install host); tree released on job finish after notes copy-back


- 2026-12-10T22:00Z ODO processed store = InfluxDB database/bucket 'odo' (odo_* measurements), owner decision 2026-12-10 'Everything should be in an actual database'; no SQLite for ODO; spec v1.1 §5.7 in the Plane ODO epic description (the epic text IS the plan doc)


- 2026-12-10T22:06Z ODO lives in its own repo ImMakingAJarvis/odo (module github.com/ImMakingAJarvis/odo); epic integration branch epics/ODO-1, task branches epic-ODO-1/task-N, PRs base the epic branch; local checkout /home/agent/odo


- 2026-12-10T22:08Z Plane API: work-item routes are /api/v1/workspaces/<slug>/projects/<pid>/work-items/ (x-api-key); the legacy /api/projects/<pid>/issues/ returns 'Page not found' on this Plane build. Rate limit hits quickly — space calls ~5s apart.






- 2026-12-10T22:17Z ODO repo (ImMakingAJarvis/ODO): epic work branches are epic-ODO-1/task-N, PRs target epics/ODO-1; local clone store /var/lib/jarvis/repos/odo.git, worktrees under /var/lib/jarvis/trees/odo/. Board says ODO-36/37/39 Done but no web code exists in the repo.




- 2026-12-10T22:28Z improve loop (docs/improve-loop.md): idle jobs tag=improve priority=-50 class=background run above think jobs (-100); proposals live in ~/.local/share/jarvis/improve/proposals; jarvis-improve approve auto-queues improveplan-<id>; timer jarvis-improve-topup (install: scripts/install_improve.sh)






- 2026-12-10T23:14Z switchboard timeout sweep (e6eb34b, 2026-11-28) wakes ALL waiting jobs past deadline; container was stale until 2026-12-10 — if a waiting job sits overdue, check the image predates the fix. loopd discord.approver is OFF by default: tool approvals route to the API only and stall until expiry (approval_expiry_hours) unless decided via POST /v1/tasks/{id}/approvals (body: approval_id, hash, decision approve|deny, note, decided_by).


- 2026-12-10T23:20Z loopd ops/ dir holds .full spill files (plain text) alongside op JSON; Ops() must skip them or /v1/state 500s (fixed dad8c86, PR #356)




- 2026-12-11T00:23Z InfluxDB 2.x /api/v2/query needs a JSON envelope {query,type:flux} (raw Flux body = 400); Flux range(start:<positive>) is in the FUTURE — use negative offsets; HA InfluxDB entity_id tag = entity id without domain.












- 2026-12-12T08:11Z Crush v1.0.0 at ~/.local/bin/crush; bench driver 'crush' in scripts/bench_runtime.sh; Strata /metrics is JSON and needs the Bearer key


- 2026-12-12T08:11Z bench_runtime.sh workspaces are mktemp -d /tmp/bench-ws.XXXXXX and removed by its EXIT trap unless BENCH_KEEP=1, so a queued bench job can outlive the dir it names; recreate it from docs/runtime/bench/fixtures/<id>


- 2026-12-12T08:15Z bench_runtime.sh workspace /tmp/bench-ws.B9VtZq lost its slow-test dir and .state/ mid-run (edit-small survived, no bench process running, prior run ZTwz3p intact) — per-job fixture dirs can vanish; recreate with cp -a from docs/runtime/bench/fixtures/<id>




- 2026-12-12T08:20Z bench fixture gap: bench-1796945285-* (S3) dispatched a multi-file job pointing at /tmp/bench-ws.B9VtZq/multi-file, but that workspace only held edit-small/slow-test/slow-command and had no .state dir — the fixture copy step never created it. Fixtures live in docs/runtime/bench/fixtures/<id>; recreate with cp -a fixtures/<id>/. $ws/<id>/.






- 2026-12-12T08:28Z loopctl run (cmd/loopctl/run.go:80-88) refuses to start with exit 2 while ANY job in the agentjob store is Running with driver '' or 'local' — so ELR cards that measure through loopctl must be dispatched on a non-local driver (sonnet/opus). A local (Claude Code) round can never run them, by design: the box's agent owns the work slot.






- 2026-12-12T09:49Z ODO: InfluxDB 'homeassistant' bucket on Synology 111.1.2.222:8086 (org homeassistant, id da9ff399ff5fff4e) has 365d retention, not infinite. Car entities SolCamper(Rivian)+Silver Monkey(Tesla) are written to it; odo reads via entity_id tag WITHOUT domain prefix (solcamper_odometer). odo discover car-regex does not match these nicknames — vehicles.yaml hand-written.


- 2026-12-12T10:23Z [mainline-j6-prune-report] J6 (2026-12-12): weekly sweep jarvis-worktree-prune.timer (Sun 04:30, Persistent) releases only per-job trees whose job is done/failed, idle >48h AND clean — deployed, verified via systemd run (exit 0) + sandboxed test scripts/test_worktree_prune.sh (13/13). Raw 'jarvis-worktree prune' stays manual (time-only, force).
- 2026-12-12T10:23Z [mainline-j6-prune-report] J6 legacy worktree report (2026-12-12): 296 ad-hoc worktrees, ~16.1 GiB — 187 repo .wt-*, 49 ~/.wt-*, 23 ~/wt-*, 37 kanban task-*; 57 have uncommitted changes; 10 dangling registrations on the checkout. Full table: docs/legacy-worktrees-2026-12-12.md (regenerate: scripts/legacy-worktree-report). Nothing deleted — awaiting Nathan's hand-clear.












- 2026-12-12T10:48Z InfluxDB (2.9.1, Synology 111.1.2.222:8086) credentials: jarvis-secrets odo-influx-token is READ-ONLY; influx-rw (added by Nathan 2026-12-12) has write on org/bucket homeassistant — use it for bucket/admin API calls (e.g. PATCH /api/v2/buckets/{id})


























- 2026-12-12T11:08Z Compose services deployed from a job worktree must use the live stack's project name (docker compose -p ai-agent-build ...) or they join a separate network and service-name DNS (jarvis-engine etc) fails. engine-lan gateway: 111.1.2.27:11440, open on LAN, injects the strata Bearer key.


- 2026-12-12T11:11Z engine-lan (compose svc, cmd/engine-lan, jarvis-engine-lan) publishes the brain's OpenAI+Ollama compat API on 0.0.0.0:11440 = http://111.1.2.27:11440 for off-box clients; no client auth, it injects the strata key server-side and overwrites any client Authorization; never touches the engine container


- 2026-12-12T11:14Z github-bridge + repo-refresh-listener: event-driven mainline refresh via GitHub webhooks → RabbitMQ → merge listener (PR #366)


- 2026-12-12T11:18Z RabbitMQ is the permanent job broker (Nathan, 2026-12-12) — Kafka migration halted; kafka/kshadow/kafka-exporter containers stay up inert (kshadow is a pure tap, live AMQP path never reads Kafka); queue visibility = dashboard :8080 /api/queues + /api/pending + dead-letter requeue, mgmt API 127.0.0.1:15672


- 2026-12-12T11:24Z Plane live tests (internal/plane, internal/bridge, internal/planlabels, cmd/jarvis-board) are opt-in via JARVIS_PLANE_LIVE=1 — plain go test ./... no longer writes to the board; leftovers are removed with plane-sweep








- 2026-12-12T12:09Z review-sweep now consumes github.pull_request on queue review-merge-github: a merged PR settles its review record (settled_at) and wakes jobs parked on rev-<pr>-… corrs; settled records are never revived


- 2026-12-12T12:14Z Strata brain context bumped 128K->256K via scripts/engine_ctx_bump (detached watcher, log /var/lib/jarvis/engine-ctx.log); GGUF native ctx = 1M, so 256K is within native support


- 2026-12-12T12:26Z image.describe can only run when the GPU has free VRAM: brain resident = ~587MB free (gpu placement needs 3.2GB, cpu placement can't create its CUDA context; NVIDIA_VISIBLE_DEVICES=void breaks libcuda.so.1 injection). Always-on vision = brain mmproj follow-up (engine restart window).




- 2026-12-12T12:43Z [chat-1797065180-5fe4] the agent's notes are readable at http://111.1.2.27:8080/notes (dashboard container, NOTES_DIR mount); 'jarvis-notes link <file> ["heading"]' prints the URL — never write a bare 'see notes' in a notification




- 2026-12-12T12:59Z chat container: HA camera snapshots via HA_URL + ha-token secret mounted at /run/secrets/ha-token; verify with app -camera-check
- 2026-12-12T13:01Z chat container reads HA camera snapshots via HA_URL + ha-token secret at /run/secrets/ha-token; verify with app -camera-check






























- 2026-12-12T13:46Z secrets-rotation checklist at notes/ideas/secrets-rotation-checklist.md: consumer map for all 11 store secrets; loopd-token rotation needs container recreate (atomic rename breaks bind-mount inode); influx-rw/odo-influx-token have no in-repo consumer


- 2026-12-12T13:58Z jarvis-discord notify --item none hangs (boardItemLink resolves 'none' as a Plane item, then context deadline exceeded) — use plain notify with the link in the text


- 2026-12-12T14:02Z /opt/jarvis-art and /opt/jarvis-bench are manual pinned deploy points — merged fixes (gallery local-timezone, bench 20-prompt set) never reached them; both stale as of 2026-12-12, proposal imp-20261212-e702a8










- 2026-12-12T14:33Z 187 legacy worktrees (10.5 GiB, 51 uncommitted) at /home/agent/ai-agent-build/.wt-* per today's legacy-worktree-report; cleanup needs Nathan's go-ahead


- 2026-12-12T14:34Z [improve-refill-20261212] jarvis-jobs finish marks a job done even when its deliverable is uncommitted: the worktree release then fails with exit 128 ('contains modified or untracked files') and the job store still says done — a round that edits files must commit+push BEFORE calling finish, or the work is stranded in the worktree


- 2026-12-12T20:07Z think top-up pause switch: ~/.local/share/jarvis/think-paused flag or THINK_PAUSED=1 (timer also disabled); improve live backlog: ~/.local/share/jarvis/improve/backlog.md appended by refill runs, no PR




- 2026-12-12T20:16Z Dashboard login: DASHBOARD_USER/PASS live in ~/.config/jarvis/dashboard.env (0600), loaded by the dashboard compose service; /healthz is the only credential-less path (System map probe). local.env is 600 and NOT loaded by any container.






- 2026-12-13T00:57Z Loop runtime hold: while loopd has any ready/claimed/running/waiting job, ~/.local/share/jarvis/runtime.hold + loop.lock make jarvis-jobs next skip every driver-local job (ELR-116). Stale loopctl-* jobs (from loopctl run) keep the hold forever; check with: jarvis-jobs next 2>&1 | grep -c 'loop runtime has unfinished'. Bench on Strata: /metrics is JSON and needs the Bearer key (scripts/bench_runtime.sh handles it since ELR-92).






- 2026-12-13T01:06Z loopd holds the local lane (runtime.hold + loop.lock) while it has any unfinished task; if jarvis-jobs next says 'the loop runtime has unfinished tasks' for hours, check curl -s 127.0.0.1:9110/metrics | grep -E 'loopd_(ops_running|idle_while_ready)' — ops_running 0 with idle_while_ready climbing means loopd is stuck on ready tasks (seen 2026-12-12 after engine-down DNS failures, no retry)






- 2026-12-13T01:33Z GitHub: the only credential on the box is ghapp-token (installation token for GHAPP_ORG=ImMakingAJarvis, installation 173893356). The app thisappismakingajarvis is NOT installed on the buildjarvis org (id 269479892), and repo creation is 403 in ImMakingAJarvis too — the installation was granted only actions/contents/metadata/workflows/agent_secrets/pull_requests, no repository_creation. See docs/github-access.md.




- 2026-12-13T01:48Z dashboard :8080 has no login: DASHBOARD_AUTH unset, every page 200 on the LAN, every request is nathan/owner; container carries an unrotated placeholder DASHBOARD_PASS that must be dropped before auth is switched on


- 2026-12-13T01:52Z dashboard login switch is fail-open: DASHBOARD_AUTH=on with incomplete creds serves the LAN open (now logged, PR #403); memory_service /api/pending and notifier /api/approvals both 401 once the gate closes
- 2026-12-13T01:56Z agent-run round death and the queue: internal/agentjob/checkpoint.go:174 sets a job back to Ready when its round ends without every tool call answered. A round cut off mid-stream (transcript ends inside a streamed input_json_delta) therefore re-queues for resume by design — it is not broken result recording. Symptom: the same job re-dispatched repeatedly while its PR is already open and MERGEABLE.


- 2026-12-13T02:05Z agentjob.DataDir() returns a private temp dir inside test binaries when JARVIS_DATA_DIR is unset (PR #405) — tests can no longer write to ~/.local/share/jarvis; jarvis-chat logConversation likewise no-ops in tests






- 2026-12-13T02:24Z Strata KV is per slot (full ctx each, 0.62 GiB VRAM/slot); runtime.yaml slots/sched.slots must equal compose PARALLEL, shared_context false


















- 2026-12-13T03:45Z loopd runtime.hold: only ready/claimed/running DriverLoop jobs hold slot 0; if agent-run idle-polls with ready jobs, check ~/.local/share/jarvis/runtime.hold and the loop jobs' states












- 2026-12-13T05:45Z [pf-6] plane-bridge queues a Ready card as a run_task job ONLY if the card has a parent (a sub-item under an epic); standalone top-level Ready cards are ignored by design (internal/bridge/bridge.go evaluate(), 'item.Parent != ""'). Hand-made-card tests must create a sub-item, not a top-level item. A Ready sub-item without a model: label still queues, using the default split executor.














- 2026-12-13T20:33Z ~/.config/jarvis/local.env is BOTH bash-sourced (agent-local) and a compose env_file: values with spaces must be double-quoted or every local round dies with exit 127


- 2026-12-13T20:39Z livekit-agent container jarvis-livekit-agent: outbound-only WS client of livekit:7880; turn-detector weights baked into the image (HF_HOME, local_files_only at runtime); LLM route http://jarvis-engine:8080/v1 (container-internal, not host 11434)


- 2026-12-13T20:58Z No local planner is enabled since 2026-12-12: qwen3.8-27b/qwen3.8-flash-next/glm5.3-flash are all enabled:false, and the live brain qwen4-35b-a3b is tagged [executor] only — so epic planning 404s/401s and the bridge logs 'not planning — model qwen4-35b-a3b is not a planner'. Strata does accept the bare registry id qwen4-35b-a3b (routes to qwen4-35b-a3b-ud-iq4_xs), so the D1 naming gap does not block a planner role there.




- 2026-12-13T21:06Z livekit-api 2.0.1 mints room JWTs: AccessToken(key,secret).with_identity().with_grants(VideoGrants(room,room_join=True)).with_ttl(timedelta(hours=1)).to_jwt(); local.env LIVEKIT_KEYS value is quote-wrapped while LIVEKIT_API_KEY/SECRET are bare — strip quotes when comparing


- 2026-12-13T21:41Z voice container: schedule_job tool 500s — jarvis-jobs CLI not in image and job store mounted :ro (compose). livekit-agents 1.6.10 openai TTS default model gpt-4o-mini-tts (SSE) does not work against raw-MP3 endpoints; use model=tts-1


- 2026-12-13T21:42Z livekit-agents openai TTS plugin: model must be tts-1 for jarvis-voice /v1/audio/speech (default gpt-4o-mini-tts uses SSE and gets zero frames from raw MP3); patch lives only in the running container until #430 lands
- 2026-12-13T21:53Z voice window maintain: resourced now arms jarvis-swap out --voice --maintain <call minutes + 30>; the old code passed no --maintain (script default 4h) and docs/voice-call.md's '2h' claim was stale; ExtendVoice re-arms via direct jarvis-watchdog maintain (stream.go precedent)


- 2026-12-13T21:58Z resourced preemption knobs: JARVIS_CONF, VOICE_SERVICE_URL (default 127.0.0.1:8100), VOICE_PREEMPT_GRACE 10s, VOICE_PREEMPT_POLL 1s, VOICE_YIELD_TRIES 3, VOICE_YIELD_WAIT 5s


- 2026-12-13T22:04Z resourced reads the dashboard's settings.json via SETTINGS_FILE (default ~/.local/share/jarvis/settings.json) for the GPU tenant priority list; missing/invalid file falls back to the vc-4 default order (game>voice>photo>capability>round>chat, game+voice locked), logged








- 2026-12-13T22:17Z Agent jobs carry an owner (mu-3): job.json 'owner' field, empty reads as nathan via agentjob.Store.Get (lazy, no migration); jarvis-jobs add defaults owner to $JARVIS_USER






- 2026-12-13T22:29Z jarvis-chat now runs a bot hub: one Discord client per users.json record with bot.secret (token by key name from ~/.local/share/jarvis/secrets), reconciled on 30s mtime + SIGHUP; legacy DISCORD_BOT_TOKEN bot runs as nathan until his record carries a secret


- 2026-12-13T22:35Z dashboard /api/users/{id}/test probes Discord server-side (GET /users/@me, Bot header); the dashboard image has no curl, so container egress to discord.com can only be checked after merge


- 2026-12-13T22:48Z jarvis-jobs order is now class → owner round-robin (last started_at) → effective priority (Spec.Priority + user priority − 50) → age (mu-8, PR #445)




- 2026-12-13T22:56Z dashboard login (mu-9): DASHBOARD_AUTH=on -> Discord OAuth (secrets discord-oauth-client-id/-secret, session key dashboard-session-key auto-generated); basicAuth DASHBOARD_USER/PASS removed; JARVIS_DISCORD_API + DASHBOARD_PUBLIC_URL env knobs; memory_service.py /api/pending feed 401s once login is on








- 2026-12-13T23:19Z host /usr/local/bin/jarvis-review (2026-12-13) is an older generation than scripts/jarvis-review.sh on main: host enqueues reviewer jobs via jarvis-jobs add (driver local, class fix, priority 100); main publishes to review.<model> queues (review build Job 3). No install script for jarvis-review in the repo — host copy needs manual update after merges.






- 2026-12-13T23:34Z local throughput tokens come from Strata /metrics retained requests (~500), matched by time window; uncovered rounds report EngineOK=false and the guard never acts on unmeasured rounds



- 2026-12-13T23:44Z go test ./specs TestFactsDriftLiterals is red on origin/main (2026-12-13): 39 pre-existing errors (mu-3 users, pf-3 planner.default literals); fc-5's fix (PR #449 stack) deletes the allowlist and moves code to internal/facts but has not reached main. Clean main worktree reproduces it — do not attribute to feature PRs.


- 2026-12-13T23:47Z go test ./specs/ TestFactsDriftLiterals is RED on origin/main (d9cb14b, 2026-12-13): 42 drift hits (cmd/jarvis-jobs, dashboard, errq, resourced, models spell users/brain.model/executor.local/planner.default literals; plans.go allowlist lines stale). The fc-5 re-land (#449/#450) did not make it green. Needs a follow-up facts card.

- 2026-12-13T23:47Z go test ./specs/ TestFactsDriftLiterals is RED on origin/main (d9cb14b, 2026-12-13): 42 drift hits (users/brain.model/executor.local/planner.default literals spelled in cmd/jarvis-jobs, dashboard, errq, resourced, models; plans.go allowlist lines stale). The fc-5 re-land (#449/#450) did not make it green. Needs a follow-up facts card.





- 2026-12-13T23:58Z Strata engine (0.2.29-cuda13, qwen4-35b-a3b-ud-iq4_xs) now serves with vision ON: /health images:true, model declares image input, and it answers image questions correctly (red PNG -> 'Red'); the 'vision off' stable-fact note is stale as of 2026-12-13

- 2026-12-14T00:01Z go test ./specs/ red on origin/main since fc-5/#449 merges (TestFactsDriftLiterals: 36 hits + stale allowlist lines); improve proposal imp-20261214-848208 filed 2026-12-13

- 2026-12-14T00:17Z livekit-agent image build can abort 134 at interpreter exit (livekit FFI tokio thread vs finalization); download-files now os._exit's — re-run the build if it recurs

- 2026-12-14T00:30Z Plane project MAC (epic MAC-1) = M1 Max MacBook node plan; M1 Max GPU cap is iogpu.wired_limit_mb (default ~48 GB of 64, reset on reboot); Docker on macOS has no Metal, so a Mac brain runs natively under launchd

- 2026-12-14T00:37Z Strata v0.2.29 ships a macOS arm64 Metal engine (strata-q4-lite-0.1.77-macos-arm64-metal). The box image's control code (qwen4_family.metal_ud_hidden) does not refuse UD-IQ4_XS on a 64 GB Mac; on the Mac K/V is int8 only, and below macOS 26 prompt reading is ~10x slower. The box LAN link is a 1 GbE USB NIC (enxf44dad08206f).
- 2026-12-14T00:37Z A job can be dispatched twice at once: m1-plan-1 ran in two Opus sessions on 2026-12-13, and the first one to finish removed the shared worktree /var/lib/jarvis/trees/ai-agent-build/m1-plan-1 under the other.




- 2026-12-14T01:03Z plane-epic create takes its flags BEFORE the title positional (Go flag stops parsing at the first non-flag arg); 'plane-epic create "Title" --identifier X' prints usage and does nothing



- 2026-12-14T01:06Z plane-epic takes flags BEFORE the positional title (Go flag stops at the first non-flag arg): plane-epic create --identifier XXX "title"
- 2026-12-14T01:07Z jarvis-memory write path is broken: POST /index returns 500 (sqlite3.OperationalError: database is locked in upsert_doc) while /health, /stats and /search are fine — jarvis-notes pushes silently fall back to 'on disk, next reindex'. The only holder of ~/.local/share/jarvis/memory/memory.db is the jarvis-memory container's python3; the host jarvis-memory.service unit is inactive (do not start it). Fix queued as job mem-index-lock (2026-12-13).




- 2026-12-14T01:22Z memory service: the API container and memory-reindex write one SQLite file; since 2026-12-13 the write path sets busy_timeout=15s, retries with a fresh connection, and embeds before the transaction — a colliding push waits instead of 500ing


- 2026-12-14T03:00Z planworker: an openai-compatible (Strata) planner is resident — no /api/ps, no load/unload, never swapped; mismatch fails the job and swaps nothing

- 2026-12-14T03:25Z agent-cloud cloud_workers=3: each worker has its own worktree ~/ai-agent-build-cloud-<n> and its own NoBrakes marker nobrakes:running:cloud-<n>, so the marker excludes a worker from itself, never two workers from a job. Cross-worker exclusion is the per-job flock only.

- 2026-12-14T03:38Z worker container's /config,/prompts,/repo mounts pointed at the working checkout (stale registry, no qwen4-35b-a3b) — fixed to /home/agent/deploy/ai-agent-build in PR #468; until the worker is recreated after merge, dispatched plan jobs still fail 'model not in registry'
- 2026-12-14T03:40Z plan-verify trims a trailing /v1 from registry endpoints for host runs — the models client appends its own paths; container worker unaffected (ENGINE_URL replaces the endpoint)

- 2026-12-14T03:43Z jarvis-deploy-apply: a merge that adds a specs front-matter field bricks unattended deploys until the binary is hand-rebuilt (2026-12-13, 3 runs, recovered by owner); proposal imp-20261214-0bce41

- 2026-12-14T03:54Z github-bridge + repo-refresh-listener (live since 2026-12-12) have never received a GitHub webhook delivery — the hook is not registered on GitHub (app token 403s on the hooks API); jarvis-repo-refresh.timer (5 min) is the only working refresh path; specs/repo-refresh-listener.md's 'replaces the timer' claim is false until verified (proposal imp-20261214-62b510)



- 2026-12-14T04:10Z Cloud dispatch lanes: AGENT_LANES=split (agent.env) makes agent-run take -lane local only, so sonnet/opus jobs are consumed solely by agent-cloud.service — which is active but DISABLED at boot; a reboot leaves every cloud job ready with no consumer. jarvis-stack-status does not list agent-cloud.
- 2026-12-14T04:10Z Driver routing has 4 unreconciled sources of truth: job.json.driver (intent), state.ran_with/state.model (what ran), $JARVIS_CONF/driver (last round's driver, used as fallback at scripts/agent-run:384), and config/models.yaml (registry cloud model ids). Store audit 2026-12-13: 80 of 1382 jobs diverge.







- 2026-12-14T05:09Z [improve-verify-job-lifecycle] jarvis-jobs stop writes one lane-wide stop-signal file (no job id): with two sessions on a lane, stopping one job parks/kills the other (root cause of verify-local-planner-466 parking 2026-12-13); a job parked mid-run stays parked even after a clean finish — proposal imp-20261214-d93a9d









- 2026-12-14T10:26Z the memory dir a round gets is derived from the cwd: job worktrees under /var/lib/jarvis/trees/... resolve to ~/.claude/projects/-var-lib-jarvis-repos-ai-agent-build-git/memory (EMPTY, no MEMORY.md); the 36 real memory files live under -home-agent-ai-agent-build/memory

- 2026-12-14T10:31Z lw-5 panel/switch/guard are NOT live: live dashboard/resourced/jarvis-jobs lack the code; go live only after PR #451 merges + dashboard image rebuild + resourced/jarvis-jobs reinstall. The workers switch writes local_workers in settings.json but nothing enforces it yet. Strata /metrics content-negotiates: openmetrics Accept gives a Prometheus '#' stream, JSON needs application/json (or no Accept).


- 2026-12-14T10:38Z [improve-photo-job-failure-triage] photo job failures 2026-11-08 root cause: jobs ran as iGPU 3B model rounds driving jarvis-photo CLI (no tool calls / wrong --job syntax / autocompact thrash); fixed by a94deff code executor (no model round), verified by photo-evb7




- 2026-12-14T11:09Z copyBackNotes (internal/agentjob/notes.go) copies only notes/agent/*.md and notes/conversations/agent-*.md back from job worktrees — any other notes path a job writes (e.g. notes/audits/) is lost at tree release




- 2026-12-14T11:40Z [improve-refill-20261214-3] RabbitMQ has 642 flow.*/cap.* queues with zero policies (no TTL/expiry); Prometheus has 10 targets up and zero alert rules





- 2026-12-14T12:10Z 2026-12-14: parallel-queue concurrency verified live (jobs.jsonl overlaps: 4 sonnet pqtest jobs at once 12-13 23:50-23:53Z; 3 opus jobs 12-14 00:07-00:46Z via agent-cloud worktrees) — but AGENT_LANES=split is NOT in the running agent-run env (started 12-11, env file changed 12-13 17:02 PST, restart never fired), cloud_workers=1, agent-cloud.service disabled; proposal imp-20261214-2da65d




- 2026-12-14T12:47Z go test ./specs/ TestFactsDriftLiterals is red on origin/main as of 2026-12-14 (hits: brain.model/executor.local/planner.default/users spelled in cmd/, docs/, docker-compose.yml) — pre-existing, unrelated to dashboard work; needs its own assumes/facts fix






- 2026-12-14T13:20Z reviewer containers mount the host .gitconfig + main App key, so a reviewer can push to the PR branch; the worker's go gate runs PR code (docs/work-board/review-bot-plan.md rb-5 retires both)

- 2026-12-14T13:24Z plane-epic: flags must come BEFORE the title positional (Go flag stops parsing at the first non-flag arg) — 'plane-epic create "title" --identifier X' prints usage instead of creating

- 2026-12-14T13:28Z plane-epic create takes flags BEFORE the positional title: 'plane-epic create --identifier OSS "Title" --description ...'. Passing the title first makes Go's flag parser stop at the positional and the command prints usage and exits 0 (silently wrong).
- 2026-12-14T13:28Z go test ./specs/ is red on main (2026-12-14): config/facts-drift-allow.txt still lists internal/dashboard/plans.go:brain.model, :planner.default, :planner.default_email which no longer have hits. Pre-existing, not caused by docs PRs.



- 2026-12-14T13:39Z engine-lan gateway (:11440) is deliberately open on the LAN with NO client auth — it injects the Strata engine key for every caller (specs/engine-lan.md 'Failure modes'; proxy() in cmd/engine-lan/main.go overwrites Authorization). Host has no firewall: ufw inactive, iptables INPUT ACCEPT (0 rules), DOCKER-USER empty; 111.1.2.27 is a local interface in public IP space (111.1.2.0/24) with a default route to the internet, so the upstream router is the only isolation. Proposal imp-20261214-a0bf0b pending.


- 2026-12-14T13:54Z [improve-loopd-plane-run-redispatch] loopd re-dispatch: plane-bridge 5m catch-up re-triggers terminal plane-run entries on Ready cards (consumer.go applySchedule) — 14 stuck cards looped 73x/6h on 2026-12-14; proposal imp-20261214-eb7cc3 bounds it (Done-filter, cooldown, cap, reconcile)





- 2026-12-14T14:25Z improve refill runs must write notes/ideas/improve-refill-<date>-<run>.md (suffix the run number) — improve-refill-20261214.md was reused by run 1 and run 5, so run 5's note never reached the live checkout

- 2026-12-14T14:42Z failed-job evidence lives in <job>/output.txt (bounded tail) beside state.json; run.go:1131 writes it — state.json's error is often just 'exit status 1'





- 2026-12-14T15:14Z [improve-oss-release-redaction-audit] OSS scrub audit baseline (2026-12-14): code dirs are not clean — 6 functional hardcoded LAN-IP defaults (internal/art DefaultGallery, cmd/loopd LinkBase, dashboard auth.go defaultPublicURL, dashboard notes.go fallback, scripts/cast_audio.py HA_URL, scripts/jarvis-notes DASHBOARD_URL) plus jarvis-chat runtime 'Nathan:' log strings; owner name in 255 tracked files, box IP in 75. Checklist proposal imp-20261214-3253a8.


- 2026-12-14T15:29Z [improve-voice-call-preemption-verify] LiveKit voice path (jarvis-livekit-agent) posts its LLM straight to the brain (AGENT_LLM_URL=http://jarvis-engine:8080/v1) with RUNTIME_URL empty — it bypasses loopd's reserved chat slot and never requests a resourced swap window. The swap-window preemption (vc-4) belongs to the voice-service call path (POST /voice/session/start / trigger phrase → Moshi, no tools). A round cut for a call is requeued via the restart-signal and re-runs cold (only !fixnow saves context).

- 2026-12-14T15:40Z memory service (jarvis-memory) has no repo mount: compose gives it only /opt/jarvis-memory and ~/.local/share/jarvis, so index_repo_docs sees nothing and notes/conversations/ (verbatim discord-*.md + agent-*.md, 1.51 MB) has never been indexed. jarvis-notes add still works (POST /index). Proposal imp-20261214-57d7e8.



- 2026-12-14T16:14Z Cloud API quota outage active 2026-12-14: opus/sonnet driver rounds die with 'API Error: 400 ... usage limits', regain access 2027-01-01; no fallback existed — proposal imp-20261214-a5b46e pending approval

- 2026-12-14T16:17Z jarvis-image-freshness (-stale-only/-json) audits every built compose image against its newest source commit; RUNTIME-ONLY = code is bind-mounted, check the mount not the image






- 2026-12-14T16:59Z job store ~/.local/share/jarvis/jobs: 19 GB / 1772 dirs (2026-12-14); transcript.txt = 18.9 GB of it (unbounded JSONL session streams); 95% is done jobs; nothing prunes job dirs (jarvis-worktree-prune = worktrees only); proposal imp-20261214-abfe1b: prune transcripts of done/failed/skipped jobs older than 14d, frees ~10.3 GB

- 2026-12-14T17:12Z [improve-plan-chain-orphan-followthrough] jarvis-worker/chat/review-sweep mount config from /home/agent/ai-agent-build (working checkout, docker-compose.yml:542/669/985) — stale branch there breaks registry lookups; deploy tree is the rule

- 2026-12-14T17:14Z Local kanban store is a frozen legacy snapshot: last write 2026-11-20, 133 tasks, 0 comments; Plane has 475 issues and is ahead on every linked pair. board-migrate's retire-old-board step (WBD P5) never happened. internal/nobrakes nightly auto-enqueues on a kanban 'nightly' tag that exists only there.









- 2026-12-14T18:25Z engine rollback slots: cutover start_old_engine mounts host /dev/shm/jarvis-slots (RAM tier) at /var/lib/jarvis/slots-ram — not the compose disk tier /var/lib/jarvis/slots; /opt/jarvis-engine/models holds 38.8 GB unreferenced .bak.q4/.bak.q6 quants beside the 16.4 GB rollback GGUF

- 2026-12-14T18:26Z mac-node readiness: 3 cards ready now (mac-1, mac-10, mac-11), 2 decisions open (DHCP, Remote Login), lw-4 #451 MERGEABLE unblocks mac-3/4/5/9


- 2026-12-14T18:40Z notes/ideas/improve-refill-<date>.md collides across same-day refill jobs — refill-1's file overwrote later rounds'; write notes/ideas/<job-id>.md instead

- 2026-12-14T18:55Z [improve-state-backup-coverage] 2026-12-14 backup audit: NO backup path exists for agent state. /mnt/win-backup (fstab) is the same-chassis Windows partition, ro, no jarvis data — not a destination. Repo+notes recover via GitHub; unique local-only: jobs/ 19G (1444 transcripts), kanban 612K/133 tasks, secrets 48K, improve store, /var/lib/jarvis/slots 12G, ~/.claude 1.4G, custom jarvis-* units + agent.env. memory.db is derived (reindexable). Pending proposals: imp-20261214-1ec121, imp-20261214-37cd16 (need Nathan: destination, scope, retention).

- 2026-12-14T18:55Z secrets-store audit 2026-12-14: used = loopd-token (compose mounts), 5x plane-*-bot (reviewplane/keys.go), Claude-API-Key-9152027 (agent.env rotation source), Brave-API-key (hermes fallback, env-shadowed); orphans = influx-rw, odo-influx-token, ha-token. Proposal imp-20261214-ec15f6 pending approval.



- 2026-12-14T19:27Z go test ./specs (TestFactsDriftLiterals) red on clean origin/main 2026-12-14: 54 un-allowed fact-literal hits + 6 stale config/facts-drift-allow.txt lines; needs a cleanup job


- 2026-12-14T19:40Z [improve-planerun-dep-wait-stall] Plane dep chains can deadlock: bridge only schedules Ready sub-items; a dep in Backlog/Blocked never runs, so Ready waiters churn every 5 min (task-runner settles Skipped, card stays Ready). Check journalctl -u task-runner for repeated 'run_task waiting' with zero 'run_task done'.





- 2026-12-14T20:26Z kshadow 'Offset Out Of Range' loop root cause: mirror.go:243 + kq/scan.go:43 use io.SeekStart, which kafka-go treats as relative-to-first-offset (absolute = kafka.SeekAbsolute); deterministic since events log-start passed 0 via retention. Proposal imp-20261214-2dcbc6; mirror writes themselves are fine.



- 2026-12-14T20:46Z notes canonical store = /home/agent/ai-agent-build/notes (worktree notes copy back at job finish, then the tree is cleaned — commit 6072039); the git half of persistence is manual, enforced by nothing

- 2026-12-14T21:01Z dashboard serves job logs through runtime/redact since PR #502: transcripts stay raw on disk, HTTP serve path (HTML log, events stream, raw stream, live SSE) is scrubbed; redactor refreshes on secret add/remove

- 2026-12-14T21:03Z Alerting boundary: jarvis-watchdog covers only jarvis-engine/-igpu, rabbitmq, worker + agent-run(failed) + agent.log; the other ~38 containers are covered solely by Docker restart policies (silent crash loops), only jarvis-engine and jarvis-sim-racetrack have HEALTHCHECK, and Prometheus has no rule files/alerts. See specs/jarvis-watchdog.md Coverage (PR #503).


- 2026-12-14T21:13Z jobs.jsonl lives at ~/.local/share/jarvis/jobs.jsonl (data dir), NOT inside jobs/ — 51MB, ~260k lines, last-record-per-id wins; agentjob.Open(dir) puts per-job dirs under dir/jobs/





- 2026-12-14T21:56Z jarvis-redis is a keep: per-job live streams (jarvis:job:<id>, XADD by agent-run, tailed by dashboard /jobs/{id}) + NoBrakes flag store (nobrakes:*) + !fixnow context; RabbitMQ carries the capability bus, not these




- 2026-12-14T22:43Z jarvis-jobs plan-deliver --job <plan job> --tasks list.json files a plan's TaskList into the store via planworker.Deliverer (jobs <plan>-t<n> + task.submitted events); --keep-executor keeps the cards' own executors, --dry-run validates without writing


- 2026-12-14T23:17Z errq transient rule: bare EOF / 'use of closed network connection' count as connection errors (reConnClosed, case-sensitive); local-engine health wait is TransientWaitMaxLocal=15m (a swap window), cloud stays 5m.

- 2026-12-14T23:23Z go test ./specs/ currently fails on origin/main: users fact-drift hits in cmd/jarvis-chat, cmd/resourced, internal/agentjob etc. — pre-existing, not caused by feature branches.

- 2026-12-14T23:32Z cmd/plandeliver runs the real planworker.Deliverer from the agent lane (plan jobs whose worker run failed); prompts/task.schema.json requires epic minLength 1 and rejects deps not in the same TaskList, so cross-plan deps cannot be expressed

- 2026-12-14T23:36Z plan_epic jobs can fall back to the agent-run loop (worker plan handler unavailable); the planning run's deliverable is ingesting the plan's cards as jobs <plan-job-id>-t<N> with depends_on wired, as the PLG delivery does



- 2026-12-14T23:47Z go test ./specs/ TestFactsDriftLiterals is RED on main (e3444bb): 19 hits for fact 'users' across cmd/jarvis-chat/*.go, specs/chat.md, specs/jarvis-discord.md, specs/memory.md — pre-existing, unrelated to PR #522

- 2026-12-14T23:52Z Stray job store /home/nathan/.local/share/jarvis/jobs holds 7 ready jobs that never ran (2026-12-13); agent store is /home/agent/.local/share/jarvis/jobs






- 2026-12-15T00:09Z Jarvis Postgres: container jarvis-postgres (postgres:18.7), LAN 111.1.2.27:5432, TLS via /var/lib/jarvis/tls CA, scram-sha-256; roles jarvis_owner/app/reader/nathan + groups jarvis_read/worker; db jarvis (owner jarvis_owner, PUBLIC locked); data /var/lib/jarvis/postgres; bring up with scripts/setup_postgres.sh

- 2026-12-15T00:15Z jarvis-bench container is Exited (since ~2026-12-12); bench code deploys via scripts/install_bench.sh to /opt/jarvis-bench and starts with docker compose up -d bench; status page verified in a throwaway jarvis/art:local container (uid 1001 — bind-mounted dirs must be chowned 1001:1001)

- 2026-12-15T00:19Z internal/settingsui: a section's Field.Key IS its settings.json key, so Values/ToKeys marshal settings.Settings and pick keys — no per-section code. Widget sections (cloud-lane, users) own no settings.json key.


- 2026-12-15T00:25Z docker-compose.yml now sources RABBITMQ_URL from /home/agent/.config/jarvis/rabbitmq.env (env_file) for 23 services; a missing env file makes 'docker compose up' refuse the WHOLE project, so provision it (scripts/jarvis-rabbit-env) before deploying. RABBITMQ_PASS has no default (:?).


- 2026-12-15T00:39Z planworker.Deliverer maps depends_on only within one TaskList and silently drops cross-epic ids (internal/planworker/deliver.go:135); cross-epic gates must be added to the stored job spec after delivery
- 2026-12-15T00:39Z agentjob.readyCandidates (internal/agentjob/group.go:267) is the dep gate the runner uses; SweepDeps parks only on failed/skipped/missing deps, so a ready dep just delays



- 2026-12-15T02:18Z origin/main (cca04a8, 2026-12-14) is red: internal/errq/hook_test.go:226 missing closing brace (vet/test fail to parse; stash errq-eof-fix-1797287312 from a parallel job) and specs facts_drift fails on specs/memory.md + specs/postgres.md spelling fact users


- 2026-12-15T02:26Z internal/queue: one delivery budget now — applyRetryBudget (pluginq.go) is called by both ConsumeLoopEvents and ConsumePlugin; MaxAttempts=3 then dead-letter to jarvis.dlx



- 2026-12-15T02:34Z setup_postgres.sh --profile-only re-writes /etc/profile.d/jarvis-pg.sh only; an unrecognised arg is now an error (was: silent full re-setup). scripts/jarvis-infra-restart postgres --yes calls it after an endpoint moves.

- 2026-12-15T02:41Z voice WS /voice/ws had a latent TTS cancel race: finally-block worker.cancel() dropped all audio on a fast one-burst LLM reply (fixed 2026-12-14, PR #549). Voice deploy: code to /opt/jarvis-voice + compose build/up per specs/voice.md; second in-container instance on a spare port can verify new code without restarting the live service (needs voice_prompts copied alongside).

- 2026-12-15T02:43Z Agent-job queue semantics: a plan card is marked done when the worker's round ends (PR opened), NOT when the PR merges — a downstream card with depends_on that card can be dispatched against an API that is not on origin/main yet. Before building on a 'done' dependency, check the dep's PR state (gh pr view <n> --json state,mergedAt).






- 2026-12-15T02:59Z NAS backup share is JarvissFolder (not 'Jarviss' — that name never existed; Nathan's 2026-11-04 clarification was misread for months). /mnt/jarvis automounts it on access (mnt-jarvis.automount, cifs soft/30s/nofail, uid 1001, unmounts after 600s idle); backup tree /mnt/jarvis/backups/jarvis-db; install: scripts/install_nas_mount.sh; creds /etc/jarvis-nas.credentials (root 600)



- 2026-12-15T03:09Z GitHub App ThisAppIsMakingAJarvis (id 5313087) declares repository_creation:write at the app level but installation 173893356 was never granted it — the granted set is a subset of the declared set. The fix is a one-time owner action: accept the pending permission change on the installation.

- 2026-12-15T03:13Z Dashboard container gets RABBITMQ_URL inline from docker-compose.yml's dashboard service environment: (~line 719), NOT from its env_files — neither /home/agent/.config/jarvis/agent.env nor dashboard.env defines it. Relevant now that queue.ResolveURL() has no default: moving that line into an env file would break dashboard startup.











- 2026-12-15T03:42Z jobdb.Migrate takes pg_advisory_lock(7710001) BEFORE creating schema_migrations — CREATE TABLE IF NOT EXISTS is not race-free (23505 pg_type_typname_nsp_index); the plan's step order is wrong here.
- 2026-12-15T03:43Z Postgres: a database with no line in postgres/pg_hba.conf is unreachable over TCP; jarvis_test lines ship in PR #571 and only reach the server when the deploy tree picks the merge up.

- 2026-12-15T03:45Z agent-run context window is set by systemd/agent-run.service.d/output-tokens.conf (MAX_CONTEXT_TOKENS + AUTO_COMPACT_WINDOW) and must move with the engine's CONTEXT; it applies to every driver, local and cloud. Installed at /etc/systemd/system/ and defaults in /usr/local/bin/agent-local — a repo change needs install_agent_run.sh + daemon-reload, and only lands on the next agent-run start.

- 2026-12-15T03:50Z dashboard RESOURCED_URL env overrides the resourced /state endpoint (default http://127.0.0.1:9104) — useful for fixture-driven live checks of /api/resources on a spare port






- 2026-12-15T04:46Z repo-refresh-listener was found down and disabled 2026-12-14 (restarted + systemctl enable); dead.repo-refresh-github holds 176 stale cap.capwr-* capability dead-letters



- 2026-12-15T05:17Z scripts/jarvis-node add needs rabbitmq/remote-user.sh in permission-regex mode (PR #574); without it add stops at a message naming the call. Its revoke refuses to run at all unless jarvis-jobs has drain-node.
- 2026-12-15T05:17Z psql \password works with the password piped on stdin (docker exec -i ... psql -c '\password <role>'), two lines: value then confirmation.



- 2026-12-15T05:30Z Plane project identifier for the OSR epic is OSS (item OSS-1 'Open-source product'), not OSR — job cards saying OSR-<n> map to OSS-<n>


- 2026-12-15T06:09Z GitHub webhook not registered or misconfigured - github-bridge service healthy but not receiving events from GitHub (verified with test webhooks, real PR merges not triggering)

- 2026-12-15T06:11Z go test ./specs/ is red on origin/main as of 2026-12-14: 22 facts_drift_test lines, all the 'users' fact (specs/chat.md, jarvis-discord.md, memory.md, postgres.md, internal/dashboard/*_test.go); fix open as PR #581. Check any new spec failure against that baseline.

- 2026-12-15T06:12Z Live RabbitMQ (jarvis-rabbitmq) serves plaintext amqp on 5672 only — no ssl listener, no 5671, as of 2026-12-14. Any status/settings surface must not advertise amqps/5671 until PR #533 (compose TLS port) merges and the broker is reconfigured.

- 2026-12-15T06:34Z gh CLI auth is 401 but git pushes via a ghapp-token credential helper; GH_TOKEN=$(ghapp-token) gh <cmd> works for API calls (PR #590)


- 2026-12-15T06:44Z agent-cloud is a boot unit and was disabled while AGENT_LANES=split — enabled 2026-12-14; the cloud lane never started after a reboot





- 2026-12-15T10:04Z jarvis-postgres (rebuilt 2026-12-15 from deploy tree/main) has a pg_hba.conf without the jarvis_test lines that exist on the pgq stack branches — scripts/test-pg needs JARVIS_TEST_PG_DSN pointed at a scratch server (e.g. docker run postgres:18 trust on 127.0.0.1:55433) until the stack merges













- 2026-12-15T10:44Z Sonnet API at usage limit until 2027-01-01 (errq 2026-12-14); cloud-lane jobs must run local for now




- 2026-12-15T11:19Z jarvis-watchdog logwatch (agent.log ECONNREFUSED/api_error round-death signature) is dormant since PR #611 removed the runner's stdout tee; agent.log now holds only runner status lines. Round output lives in ~/.local/share/jarvis/jobs/<id>/transcript.txt and Redis stream jarvis:job:<id>.


- 2026-12-15T11:41Z agentjob db modes: claims carry leases (job_lease_seconds, default 180, 60..1800); keeper renews at ttl/6; reaper reaps expired leases only (no PID/loop.lock checks, NULL-lease left alone); fencing refuses stale writes with ErrLeaseLost + stale_write event; JARVIS_WORKER_ID names the worker; drain-node <node> requeues a box's leases


- 2026-12-15T11:50Z agentjob round prompts now end with runner.JobNotesSpec; Runner.finish stores <job>/job-notes.md (or capped result text) via internal/runner.SaveRoundNotes — FileStore interface, pgq job_files store implements it later









- 2026-12-15T12:29Z JDB (jobs-in-Postgres) is NOT on main as of 2026-12-15: no internal/jobdb, no 'jarvis-jobs db' subcommand, no scripts/jarvis-infra-restart. Only pgq-2 (#529) merged; pgq-6..pgq-15 are open PRs #571,#578,#586,#590,#596,#601,#608,#613,#618, all mergeable with 1 review request and 0 reviews. The live job store is still files-only (~/.local/share/jarvis/jobs). Live cutover jobs pgq-12/pgq-16 must not run until that stack merges.

- 2026-12-15T12:36Z dashboard /mcp is registered on an outer mux in Server.handler() ahead of requireLogin — an MCP client has no Discord session, so the session gate would only redirect it; the route carries its own bearer check
- 2026-12-15T12:36Z /home/agent/.config/jarvis/mcp-tokens.json exists but holds 0 tokens as of 2026-12-15 — no reader token has been minted yet, so POST /mcp fails closed for everyone until one is

- 2026-12-15T12:37Z [plan-dashboard-friendly-plan-1797287312-t11] uix epic (/settings sections, /resources) is not on main: settingsui is declared but unimported, /resources 404s. Blocker PRs uix-3 #542, uix-7 #566, uix-8 #573, uix-9 #593, uix-10 #598, uix-5 #588 all open. Live check job uix-11 blocked on them.



- 2026-12-15T12:56Z Review App conf ~/.config/ghapp-review does not exist on the box yet (review-bot plan step 5) — the review-bot reconcile cannot mint a token until Nathan creates it
- 2026-12-15T12:56Z plugind has no compose service yet (plg-5, PR #589) — plugins have no host on main; the review-bot reconcile's REVIEW_APP_CONF mount is recorded in specs/plugin-review-bot.md instead






- 2026-12-15T13:32Z The box's RabbitMQ has no dispatch.* queues until jobsd (pgq-17) is deployed; a consumer on them gets 404 NOT_FOUND, which queue.WaitDoorbell reports as ErrQueueNotDeclared — not a dead broker.

- 2026-12-15T13:38Z jobops.ReadAudit reverses only when n>0 AND n<len(entries) — a log shorter than n comes back oldest-first; callers promising 'newest first' must sort themselves




- 2026-12-15T13:57Z [plan-jobs-mcp-plan-1797294450-t8] plane-epic create parses flags Go-flag style: the flag must come BEFORE the positional title (plane-epic create --identifier JMC "Title"); the usage text shows <title> --identifier XXX and fails with a usage dump if followed literally. JMC Plane project + JMC-1 epic created 2026-12-15 (was missing; jmc-7/jmc-8 reference it).

- 2026-12-15T14:06Z jarvis-jobs finish <id> <code> from inside a round now reads the live transcript.txt back when output is empty, so errq reports keep the round's last words; a round-set Failed verdict survives a 0 exit (2026-12-15, PR #637)


- 2026-12-15T14:26Z github-bridge publishes github.pull_request but has logged zero github.pull_request_review events (3 days to 2026-12-15) — the main App's 'Pull request review' subscription is unconfirmed; rvb-9 and plg-12 need it


- 2026-12-15T14:56Z jarvis-rabbitmq: compose pins hostname 9eb3df113aa5 (mnesia dir rabbit@<hostname> must survive recreates) and ulimits.nofile 65536 (1024 soft cannot recover ~1020 durable queues). Recreate without the pin = empty node, 403 logins. specs/rabbitmq.md has both failure modes.
- 2026-12-15T14:56Z rabbitmq queue count 2026-12-15: 1020 durable queues and growing — fd headroom is fine at 65536, but a queue-cleanup pass (stale flow.*/taskreplies.* e2e leftovers) may be worth an improve item



- 2026-12-15T15:01Z jarvis-jobs skip <id> [reason...] records the reason in the job state summary and files no errq fix job — the sanctioned close for a duplicate job (PR #640, 2026-12-15)


- 2026-12-15T15:15Z jarvis Postgres: schema_migrations needed GRANT SELECT to jarvis_app/jarvis_worker for jobsd startup (applied on live DB 2026-12-15; migration 0001 still lacks it). pgqtest pool dispatch test: declare dispatch.<pool>.any bound <pool>.# via rabbitmqadmin -u jarvis -p jarvis-local; management API 405s for guest

- 2026-12-15T15:23Z jobdb schema_migrations: service roles (jarvis_app/worker/read) need SELECT — permission-denied is fatal at jobdb.Require startup; granted by migration 0002




- 2026-12-15T15:33Z go test ./... on main also fails in runtime/loop, runtime/tools and specs (facts-drift, 'users' fact) — pre-existing, reproduce on a clean origin/main worktree


- 2026-12-15T15:47Z pgq-23 (dashboard ledger/history/nodes) cannot be built until pgq-6 #571 (internal/jobdb pool + schema 0001), pgq-13 #608 (events read path) and pgq-11 #601 (job_runs writer) merge — internal/jobdb is not on origin/main and main's go.mod has no pgx, so a jobsdb.go importing it would not compile and the live /ledger curl check cannot pass (services deploy from main only).


- 2026-12-15T16:00Z [plan-jobs-mcp-plan-1797294450-t8] JMC (jobs MCP) is NOT live as of 2026-12-15: origin/main has no internal/jobops or internal/mcpserver, dashboard POST /mcp -> 405, GET /api/jobops/audit -> 404, 'jarvis-jobs mcp-token' unknown command. Chain open in PRs #610 #614 #619 #623 #628 #633. jmc-8 (live check) cannot run until those merge and the dashboard image is rebuilt.

- 2026-12-15T16:09Z sudo -iu nathan bash -lc '<one-liner>' re-parses the command in nathan's login shell, breaking loop variables/quoting — put loops in a script file and run: sudo -iu nathan bash /path/script.sh

- 2026-12-15T16:15Z dashboard: PLUGIND_URL=http://plugind:9120 (plg-7); plugind absent → /api/plugins 502 and /settings Plugins banner; go vet ./... was broken on main by merge 95ec58e (missing brace in errq hook_test.go), fixed on the plg-7 branch


- 2026-12-15T17:44Z pgq-25 (retire Kafka/kafka-exporter/kshadow) blocked on Nathan's Retire/Keep answer 2026-12-15 — asked twice (08:18, 09:19), no reply; job requeued, removal scope mapped in notes/conversations/agent-2026-12-15.md; containers still running, nothing changed


- 2026-12-15T17:55Z dashboard /channels (plg-18) reads msgboard Redis keys directly; claims key builders are unexported so channels.go mirrors jarvis:board:claims:* prefixes; posting goes out as board.<ch>.post events for the message-board plugin to append (it is the board's one writer)

- 2026-12-15T17:59Z jobops.TokensPath()/AuditPath() honour $JOBOPS_TOKENS/$JOBOPS_AUDIT; jarvis-jobs audit subcommand reads the NoBrakes log (<dataDir>/nobrakes/audit.jsonl), NOT the jobops audit log (<dataDir>/jobops-audit.jsonl) — two different logs


- 2026-12-15T18:28Z jarvis-jobs finish from inside the job's own live round writes state only — OnEnd (errq report, worktree release) fires once at the runner's settle at process exit; recorded Failed survives the settle


- 2026-12-15T18:48Z Kafka stack retired 2026-12-15 (pgq-25, PR #654). Volume ai-agent-build_kafka_data to be deleted by 2027-01-14. Containers stopped by hand after merge (deploy-apply never touched kafka*).



- 2026-12-15T19:05Z the shared 'dead' queue on this box holds real dead letters (253 on 2026-12-15); ListDead(max) peeks oldest-first, so tests probing fresh dead letters need a limit that clears the pile


- 2026-12-15T19:11Z pre-existing red on main 2026-12-15: specs TestFactsDriftLiterals fails on origin/main (users-fact drift, many files); #589 branch adds internal/queue TestPluginMessageDeadLettersInsteadOfLooping which fails consistently there — both flagged, neither blocks compose work







- 2026-12-15T19:30Z plugind is not deployed: no cmd/plugind, no plugind compose service, no internal/plugins/ on origin/main as of 357c56d — plugin tasks plg-4..plg-20 are all unmerged PRs




- 2026-12-15T19:45Z go test ./specs TestFactsDriftLiterals fails on pristine origin/main (users-fact literals) and internal/errq hook_test.go has a syntax error on main (fix: PR #644) — repo-wide go vet/test gates are red independent of feature branches

- 2026-12-15T19:53Z agentjob db/dbonly modes: mirror failures log to <dataDir>/jobdb-errors.log under prefix 'agentjob: mirror:' (MirrorLogPrefix) — stable counter token; files-mode store never opens a pool

- 2026-12-15T20:00Z main's go vet is red from merge #467 dropping a brace in internal/errq/hook_test.go (fix: PR #644); internal/settings + one dashboard test fail on machine-env postgres leakage — both pre-existing, verified on clean base




- 2026-12-15T20:29Z go test ./specs/ fails on origin/main: TestFactsDriftLiterals flags 24 'fact users' literals repo-wide (setup_postgres.sh, specs/chat.md, specs/postgres.md, ...) — pre-existing, unrelated to the jobs-db stack




- 2026-12-15T20:50Z internal/jobdb schema facts for relay work: outbox column is published_at (partial index job_outbox_pending); not_before is a generated column on jobs, not on job_outbox; job_events is append-only by trigger job_events_append_only, so deletes must disable/restore it in one tx; spec/state are jsonb so Postgres re-renders them (never byte-compare).

- 2026-12-15T20:59Z jarvis_test_owner role password (throwaway jobdb test DB, 111.1.2.27:5432/jarvis_test) now equals the postgres-owner secret value; DSN: sslmode=verify-full, sslrootcert=/etc/jarvis/jarvis-ca.crt

- 2026-12-15T21:02Z docker/jarvis-go runtime image is debian:trixie-slim with NO wget/curl (only ca-certificates, procps, pciutils) — to scrape a jarvis-go service's metrics port use a container that has wget, e.g. docker exec jarvis-prometheus wget -qO- http://<svc>:<port>/metrics (prom image is busybox-based)

- 2026-12-15T21:13Z errq.Redact redacts URL userinfo (scheme://user:pass@host → password replaced); it did not before 2026-12-15, so AMQP/Postgres dial errors leaked the broker password in logs

- 2026-12-15T21:18Z jarvis_test DB on jarvis-postgres is owned by jarvis_test_owner; jarvis_owner needed GRANT CREATE on it for jobdbtest schemas (granted 2026-12-15)

- 2026-12-15T21:21Z agent-run/agent-cloud doorbell dispatch (PR #682) is inert until PR #680 merges and jarvis-jobs is rebuilt — old binary exits 2 on -wait and the loops fall to the idle path; install binary before restarting the loops

- 2026-12-15T21:28Z internal/errq/hook_test.go had a missing closing brace on main (since 95ec58e) breaking go vet ./... and the whole test suite; fixed in PR #683. specs TestFactsDriftLiterals (users fact) fails identically on clean origin/main — pre-existing.





- 2026-12-15T22:08Z show -json exists in two competing stacks: #669 fixed row {id,spec,state,status,...} vs #639/#686 whole flattened Job{Spec,State} doc; .kwh/.model are top-level in the latter, nested under .state in the former



- 2026-12-15T22:22Z dashboard reads the job store via JARVIS_JOBSDB_DSN (user jarvis_reader, 5s statement_timeout); unset => the five pages render a notice, not an error

- 2026-12-15T22:28Z jobs DB roles: nathan is SELECT-only via jarvis_read group (job text's 'ad-hoc writes' was wrong); go vet ./... is pre-existing-red on origin/main at internal/errq/hook_test.go:226




- 2026-12-15T22:40Z jarvis-jobs finish <id> <code> is for rounds that ran OUTSIDE Runner.Run (post-reboot resume only). A round still holding its round.lock gets exit 2 'a round is live on this job'; the runner settles a live round when the round ends, so never call finish from inside your own round.

- 2026-12-15T22:41Z job test-pgq-1 and pgq-live-1/2 are e2e dispatch probes for the jobs-DB queue; 'pgqtest' appears nowhere in the repo code

- 2026-12-15T23:18Z RabbitMQ dead queue on the shared broker accumulates probe/test junk; peek 200 can hide a message. Cleanup: internal/queue DropDead; dashboard GET/POST /api/dead-letters on :8080

- 2026-12-15T23:23Z RABBITMQ_PASS provisioning: scripts/jarvis-rabbit-env writes ~/.config/jarvis/{rabbitmq.env,rabbitmq-host.env,rabbitmq-pass.env} (0600) and merges the var into /home/agent/deploy/ai-agent-build/.env; consumers: jarvis-stack.service EnvironmentFile + jarvis-deploy-apply ensureRabbitmqPass (systemd-run gives no env). Broker password still the legacy jarvis-local — rotation is a deliberate follow-up job.


- 2026-12-15T23:33Z jarvis-deploy-apply runs via bare systemd-run (no env): compose interpolation vars must be self-loaded; rabbitmq-pass.env (0600) is the RABBITMQ_PASS source read by jarvis-stack.service and deploy-apply


- 2026-12-15T23:38Z GitHub auto-closes a PR when its base branch is deleted (merge + branch delete). Closed PRs cannot be retargeted/reopened with the base gone — recovery is a fresh PR from the same head branch against main. Stacked PRs must be retargeted before the base merges (CLAUDE.md rule, 2026-12-15).


- 2026-12-15T23:48Z [plan-jobs-db-plan-part1-1797287312-t63] Kafka retired 2026-12-15 (Nathan, Discord): no kafka/kafka-init/kafka-exporter/kshadow services, no internal/kq|kshadow, no /kafka dashboard page; RabbitMQ is the broker. kafka_data volume deleted on/after 2027-01-14 (PR #701).



- 2026-12-16T00:19Z rabbitmq box state 2026-12-15: broker user table was empty after recreating rabbitmq from the deploy tree (it had been mounted from a foreign worktree); user jarvis created by hand (administrator, full perms on /). TLS for 5671 is a self-signed stopgap in /var/lib/jarvis/rabbitmq-tls — jarvis-ca is not installed anywhere. scripts/jarvis-rabbit-env cannot create the user (passes TAGS as 3rd add_user arg); fix job fix-rabbitenv-adduser-20261215-1 queued.



- 2026-12-16T00:36Z scripts/git-hooks/pre-commit ran 'jarvis-mq claim check-staged' (claim is a subcommand of board) until PR #704 — job commits failed on it; worktrees pick the fix up from main

- 2026-12-16T00:47Z jarvis-secrets honours JARVIS_DATA_DIR — fetch secrets before exporting a scratch data dir; scripts/git-hooks/pre-commit requires jarvis-mq with a claim subcommand (installed binary lacks it; plugin off)







- 2026-12-16T01:17Z gh pr edit --base fails repo-wide since 2026-12-15 (Projects-classic projectCards GraphQL deprecation) — retarget PRs with: gh api -X PATCH repos/<o>/<r>/pulls/<n> -f base=main; a child whose head is fully in main gets 422 'no new commits' (zombie PR — close it)
- 2026-12-16T01:17Z scripts/git-hooks/pre-commit (plg-17 claim gate) aborts job commits when the host jarvis-mq lacks the claim subcommand (exits rc=2); host binary was stale vs origin/main 2026-12-15 (claim merged via #698); proposal imp-20261216-2e12de












- 2026-12-16T01:47Z Round ledger = file ~/.local/share/jarvis/jobs.jsonl (append-only: running line + terminal line, readers dedupe; 50MB/260K rows as of 2026-12-15, 0 unparseable). RunSink (#664) is seam-only, unwired until PR #666. Job-store backend is files mode; jobdb Postgres schema never provisioned (jobdb-errors.log: permission denied schema_migrations). Global history viewer = open PR #690 (jobs-db epic).
























- 2026-12-16T03:31Z RabbitMQ queue leak verdict 2026-12-15: still latent + re-accumulating. Current node 90 queues (10 with msgs), list_policies empty. 642->90 drop is an artifact: 7+ orphaned rabbit@<container-id> mnesia node dirs on the shared volume; each container recreation changes hostname -> fresh empty node, old queues/messages silently lost. Current node regrew 57 ephemeral queues (40 flow.*, 17 cap.test.*) in ~2.5h. Proposals: imp-20261214-73ee71 (TTL fix, unapplied) + imp-20261216-5443bc (hostname pin, prune stale node dirs).









- 2026-12-16T04:17Z scripts/git-hooks/pre-commit is stale: calls retired 'jarvis-mq claim check-staged' (now under 'board'); blocks commits in job worktrees until fixed



- 2026-12-16T04:23Z agentjob test runs leaked ~221 'while sleep 0.1' orphan processes before PR #672 (Setpgid+Pdeathsig); none since the 2026-12-15 merge — group-kill verified. Residual: /tmp/uix7-dashboard + /tmp/dash-verify orphan binaries






- 2026-12-16T06:53Z hand-started test containers squatting compose ports break deploy-apply (kokoro-tts :10210 on 2026-12-15; jarvis-whisper-test :10300 is the same pattern, port unclaimed today) — check docker ps port bindings before compose up; docker logs of kokoro-wyoming stay empty (buffered stdout), verify via handshake instead





- 2026-12-17T12:46Z agent.log capped by /etc/logrotate.d/jarvis-agent-run (weekly or 200MB, 3 compressed copies, copytruncate — StandardOutput=append: never rotates); installed by scripts/install_agent_run.sh











- 2026-12-21T01:59Z HA WebSocket config/entity_registry/remove takes a singular entity_id (not entries:[ids]); back-to-back removals on one connection answer id_reuse 'Identifier values have to increase' and change nothing - reconnect per entity. Matter unique_ids embed the node id, which is what separates a re-provisioned device's old and new entity sets.




- 2026-12-21T02:17Z loopd claims nothing while a local job runs (ELR-118) or a ready local fix outranks the loop queue (#729); since PR #741 a loop job ready >loop_claim_starve_after (15m) is claimed anyway — after deploy, the ready loop backlog should drain




- 2026-12-21T02:35Z A loopd round can report a card 'done' without ever pushing its branch — card C1 (task-1797402342-253b7c23, 2026-12-16) is gone from main with no PR and no remote branch. Before building a card that depends on another, grep the tree for the symbol it names, not the job log.

- 2026-12-21T02:41Z resourced brain standing lease = sum of strata*/llama-server process used_memory from nvidia-smi compute-apps; fallback = used total minus declared co-tenant leases (E1, 2026-12-20)

- 2026-12-21T02:45Z loopd scheduling gates: Store.LocalRunning() (a live local job blocks ALL claims) and Store.LocalOutranksLoop() (ready local fix job {fix,0} outranks every ready loop job) sit upstream of the tick — the queue page's 'starts now' ignores them, so loopd idles by design while local fix jobs wait for agent-run. loopd container TZ=UTC vs host UTC-8 when aligning timelines; docker logs survive restart but not recreate; Prometheus does not scrape loopd.





- 2026-12-21T03:53Z loopd container mounts config/capabilities.yaml at /etc/jarvis/capabilities.yaml (the capability tool's catalog guard) — 2026-12-21

















- 2026-12-21T04:57Z HA Voice satellite (09897c) speaks via tts.kokoro since 2026-12-20 (kokoro-wyoming container jarvis-kokoro-tts :10210 on this box, CPU, no speed knob); Piper no longer in the satellite loop. Kokoro reads 'One, two, three, four, five.' in 1.67s vs google_translate 4.42s (2.65x fast); owner verdict pending (q-80db0646).

- 2026-12-21T05:07Z postgres18 verify (2026-12-20): jarvis-postgres 18.7 healthy, fresh 12-15 init (no upgrade-from-older path), nightly backups ok, restore drill PASS 12-14 documented in PR #692; only defect found = compose healthcheck pg_isready -U postgres runs as root and FATAL-logs every 10s (proposal imp-20261221-9d990f)







- 2026-12-21T05:59Z plane-bridge catch-up (5m) republishes a schedule event per Ready sub-item, so a card that cannot run (e.g. deferred behind a fix backlog) accumulates one jobs.cpu message per pass until consumed; the 2026-12-20 gate deploy drained days of duplicates (~2141 messages, 9 min) — queue empty after


- 2026-12-21T06:15Z [improve-review-on-brain-driver-verify] loopd review routing verified 2026-12-21: config/runtime.yaml review_model:"" (#728) sends every loop-driver review child to the primary Strata brain — reviewBackend() returns the review pair only when review_model names an engine, and with no device: fields in models.yaml backendFor() always returns primary, so even a stale want_model:igpu cannot reach igpu. Setting review_model:igpu moves reviews to the iGPU helper with a per-tick health fallback to the brain.




- 2026-12-21T06:44Z iGPU helper: model file is named by engine-igpu compose -m (qwen3.5-4b.gguf); /opt/jarvis-igpu/models/jarvis-igpu.gguf is a legacy alias the engine does not load. Brief /opt/jarvis-helper/context.md is read per question - redeploying needs no restart.



- 2026-12-21T07:18Z no-cloud flag ($JARVIS_CONF/no-cloud) + AGENT_LANES=split strands cloud-driver ready jobs: agent-cloud idles on the flag, agent-run's local lane excludes cloud drivers at the picker, so opus/sonnet jobs never run while it is set (six sat ready 12-13→12-20). Queue plan + Workers panel now mark them; resolve via proposal imp-20261221-a02597 (requeue to local vs clear flag — Nathan's call).



- 2026-12-21T07:22Z HA voice satellite speaks via tts.kokoro (this box's jarvis-kokoro-tts, :10210, compose service kokoro-tts) since 2026-12-20; Piper out of the loop. Changing the satellite voice is now an edit on the agent box, no HA Supervisor access needed. Kokoro has no tempo knob (bare compose, no CLI args/env).











- 2026-12-21T08:44Z Two containers run with no compose project label and no owner in the repo: jarvis-home-agent (Nathan's hermes gateway, launched by /home/nathan/jarvis-home-agent/run.sh, 111.1.2.27:8642, image :latest) and jarvis-whisper-test (wyoming-whisper 3.13.0, 0.0.0.0:10300, still serving real audio as of 2026-12-20, client unidentified). Neither is in compose, neither has a spec, deploy-apply never touches them. Proposal imp-20261221-80ba65 pending.


- 2026-12-21T08:58Z postgres: the job store runs in files mode (no ~/.local/share/jarvis/settings/jobs_backend.json, no JARVIS_JOBS_BACKEND); jarvis-jobs db status confirms backend=files, schema 2 of 2. The jarvis db holds 0 jobs but 106 job_events / 27 job_outbox / 1 worker (lane 'pgqtest') / 2 store_settings — all from a single 2026-12-15->16 pgqtest experiment; zero client connections since.
- 2026-12-21T08:58Z postgres GOTCHA: the live jarvis db records schema_migrations version 2 as 'schema_migrations_grants', a name in no repo revision and not on origin/main. internal/jobdb/migrate.go skips by version NUMBER only, so the repo's 0002_transcript_ref.sql can never apply — jobs.transcript_ref is absent while 'jarvis-jobs db status' still reports 'schema 2 of 2'. Renumber before any db-mode flip (proposal imp-20261221-b1308f).
- 2026-12-21T08:58Z postgres GOTCHA: psql via 'docker exec -u postgres jarvis-postgres psql' defaults to the postgres database, which holds a stale duplicate jobdb schema (8 tables, version 1, 0 rows) from a first bring-up run without -d jarvis. Always pass -d jarvis; an unqualified query silently inspects the wrong database.

- 2026-12-21T08:59Z jarvis-stack-status is installed by scripts/install_agent_run.sh as of PR #776; /usr/local/bin copy had drifted (missing agent-cloud) because it had no installer


- 2026-12-21T09:30Z Round briefs live in ~/.config/jarvis/stage3-{local,igpu,sonnet,opus}.txt, written by bootstrap.sh; check them with scripts/check-agent-loop-md.sh --installed (facts come from specs/engine.md)




- 2026-12-21T10:02Z Plane writers are disjoint: plane-sync writes only items it mirrors (all in AAB), plane-bridge outbox only agent-named refs; no collision as of 2026-12-21



- 2026-12-21T10:12Z Context-guard state is one global file (~/.local/state/jarvis/context-window.json, last writer wins); the round prompt's 'Context window (last check)' line therefore names the previous round's job — proposal imp-20261221-836e41.


- 2026-12-21T10:37Z DeepSeek-V4.1-Flash-1214 (owner pull 2026-12-16, /mnt/data2t/deepseek-v4.1-flash-1214-ud-q2_k_xl) = 748B-A16B, 384 experts/6 used, 1M ctx YaRN, 312 GiB UD-Q2_K_XL over 7 shards — cannot run on this box (122 GiB RAM, brain holds 23.1/24 GB VRAM, no disk-paged expert runtime); the IQ2_XXS sibling download (~138 GB) never completed
- 2026-12-21T10:42Z jarvis-rabbitmq live container (created 2026-12-16) has no healthcheck, so loopd's depends_on condition: service_healthy is unsatisfiable — 'docker compose up -d loopd' fails; recreate rabbitmq to land the healthcheck (imp-20261221-2832a5)


- 2026-12-21T10:58Z rabbitmq delivery hold (PR #720) verified live 2026-12-21: consumer_timeout=14400000 (4h) in force on jarvis-rabbitmq, no rabbitmq policies/queue args involved; task-runner holds run_task deliveries unacked up to 3x45min (manual ack); held messages visible only in the loopback management UI (:15672), not the dashboard (ready-only depths) — visibility proposal imp-20261221-9d96c4




- 2026-12-21T11:23Z No engine on the box can load Mistral 5 Nano yet: Strata 0.2.29 KNOWN_ARCHS lacks nemochonk (packs need 0.2.35+, release v0.2.36 2026-12-20); host llama-server 7170cad4d (2026-10-22) and iGPU 8c0ed85 predate src/models/nemochonk.cpp, which llama.cpp v1.2.0 has

- 2026-12-21T11:38Z byDepRestart bookkeeping is per target index now: one spec can own several compose targets (-cpu/-gpu variants); cycle stalls force-take the min-left target instead of dumping alphabetical

- 2026-12-21T11:55Z loopd /metrics on 127.0.0.1:9110 is unauthenticated: loopd_ops_running, loopd_ready_jobs, loopd_claim_attempts_total — use for lane verification





- 2026-12-21T12:23Z igpu-bench.sh: -ngl 0 alone is not CPU-only on llama.cpp 1.1.1-dev — the Vulkan backend reserves compute buffers on every visible device, so with the brain holding the 4090 the run dies ErrorOutOfDeviceMemory and prints no rows with exit 0; use GGML_VK_VISIBLE_DEVICES= (empty). GGML_VK_VISIBLE_DEVICES=Vulkan1 does NOT select the iGPU (silent CPU fallback); select with -dev Vulkan1. Also -t 16 is 2.5-3x slower than the default 8 threads on this box.


- 2026-12-21T12:32Z /opt/jarvis-igpu/models/jarvis-igpu.gguf is a root-owned symlink to qwen2.5-3b.gguf that NOTHING loads — the engine-igpu container runs -m qwen3.5-4b.gguf from compose. Swapping the helper model = edit compose -m (+ chat template + --ctx-size), never replace that file; writing through the symlink overwrites Qwen2.5-3B. Source of truth: specs/engine-igpu.md; enforced by specs/helper_model_drift_test.go.

- 2026-12-21T12:44Z Strata (brain engine, through 0.2.36 built 2026-12-20) does NOT support nemotron_h_moe (Nemotron-Labs-Cascade-3 / Mamba2+MoE); FreeToken 0.2.1 neither. Only llama.cpp >= 59b7165 runs it; the box's Vulkan build 8c0ed85 (/opt/jarvis-igpu/bin) is validated with Cascade-3-30B Q4_0-experts-Q8_0 GGUF.
- 2026-12-21T12:46Z dashboard serves every response uncompressed — no gzip/Content-Encoding anywhere in internal/ or cmd/; /improvements is 602 KB, gzip -9 gives 147 KB (proposal imp-20261221-ca35b7)

- 2026-12-21T12:49Z docker data root is /mnt/data2t/docker (containerd snapshotter), 1.8TB/1.1TB free - not on /; notes/ideas/disk-budget.md is stale on this





- 2026-12-21T13:31Z parked pile (2026-12-21): 129 of 256 parked jobs carry no park reason — the park path writes none; /parked page now shows the breakdown



- 2026-12-21T14:01Z Jellyfin admin API rejects the creds in ~/.config/jarvis/jellyfin.env (401 on /System/Info, /Library/VirtualFolders, /Items; /Users/Authenticate 401 too) as of 2026-12-21 — only keyless /System/Info/Public and /web/ work. Re-issue before any rescan.


- 2026-12-21T14:14Z task-runner blocked-card loop: runner's blockCard succeeds (no state-move errors) but the card is re-published ~3s later; internal/bridge/bridge.go:684 gates only the catch-up path on state=='Ready', the webhook path is ungated. reportBlocked (cmd/task-runner/main.go:287) leaves the job entry unsettled, which re-arms the card when the errq fix resolves. Local kanban store has no Blocked state — blocking is Plane-only.



- 2026-12-21T14:43Z Dashboard nav has no /metrics link (verified 2026-12-21): the only Metrics link is {{metricsURL}} -> http://111.1.2.27:3000/d/home-ai-dashboard (nav.html:46, dashboard.go:352, JARVIS_GRAFANA_URL override); Grafana is published on 0.0.0.0:3000 and Prometheus on 0.0.0.0:9090, both reachable from the LAN and anonymous-read; all 17 homepage nav hrefs return 200. The 2026-12-21 backlog entry metrics-nav-deadlink is void.



- 2026-12-21T15:02Z docker.service pins /mnt/data2t (hand-written drop-in 2026-12-17) but NOT /mnt/ssd1t - the model disk (brain weights + fstab-bound art/bench/vlm dirs), mounted nofail. Last boot won by 12s of luck. Proposal imp-20261221-aa4ab2.

- 2026-12-21T15:17Z cmd/loopd has no errq/JobEnded wiring - it is a broker dispatcher; the failure hook lives in runnerFor (cmd/jarvis-jobs/main.go). agent-run logs to /home/agent/.local/state/jarvis/agent.log, not the journal.

- 2026-12-21T15:21Z queue dispatch: AGENT_LANES=split + ~/.config/jarvis/no-cloud strands every sonnet/opus job — nextRunnableLane filters on the spec driver, ResolveDriver remaps to local only after a pick, and agent-cloud idles the cloud lane; agent-run then logs 'queue empty' with jobs ready. Diagnose with jarvis-jobs next -lane local / -lane cloud / plain.


- 2026-12-21T15:45Z jarvis-jobs list filters by status positionally or via -state; unknown status now exits 2 (was: silent empty list). scripts/jobsdb.py is dead code against the unbuilt pgq-13 -json surface.

- 2026-12-21T15:46Z /home/agent/ai-agent-build is a notes sink, not a tracked checkout: jarvis-repo-refresh never touches it (fetch + deploy tree only), its detached HEAD sat at 2026-11-21 (bb8e8c0e) with 430 dirty files; the disk notes there are the record copyBackNotes merges into at tree release

- 2026-12-21T16:00Z GitHub ruleset 'Protect Main' (id 27689453) on ai-agent-build carries only deletion + non_fast_forward — no required review, no merge restriction; nothing on the GitHub side stops the app token from merging

- 2026-12-21T16:00Z Kafka retirement leftovers still on the box (2026-12-21): 4 exited containers (jarvis-kafka*, kshadow), 3 images ~1.3GB, volume ai-agent-build_kafka_data must be removed on/after 2027-01-14 — no owner yet; cleanup proposed as imp-20261221-3a005d, guards in docs/service-retirement.md






- 2026-12-21T17:00Z loopd container image built 2026-12-20 (post PR #714); /tmp tmpfs mounted exec; loopd GET /v1/config echoes the yaml only — effective tick_max_tokens comes from Default() when the key is absent





- 2026-12-21T17:32Z hermes enqueue_job/delegate (internal/hermes/builtins.go) return 'job enqueued' without publishing; SetQueueConn has zero callers so Agent.queueConn is always nil — plain-language build requests queue nothing (proposal imp-20261221-8de589)

- 2026-12-21T17:34Z failed pile (2026-12-21): 117 jobs, 62 over 30d, only 11 under a week, 36 with no finished_at; jarvis-jobs has no retire/cancel verb




- 2026-12-21T18:16Z errq.Resolve silently drops a waiter that is no longer Waiting when its fix job completes (internal/errq/errq.go:440-441): no outcome, no Discord notice, no retry — a source job skipped/moved while its fix is open is orphaned. Proposal imp-20261221-03610c.



- 2026-12-21T18:31Z capworker SDK dead-letter path publishes an error Result to ReplyTo before nack (deadLetterNotifyTimeout 15s); live test TestWorkerRetriesThenDeadLetters covers it








- 2026-12-21T19:46Z :8080 is the dashboard container (queue/kanban/secrets//map//notes); task-runner has no listener; jarvis-memory is compose on 127.0.0.1:8101


- 2026-12-21T20:01Z [improve-amqp-lan-exposure-check] rabbitmq 5671 TLS material is a self-signed CN=rabbitmq cert (its jarvis-ca.crt copy is itself); real Jarvis LAN CA not in chain — broker unaffected (verify_none) but remote-capworker ca_file auth would fail; reissue proposal imp-20261221-c58797



- 2026-12-21T20:31Z Grafana :3000 on the LAN accepts admin/admin (verified 2026-12-21); Prometheus :9090, nvidia-exporter :3001, node-exporter :9100 LAN-open without auth — proposal imp-20261221-ace2f4 pending Nathan's choice



- 2026-12-21T20:52Z github-poller service: polls /repos/<repo>/pulls every 60s (ETag 304 = free), publishes to the events exchange on github.pull_request; state ~/.local/share/jarvis/github-poller/state.json; health/state on :8104; unit github-poller.service + drop-in to rabbitmq-host.env
- 2026-12-21T20:52Z RabbitMQ on this box has no guest user — only 'jarvis' (administrator). Host services get RABBITMQ_URL from a systemd drop-in reading ~/.config/jarvis/rabbitmq-host.env, not from agent.env.
- 2026-12-21T20:53Z repo-refresh-listener exits 0 on a RabbitMQ 'channel closed' (broker restart), so Restart=on-failure does NOT bring it back — it was dead 6h on 2026-12-21 until restarted by hand. Needs a reconnect loop or a non-zero exit. Same shape may affect other AMQP consumers.

- 2026-12-21T21:00Z [improve-bench-nano-igpu-redispatch] agent-run's sidecar workers (local_workers>1) dispatch with no -driver flag, so jarvis-jobs run defaults to local and every job a sidecar claims runs on the brain regardless of its spec driver; worker 0's fullauto path resolves the driver, the sidecar never calls the resolver (scripts/agent-run:440 vs :774/:818)
- 2026-12-21T21:00Z [improve-bench-nano-igpu-redispatch] jarvis-jobs ask parks a job for QuestionWait = 14 days (internal/agentjob/question.go:24), not the 2h yield default; Store.Ask never tells the round a previous question is already answered, so a woken round can stack a second ask and park again


- 2026-12-21T21:16Z swap.log is naive host-local (PST, no offset, scripts/jarvis-swap:143); resourced.log is RFC3339 with offset. Correlate window attribution via resourced.log — grepping swap.log by UTC gives false 'unattributed brain restart' alarms (8h off).

- 2026-12-21T21:16Z /usr/local/bin/jarvis-stack-status has no installer; the runner prefers it over PATH so merges do not reach rounds — installed copy was 46 lines behind main on 2026-12-21


- 2026-12-21T21:48Z repo-refresh-listener exited 0 on a closed AMQP deliveries channel, so Restart=on-failure never restarted it (dead 06:58-12:52 on 2026-12-21); fixed to re-subscribe in-process after 5s (PR #821). Running binary keeps the defect until merge + scripts/install_github_bridge.sh.


- 2026-12-21T22:11Z [improve-ci-main-module-gate] GitHub CI for the main go module: .github/workflows/go-ci.yml runs build/vet/test on every PR into main (PR #820). Suite is runner-hermetic as of 2026-12-21: JARVIS_REDIS off + JARVIS_TRANSCRIPT_DIR temp in agentjob newStore, RESOURCED_URL pinned in jarvis-jobs laneStore, git identity env in the workflow.



- 2026-12-21T22:19Z jarvis-chat's brain can invent benchmark numbers/paths (2026-12-21 'internal-bench/results/mistral-20261221.txt'); fixed by voices.GroundingRule in internal/voices, carried by every registered voice

- 2026-12-21T22:20Z jarvis-chat fabricated a Mistral benchmark result (12% token efficiency, internal-bench/results/mistral-20261221.txt) to Nathan on 2026-12-21 22:13; that file does not exist. Verify any 'benchmark result' a chat reply cites before acting on it.


- 2026-12-21T22:37Z agent-run sidecars (local_workers>1, rounds *-sideN) ignored the spec driver until PR #825 — check lane=local vs driver=igpu in job state.json when a job ran on the wrong model
- 2026-12-21T22:37Z brain-guard-hook.sh blocks Bash commands whose TEXT mentions jarvis-swap out/docker-stop even for queue-only commands; pass job instructions via file + stdin redirect




- 2026-12-21T23:21Z jarvis-mq ask/tell/answer: Go flag parsing stops at the first non-flag arg, so flags written after the subject are swallowed into the subject with no error — always put flags before the subject


- 2026-12-21T23:26Z jarvis-mq results <queue> CLAIMS the messages it prints — a second read returns nothing. Read a Result once.


- 2026-12-21T23:32Z jobs MCP job_stop (internal/jobops Ops.Stop) parks a Running job without writing the stop-signal file — the round keeps running and is then unstoppable via Stop button/CLI ('already parked'); job_skip can also settle a live round. Finish/requeue guards (PR #694) verified enforced 2026-12-21; proposal imp-20261221-8db87c.


- 2026-12-21T23:41Z Xolotl (Indras-Mirror Strata fork, /mnt/data2t/v41-xolotl/xolotl-src, engine strata-dsv41 0.1.59 sm_89/cuda13) runs DeepSeek-V4.1-Flash on this box by spreading experts over VRAM+pinned RAM+NVMe; setup.sh --check says the IST-DAS 2.00bpw set fits (2,338/15,360 experts on the card). Its default port 8080 collides with the dashboard — use 11437. Docs: xolotl-src/docs/DEEPSEEK41.md


- 2026-12-22T00:17Z Xolotl setup.sh runs the GPU smoke test even with --no-start unless STRATA_DSV41_NO_SMOKE=1, and its default port is 8080 (the dashboard's) — always pass --port






- 2026-12-22T00:59Z plugind has no resubscribe-on-reconnect: after a RabbitMQ restart its AMQP consumers die silently (found 2026-12-21: no connection in list_connections, plugin.weekly-audit queue 0 consumers + 1 stuck tick, no log since startup). The orphan jarvis-sched-audit container is the only working weekly-audit consumer until proposal imp-20261222-1227b8 is approved and executed.

- 2026-12-22T01:00Z pg restore drill: last run 2026-12-14 19:21 PST (install proof), PASS on jarvis-20261215T0321Z.dump, table sets matched, jobs-ratio check skipped (no jobs table then); live db now has jobs + 7 job_*/schema tables so the 2027-01-01 drill is the first full check. PASS leaves no record (journal only) — proposal imp-20261222-a5b0b9.

- 2026-12-22T01:44Z The iGPU (RADV, 7800X3D) wedges its compute ring when one Vulkan submission carries more than ~10s of GPU work: llama.cpp's default -ub 512 is ~7s at depth 0 and ~18s deep. engine-igpu now runs -ub 128 (2% prefill cost). Reproduce with docker exec jarvis-engine-igpu llama-bench -p 2048 -d 32768 -ub 512. On the host the 4090 is Vulkan0 and the iGPU is Vulkan1.
- 2026-12-22T01:47Z deploy-apply never installs scripts/<x> to /usr/local/bin — it restarts (or notify-manuals) the owning spec only; script routing needs kind: host-service, so container-owned CLIs (jarvis-art, jarvis-helper) are not even notified. jarvis-stack-status drifts forever because it is claimed only by agent-run.md (restart: manual). Proposal imp-20261222-6a2168.

- 2026-12-22T01:53Z jarvis-benchrun.service is a host unit (agent-run style): first install is by hand with scripts/install_benchrun.sh — deploy-apply cannot install a unit whose ExecStart binary is a script; the installed unit must carry /home/agent/deploy/ai-agent-build, which deploy-apply rewrites into the repo unit file
- 2026-12-22T01:54Z /home/agent/ai-agent-build is the agent's working checkout and can be arbitrarily stale (seen 1474 commits behind main on phase-reel-web, no bench/ dir) — never install or point a service at it; use /home/agent/deploy/ai-agent-build.
- 2026-12-22T02:09Z jarvis-benchrun (host service) and the bench.run capability/jarvis-bench-worker container are separate paths: the former takes the brain out and runs a bench/recipes/*.json recipe as code; the latter consumes cap.bench.run for small igpu/cpu benches. Also: scripts/install_benchrun.sh does NOT rewrite the unit's /home/agent/ai-agent-build path to the deploy tree, though specs/jarvis-benchrun.md says a hand install must -- proposal imp-20261222-e6ace1.
- 2026-12-22T02:12Z strata-dsv41 --pack-info without --pack prints usage and exits 0 — use scripts/dsv41-planner packinfo (host-only, runs with the brain up)



- 2026-12-22T04:02Z github-poller :8104 serves only /healthz+/state (counts, no secrets); zero LAN consumers; proposed rebind to 172.17.0.1:8104 (gateway-only, resourced precedent) in imp-20261222-eb09b4 — a 127.0.0.1 bind would break the dashboard container's map health probe
- 2026-12-22T04:49Z jarvis-whisper-test :10300 is Home Assistant's STT backend, not a stray test container: HA's wyoming 'faster-whisper' entry was created 33s after the container (2026-12-16T05:06:23Z vs 05:05:50Z) and stt.faster_whisper's last_changed (2026-12-20T09:33:08Z) lands on the container's last transcription (09:33:13Z). Do NOT remove it — answers the open question in imp-20261221-80ba65. LAN-exposure audit 2026-12-21: kokoro-tts :10210 (HA tts.kokoro, HA on 111.1.2.200) and sim-racetrack :8200 (documented LAN-driven sim) are also intended; no bind changed (PR #848). GOTCHA: Wyoming is raw TCP — an HTTP probe to 10210/10300 returns nothing on a healthy service, use a TCP connect.
- 2026-12-22T06:03Z Plane v1 REST 404/401s from this host; use 'jarvis-board item <uuid>' for a work-item state
- 2026-12-22T06:16Z review-sweep holds one broker connection from startup with no reconnect (Conn.Publish, internal/queue/connection.go); after a RabbitMQ recreation it runs disconnected silently whenever its record set is empty. No port, no health key, so /api/map/health has no review-queues entry.
- 2026-12-22T06:19Z jarvis-worker history is in ~/.local/share/jarvis/jobs.jsonl (shared with agent-run; filter type!=agent for queue jobs); wake-queue.service is the only voice-queue producer and is disabled
- 2026-12-22T06:32Z RabbitMQ mgmt API: curl -u jarvis:$(docker exec jarvis-rabbitmq printenv RABBITMQ_DEFAULT_PASS) http://127.0.0.1:15672/api/...; queue /get needs ackmode; broker 3.13.7 stores topic bindings in rabbit_topic_trie_binding (owner 'const' can outlive the creating channel)
- 2026-12-22T07:02Z [improve-deploy-apply-unknown-unit-verify] transcript-prune timer (jarvis-transcript-prune.service/.timer, named in specs/agent-run.md) is NOT installed on the host since ~2026-12-15 — nightly pruning not running. scripts/install_transcript_prune.sh installs+enables it. deploy-apply #834 correctly treats it as a MANUAL step (never a failed deploy).
- 2026-12-22T07:16Z jobs-MCP audit log lives at ~/.local/share/jarvis/jobops-audit.jsonl (dataDir, not .../jobs); dashboard auth is OFF on the LAN box so owner-gated /api/jobops/audit is LAN-reachable (global state, not a jobs-mcp defect)
- 2026-12-22T08:04Z /api/map/health probes every spec health target from inside the dashboard container — targets must be compose service names or host.docker.internal, never localhost/127.0.0.1
- 2026-12-22T08:06Z The JDB Plane project holds 428 mirrored job items, no epic card, and the ?labels= filter is ignored server-side; Plane API path is /api/v1/workspaces/jarvis/projects/<uuid>/work-items/
- 2026-12-22T08:18Z jarvis-image-freshness -tree defaults to the cwd when it holds a docker-compose.yml (repoDefault in cmd/jarvis-image-freshness/main.go), falling back to /home/agent/deploy/ai-agent-build — run from a feature worktree it audits that worktree, not what is deployed; any timer/dashboard wiring must pass --tree explicitly
- 2026-12-22T08:37Z Go html/template gotcha live on the dashboard: {{ if $x }} on a value-type time.Time is ALWAYS true (structs are never false) — test .IsZero; sections.html Leases card had this, fixed in PR #859
- 2026-12-22T08:45Z dashboard benchmark exchange: DATA = parent of BENCHRUN_RESULTS_DIR; recipes.json/queue.json read, requests/<unixnano>-<action>.json written; queue.json mtime >90s = runner down (409)
- 2026-12-22T08:48Z improve backlog archive: consumed entries (slug has a job) live in ~/.local/share/jarvis/improve/backlog-archive.md; only improve_topup.py reads the live file and it dedupes via the job store, so archiving never re-opens a slug
- 2026-12-22T11:05Z /benchmarks live view (PR #866) is fed only by benchrun 4090 recipes: the bench client writes $RUN_DIR/live.json via bench/coding/livefeed.py, dashboard reads it at /api/benchruns/live for the run with status=running. The echo/llm.small/bench.run capability workers never appear there. Verified mid-run via a throwaway dashboard instance + iGPU streaming run (2026-12-22).
- 2026-12-22T11:44Z jobs MCP agent token cannot change pre-CreatedBy jobs (no recorded creator); the on-box sanctioned verb for closing a duplicate job with a reason is 'jarvis-jobs skip <id> <reason>' (terminal, non-error, Revivable, no errq fix job)
- 2026-12-22T11:47Z jarvis-think-digest.service ExecStart pointed at /home/agent/ai-agent-build (working checkout, abandoned on phase-reel-web since 2026-11-21) instead of the deploy tree — the 08:00 digest ran a month-old think_digest.py with no PR #819 audit code; proposal imp-20261222-bce571 carries the fix. Think notes/audits are git-committed and reach /home/agent/deploy/ai-agent-build via repo-refresh, so the deploy tree is the correct read source. Digest marker (~/.local/state/jarvis/think-digest.last) only advances on a sent message.
- 2026-12-22T12:01Z /benchmarks has no coding-battery results section; the only 'coding battery' text on it is the bench-worker recipe catalog (cascade3, nano-compact, nano-ultra). Brain battery scores: /var/tmp/nano-bench-results/coding-brain-8k.json (78/86) and coding-brain-verify-20261222.json (86/86) — not deterministic, quote the range.
- 2026-12-22T12:32Z jarvis-stack-status honours SWAP_WINDOW_STATE (default ~/.local/state/jarvis/swap-window.json) — point it at a temp file to test the window-open path without racing resourced, which owns that marker
- 2026-12-22T12:35Z Single-file bind mounts go stale: when a repo file is replaced (new inode) a running container keeps the old copy and 'docker compose restart' cannot fix it — only 'up -d --force-recreate' re-resolves. Verified 2026-12-22: jarvis-prometheus serves a 65-line prometheus.yml while the deploy tree has 71, so the jobsd scrape job from PR #854 was never loaded. docker-compose.yml has 14 repo-tree single-file mounts.
- 2026-12-22T13:18Z Voice call engine resolution (verified 2026-12-22): per-call 'engine' on POST /voice/session/start, else VOICE_CALL_ENGINE in the jarvis-voice container env (compose env_file ~/.config/jarvis/local.env, currently sets no engine key), else the code default 'moshi' (voice_service.py:238). jarvis-swap reads the same file with the same default and resourced forwards --voice-engine (validating moshi|voicechat|brain). Outside a window a call degrades to normal LLM routing (brain, iGPU while the brain is out). Caveat: /voice/session's engine_up probes engine-voice :11436 only, so it reads false in a healthy moshi/voicechat window — read 'live' instead.
- 2026-12-22T14:47Z benchmarks/runs: 5.26 GB of 11 runs is 99.97% ctnr-data container scratch (qwen4 conversation-spill .session, 2.6 GB/run); the useful record of all 11 runs is 1.5 MB. Engine conversation-spill on /mnt/ssd1t grows ~1 GB per agent round (23 GB in 3.5 h uptime), bounded by engine uptime.
- 2026-12-22T15:01Z loopd jobs have no owner-failure notification: task.done(failed) is consumed only by plane-sync (Plane-linked items); chat-origin jobs die silently — proposal imp-20261222-7df712
- 2026-12-22T15:07Z jarvis-jobs list -json carries the job title at .spec.title, not a top-level key — the row's key set mirrors the jobs table's and only changes with a version bump
- 2026-12-22T15:18Z Xolotl packs are an index, not a copy: tensors.txt names the source GGUF shards and the engine reads tensors from them at start-up, so deleting the shards leaves the 8.6 MB pack metadata intact and any file-listing check passes on a pack that cannot load — gate on 'strata-dsv41 --pack <p> --pack-info' instead
