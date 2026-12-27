# done — what the agent has shipped
# One line per finished job or PR: `- <UTC ts> [<job>] <what> (PR #n)`.
# Keep it curated; the full detail lives in the job transcript in the vector graph.
# (Seeded 2026-10-28 with recent merges; each round appends one line.)

- 2026-10-28T03:23Z Conversation notes: agent notes + Stop-hook enforcement (PR #57)
- 2026-10-28T03:23Z Worker: interrupt a running job from the queue site (owner messages, no restart) (PR #58)
- 2026-10-28T03:23Z Worker: priority order jobs > fix > build > background (PR #64)
- 2026-10-28T03:23Z Queue: drag to reorder & reclassify jobs, mouse + touch (PR #65)
- 2026-10-28T03:23Z Voice chat: HTTPS mic (secure context) + IP-based link (PR #66)
- 2026-10-28T03:23Z Kanban: fix empty board render (list APIs answer [] not null) (PR #70)
- 2026-10-28T03:23Z Voice chat: schedule jobs + search job history via tool calling (PR #71)
- 2026-10-28T03:23Z Queue: runtime re-prioritization of band order (PR #75)
- 2026-10-28T03:23Z Mobile chat: Jarvis Chat PWA, iOS + Android (PR #76)
- 2026-10-28T03:23Z PWA mic: decode webm/opus uploads via ffmpeg (PR #78)
- 2026-10-28T03:23Z Voice: fix broken multi-line replies (newlines in reply headers) (PR #80)
- 2026-10-28T03:23Z Dashboard: /logs page with engine status + log tails (PR #81)
- 2026-10-28T03:23Z Dashboard: in-progress / recently-finished job lists (PR #82)
- 2026-10-28T03:23Z Stack: containerize all self-built services (compose + Dockerfiles + boot) (PR #83)
- 2026-10-28T03:23Z Chatbot: memory of the work logs (vector DB wiring, RAG + search tool) (PR #85)
- 2026-10-28T03:29Z [chat-1792998605-81b4] Agent notes: three-bucket done/system/asked notes + jarvis-notes CLI, wired into the vector graph (PR #87)
- 2026-10-28T03:57Z [chat-1793040169-43b4] FreeToken runner hardened: clone at /home/agent/freetoken (v0.2.1), editable venv /home/agent/ftvenv verified (PR #89)
- 2026-10-28T04:21Z [chat-1793001320-4d10] Voice chat mic: HTTPS 8443 listener restored in the containerized stack — compose publishes 8443 + bind-mounts ~/.config/jarvis/tls ro; plain-HTTP-only origin was why the browser never prompted for the mic (PR #90)
- 2026-10-28T04:39Z [chat-1793161590-d967] Discord chatbot 'stumbling' fixed — models.NewClient now reads ENGINE_URL (was OLLAMA_URL/localhost only), so brain calls work in the containerized stack; dashboard given ENGINE_URL too (PR #92)
- 2026-10-28T04:43Z [chat-1793161502-641f] Scheduled voice-natural-tts job (build/medium): fix sped-up/modulated voice output, natural conversational persona
- 2026-10-28T05:06Z [chat-1793008053-3f25] Diagnosed VPE 'wake word fires then pulses and stops': root cause is dead HA STT stt.speech_to_phrase (unknown since ~Oct 23); wake word + VPE->HA + local brain/voice all healthy, pipeline stalls at listening until STT timeout. Fix = load installed Whisper STT on HA + point 'Jarvis' pipeline at it (PR #93)
- 2026-10-28T05:36Z [chat-1793164047-6316] PR #93: corrected HA-access wording — this box CAN see HA via MCP/REST/WS (re-verified dead STT live); only the pipeline/STT config is not settable from here (job chat-1793164047-6316)
- 2026-10-28T05:41Z [chat-1793162906-6c4d] [chat-1793162906-6c4d] Dumped details of the 10 kanban task JSONs (6 NoBrakes + 4 VRAM-benchmark tasks, all backlog/p5) to notes/kanban/kanban-dump-2026-10-27.md (PR #94)
- 2026-10-28T06:26Z [chat-1793163063-9121] CLAUDE.md: read the kanban board entry (task+epic+comments, ID from job title) before building; comment system absent so queued job kanban-comments (PR #95)
- 2026-10-28T06:50Z [chat-1793164192-8d46] Voice channel epic 'camera mics + direct Sonos/Google speakers (no HA)' on the kanban: 12 tasks in dependency order + design doc (job chat-1793164192-8d46, PR #96)
- 2026-10-28T07:19Z [chat-1793010774-0126] iGPU model-handler investigation: 7800X3D's RDNA2 iGPU works as a llama.cpp Vulkan handler (parallel to the 4090 brain) but decodes ~2x slower than CPU (~27 vs ~49 GB/s); staged disabled, not recommended as default — PR #97
- 2026-10-28T10:21Z [chat-1793177028-8f95] Plan upload: dashboard Plans section (POST /api/plans) stores plan files under ~/.local/share/jarvis/plans/<id>/ and enqueues a ready agent job with the same id whose instructions are the worker's breakdown recipe; jarvis-jobs add gains -depends (PR #98)
- 2026-10-28T20:11Z [chat-1793046157-6cbc] Fix-queue priority job chat-1793046157-6cbc closed as already done: PR #64 (agentjob class ordering) + PR #74 (worker SetDepths), both merged; evidence comment on PR #74
- 2026-10-28T20:30Z [chat-1793091300-027f] Discord !photo command (jarvis-chat → art service, image attachment DM) + photo gallery site at :8120 with per-image prompt metadata (PR #99)
- 2026-10-28T20:38Z [chat-1793218355-0e62] Fixed PR #97 (iGPU model-handler investigation) merge conflict — merged origin/main into phase-igpu-model-handler, kept all notes entries from both sides, back to MERGEABLE (PR #97)
- 2026-10-28T21:00Z [chat-1793219796-26cb] !restart from Discord kills a running coding round and re-queues its job for a fresh run (PR #100)
- 2026-10-28T22:37Z [chat-1793219709-180a] !photo fix: chat container now mounts /var/lib/jarvis/art read-only; generated PNGs reachable by SendImage (PR #101)
- 2026-10-28T23:01Z [chat-1793219773-c61e] agent-run restart helper: /usr/local/bin/agent-run-restart (deferred via agent-run-restart-later oneshot mid-round; restarts immediately when idle/down; --now hard restart; respects disable/resume-pending) + jarvis-jobs restart [--now] + DM !restart-service [now] (PR #102)
- 2026-10-28T23:26Z [chat-1793124710-b1cf] jarvis-helper: always-on iGPU helper model (Qwen2.5-3B Q4_K_M on jarvis-engine-igpu:11435) + setup-brief CLI (PR #103)
- 2026-10-29T01:20Z [chat-1793228762-992f] Live worker view: job page streams the agent's thoughts/tool calls in real time (stream-json -> Redis stream -> SSE), with file-tail fallback; new redis:7 compose service (PR #104)
- 2026-10-29T03:46Z [chat-1793238260-8ce0] Job log 'Human readable' checkbox + stream_event envelope parser fix (PR #106)
- 2026-10-29T04:53Z [chat-1793245037-c587] jarvis-stack-status tool — reports running containers + loaded models (engines via /proc, /v1/models, nvidia-smi; --json; exit 1 on down engine) (PR #107)
- 2026-10-29T05:21Z [chat-1793245037-1362] Fixed double Discord chatbot: host jarvis-chat unit was running next to the Docker chat (same bot token → duplicate replies + double-enqueued jobs). Disabled host unit, mounted notes/conversations into the chat container, install_chat keeps unit down while container runs, agent-run watcher container-aware (PR #108)
- 2026-10-29T05:51Z [chat-1793250021-1f7f] Fixed merge conflicts on the three open PRs — merged origin/main into phase-stack-status-tool, phase-liveview-readable-log, phase-igpu-helper-model; kept all note entries from both sides; all back to MERGEABLE (PRs #107, #106, #103)
- 2026-10-29T07:31Z [chat-1793252684-1127] Fixed open-PR merge conflicts: #106 (the only open PR) back to MERGEABLE after merging main + resolving 4 notes-file conflicts (kept all entries) (PR #106)
- 2026-10-29T07:59Z [chat-1793248851-31c8] Benchmarked the Qwen2.5-3B Q4_K_M helper model CPU vs iGPU: decode 22.9 (CPU) vs 13.55 (iGPU) tok/s — CPU 1.69× faster; prefill 116.7 (iGPU) vs 45–49 (CPU) tok/s — iGPU ~2.2× faster (compute-bound). Found llama-bench (Vulkan build in /opt/jarvis-igpu/bin) reports CPU pp512 ~75× too high — verified against llama-server prompt-eval times; flagged the 1B/7B CPU prefill rows as suspect. Updated docs/igpu-model-handler.md (PR #109)
- 2026-10-29T18:22Z [chat-1793249102-d283] docs: helper model options analysis + 30B-A3B iGPU/CPU bench — MoE decode inverts dense result, iGPU 11.26 vs CPU 6.24 tg tok/s (PR #110)
- 2026-10-29T19:51Z [chat-1793252974-720f] Photo requests now go through the thinking mind: internal/photomind + Discord !photo (expand+generate) / !photoassist (prompt shown, refinable with context) / !photocheck (2-pass critique iteration); brain-down fallback to raw words; jarvis-art enhance / generate --mind (PR #111)
- 2026-10-29T21:11Z [chat-1793301484-1e78] Scheduled the MOE vram-cache sweep: epic f4cf6031's 4 kanban tasks -> build jobs moe-bench-100/150/200/250 (driver sonnet, p5, kanban id in titles, 100->250 order); PR adds the shared benchmark prompt fixture + sweep plan doc; stopped the crash-looping legacy jarvis-engine systemd unit (brain engine is the docker compose container)
- 2026-10-29T22:29Z [chat-1793307691-2e95] Grafana metrics fix (container-name scrape targets + llama.cpp client fallbacks in internal/models) + igpu round driver for small-model rounds (PR #113)
- 2026-10-30T01:59Z [chat-1793307553-f424] t2i model options research doc — all local image-gen options, reference-image capability, time estimates (PR #115)
- 2026-10-30T02:48Z T2I benchmarker planned: jarvis-bench design (compose bench, :8121) + 8 queued jobs plan-jarvis-model-downloader-1793259146-1..-8 (skeleton, prompts, downloads, runner, full run, blind UI, metrics, docs) + kanban epic e991aacc (job plan-jarvis-model-downloader-1793259146)
- 2026-10-30T03:13Z [chat-1793327656-30ec] Closed duplicate t2i benchmarker plan request — design + 8 queued jobs (plan-jarvis-model-downloader-1793259146-1..-8) + kanban epic e991aacc verified in place from the 02:48Z round; notes-only PR
- 2026-10-30T03:44Z [plan-jarvis-model-downloader-1793259146-1] t2i bench service skeleton: jarvis-bench compose service (jarvis/art image, 127.0.0.1:8121), /health + /api/status, 5-table SQLite schema, YAML config loader, kill switch via /var/lib/jarvis/bench.disabled (PR #117)
- 2026-10-30T07:07Z [chat-1793338721-45ee] Grafana dashboard fixed — provisioned Prometheus datasource pointed at localhost:9090 (dead inside the grafana container, all panels 502); now uses the compose service name (PR #118)
- 2026-10-30T23:28Z [plan-epic-planner-plan-with-m-1793259204] Broke uploaded plan 'Epic Planner Plan with Model.md' (Plane work board) into 23 queued jobs plan-epic-planner-plan-with-m-1793259204-1..-23 (phases 0/A/B/C/D, linear chain, branch phase-work-board-plane); kanban epic a09c0197 with 23 tasks
- 2026-10-31T10:41Z [plan-epic-planner-plan-with-m-1793259204-1] P1 Plane work board: verified Plane CE live on NAS (TempleOfTime 111.1.2.222:8088) - login page 200 + X-Api-Key /api/v1/users/me/ 200 from AI box; plan doc at docs/work-board/PLAN.md, shared branch phase-work-board-plane for all 23 jobs (PR #119)
- 2026-10-31T18:47Z [chat-1793441273-bca6] Plane wired into daemon env config: PLANE_URL/PLANE_API_KEY in ~/.config/jarvis/agent.env, key verified live (PR #120)
- 2026-11-01T01:44Z [plan-epic-planner-plan-with-m-1793259204-4] plane-bridge service (P4): Plane webhooks HMAC-verified, bot events ignored, JSONL event log, trigger check (plan_epic/run_task), catch-up sync on start; systemd unit active+enabled on :8102, live end-to-end test ~17s (PR #123)
- 2026-11-01T02:03Z [chat-1793484795-2f4c] check-camera-logs (chat-1793484795-2f4c): no camera devices or 24h camera logs, no unexpected video-device access, audio stack clean; investigation job, note PR #125
- 2026-11-01T02:24Z [chat-1793498564-c8cc] backdoor UniFi camera diagnosis (chat-1793498564-c8cc): camera healthy, NVR 111.1.2.1 reachable on :7441 (stale 10-27 'unreachable' note superseded), no reconnect loop, no stream-writer processes on agent box, one 19:12PDT sound event (no repeat); g5_bullet + g4_doorbell_pro offline since 10-29 — notes PR #125
- 2026-11-01T03:09Z [plan-epic-planner-plan-with-m-1793259204-5] P5 work board: all 8 open epics + 52 open tasks migrated from old kanban to Plane AAB (epic label + sub-items, markers migrated-from: old-board); jarvis-dashboard retired (stopped, disabled, inhibit file); idempotent cmd/board-migrate with 429 backoff (PR #126)
- 2026-11-01T04:40Z [plan-epic-planner-plan-with-m-1793259204-6] P6: model-prefixed Plane comments (jarvis-board CLI) + Discord board links (notify --item), JARVIS_MODEL in round env; bridge live-test human-edit half fixed (PR #127)
- 2026-11-01T06:58Z [chat-1793504779-d19c] One Plane project per epic: 60 AAB items migrated to 8 projects (E2E/TST/NBR/MOE/QDB/VCH/T2I/WBD), AAB retired to AAB-62; plane-epic create is the standard, bridge watches PLANE_PROJECTS, 429 retry client-side (PR #128)
- 2026-11-01T07:27Z [chat-1793508467-d4d3] Fixed PR #109 (3B CPU vs iGPU bench doc) merge conflict: merged origin/main into phase-bench-qwen3b-cpu-igpu, resolved 4 notes-file conflicts keeping all entries (PR #109)
- 2026-11-01T09:05Z [chat-1793508833-9f69] One-project-per-epic enforcement documented (CLAUDE.md + NOTES.md); verified no code change needed — plane-epic is the only create path, no task-sync script yet (PR #129)
- 2026-11-01T09:27Z [plan-epic-planner-plan-with-m-1793259204-7] work-board Phase A1: config/models.yaml registry + internal/registry load/validate test (PR #130)
- 2026-11-01T09:40Z [plan-epic-planner-plan-with-m-1793259204-8] Work-board A2: registry.ByRole(role) — enabled models per role, disabled skipped, unknown-role error (PR #131)
- 2026-11-01T10:20Z [plan-epic-planner-plan-with-m-1793259204-9] A3: sync planner models to Plane plan: labels — planlabels pkg (Sync + 15s mtime poll), DeleteLabel, bridge wiring staggered after catch-up; live-verified enable/disable on the 8 watched projects (PR #131 with A2)
- 2026-11-01T21:19Z [plan-epic-planner-plan-with-m-1793259204-10] A4 VRAM/RAM fit check: internal/fit package (fits/needs_offload/too_big from nvidia-smi + MemAvailable vs registry vram_gb/ram_gb), plane-bridge posts verdict comment when a plan_epic job is queued (PR #132)
- 2026-11-02T04:57Z [plan-epic-planner-plan-with-m-1793259204-11] work-board A5: internal/placement (Decide/Detect/Sync) + bridge model:/run: label sync — 14-case Decide table, live-verified 32 labels on 8 projects (PR #133)
- 2026-11-02T05:49Z [plan-epic-planner-plan-with-m-1793259204-12] A6: per-location queues jobs.gpu/cpu/igpu, one Go worker each (dedicated AMQP channel per worker), watchdog pauses only the GPU queue (PR #133)
- 2026-11-02T11:32Z [plan-epic-planner-plan-with-m-1793259204-13] B1: plan_epic jobs jump the front of the background queue — root cause of the broker ignoring message priority was the wrong queue arg name (x-priority, which RabbitMQ ignores; correct arg is x-max-priority). Fixed declare args in code + definitions.json + tests, migrated live voice/coding/background (x-max-priority 10/5/10), re-deployed jarvis-worker and plane-bridge (PR #134)
- 2026-11-02T18:59Z [plan-epic-planner-plan-with-m-1793259204-14] B2: planning worker handler — plan_epic jobs run on their named planner model: local swap (unload work model, load planner, restore; front-end iGPU model untouched) or cloud API call; worker serializes plan runs, resolves the agentjob store entry, degrades to the agent-run fallback if no registry (PR #134)
- 2026-11-02T21:12Z [plan-epic-planner-plan-with-m-1793259204-15] B3: Plan/Decompose/Review prompts (prompts/) + task JSON schema + pipeline with 2-retry invalid-JSON handling; worker stores tasks.json (PR #136)
- 2026-11-02T22:09Z [plan-epic-planner-plan-with-m-1793259204-16] B4: plan delivery to Plane — plan page + sub-items in Plan review with blocked-by relations and model: labels, epic moved to Plan review; worker wired (PR #136, now B3+B4)
- 2026-11-03T00:19Z [plan-epic-planner-plan-with-m-1793259204-17] B5 approval + re-plan: Plan approved moves sub-items to Ready and queues run_task jobs; Planning (with a delivered plan) re-plans with the epic's human comments in the prompt, bot notes filtered (PR #136, phase-work-board-plane)
- 2026-11-03T17:41Z [chat-1793680868-98b5] Grafana engine metrics fixed: llama-server --metrics (llamacpp:* counters/gauges) + llama_engine Prometheus job + dashboard token/decode/eval panels retargeted engine-wide (PR #138) (job chat-1793680868-98b5)
- 2026-11-03T18:17Z [chat-1793692454-33ac] worker-busy fallback: voice + Discord chat LLM calls route to the iGPU helper model (Qwen2.5-3B :11435) while a job is running, brain otherwise (PR #139)
- 2026-11-03T18:41Z [plan-jarvis-build-plan-open-s-1793478730] Reel 'open source Plex clone' plan (plan-jarvis-build-plan-open-s-1793478730) broken into 16 queue jobs -1..16: Jellyfin baseline, Gate 1 decisions, Go server+OpenAPI, scanner, TMDB, web UI, direct play, NVENC HLS transcode, users, Gate 2, Android x2, Apple x2, Tailscale, v1/Gate 4 — shared branch phase-reel; kanban epic 18108759 + 16 tasks
- 2026-11-03T18:56Z [chat-1793729973-0404] 2026-11-03T18:56Z [chat-1793729973-0404] PR #139 merge conflict fixed: merged origin/main, resolved notes-only conflicts keeping both sides chronological, branch pushed, MERGEABLE (PR #139)
- 2026-11-03T20:08Z [nobrakes-1] NoBrakes 1/6: Redis flag store — reused stack redis, nobrakes:auto_mode/nightly_flag keys, internal/nobrakes helper + miniredis tests, docs/nobrakes/redis.md (PR #140)
- 2026-11-03T21:29Z [nobrakes-2] nobrakes-2 (NoBrakes 2/6): agent-run loop reads Redis auto_mode each iteration; parked nightly-tagged jobs auto-enqueue when on (once per UTC day via nightly_flag), off = unchanged, redis down = warn+off; new parked status + jarvis-jobs nightly/enqueue/-tags; fixed nobrakes-1 New() closed-client bug (PR #141)
- 2026-11-03T22:01Z [nobrakes-3] nobrakes-3 (NoBrakes 3/6): !automode on/off Discord command in jarvis-chat — owner-only control surface for the NoBrakes auto_mode flag in Redis (PR #142)
- 2026-11-04T00:46Z [chat-1793749887-62af] NoBrakes full auto mode: nobrakes:full_auto flag, jarvis-jobs fullauto on|off, owner-only !fullauto, agent-run loop runs the next ready job at any time without asking (spec driver, idle-poll when empty, fails safe to off) (PR #143)
- 2026-11-04T03:58Z [nobrakes-4] NoBrakes 4/6: kanban nightly tag — Task.Nightly on the board (API + UI), job link via Spec.KanbanTaskID / jarvis-jobs add -kanban-task, gate resolves auto-eligibility from the board tag with job-tag fallback (PR #144)
- 2026-11-04T05:12Z [nobrakes-5] NoBrakes 5/6: worker-loop audit log — durable JSONL of every auto-enqueued job (ts, window, id/title, trigger=auto_mode), written in-gate after each Enqueue; jarvis-jobs audit + GET /api/nobrakes/audit; audit failure never blocks the batch (PR #145)
- 2026-11-04T07:15Z [chat-1793767756-de2c] PR #143 merge conflict fixed: merged origin/main into nobrakes-full-auto, kept both sides (jarvis-jobs audit + fullauto, notes chronological), build/test green, MERGEABLE (PR #143)
- 2026-11-04T07:49Z [nobrakes-6] NoBrakes 6/6: safety guardrails — nobrakes:running marker (max 1 concurrent auto job, stale takeover, run -auto exit 3 when held), autopause (auto_mode+full_auto off + Discord DM on auto-job failure), running [clear], manual override unblocked, docs/nobrakes/safety.md
- 2026-11-04T10:05Z [chat-1793731150-092b] Super Agent: autonomous plan→act→verify agent loop (internal/superagent) + cmd/superagent CLI + superagent queue driver; live-verified on 4090 (PR #147)
- 2026-11-04T17:32Z [chat-1793779634-9250] NoBrakes 7/7: brain set_automode/set_fullauto actions flip the flags directly (never enqueue a job); !fullauto on / set_fullauto on wake a stopped loop via WakeLoop; fast path + classifier treat 'do nothing' as a valid chat outcome (PR #148)
- 2026-11-04T17:46Z [chat-1793781308-8f20] jarvis-board state/done subcommands + CLAUDE.md rule: worker moves the Plane item to Done (PR comment) or Blocked on job finish (PR #149)
- 2026-11-04T17:57Z [chat-1793813751-5335] Fullauto loop enabled: rebuilt+installed jarvis-jobs from main (installed binary predated #143, no fullauto subcommand), ran install_agent_run.sh (running loop was on the pre-#143 script), rebuilt chat container so !fullauto flips the flag directly, set nobrakes:full_auto=on, armed deferred agent-run restart — next ready job runs without asking
- 2026-11-04T18:54Z [plan-jarvis-build-plan-open-s-1793478730-1] Reel P0: stock Jellyfin 12.4 baseline live — compose service (port 8096, NVENC verified), movie+TV libraries, direct-play/resume verified, boot-safe, docs/reel/jellyfin-baseline.md (PR #151)
- 2026-11-04T19:48Z [chat-1793815219-b8c6] PR #147 merge conflict fixed: merged origin/main into superagent-new-agent, conflicts only in 4 notes files, kept both sides chronological, build/vet/test green, MERGEABLE (PR #147)
- 2026-11-04T20:01Z [chat-1793821235-c342] Steam stopped (Big Picture, 16 procs as nathan) + 288G steamapps library deleted — /home 99%→66% (302G free); client/login kept so games re-download (PR #152)
- 2026-11-04T20:13Z [chat-1793822232-d332] Grafana: System — Disk row — per-drive usage %, free space, used-over-time for /, /boot/efi, /mnt/ssd1t, /mnt/windows (PR #153)
- 2026-11-04T20:23Z [chat-1793822848-3da3] NoBrakes flag fix: chat container had no JARVIS_REDIS so !automode/!fullauto dialed its own loopback and always failed; set JARVIS_REDIS=redis://redis:6379 on the chat service, verified handler path against live Redis, and enabled fullauto (nobrakes:full_auto=on, auto_mode left off) (PR #155)
- 2026-11-04T20:34Z [chat-1793820896-38de] Spare SSDs identified + prepped: 2TB=nvme1n1 990 PRO NTFS (S/N S73WNJ0W616229E) ro-mounted at /mnt/win-backup (new fstab line, for the NAS copy; /mnt/windows kept for Grafana), 1TB=nvme0n1 980 PRO ext4 at /mnt/ssd1t (from Reel P0 round, verified); both SMART PASSED (PR #156)
- 2026-11-05T03:43Z [chat-1793849788-18bc] requeued 13 of today's failed jobs (all from the afternoon connection-refused outage) back to ready (job chat-1793849788-18bc)
- 2026-11-05T04:37Z [chat-1793831245-3eb6] NoBrakes checkpoint buttons (Full auto / Auto mode / Keep going) on the supervised ask + keep-going mode: !keepgoing, jarvis-jobs keepgoing on|off, jarvis-jobs failnote; a failed auto job notifies without pausing while keep_going is on, off by default, fails safe (PR #159)
- 2026-11-05T06:07Z [chat-1793833477-49fb] GLM 5.3 flash joined the MoE benchmark lineup: Plane project GLM (epic GLM-1 + 6 cache points GLM-2..7), list doc + sweep plan, registry entry glm5.3-flash (PR #160)
- 2026-11-05T09:28Z [chat-1793835402-fab7] jarvis-chat: !auto_mode/!full_auto/!keep_going underscored commands accepted by daemon (short forms still work); checkpoint buttons Full auto/Auto mode/Keep going deployed; all chatbot prompts know modes are switches not jobs (PR #162)
- 2026-11-05T11:43Z [chat-1793863563-afa2] jarvis-chat: a Discord DM reply now carries the replied-to message + its author into the brain's chat context (fetch 5s timeout, fail-open); plain words still go to history + log (PR #163)
- 2026-11-05T14:57Z [chat-1793859813-fc82] jarvis-art: !photo no longer 503s instantly on CUDA OOM — /generate waits up to 90s for 12GB free VRAM (poll 2s, cache emptied between polls) before generating; precise free-vs-needed 503; /health exposes free_vram_mb/min_free_mb/vram_wait_s; 6 unit tests (PR #164)
- 2026-11-05T16:32Z [chat-1793847447-ba6c] relisted the Nov 4→5 engine-outage batch of failed jobs (10 jobs): 3 had already run back to done, 6 were already requeued, and I re-queued the 1 still stuck (chat-1793834731-6904) after adding a no-image constraint to its instructions
- 2026-11-05T17:15Z [chat-1793834731-6904] job log UI Talk box + Stop work verified already-shipped: PR #161 merged, deployed (dashboard container + runner binary), full go test green, live end-to-end Talk probe injected into the running worker (job chat-1793834731-6904, PR #161)
- 2026-11-05T21:53Z [chat-1793850561-e3c1] Worker failsafe: diagnosed the 2026-11-04 MOE-incident (bench round stopped its own brain; 11 rounds died on ECONNREFUSED) and shipped scripts/jarvis-watchdog (systemd, live) — restarts dead brain/iGPU/engine-ct/rabbitmq/worker, rate-limited, tails agent.log for the death signature, maintain mode for bench windows; stage3-local brief guard + agent-run spec-divergence note (PR #165)
- 2026-11-05T22:38Z [chat-1793853777-c10e] System frame doc: docs/system-frame.md maps the whole stack — all 11 Discord daemon commands (verified in code), Hermes actions, the two job queues, every container/unit/external box with connections, data stores, and the 2026-11-05 deviations; discord.md + services.md synced (PR #166)
- 2026-11-06T00:07Z [chat-1793859839-b30e] jarvis-chat: agent-run liveness check fixed — pgrep in-container needed procps + pid:host; anchored pattern; PR #167
- 2026-11-06T02:19Z [chat-1793860390-eb5b] Brain swap protocol: scripts/jarvis-swap (status/out/in/handoff) + driver-aware jarvis-jobs next + requeue -driver/-class/-priority + docs/brain-swap.md runbook + CLAUDE.md section (PR #168)
- 2026-11-06T03:30Z [chat-1793929405-6103] Image queue: photo generation above all queues except voice and fix — worker ingests image messages as photo agent jobs, dashboard peek no longer drops jobs (PR #169)
- 2026-11-06T04:48Z [chat-1793860533-bc43] Reduced repeated machine-state thinking (PR #170): jarvis-stack-status extended (host/services/queue/swap) and its output injected as MACHINE SNAPSHOT into every round prompt (Runner.StackStatus); new gh-pr-wait polls PR mergeability; Machine-state section in stage3 briefs + global CLAUDE.md; bootstrap.sh drift fixed (brain-guard paragraph backfilled)
- 2026-11-06T08:46Z [feat-event-driven-mq] flow queues + jarvis-mq CLI + superagent rabbitmq tool for event-driven handoff between models (PR #171)
- 2026-11-06T08:51Z [e2e-flow-wake-1793953900] Event-driven E2E round-trip verified end-to-end: consumed flow.e2e-wake (result=ok + image + context), deleted queue, closed the loop (consume side of PR #171)
- 2026-11-06T11:14Z [chat-1793835565-142a] C1 run_task execution loop live end-to-end: PR #173 (task-runner + placement routing + docs/plane-to-queue.md guide + bridge/runner broker-restart reconnect fixes); TST-3 executing, first task the loop has run (job chat-1793835565-142a)
- 2026-11-06T15:25Z [chat-1793957159-1ac1] Queue watcher auto-brackets photo batches with a brain-swap window: opens jarvis-swap out on the first photo-tagged pull, re-flips on each, jarvis-swap in when the batch drains (PR #175; tag from image-queue ingestion PR #169)
- 2026-11-06T17:38Z [plan-jarvis-build-plan-open-s-1793478730-1] Reel P0 stock Jellyfin baseline: confirmed already merged (PR #151, 2026-11-04); re-verified live 2026-11-06 (Movies+TV browse, direct play of 1 movie + 1 episode, NVENC set, healthy compose container). Added verified 12.x play-state/unwatch API notes (PR #176). NAS 'Jarviss' share still missing -> flagged demo library in use per the job's fallback clause.
- 2026-11-06T23:09Z [chat-1793989095-79bf] !photo / !photoassist / !photonow / !photoassistnow now queue photo jobs (photo-tagged, igpu driver) instead of failing synchronously on VRAM; photos sit at top of build band (999, below fix, above build), *now at top of fix band (1000, preempts + restart-signal); new jarvis-photo executor (make --job) generates in the brain-swap window and DMs the image (PR #179)
- 2026-11-06T23:47Z [chat-1793996352-e26d] Photo queue band + edit-job-text in the dashboard queue UI: /api/queue leads with a display-only photo band (sidecar prompts), POST /api/queue/edit + Store.Edit rewrite ready jobs' title/instructions, photo edits go to the prompt sidecar (PR #180)
- 2026-11-07T01:00Z [chat-1794008080-5efb] Photo delivery fix: agent-run photo-window bracket committed (watcher was never restarted — bash inode semantics) + photos/<id>.sent delivery marker that fails photo rounds ending without it (iGPU agent exits 0 even on jarvis-photo failure); dashboard queue section gets a Gallery button to the art service's all-images page (PR #182)
- 2026-11-07T03:02Z [chat-1794017962-5065] All 16 open PRs made MERGEABLE (15 fixed: merged origin/main into each branch; notes conflicts resolved keeping all entries chronologically; PR175/168 jarvis-jobs PhotoReady code conflict resolved to main's []Job API; PR177 stacked on phase-reel got that merged) (PR #185)
- 2026-11-07T04:00Z [chat-1794018010-ac43] Queue page (:8080) shows in-flight photo jobs + Log links on every card (PR #186) (PR #186)
- 2026-11-07T11:34Z [chat-1794019399-8818] Grafana: historical all-time token totals + per-day/week/month buckets (token-ledger service, PR #187)
- 2026-11-08T02:41Z [chat-1794016094-a2ac] Fixed all 8 open PRs with merge conflicts (job chat-1794016094-a2ac): #163 #164 #165 #166 #174 #175 union-merged in worktrees (notes/docs files only, count-verified); #176/#169 Nathan merged mid-round; all six verified MERGEABLE. Notes PR #189.
- 2026-11-08T04:30Z [chat-1794091523-cf6f] All 8 open PRs MERGEABLE: merged origin/main into 6 conflicting branches (#174 #166 #164 #163 #162), notes-only conflicts resolved keeping both sides chronologically (job chat-1794091523-cf6f)
- 2026-11-08T05:54Z [chat-1794102293-f513] Photo fix: igpu driver env no longer clobbered by JARVIS_JOB_ID tagging (jarvis-jobs) + agent-run stops asking who runs photo jobs; probe round verified jarvis-igpu end-to-end (PR #191)
- 2026-11-08T07:18Z [chat-1794102878-59c7] Dashboard Machine panel on :8080 — loaded model per engine, brain-swap state + last change, VRAM free/total, on-hold queue (photo batch/ready/running/failed); /html/machine, 5s refresh, 2s-timeout probes (PR #192)
- 2026-11-08T11:25Z [chat-1794102904-04a7] opus is now a job driver (claude --model opus, like sonnet) for the rounds the local model can't close; AGENT_OPUS_MODEL pins the model; new stage3-opus brief (PR #194)
- 2026-11-08T11:32Z [chat-1794103295-92e6] PR conflict sweep: no open/unmerged PRs existed, nothing to fix; 16 unmerged remote branches are squash-merge leftovers (PR #195 notes)
- 2026-11-08T11:42Z [chat-1794106018-34cb] Notes/docs merge conflicts prevented: brain rule — note files (notes/agent/*.md, notes/conversations/*.md) stay in the working tree, never committed in a job PR; persisted via a small notes-only commit rebased onto latest main (PR #196)
- 2026-11-08T11:46Z [chat-1794113933-a1c8] PR merge-conflict check: nothing to fix — only open PR #196 is MERGEABLE/CLEAN (gh-pr-wait exit 0); also first use of the notes-only persist flow (this PR)
- 2026-11-08T12:26Z [chat-1794120504-40ab] Discord reply-to-worker routing: bot-message replies go to the agent inbox (quoted context) + 👍 reaction, chatbot ignores them (PR #198)
- 2026-11-08T13:24Z [chat-1794122808-9116] iGPU helper engine moved from the host systemd unit into its own compose container jarvis-engine-igpu (service engine-igpu, port 11435, restart: unless-stopped); worker routes its 11435 endpoint to the container via IGPU_URL (mapEngineEndpoint, cmd/worker); consumers on in-network addresses; watchdog/stack-status/helper scripts + docs updated; old unit disabled as rollback (PR #199)
- 2026-11-08T13:50Z [chat-1794123627-6324] Gallery link fix: owner-facing gallery URL defaults to the LAN IP http://111.1.2.27:8120 (was 127.0.0.1 for host-side callers + dashboard); art gallery timestamps now render in the viewer's local timezone via moment (CDN + fallback); deployed jarvis-photo + /opt/jarvis-art + dashboard, live :8080 link verified (PR #200)
- 2026-11-03T19:19Z [chat-1793730035-55f8] NoBrakes made highest priority: kanban tasks 329068b7 bumped to top (100-95) + enqueued as nobrakes-1..6 (build, chained) so next round runs NoBrakes 1/6 Redis Setup (job chat-1793730035-55f8)
- 2026-11-08T15:02Z [chat-1794124122-d693] Photo jobs run as code: jarvis-photo executor (start art, wait for load, generate, DM, gallery, queue follow-up) — no model round at all; all enqueue paths write the prompt sidecar; jarvis-jobs add -tags photo requires -prompt (PR #201)
- 2026-11-08T16:00Z [chat-1794120390-5db0] scripts/blue_square.py — small blue square on the screen (GTK4/PyGObject) (PR #202)
- 2026-11-08T16:44Z [plan-plan-event-driven-brain-1794016330] Broke PLAN-event-driven-brain.md into 38 queued jobs plan-plan-event-driven-brain-1794016330-1..38 (Phases 0-7 chain; Plane epic EVB; kanban epic 5e4cd00b + 38 tasks; shared branch phase-event-driven-brain)
- 2026-11-08T16:54Z [plan-plan-event-driven-brain-1794016330-1] EVB-1: notes/** merge=union (.gitattributes) + *.pyc gitignore; test-merge loop 20/23 clean, no notes/ conflicts (PR #204)
- 2026-11-08T17:15Z [plan-plan-event-driven-brain-1794016330-2] EVB-2 (board EVB-3): verified phase-photo-window already merged to main (PR #175); jarvis-swap install path added to install_agent_run.sh (PR #204)
- 2026-11-08T18:36Z [plan-plan-event-driven-brain-1794016330-3] EVB-3: verified phase-work-board-plane already merged to main (PR #173, no re-merge); the run_task e2e (card TST-5) found+fixed+deployed 3 task-runner loop bugs (ShellChecker cmd.Dir, epic worktree reuse on blocked re-run, worktree prune before branch -D) with regression tests; e2e card Done (commit 0b0309f -> epics/TST-4) (PR #204)
- 2026-11-08T18:57Z [plan-plan-event-driven-brain-1794016330-4] EVB-4: six Phase 0 branch merges verified already on main (PRs #162-166, #169; plan table stale); added missing peek live test internal/queue/flow_live_test.go (PR #204, EVB-1..4)
- 2026-11-08T19:57Z [plan-plan-event-driven-brain-1794016330-5] EVB-5 (EVB Phase 0 wrap-up): dashboard pagination merged to main via PR #204 (Nathan merged mid-round at 19:52Z); 8 notes-only commits from 7 stale branches swept into one commit; 13 remote branches deleted after per-line verification; Reel Gate 1 decisions documented in docs/reel/decisions.md (PR #204 merged; notes PR follows)
- 2026-11-08T21:28Z [plan-plan-event-driven-brain-1794016330-6] EVB-6: triaged both WIP branches — phase-chatbot-memory-vectordb: nothing taken (all live/superseded, PR #206); phase-grafana-model-run-info: planner dropped, HomeAI TTS cherry-picked (PR #205); branches closed via #206/#207 + deleted; ghapp-token cache race fixed (PR #205)
- 2026-11-08T22:24Z [plan-plan-event-driven-brain-1794016330-7] EVB-7: Phase 0 stabilization gate passed — zombie-engine resolved per Nathan's option A (compose canonical; already deployed since #184), go build/vet/test green, 13 unmerged branches audited with reasons, manual photo window end to end (PR #205)
- 2026-11-08T23:06Z [chat-1794173444-f261] Photo sizes: !photo accepts a size token (16x9 / 16:9 / WxH); service resolves aspect ratios (long side 1024, VAE 16-grid), size rides as <id>.size sidecar through the swap window; photomind composes for the frame (PR #208)
- 2026-11-08T23:50Z [plan-plan-event-driven-brain-1794016330-8] EVB-8: queue.Message v2 capability envelope (capability/correlation_id/reply_to/wake_job/parent_job/input/input_refs/out_dir/location/resources/deadline/attempt/v, all omitempty) + Resources + Result type + DoneMarker(<out_dir>/.done-<corr>); all 4 publish paths via newPublishing(m,priority) mirror correlation_id/reply_to onto AMQP; v2 round-trip + v1-compat + AMQP-mirroring + live tests; docs/event-driven.md (PR #205)
- 2026-11-09T00:28Z [plan-plan-event-driven-brain-1794016330-9] EVB-9: events exchange (definitions.json + idempotent declare) + lifecycle event publisher — worker/task-runner emit job.*, jarvis-mq event/tail subcommands, agent-run emits agent.<job-id>.resumed; all 3 acceptance checks verified on machine (PR #205, board EVB-10)
- 2026-11-09T01:25Z [plan-plan-event-driven-brain-1794016330-10] EVB-10: dead letters — jarvis.dlx + durable dead queue (definitions.json + idempotent declare), x-dead-letter-exchange on every cap.*/flow.* queue (406 migration: empty pre-EVB-10 queues migrated, occupied kept), MaxAttempts=3 consumer budget (x-attempts; no broker-side cap exists), x-death parsed in classic + RabbitMQ 3.13+ table encodings, dashboard Dead Letters section (list/requeue/drop — requeue recreates a missing original queue), StartRabbitMQ finally wired into cmd/dashboard; live tests poison/requeue/drop/migration/budget/TTL + unit tests; E2E on scratch dashboard (PR #205, board EVB-11)
- 2026-11-09T01:58Z [plan-plan-event-driven-brain-1794016330-11] EVB-11: fix declared in definitions.json (+ tasks binding), jarvis-mq publishes envelope v2 and cap.* queues, docs/event-driven.md has the full Queues topology (PR #205)
- 2026-11-09T02:34Z [plan-plan-event-driven-brain-1794016330-12] EVB-12: agentjob waiting status + Yield/Wake state machine — Yield(id,waitOn,waitUntil,note) parks a running round (invariant-2 deadline enforced at the call), Wake brings it back ready with a priority bump (reason all vs timeout in wake.json, results.json sidecar via RecordResult), Next skips waiting, dashboard shows 'waiting on <corr> (<age>)' (PR #205)
- 2026-11-09T03:21Z [plan-plan-event-driven-brain-1794016330-13] EVB-13: continuation files (continuation.md/.json, invariant-8 refusal) + jarvis-jobs yield/waiting/wake; handoff is the current-window pointer only (PR #210)
- 2026-11-09T05:28Z [plan-plan-event-driven-brain-1794016330-14] EVB-14: switchboard service — owns the wait/wake listeners (one JSON file each under ~/.local/share/jarvis/listeners/, survives restart); peek-each-listened-queue poll loop (ch.Get, not amqp.Consume) with wake (PEEK result, RecordResult, Wake, leave msg for the woken round) / forward (confirm-mode republish) / notify (Discord); checkTimeouts wakes a waiting job past its WaitUntil with reason timeout; resubscribe on Conn.Dead->Reconnect, listener set re-read from disk each pass; Prometheus :9103 (private registry) + compose jarvis-switchboard (restart always) + scrape target; unit (broker-free) + integration (-tags integration, throwaway rabbitmq) all 4 acceptance criteria green (PR #211, board EVB-15)
- 2026-11-09T07:46Z [chat-1794200798-5afb] Reference photos: FLUX.2 [klein] 4B in the art service (lazy-loaded, ref-preserving), gallery page send form (prompt + size + upload + Assist), Discord !photo attachments become the reference sidecar (PR #212)
- 2026-11-09T08:30Z [plan-plan-event-driven-brain-1794016330-15] EVB-15: jarvis-mq capability-loop CLI (listen/unlisten/listeners/submit/results/caps) with shell round-trip + store tests (PR #211, with EVB-14)
- 2026-11-09T09:20Z EVB-16 (plan task 16, board EVB-17): resumed rounds carry continuation.md + results in the prompt, JARVIS_JOB_ID/JARVIS_REPLY_QUEUE round env, yield/wake Plane comments via internal/boardnote (PR #211)
- 2026-11-09T11:47Z [plan-plan-event-driven-brain-1794016330-17] EVB-17: cap.echo test worker + minimal capworker SDK + Phase 2 wait/wake gate — 4/4 PASS live (nil-conn reconnect panic caught by the gate's first run, fixed in-PR) (PR #213)
- 2026-11-09T11:55Z [chat-1794220886-a989] Gallery URLs use the LAN IP (http://111.1.2.27:8120) on every owner-facing emitter: chat !photo DM (compose env, already deployed), jarvis-photo photo-DM caption + dashboard Gallery button (code default, PR #200 open/mergeable, awaits merge)
- 2026-11-09T22:06Z [plan-plan-event-driven-brain-1794016330-18] EVB-18: resume-vs-continuation measured (3 tasks x 2 modes, 18/18 correct) -- --resume saves 71-76% fresh input + 67% output per wake; wired as the woken-round default in Runner.Run with fresh-round fallback, SessionID recorded at yield (PR #215)
- 2026-11-10T01:15Z [plan-plan-event-driven-brain-1794016330-19] EVB-19: capability-worker SDK (internal/capworker) + capability catalog (internal/catalog + config/capabilities.yaml) + broker-side consumer-priority scheduling + dead-letter retry budget; flaky TestWorkerConsumerPriority root-caused — RabbitMQ bind-ok is not a routing barrier (PR #216)
- 2026-11-09T19:55Z [chat-1794227042-13bc] conflict sweep — merged origin/main into all 4 conflicting PRs (#201/#203/#209/#212); Nathan merged #201/#203/#209 mid-round, re-merged #212 on the new main; all open PRs MERGEABLE; cleaned the leftover notes/agent conflict markers my own #203 merge commit had left in main (notes PR #214)
- 2026-11-10T03:12Z [chat-1794262130-71d7] Dory 1.0 4B (NVIDIA) benched on iGPU+CPU (PR #217): iGPU tg512 3.56 t/s (97% of the bandwidth ceiling for its fixed 4-loop design), CPU 1.16 — kept Qwen2.5-3B helper, no CPU adoption; Plane project DRY created for the cpu/igpu lanes (DRY-6/7/9 infra backlog)
- 2026-11-10T03:32Z [chat-1794262173-30ef] PR #215 (EVB-18 resume) unblocked: merged origin/main (4e14c5a) into phase-event-driven-brain — auto-merged clean, no manual edits; pushed 87f4e20, MERGEABLE again, awaits merge
- 2026-11-10T04:30Z [chat-1794262476-476a] !fixnow: a fix that interrupts the running round and runs first (top-of-fix-band, priority 1000 = photonow); a !fixnow cut-off saves the round's transcript to transcript.preempted.txt + Redis (24h TTL) and Prompt() re-injects a RESUME block on the re-run (PR #219)
- 2026-11-10T05:06Z [chat-1794263128-a1f4] Plane project WRD 'Website Redesign' (epic WRD-1) + 12-task breakdown WRD-2..13 (queue-page redesign: inventory → design spec → scaffold on new route keeping old site → core views → extras → visual/mobile/a11y → parity → cutover)

- 2026-11-10T09:07Z [plan-plan-event-driven-brain-1794016330-21] image.describe capability worker (EVB-21, PR #222): vlmserver coprocess manager + one-binary gpu/cpu placements (2B gpu spare-VRAM lease-gated, 8B cpu VRAM-neutral), fixed 7-image bench + doc, shell E2E verified with live GPU→CPU fallback
- 2026-11-10T09:19Z [plan-glm53-flash-vram-sweep-p-1793859678] GLM 5.3 flash VRAM sweep plan broken into 7 queue jobs (pull + 6 points 100-400MB, driver sonnet, kanban epic d635d2fe, Plane GLM-2..7) — no PR, planner job
- 2026-11-10T11:22Z [plan-glm53-flash-vram-sweep-p-1793859678-1] GLM 5.3 flash model pulled (UD-IQ2_XXS) + provenance (PR #223)
- 2026-11-10T12:51Z [plan-glm53-flash-vram-sweep-p-1793859678-4] GLM 5.3 flash sweep pt 3/6 (200 MB): engine loads but serves nothing — KDA autotune needs 256 MiB (PR #223)
- 2026-11-10T13:39Z [chat-1794313175-cda3] iGPU worker down fixed: dashboard+chat containers kept stale host.docker.internal:11435 URLs from before the iGPU container move (9734d81); recreated both (machine panel back up) and jarvis-stack-status now flags engine-URL env drift vs compose (PR #224)
- 2026-11-11T04:43Z [moe-bench-250] moe-bench-250: Flash-Next VRAM sweep 4/4 at 250MB free (PR #237)
- 2026-11-11T00:56Z [plan-plan-event-driven-brain-1794016330-24] bench.run capability worker (EVB-24, Phase 3 last worker): llama-bench + live bench as thin cap-worker handler, scores in Data on the flow queue + report artifacts under OutDir; Phase 3 gate all three pass on the box while the brain ran (PR #231)
- 2026-11-11T02:45Z [plan-plan-event-driven-brain-1794016330-25] resourced: VRAM/RAM ledger + lease API (EVB-25) (PR #233)
- 2026-11-11T03:56Z [chat-1794362317-f034] Scheduled-work cadence queues (hourly/daily/weekly/monthly on the events exchange) + sched-tick cron publisher + sched-audit weekly brain notes-audit subscriber (PR #235)
- 2026-11-10T22:03Z [plan-plan-event-driven-brain-1794016330-23] llm.small capability worker, Qwen2.5-7B-Instruct Q4_K_M on GPU-spare/CPU (PR #226)
- 2026-11-10T22:23Z [chat-1794348211-f033] claude-fable-5-1 added to config/models.yaml as an opt-in planner-only cloud planner (plan: label in all 13 projects; thinking param omitted — Fable 400s on budget_tokens) (PR #229)
- 2026-11-10T14:13Z [plan-glm53-flash-vram-sweep-p-1793859678-5] GLM sweep pt4 250MB: nothing servable, autotune OOM (PR #223)
- 2026-11-10T14:26Z [plan-glm53-flash-vram-sweep-p-1793859678-6] GLM 5.3 flash VRAM sweep 300 MB point: nothing servable (PR #223)
- 2026-11-10T21:04Z [plan-plan-event-driven-brain-1794016330-22] audio.transcribe@cpu worker (EVB-22, PR #226): faster-whisper small int8 on CPU, bench-picked over whisper.cpp 3.6x; per-request subprocess, RAM lease, InputRefs read-only; E2E + co-existence + no-GPU evidence on a downloaded LibriVox clip
- 2026-11-11T06:41Z [plan-plan-event-driven-brain-1794016330-26] EVB-28 (plan EVB-26): capworker lease gating — leaseManager state machine + ResourcedBroker + LeaseFor, all 6 worker mains + 8 compose services wired to resourced, fail-open documented, unit + live-queue + integration tests green (PR #231, carries EVB-24/25/26)
- 2026-11-12T08:49Z [pr76-app-voice] Real app voice: tap-to-talk mic + 5s-silence auto-stop in jarvis-mobile (Expo/RN) — PWA VAD (PR #79, closed) ported to pure src/vad.js fed by recorder metering (unit-tested 8/8), HIGH_QUALITY upload m4a/webm (server transcodes, PR #78), native TTS playback, per-platform cert defaults (iOS/web https :8443, Android http :8100), scaffold recovered from failed pr76-realapp-scaffold as its own commit; web+android+ios bundles export clean (PR #241)
- 2026-11-11T09:36Z [plan-plan-event-driven-brain-1794016330-27] EVB-27 (plan EVB-27, board EVB-29): swap-window controller — jarvis-swap --for + swap-window.json, DecideWindow policy (rules 3-4, 2h/20m/2m defaults), resourced 30s-tick controller driving real windows (photo jobs excluded from rule-3 counts), agent-run photo bracket removed, dashboard reads swap-window.json, resourced moved to a host systemd service on 172.17.0.1:9104 (containers via host.docker.internal), cutover done, brain untouched (PR #231)
- 2026-11-11T06:56Z [chat-1793139397-903d] queue-dashboard epic (933d6d1f) planned in kanban: 6 tasks, build order = task_ids order, priorities 25-20, model local, branch phase-queue-dashboard; 4 lists = in-progress/ready/unqueued(parked)/failed, spec task is the interpretation gate
- 2026-11-12T10:49Z [plan-plan-event-driven-brain-1794016330-28] EVB-28 co-scheduling + measured-VRAM overlay: resourced re-grants queued leases that fit after every grant (rule 5), co-tenant subtraction (brain lease = nvidia-smi − worker leases), live-RAM gate for cpu/iGPU, capworker first-run/reload nvidia-smi measurement → POST /measure overlay (~/.local/state/jarvis/cap-measurements.json, budget max(declared,measured), over-declaration alert), dashboard Measured VRAM card; deployed resourced + all 8 worker containers (PR #231)
- 2026-11-12T11:35Z Discord avatar set — nocturnal moth with wings of a glowing amber constellation, drawn to a warm light (job chat-1794474399-e223)
- 2026-11-12T12:17Z [voice-natural-tts] voice-natural-tts: default voice profile glados→jarvis (natural persona, GuyNeural) deployed + PR #244; satellite 'sped up' TTS diagnosed as Piper add-on 1.55x tempo (length_scale on HA box); verify job voice-tts-verify queued
- 2026-11-12T13:10Z [plan-plan-event-driven-brain-1794016330-29] EVB-29: game/stream watchdog in resourced — stream start revokes cap workers' GPU leases (granted+queued, brain+RAM untouched), GPU hold, closes open window (brain back first); stream events/gauge; task-26 drain unchanged (PR #231)
- 2026-11-12T13:47Z [kanban-comments] Kanban comments: store + dashboard API/UI + jarvis-kanban CLI + vector-graph indexing + CLAUDE.md read step (PR #247)
- 2026-11-13T01:40Z [chat-1794516948-ff41] Merged all 17 open PRs: event-driven brain EVB-24..30 (#231), sched cadence queues (#235, events.go union fix), bench 250 (#237), voice TTS (#244), kanban comments (#247), 11 notes PRs (job chat-1794516948-ff41)
- 2026-11-13T07:47Z [plan-plan-event-driven-brain-1794016330-30] EVB-30: Phase 4 gate PASS 3/3 in 5m09s, unattended (co-lease 12288+3244+5500 MB, voice→iGPU fallback, game drain) — transcript PR #249, code landed via #231
- 2026-11-13T10:47Z [plan-plan-event-driven-brain-1794016330-31] EVB-31: 'Think in events' section in agent CLAUDE.md + jarvis-mq caps catalog and cost model in the round preamble; binaries deployed (PR #249, with EVB-30)
- 2026-11-13T19:23Z [chat-1794567713-a417] Steam game stops the brain, Sunshine desktop stream is a no-op — EVB-29, PR #251 (resourced owns the game window: hold + revoke + jarvis-swap out --game; 60 s keepalive)
- 2026-11-13T20:10Z [chat-1794597469-d82a] Dashboard secrets page: write-only add/remove for agent secrets (PR #252); jarvis-secrets CLI is the agent reader
- 2026-11-13T21:49Z [plan-plan-event-driven-brain-1794016330-32] EVB-32: superagent rabbitmq tool gains caps/submit/listen/yield (in-process, same libs as the CLI) + Hermes submit_capability (full-access-only) with the jarvis-chat watcher replying on Discord when cap Results land; fast classifier defers capability-verb messages to the LLM; both acceptance demos ran end-to-end on the live stack (PR #253)
- 2026-11-13T23:14Z [plan-plan-event-driven-brain-1794016330-33] EVB-33: task cards carry capability: → task-runner submits to cap.<capability> (reply-to flow.<card-id>, corr = card id) and awaits the Result — NO LLM round; the planworker prompts + task model learn the capability catalog so a card can name the capability that does its whole job (input in the description). Cards without capability: run an LLM round as before (PR #253, with EVB-32)
- 2026-11-14T00:23Z [plan-plan-event-driven-brain-1794016330-34] EVB-34 (EVB-36): capability-choice eval — 5 scripted tasks, 5/5 on the rubric; docs/evals/capability-choice.md (PR #253)
- 2026-11-14T03:37Z [plan-plan-event-driven-brain-1794016330-35] EVB-35/37 agent mailboxes: agent.<name>.inbox durable queues + envelope, jarvis-mq ask/tell/answer/inbox/take with wake wiring + Plane mirroring, switchboard decode, DLX live-test peek fix (PR #253)
- 2026-11-16T02:03Z [plan-plan-event-driven-brain-1794016330-36] EVB-36 reviewer flow: full agent-to-agent loop demoed on a real PR (PR #254: request→local reviewer→wake→nits addressed→MERGEABLE); EVB-38 done (PR #254)
- 2026-11-16T08:02Z [plan-plan-event-driven-brain-1794016330-37] EVB-37/39 remote capworker: Result-reply nack fixed — remote-user.sh now grants write amq.default + read flow.* (minimality-swept), self-provisioning live test, e2e verified (PR #254)
- 2026-11-16T10:55Z [plan-plan-event-driven-brain-1794016330-38] jarvis-mq call — synchronous RPC via direct reply-to: refusal gate (needs_brain_out), timeout-is-not-cancel, worker follows the rewritten reply-to property (PR #254; EVB plan 38/38 complete)
- 2026-11-16T12:02Z [audit-weekly-2026-11-16] Weekly notes & files audit (week of 2026-11-16): report at notes/audits/audit-2026-11-16.md — 12 still-needed, 17 change proposals (photo-window 'queue watcher' wording stale in ~/.claude/CLAUDE.md + docs/brain-swap.md + docs/agent-run.md per EVB-27, jarvis-memory container wording, 10 stale system.md lines, iGPU helper brief), 5 removals (7 duplicate lines, stray resourced ELF at repo root, tracked .pyc); read-only, no PR (notes/ deliverable)
- 2026-11-17T21:46Z [chat-1794951392-2050] Merged all open PRs: #250 notes-2026-11-13, #251 resourced Steam/Sunshine (EVB-29, import conflict resolved), #254 event-driven brain (EVB-36/37/38)
- 2026-11-18T04:19Z [chat-1794971453-0657] chatbot check_status now reports real status from inside the chat container: brain engine over HTTP (llama.cpp /health + /v1/models, iGPU-fallback note), agent-run via anchored pgrep (pid:host), live queue counts + running job title from the mounted agentjob store; start/stop engine fail with a clear in-container message (PR #256)
- 2026-11-18T05:20Z [chat-1794971552-11ac] T2I-3: 20-prompt bench set + 5 input image assets for the t2i bench (bench/prompts.yaml 5/3/4/2/3/3 = 26 imgs/model; bench/imgs/; PR #257)
- 2026-11-18T08:50Z [chat-1794975743-c539] Weekly notes audit applied (audit-weekly-2026-11-16, sched.weekly chron cadence): dedup + in-place updates in notes/agent/{done,asked,system}.md; docs/agent-claude.md, docs/brain-swap.md, docs/agent-run.md + scripts/jarvis-helper-context.md to post-EVB-27 window-controller wording; git rm'd tracked __pycache__ pyc (PR #258)
- 2026-11-18T13:06Z [chat-1794999106-6122] MoE benchmarks page on the dashboard: /benchmarks with Ollama A/B + Qwen 3.8 Flash Next & GLM 5.3 flash FreeToken sweeps (PR #260)
- 2026-11-18T17:21Z [chat-1795017563-20e9] MoE 128K suite harness (5 coding exercises + standard-sweep + 128K-needle runners) and suite plan; CTX Plane project created (PR #262)
- 2026-11-18T18:12Z [chat-1795022578-067d] Voice chat fixed: ffmpeg installed in the jarvis-voice image — every voice turn was 500ing (ensure_wav + 16kHz resample paths) (PR #263)
- 2026-11-20T02:04Z think render-deep-dive: paid GPU-sharing networks verified no-go for a 24/7 brain on one 4090 (Salad=Windows-only, Vast=whole GPU, Golem=dead); GO on BOINC as gated floor; docs/render-network.md updated with verdicts + 2026-11-19 numbers
- 2026-11-20T02:16Z [plan-pr-review-build-plan-1795138624] REV plan pr-review-build-plan.md broken into 13 queued build jobs (plan-pr-review-build-plan-1795138624-1..-13, branch phase-pr-review-queues); kanban epic 51a11ccf
- 2026-11-20T02:33Z [plan-pr-review-build-plan-1795138624-1] Seeded the REV Plane board (plan job 1/13): project REV, epic REV-1 + 42 cards REV-2..REV-43 in Backlog with blocked-by chain, no labels; spec + idempotent seeder committed on phase-pr-review-queues, no PR per spec (job plan-pr-review-build-plan-1795138624-1)
- 2026-11-20T02:57Z [plan-pr-review-build-plan-1795138624-3] REV stamps: internal/reviewstate per-PR record store, stamp rules (ApplyPush/ApplyStamp/PassToken), revival log with LA day split (plan job 3/13, branch phase-pr-review-queues)
- 2026-11-20T03:16Z [plan-pr-review-build-plan-1795138624-4] PR review build Job 3 (queues): review.{sonnet,opus,fable,local} in definitions, reviewroute.Queue, jarvis-review.sh publishes to the queue (fix-band enqueue deleted) — REV-9..12 done, phase-pr-review-queues
- 2026-11-20T03:30Z [plan-pr-review-build-plan-1795138624-5] PR review build: plan job 5/13 — internal/reviewrequest: RequestReview publishes to the review queue, Fable stays held until Release (REV-13/14/15 done)
- 2026-11-20T04:17Z [plan-pr-review-build-plan-1795138624-6] !review / !review-release Discord commands + !fullauto on <reviewer> (nobrakes:full_auto_reviewer) in jarvis-chat; chat container mints GitHub App tokens itself; deployed to the chat container (plan job 6/13, branch phase-pr-review-queues)
- 2026-11-20T04:56Z [plan-pr-review-build-plan-1795138624-7] PR review build: plan job 7/13 — cmd/review-worker, the cloud PR review worker (consume one review queue, prefetch 1, manual ack; PR branch in a throwaway worktree, go test/vet gate in the worktree, claude reviewer no-GPU; review.local refused, poison/held/failed-gate acked, error/panic nacked no-requeue, output trimmed to 4000B); REV-19..22 done, branch phase-pr-review-queues (3c40d53)
- 2026-11-20T05:07Z [plan-pr-review-build-plan-1795138624-8] PR review build: plan job 8/13 — internal/reviewturn: AllowPush/Push (only the token holder pushes, a failed check never invokes push), NotePush (a push updates the stamps and ends the turn: token to the other model, TurnPushed false), AuthorJob (class build, priority 500, title carries the PR number, instructions: read commits since the last stamp, reply on the Plane item, stamp head with no push or push a correction, never merge to main); REV-23..26 done, phase-pr-review-queues
- 2026-11-20T05:29Z [plan-pr-review-build-plan-1795138624-10] REV full auto limits and risk: internal/reviewauto — CanOpen/CanStart (2-PR cap while full auto on), AddSpend/OverCap/MonthKey/SpendBlocked ($10 LA-month cap), Rate/NeedsReview (sensitive floor from config/review.yaml) (plan job 10/13, branch phase-pr-review-queues)
- 2026-11-20T07:00Z [plan-pr-review-build-plan-1795138624-13] PR review queues: four CPU-only review containers (review-sonnet/opus/fable/sweep) + TestComposeReviewNoGPU + the PR review standing note in docs/agent-claude.md (PR #274, open, MERGEABLE)
- 2026-11-20T07:11Z [chat-1795156692-9445] deployed dashboard for PR #273 (service specs + interactive /map): rebuilt + recreated jarvis-dashboard from main's code; /map, /api/map, /api/map/health live at :8080 (52 nodes/122 edges, health 16 up / 3 down) (PR #273)
- 2026-11-20T07:21Z think power-economics: box ~$22/mo as it runs (idle 95, work 76, think nights +119 kWh); think night ~4 kWh/50c, heat 13.5k BTU pays its own electricity in winter; set JARVIS_POWER_RATE (currently 0 -> all power_cost $0)
- 2026-11-20T07:34Z think docs-drift-audit: system-frame.md is the stale core (missing 1/3 of the stack: event-driven layer, 5 host units, 13 CLIs); 4 files need a sync + a specs_test drift guard (notes/ideas/docs-drift-audit.md)
- 2026-11-20T07:48Z think failed-triage: 62 failed jobs = 57 stale/superseded (pre-watchdog era + rebuilt work), 5 requeue candidates (Reel -4 blocks 12 ready jobs, moe-bench-200, voice-call-e2e-1, TST-3 /health, 1 test photo) + 1 GLM sweep-tail bench.run job — note in notes/ideas/failed-triage.md
- 2026-11-20T07:58Z think stack-ideas-5: five value/effort-ranked projects — nightly E2E self-proof, finish Reel (12 jobs behind 1 scanner job), house-brain HA+energy automations, MoE bench→install decision, natural voice; do self-proof first (notes/ideas/stack-ideas-5.md)
- 2026-11-20T08:11Z think voice-latency-map: live path traced + measured — non-streaming LLM (whole-reply wait) and the discarded double TTS on the satellite path are the cuts; warm prefix reuse already 0.29s TTFT; recommend streaming+sentence-TTS, text-only /voice/json for HA, and a 5-line stage-timing log first
- 2026-11-20T08:16Z think reel-gap: Reel is scaffold-only (6 API ops, no playback); top gaps = no library (scanner -4 failed mechanically + NAS share missing), no streaming (-7/-8), no front door (-5/-6); recommend requeue -4 + ask NAS share, then -7→-8→-5→-6 (notes/ideas/reel-gap.md)
- 2026-11-20T08:22Z think backup-audit: agent state (6.4G) + config + bench (46G) are single copies on the system disk with zero backup mechanism; recommend nightly rsync to /mnt/ssd1t + NAS copy once the Jarviss share exists; models just record re-download source
- 2026-11-20T08:30Z [think-dashboard-ops-ideas] think dashboard-ops-ideas: 5 ops improvements (failed-band tri w/reasons+bulk, GPU-headroom verdict, running-now live tile, bench side-by-side+installed marker, kanban task→job/PR link); do failed-band first
- 2026-11-20T08:40Z [think-moe-scout] think moe-scout: Qwen3.6-35B-A3B Q4 on llama.cpp is the only MoE class that can beat the 27B brain on speed+context+quality-gen; bench it first, then resume the CTX 128K suite
- 2026-11-20T08:46Z think digest-design: spec for the 08:00 DM — keep the notes list, add needs-you (PRs/unverified) + failures (id+reason) + health/power lines; trim to 1900 chars, degrade per source, DRY_RUN flag; note: the digest never delivered (11-19 08:00 ENOENT), first real run is today 08:00
- 2026-11-20T08:53Z think ha-automation-ideas: five automations (washer->dryer handoff, night arrival lights, Jarvis-down alarm, GPU-heat/AC coordination, working-light) — key finding: jarvis-ha publisher inactive since 10-27 so the jarvis_* sensors are not in HA; restart+MQTT check unblocks 3 of 5; rec = Jarvis-down alarm
- 2026-11-20T09:00Z [think-refill-20261120] think refill 20261120: appended 8 new backlog entries (queue-sequencing, brain-upgrade-gate, lan-security-audit, jarvis-ha-mqtt-trace, discord-bot-minimum, cpu-load-audit, game-gpu-coexistence, agent-cost-ledger)
- 2026-11-20T09:22Z think queue-sequencing: all 81 ready jobs are 4 deadlocked chains (phantom j0-2 dep, failed C1/Reel-4/t2i-2,3 heads); unblock heads then let encoded order run; Q1 stale (brain already 3.8)
- 2026-11-20T09:29Z think brain-upgrade-gate: gate memo written — bench 35B-A3B on llama.cpp (brain baseline first, free), gate table on coding/speed/needle/tools/VRAM, swap = maintain window + GGUF rename + compose up, rollback ~5 min; 128K→96K is the real trade
- 2026-11-20T09:40Z think lan-security-audit: ufw off + LAN probes show dashboard:8080, Grafana:3000 (admin/admin), voice:8100, Prometheus/exporters all unauthenticated; engines are loopback-only; minimal order = wire dashboard auth + Grafana pw + loopback metrics, then ufw backstop (notes/ideas/lan-security-audit.md)
- 2026-11-20T10:12Z think jarvis-ha-mqtt-trace: no HA MQTT integration (never configured) + RabbitMQ MQTT plugin won't redeliver retained configs to wildcard discovery subscribers (restart publisher after adding integration) + main.go:97 swaps TodayPowerCost kwh/cost — note written with fix options
- 2026-11-20T10:19Z think discord-bot-minimum: v1 = 7 jobs (R1.1/1.2/1.3 + D4/D3.1/D5.2/D8) — reliability + visibility; ~half the 31-job D/R plan is already live in jarvis-chat or stale (notes/ideas/discord-bot-minimum.md)
- 2026-11-20T10:43Z think cpu-load-audit: load 35 was 33 threads leaked by Cursor-agent rg runs on the dead TempleOfTime AFP/FUSE mount; aborted FUSE conn 70, load verified 35→2.3
- 2026-11-20T11:07Z think game-gpu-coexistence: the game path is fully automatic and live (resourced cuts the mid-round, stops the brain, frees VRAM); the real gap is the policy lives only in code comments — recommend docs/game-gpu.md
- 2026-11-20T11:22Z think agent-cost-ledger: week ≈ $5 GPU power + ~$0 API (all-time $57 sonnet, cache=93% of it); top waste = 656-round restart/requeue storm (98% of 7d failed attempts, one job blocked 11.4h), then context thrash; levers: scheduler backoff on infra failures + per-round token accounting
- 2026-11-20T11:28Z [chat-1795173117-d445] deployed PR #276 (agent-run full-auto spin fix + Redis stream bounds): rebuilt jarvis-jobs from origin/main, installed agent-run scripts, agent-run restart armed for end of round
- 2026-11-20T12:56Z [plan-board-before-think-1795178883] plan board-before-think.md filed on Plane as BWT-1 (state Planning, assigned jarvis-bot2) — planning pass will break it into cards (job plan-board-before-think-1795178883)
- 2026-11-20T14:43Z [chat-1795183886-922c] Deployed plane-bridge from origin/main c8f85f3 (PR #277: plan label paging + 409 tolerance) — plan: 409 loop gone; BWT-1 list-call assignee key is 'assignees' (value [e93898be-68c5-4fc1-be37-b04dfca95448]); new placement-phase 409 loop found on TST (model:qwen3.8-27b) — needs 409 tolerance in placement.Sync too
- 2026-11-20T22:29Z [chat-1795212916-6bb7] LG OLED TV (OLED48B5PUA, webOS 25) privacy-audit + RE plan: Phase 0 recon (mDNS identity, 8 open TCP ports incl. UPnP/Cast) + 5-phase playbook (passive DNS/pcap, in-OS audit, dev-mode probe, jailbreak/static firmware RE, hardening) (PR #278)
- 2026-11-21T00:50Z [chat-1795218230-bcdc] plan-to-task deadlock fixed: dep-block sweep parks ready jobs behind failed/skipped/missing deps with named blocker + auto-unblock on requeue; live: 81/83 'ready' jobs were dead, queue now honest, Reel 12-job chain unblocked (PR #280)
- 2026-11-21T01:12Z [chat-1795218343-3796] MoE 128K suite unblocked: GPU phase requeued on sonnet (igpu 3B can't take round prompt), harness smoke-verified live + 86/86 reference checks, ft pre-flight recorded (PR #281)
- 2026-11-21T02:42Z [chat-1795222041-da98] context-window guard: per-turn prompt measurement, 65/75/85% tiers, output cap 32768, stack-status line (PR #282)
- 2026-11-21T09:06Z [chat-1795228874-940b] MoE 128K suite unblocked + scheduled: 12 slim iGPU point jobs chained in ladder order + local summary job (PR #281); iGPU rounds run without CLAUDE.md to fit the 3B's 32K window
- 2026-11-21T12:24Z [chat-1795252425-7e90] grafana dashboards: login wall was the 'broken' — enabled anonymous read-only Viewer access (PR #284, deployed + verified live unauthenticated)
- 2026-11-21T12:36Z [chat-1795252621-71aa] RabbitMQ → Kafka migration investigated + planned: per-priority topics, dead-topic janitor, RPC topics, shadow dual-write + per-family cutover with watermark rollback, jarvis-kq queue-tools spec; build chain queued (kafka-shadow-0/-1, kafka-tools-1, kafka-cutover, kafka-mqtt) (PR #285)
- 2026-11-21T12:53Z [chat-1795264274-41cb] Modal bigger-brain investigation + plan: docs/modal-smarter-ai.md — free $30/mo ≈ 12 h A100-80GB, modal driver reuses agent-local, pros/cons + unscheduled P0-P4 plan (PR #286)
- 2026-11-21T14:44Z [plan-jarvis-build-plan-open-s-1793478730-4] Reel -4: library scanner via queue + test library (PR #287)
- 2026-11-21T15:09Z Planned the JS race-car sim: PR #288 (docs/sim-racetrack.md), Plane project RAC (RAC-1 epic, RAC-2..6), 5 chained background jobs sim-rac-* (no sim code yet)
- 2026-11-21T16:34Z [plan-jarvis-build-plan-open-s-1793478730-5] Reel -5: TMDB metadata + artwork cache — internal/tmdb client (disk cache, 429 backoff), item_meta in scans, metadata+artwork in API, key env-only (PR #289, stacked on #287)
- 2026-11-21T23:12Z [moe128k-ctx-items] MoE 128K CTX tracking items: created all 12 in Plane (came out CTX-5..16, not CTX-2..13, because 4 CTX items pre-existed); fixed + reinstalled create-ctx-items.py (workspace-scoped routes + sequence_id field) and wrote the true mapping to ctx-refs.txt
- 2026-11-22T02:31Z [chat-1795295969-b9e4] [chat-1795295969-b9e4] Diagnosed log-stream UI 500 (job chat-1793834731-6904): root cause = the worker's brain engine (llama.cpp :11434) runs a text-only model with no mmproj, so the failed run's attempt to Read/view an image 500ed with 'image input is not supported'; the log-stream endpoint itself is healthy (200). No code changed (diagnosis only).
- 2026-11-22T08:39Z [kafka-shadow-0] Kafka shadow phase 0: KRaft broker (two-listener) + jarvis-kq CLI + in-repo exporter, kafka_brokers up in Prometheus, verified live (PR #290)
- 2026-11-22T10:50Z [kafka-shadow-1] Kafka shadow phase 1: kshadow dual-write mirror (kq.mirror tap) + kq.watermark + jarvis-kq parity + dashboard tile; fixed kafka-go offset write-back and mgmt vhost path bugs; 48h gate in progress (PR #291)
- 2026-11-22T13:31Z [kafka-tools-1] kafka tools: jarvis-kq modify commands (pop/seek/replay/requeue/edit/dead*/pause/resume/throttle/rebalance) + rollback to the kshadow mirror boundary, dashboard Kafka tiles (queues/history/dead with requeue+drops round-tripped), kafka_exporter in Prometheus (PR #292)
- 2026-11-23T00:36Z [kafka-cutover] Kafka migration phase 2: kshadow dry-run consumer per family + 7-day parity gate deployed and running from 2026-11-23T00:06Z (PR #293) — 3 live bugs fixed incl. kafka-go SetOffset quirk
- 2026-11-23T01:03Z [sim-rac-track-car] RAC-2: race track + arrow-key car live at http://111.1.2.27:8200/ (PR #294) — plain JS, 2 colors, wall collision; headless full-lap harness passes; browser drive left for a human
- 2026-11-23T02:11Z [sim-rac-camera] RAC-3: fake camera B/W pixel grid + live CAM panel for the sim-racetrack (JS sim 2/5) (PR #295, stacked on RAC-2 #294)
- 2026-11-23T02:45Z [chat-1795399839-02c8] RAC-3 fix: fake camera rebuilt as a top-down view of the whole circuit (framed on Track.bounds(), car = black dot) — PR #297 (stacked on #295/#294)
- 2026-11-23T03:14Z [sim-rac-gates] RAC-4: headless logic-gate circuit engine sim/racetrack/gates.js (NOT/AND/OR/NAND/NOR/XOR/XNOR over cam.r<row>.c<col> + consts; pure step()/values(); 20 node --test tests) + spec (PR #298)
- 2026-11-23T05:02Z [sim-rac-editor] RAC-5: circuit editor UI + AUTO mode on the sim page — pure circuit model (circuit.js, cycle-safe, JSON save/load), DOM editor panel (pixel inputs, gate wiring, live signals, MANUAL/AUTO via pre-frame hook, RESET), acceptance circuit verified headless (PR #299)
- 2026-11-23T12:10Z think refill 20261121: appended 10 new backlog entries
- 2026-11-23T12:17Z think refill 20261122: appended 10 new backlog entries
- 2026-11-23T12:33Z think refill 20261123: appended 8 new backlog entries
- 2026-11-23T13:29Z think kafka-migration-review: mirror 27h green (zero mismatch), but phase-2 dry-run gate unmeasurable — no production job.*/agent.* lifecycle events exist (agent.* has no emitter; task-runner/capworker emits vanish); NO-GO for cutover until gate fixed + replay/rollback/failure drills run (notes/ideas/kafka-migration-review.md)
- 2026-11-23T13:38Z think parked-triage: 87 parked = 5 dead chains + 2 live asks — 79 skip, 7 wake (moe128k + game-startup), 1 (RENDER) for Nathan; notes/ideas/parked-triage.md
- 2026-11-23T13:47Z think brain-vision-gap: brain's mmproj already on disk + build supports --mmproj — recommend loading it (deploy in swap window, verify Anthropic-format image request first) plus a PreToolUse guard; iGPU/cloud options rejected (notes/ideas/brain-vision-gap.md)
- 2026-11-23T13:53Z think reel-v1-scope: watchable v1 = -6 (finish uncommitted web UI, rebase on main) + -7 (direct play + resume) only; -8/-9 parallel second wave, -10 after, apps/Tailscale/-16 defer; flags: -6 tree 34 commits behind main, admin screen unverified, NAS Jarviss share still missing
- 2026-11-23T13:58Z think reel-vs-jellyfin: split is per-client in queue order (web -6/-7, transcode -8, users -9, native -12/-14); keep both running, retire call at Gate 2/Gate 4; NAS Jarviss share is the real blocker
- 2026-11-23T14:13Z think swap-window-review: photo bracket ~50s/window at 1.04 jobs/window (worth it, MinWindow already batches); real waste = EVB-29 game watchdog — 97% of 661 'game' sessions <10s phantoms, 11-19 flap = 65 brain stops + 127 DMs while a stale-running round blocked the guard 11h; fix: debounce detection + stale-running sweeper
- 2026-11-23T14:22Z think igpu-offload-ideas: offload reading not reasoning — 5 candidate tasks (triage fan-out, audit digest, status questions, diff summaries, notes drafting) + keystone: llm.small igpu placement on the always-on :11435
- 2026-11-23T14:29Z think idle-container-audit: idle burn is ~270 MiB total across all 17 suspects (1.3% of stack, 0 VRAM); evb37-demo is the only true leftover (retire) — real costs are stale worker images + no resource data in the round prompt
- 2026-11-23T14:38Z think queue-hygiene-rules: 148/150 failed+parked jobs are dead (85 chain-dead behind failed/missing heads); recommend jarvis-jobs prune + daily timer, trigger metric = dead count > 15 (notes/ideas/queue-hygiene-rules.md)
- 2026-11-23T14:44Z think watchdog-coverage-audit: watchdog covers 6 targets; spec health probes are pull-only via the map; unwatched stalls = resourced/switchboard, hung rounds, wedged brain, disk full, watchdog itself — note with 4 minimal probe additions in notes/ideas/watchdog-coverage-audit.md
- 2026-11-23T14:55Z [think-rac-series-scope] think rac-series-scope: memo notes/ideas/rac-series-scope.md — merge the 5-PR stack now; RAC-6 pivot = oriented car marker + pursuit circuit (2-round time box), fall back to partial-lap demo + limit README if heading quantization fails; skip memory-engine option
- 2026-11-23T15:05Z think modal-brain-policy: recommend scoped GO on the P1 Modal spike — route only long planning rounds + the reframed 128K MoE bench (35B/80B-A3B VRAM-resident); reviewer stays sonnet; cap $30. Key finding: agent.env ANTHROPIC_API_KEY is dead (401) while the secret-store claude-api-key is alive — fix it regardless; the CTX ladder's two target models (~100-110 GB) don't fit A100-80GB so the ladder itself can't move, only the question behind it
- 2026-11-23T15:16Z think memory-graph-check: repo-doc frozen since 2026-11-12 (reindex container can't see the repo, host timer disabled) — 10-question test 0 clean/5 partial/5 miss; recommend ro repo mount + rendered job JSON (notes/ideas/memory-graph-check.md)
- 2026-11-23T15:30Z think kafka-gate-readout: gate 15.2h/168h, mirror clean (0 mismatch/0 drops/0 consumer errors), gate red on the 12 known stale entries; structural blocker: no-worker cap.echotest probes can't age out so gate can't go green as specified; NO-GO for events cutover today (fix metric+clock restart, or canary override)
- 2026-11-23T15:37Z think round-context-budget: 44-session guard log → 26.2K median round start (agent CLAUDE.md = 6.2K, biggest controllable), median peak 73K, one hard hit at 86%; recommend rotate-long-rounds-at-trim (message edits) + split CLAUDE.md to ~3K
- 2026-11-23T15:53Z think switchboard-audit: wake loop healthy (6ms wakes, 1 good timeout in 9d) but 2 waiting jobs orphaned past deadline (no listener = no auto-wake), 3 stale listeners, 628k-line log flood from unclaimed-message churn — options in notes/ideas/switchboard-audit.md
- 2026-11-23T16:01Z [think-notes-workflow-review] think notes-workflow-review: notes git-persist is the incident source (tree+graph are already the truth); recommend notes out of build-repo git + dumb off-box backup (A: append-only ff-only branch as in-git fallback)
- 2026-11-23T16:09Z think nightly-schedule-review: nightly schedule is mostly phantom (NoBrakes gate never fired, j1-7 pg_dump chain dead, 0 nightly-tagged jobs/tasks); real gap = no backup of ~/.local/share/jarvis — recommend sched.daily backup job
- 2026-11-23T16:19Z think plane-reliability: flakiness is self-inflicted — per-key 429 herd (fixed 30s no-jitter backoff, 2-min CLI ctx < 5-min client budget) + a permanent 409 label loop (soft-deleted rows block model:/plan:qwen3.8-27b names) taxing the shared key; min fix = 409 tolerance in placement.Sync + jitter + CLI ctx bump (notes/ideas/plane-reliability.md)
- 2026-11-23T16:36Z think review-flow-review: flow reviewed 1 PR ever (#254 local approve 15m); #290-299 never entered it — dead agent.env Anthropic key (secret-store key live, 2-line fix) + REV queue build never brought up; recommend keep+fix+consolidate, re-measure after 5 real reviews
- 2026-11-23T16:44Z think ha-mqtt-prep: phase 4 pre-flight — only the mosquitto+HA half is safe now (HA integration was never added; mosquitto also kills the retained/wildcard gap); rabbitmq retirement is sequenced ahead of an un-done phase 3 (no KQUEUE switch, gate red, cutover parked) and must wait — rec: split kafka-mqtt into kafka-mqtt-1 + post-cutover kafka-retire with queue-sensor/remote-worker/prometheus gaps flagged
- 2026-11-23T17:00Z think moe-128k-readout: 12-point ladder is 0/12 — 6 qwen points falsely 'done' (3B rounds never executed the script), 3 executed runs died at preflight 'brain :11434 not up'; gate still needs the step-0 brain baseline (86-check battery on :11434, never run) + a working driver before the 27B swap decision
- 2026-11-23T17:14Z think dep-blocked-triage: 85 = 5 frozen chains; 0 auto-unblock misses — 4 roots are bogus infra failures + 1 phantom (j0-2, done-but-erased); recommend skip/archive 79, requeue only the 6 MoE jobs (after readout fixes)
- 2026-11-23T17:21Z think nobrakes-night-prep: NoBrakes execution layer is production-ready (full_auto already carries the think loop nightly); the unattended-night gate is the net — stuck-round detection + backup first, game debounce if he plays at night; supervised-night checklist written (2026-11-23)
- 2026-11-23T17:46Z think loop-reliability: 2-week idle audit — loop ran ~18% of the time; 3 events (33h phantom chat-queue, 23h Nov 11, 11.3h game-flap livelock) ≈ 28% of idle; think queue killed empty-queue idle after Nov 20; cheapest fix = set game-hold at stream start / debounce resourced preemption
- 2026-11-23T17:56Z think skipped-triage: 89 = 84 archive (verified closed/superseded/pruned), 1 requeue (discord avatar — asked twice, first attempt failed), 3 confirm with Nathan (settings page, weekly report, RGB-off-at-boot); notes/ideas/skipped-triage.md
- 2026-11-23T18:03Z [think-model-swap-knowledge-gap] think model-swap-knowledge-gap: memory survives GGUF/driver swaps (it's on disk); the real gaps are 6 failure-mode one-liners missing from guaranteed context (agent-claude.md/specs) + unversioned memory dir — recommend one small PR promoting them + prune 3 stale memories (note: notes/ideas/model-swap-knowledge-gap.md)
- 2026-11-23T18:10Z think voice-in-production: 1 test session in 4d (9 turns Nov 18, 0 satellite turns since); voice schedule_job broken in prod (jarvis-jobs CLI never baked into image); voice service 268 commits behind main; Piper verify still blocked on Nathan's unanswered 3-choice ask — re-ask now (notes/ideas/voice-in-production.md)
- 2026-11-24T00:13Z [think-refill-20261124] think refill 20261124: appended 9 new backlog entries (vram-headroom-readout, dory-helper-readout, kafka-cutover-day, monitoring-in-production, reel-first-viewer, spec-compliance-audit, backup-plan-status, watchdog-in-production, board-hygiene-readout) (entries 49-57)
- 2026-11-24T00:44Z [think-vram-headroom-readout] think vram-headroom-readout: measured 4090 headroom = 4.5 GB idle / 1.7 GB at conversation peak (6 GB claim stale); game-yield policy validated; 35B-A3B gate ctx math infeasible (3.7 GB measured overhead), LFM2.5-24B-A2B now the only fitting upgrade
- 2026-11-24T00:55Z think dory-helper-readout: re-read the Dory bench (PR #217 / 6bc1f91) — 3B helper stays on both lanes (iGPU 3.56 < 4 gate, CPU 1.16 vs 22.9); found the doc's ceiling math inconsistent (208→192 passes, '3.7 t/s/97%' not derivable from 27 GB/s ÷ ~9.9 GB; loop-1 est. ~13 t/s is optimistic, real ~7–8) and PR #30306 still open/active — decision stands, note in notes/ideas/dory-helper-readout.md
- 2026-11-24T01:12Z [plan-odo-spec-1795481457] Filed uploaded plan odo-spec.md on the board: project ODO, planning card ODO-1 in Planning, assigned to jarvis-bot2 (Qwen) (no PR)
- 2026-11-24T03:01Z [plane-plan_epic-e606f6ee-c4f3-4872-8673-b6a7f45cb64f] planned + delivered the ODO epic to Plane: 24 S/M tasks in Ready with blocked-by chain and model:qwen3.8-27b label, plan page linked on epic ODO-1, epic moved to Done; worker already picked up ODO-2 (board job, no PR)
- 2026-11-24T04:46Z [chat-1795487152-02ca] MoE 128K glm 400MB point decomposed into launcher/checker/sonnet jobs (PR #300) — iGPU launcher detaches the point (3h cap), checker follows with one verdict, parked sonnet fallback fired by the point's own exit trap
- 2026-11-24T11:32Z [moe128k-glm-400-check] moe-128k /api/tags→/health probe fix — root cause of every iGPU point/launcher failure; live-patched + PR #300 commit 4920ebd
- 2026-11-24T19:13Z [chat-1795515224-5027] Runner Anthropic key: agent.env updated from claude-api-key secret, deferred agent-run-restart armed, sonnet verify job queued (spec doc PR #301)
- 2026-11-25T10:24Z think kafka-cutover-day: cutover-day memo written (notes/ideas/kafka-cutover-day.md) — day-3 gate red on cap(9)/jobs(27) structural causes, phase-3 KQUEUE switch unbuilt; path = fix metric + restart clock + build switch in parallel, cutover day = first full-window parity exit 0
- 2026-11-25T10:35Z think monitoring-in-production: 10 Prometheus targets all up/180d, but worker+rabbitmq+kafka have no panels; brain queue depth not a metric at all; zero alerting; flagged a 19.4k unlabeled RabbitMQ backlog
- 2026-11-25T10:42Z think reel-first-viewer: chain stuck on failed -6 whose React work is uncommitted-but-green in tree (crashed on image Read); reeld never deployed, no TMDB key; recommended 2-PR day-one rescue + LAN acceptance gate for -6..-16 (notes/ideas/reel-first-viewer.md)
- 2026-11-25T10:52Z think spec-compliance-audit: 15/15 service PRs updated specs (no missed spec, no stale statements in sample); real gaps = reel has no spec (out of compose + own module, blind to all 3 existence tests) and parent module has no CI — recommend specs/reel.md + Dockerfile-coverage test + spec<->compose port check in one small PR (notes/ideas/spec-compliance-audit.md)
- 2026-11-25T10:59Z [think-backup-plan-status] think backup-plan-status: only backup ever planned was j1-7's pg_dump — for a Postgres never installed (chain parked 32d on phantom j0-2, ruled dead by dep-blocked-triage); agent state 8.4G still single-copy with zero mechanisms; recommend nightly rsync to /mnt/ssd1t + skip the 59-job chain, NAS second dest when Jarviss share exists
- 2026-11-25T11:07Z think watchdog-in-production: 20-day log review — core loop solid (130 windows, 0 false restarts), ~50% of 64 DMs were logwatch noise (2 pure false positives, 25× engine_ct spam, 6 'expected'), watchdog process died twice (self-healed); audit's probe additions NOT landed — note in notes/ideas/watchdog-in-production.md
- 2026-11-25T11:33Z [think-refill-20261125] think refill 20261125: appended 9 new backlog entries (secrets-inventory, ask-vs-queue-gap, alerting-design, disk-budget, bench-coverage-gap, photo-pipeline-readout, fresh-session-brief, queue-order-policy, capability-worker-audit)
- 2026-11-25T11:47Z think secrets-inventory: 6 secrets inventoried — none stale in the store (5 plane-* keys dormant but probe-valid; claude-api-key fresh, synced 11-24); the broken credential is the shared PLANE_API_KEY in agent.env (401/429 since 11-25)
- 2026-11-25T11:58Z think ask-vs-queue-gap: 5 'add a health endpoint' jobs (11-22) claimed queued but missing from disk — ask lost; 70/87 parked jobs tied to dead asks (j0-2 chain 59, t2i 5, work-board 4, RENDER, game); live-ask unstickers worth queuing: moe128k glm-400 head, reel -6 commit+PR, ODO-2 repo scaffold, chat-enqueue persistence bug
- 2026-11-25T12:03Z think alerting-design: min DM set = brain-dark, round-death-storm, stalled-queue, window-stuck>30m, Plane-429-rate, disk>90% + watchdog freshness; dashboard gets all trends; deliver via jarvis-discord notify with per-condition dedupe; fix the 409 loop before the Plane alert (notes/ideas/alerting-design.md)
- 2026-11-25T12:13Z think disk-budget: 646G/915G measured — 188G staged flash models + 58G disabled Ollama + 53G dangling docker images dominate; ~85G safe prune identified, ~283G needs Nathan's call (notes/ideas/disk-budget.md)
- 2026-11-25T12:20Z think bench-coverage-gap: catalogued 5 harness classes + always-on accounting; 4 recurring questions unmeasured (voice e2e latency, round token/cost, search quality, swap-window duration) — cheapest fixes = aggregate existing data first (window histogram + per-round /metrics diff), then voice stage timestamps + search golden set (notes/ideas/bench-coverage-gap.md)
- 2026-11-25T12:39Z think photo-pipeline-readout: photo pipeline is currently dead — resourced tick aborts on cap queues lost in the Nov 23 broker recreation (7,300 held ticks since Nov 13); readout written with fix options (47 images total, bench never run)
- 2026-11-25T12:49Z think fresh-session-brief: first five minutes spend on prior-round state, not layout; guaranteed context is installed text that drifts (stage3-local.txt says 64K, repo says 128K) — recommend docs/orientation.md injected at round time + bootstrap re-run (notes/ideas/fresh-session-brief.md)
- 2026-11-25T12:58Z [think-queue-order-policy] think queue-order-policy: sort (band→priority→age) verified sound against live queue; real gap is flat 20-min photo-window brain-wait that ignores band (fix jobs can wait up to 2h behind a batch) — recommend band-weighted DecideWindow + doc fix for the removed review jump
- 2026-11-25T13:15Z think capability-worker-audit: 5 of 6 cap queues lost in the 11-22 rabbitmq wipe (workers spin 404, declare-once SDK bug — restart fixes, SDK re-declare is the real fix); cpu placements of llm.small/image.describe never leasable since 11-12 (residual-VRAM floor on a cpu device → ledger denial); bench.run catalog igpu placement has no worker
- 2026-11-26T02:04Z [chat-1795648507-dcb9] ELR epic queued for work: 43 card jobs added (37 local / 6 sonnet) + 3 pre-existing, priority ladder = card order; next = ELR-6 M1.1a skeleton; needs-split cards 38-77 stay in Backlog
- 2026-11-26T02:45Z [elr-m1-1a-skeleton] ELR-6 M1.1a skeleton: runtime/ + cmd/loopd + cmd/loopctl + specs/loopd.md on epics/ELR-1 (0d209a8)
- 2026-11-26T03:04Z [elr-m1-1b-docker] ELR-7 M1.1b: loopd Docker image (go+git+gh) + compose service behind profile 'loop', spec kind:container/optional (epics/ELR-1 @ 9be6311, no PR)
- 2026-11-26T03:51Z [elr-m1-2a-store-fields] M1.2a agent job store fields (Spec: parent_id/root_id/capability/want_model/workspace/acceptance; State: wait_reason/tokens/warm_slot/snapshot; SnapshotRef + Wait* constants) with round-trip + old-job tests (epics/ELR-1, bd41820)
- 2026-11-26T04:28Z [elr-m1-2b-messages-log] ELR-9 M1.2b: append-only messages.jsonl (Store.AppendMessages/Messages/MessagesPath) on epics/ELR-1 (commit f2337b3)
- 2026-11-26T04:49Z [elr-m1-2c-ops-files] ELR-10 M1.2c: LoopOp + LoopApproval job-store files (ops/, approvals/, .log) with tests (epics/ELR-1 b9264b9)
- 2026-11-26T06:03Z [elr-m1-2d-checkpoint-tests] ELR-11 M1.2d: Checkpoint API stub + 5 skipped crash-recovery tests, tests first (commit 5fa69f0 on epics/ELR-1; card m1-2e implements Checkpoint/RecoverLoop)
- 2026-11-26T06:20Z [elr-m1-2e-checkpoint-impl] ELR-12 M1.2e: Store.Checkpoint + Store.RecoverLoop implemented, 5 m1-2d crash tests enabled and green (epics/ELR-1 f743c71)
- 2026-11-26T06:45Z [elr-m1-3a-loop-events-queue] ELR-13 M1.3a shipped: loop.events durable DLX queue + LoopEvent type (internal/queue/loopevents.go, definitions.json) on epics/ELR-1, commit 0b823a0 — acceptance green, live broker round-trip verified
- 2026-11-26T07:05Z [elr-m1-3b-loop-events-consume] ELR-14 M1.3b: ConsumeLoopEvents + EventApplied/MarkEventApplied (events.jsonl); ack only after effect saved (epics/ELR-1 ae608e4)
- 2026-11-26T07:40Z [elr-m1-4-lifecycle] ELR-16 M1.4: runtime/lifecycle — Transition, the pure 7-rule state-transition function (In/Out, no I/O; idempotent on redelivery) + 25-row table test (epics/ELR-1 @ 78677ee, no PR)
- 2026-11-26T07:57Z ELR-17 M2.1a: runtime/engine Engine interface + its types (Message/ToolCall/ToolSpec/ChatRequest/Chunk/Stream/SlotState/ModelInfo.Fingerprint/SnapshotMeta/Caps/Engine) on epics/ELR-1 (8dcd265); acceptance go test ./runtime/engine/ -run TestFingerprint green
- 2026-11-26T08:11Z [elr-m2-1b-llamacpp-slots] ELR-18 M2.1b llama.cpp client: health/info/slots/save/restore/erase on epics/ELR-1 b4c7b2e (no PR, epic branch per card)
- 2026-11-26T08:47Z [elr-m2-1c-llamacpp-chat] ELR-19 M2.1c llama.cpp streaming chat with tool calls on epics/ELR-1 (bc7cd1d); *Client satisfies engine.Engine; board Done + Discord verified after CLI timeouts
- 2026-11-26T09:00Z [elr-m2-2-fake-engine] ELR-20 M2.2 fake engine for tests: runtime/engine/fake (scripted replies, simulated clock, Use timeline, slot save/restore/erase) on epics/ELR-1 @ 142437b
- 2026-11-26T09:26Z [elr-m2-3a-slot-manager-tests] ELR-21 M2.3a: runtime/slot API stub + ten tests-first tests (t.Skip until M2.3b) on epics/ELR-1 (f128473); acceptance green
- 2026-11-26T10:02Z [elr-m2-3b-slot-manager-impl] M2.3b slot manager: runtime/slot Acquire/Release/Forget/Warm implemented on epics/ELR-1 (1e83cb4), 10/10 tests pass (ELR-22)
- 2026-11-26T10:24Z ELR-23 M2.4 runtime config file (runtime/config: Default/Load/Validate/YAML, snapshot_min_tokens=900 per measurements.md) + loopctl config show (epics/ELR-1 d224ac0)
- 2026-11-26T11:31Z [elr-m3-1a-ops-runner] ELR-24 (M3.1a): runtime/ops async tool runner — Start/Cancel/Running, class timeouts (Long = no deadline), panic recovered as failed; 7 tests green under -race (epics/ELR-1 d47b77c)
- 2026-11-26T12:09Z [elr-m3-2a-perm-guard] ELR-25 M3.2a: runtime/perm Guard port (symlink-resolving CheckPath) on epics/ELR-1 28d818f
- 2026-11-26T12:41Z [elr-m3-2b-file-tools] ELR-26 M3.2b core file tools (read_file, write_file, edit_file, list, search) on epics/ELR-1 @039a25e — 10 tests, acceptance green
- 2026-11-26T13:04Z [elr-m3-2c-shell-fetch-tools] ELR-27 M3.2c: shell + web_fetch core tools in runtime/tools (epics/ELR-1 @84cfe16, -race green)
- 2026-11-26T13:24Z [elr-m3-3-output-spill] ELR-28 M3.3 output spill: runtime/tools/spill.go + search_output on epics/ELR-1 (commit 36b6230, no PR — epic-branch card) (job elr-m3-3-output-spill)
- 2026-11-26T14:04Z [elr-m3-4a-gate-test] ELR-29 M3.4a: loop API stub (runtime/loop) + skipped Gate A test — B gets the slot while A waits on a slow tool (commit cb8bf81 on epics/ELR-1)
- 2026-11-26T14:31Z [elr-m3-4b-tick] ELR-30 M3.4b: Loop.tick + prompt in runtime/loop (checkpoint, slot release, tool start, stable 2-msg prefix), 5 tests, commit 217d3b3 on epics/ELR-1
- 2026-11-26T15:10Z [elr-m3-4c-loop-events] ELR-31 M3.4c the loop: Submit/HandleOpDone/Step/IdleWhileReady — Gate A passes, slow tool releases its slot (4941d70 on epics/ELR-1)
- 2026-11-26T15:46Z [elr-m3-1b-readopt] M3.1b Loop.Recover after a loopd restart — adopt live ops by PID, lose the dead, restart pending, resubmit ready (ELR-32, epics/ELR-1 @ 907675a)
- 2026-11-26T17:04Z [elr-m3-6a-loopctl-run] loopctl run: run jobs through the loop by hand against the engine (ELR-34, M3.6a) — epics/ELR-1 27dfa02, no PR per card
- 2026-11-26T17:34Z [elr-m3-7a-block-edit] ELR-36 M3.7a block edits: runtime/tools/blockedit.go (ParseBlockEdits/ApplyBlockEdit/apply_edits) on epics/ELR-1 (000d458)
- 2026-11-26T18:50Z after_edit automatic checks after file edits (ELR-37, epics/ELR-1, commit cb264a2)
- 2026-11-26T20:06Z [chat-1795720923-70c6] Voice WS now streams: LLM sentence streaming + per-sentence edge-tts frames (TTFA 2.3s of 4.7s live), X-Audio:0 skips satellite TTS, /voice/chat binary-frame playback fixed (PR #303)
- 2026-11-26T20:23Z [elr-m1-2f-schema-version] ELR-86 M1.2f loop-file schema version: State.LoopSchema + ErrNewerSchema guards in Checkpoint/RecoverLoop, 4 tests (epics/ELR-1 81e980a)
- 2026-11-26T20:37Z [elr-m1-5-daemon-lock] ELR-87 M1.5 runtime lock: runtime/lock (flock on <job store>/loop.lock, ErrHeld, Holder) + loopd exits 3 when held; commit da112a8 on epics/ELR-1
- 2026-11-26T21:22Z [ELR-88] ELR-88 M3.4d: loop guards — empty replies / engine errors / bad-args answered once or twice, then the job fails; repeats warned at 3, failed at 5 (epics/ELR-1 9b90866)
- 2026-11-26T22:28Z [elr-m3-4e-acceptance-gate] M3.4e acceptance gate: a job is done only when its acceptance commands pass — no-tool-call reply on an acceptance job checkpoints waiting + one internal shell op accept-<n> (commands from the job, joined '&&'); pass → done with the model's last text, fail → back to the model (note with exit code + spilled output) or failed after max_acceptance_fails (5); 5 tests with real shell/write_file, -race green (ELR-89, epics/ELR-1 @ 57b51d5)
- 2026-11-26T23:18Z [elr-m3-8-redact] ELR-91: runtime/redact + loop/loopctl wiring, tool-output secrets scrubbed before store/spill/UI (epics/ELR-1 7b1cf3d)
- 2026-11-26T23:25Z think refill 20261126: appended 9 new backlog entries
- 2026-11-26T23:35Z think token-ledger-readout: 19d of real numbers (brain 1.29B tokens, 96% cache, cache week +118%); ledger is write-only — 0 Grafana panels read jarvis_tokens_total (cumulative panel reads the resetting counter) and per-job token fields are still dead; recommend repointing the panel + landing per-round accounting (cost-note lever 2)
- 2026-11-26T23:43Z think jellyfin-usage-readout: Jellyfin has 0 human playback since its own Nov 6 verify (51 MB placeholder library, no NAS share yet); env admin creds are stale (401) — fix creds, push NAS share (notes/ideas/jellyfin-usage-readout.md)
- 2026-11-27T00:08Z think restart-history-audit: every 11-12→11-26 restart was a deploy or by-design self-restart (0 OOM, 0 watchdog re-arms); the real fault is resourced's swap-window controller holding every tick since the 11-22 rabbitmq wipe — photo windows can't open (note: notes/ideas/restart-history-audit.md)
- 2026-11-27T00:57Z [think-board-job-sync-gap] think board-job-sync-gap: 101 board-ref jobs joined vs Plane — 8 truly stale items (6 skipped moves during the plane-bridge 429 storm, 2 unblocked failures); storm root-caused to placement 409 retry on TST; note with 5 options + recommendation at notes/ideas/board-job-sync-gap.md
- 2026-11-27T01:13Z think capability-usage-readout: 2 weeks of cap traffic is ~94% harness/EVB traffic (61 deliveries); real use = 23 photos by 11-12 then nothing; bench.run 0 runs, cpu placements 0 since day one; 5 cap queues still undeclared after the 11-22 wipe and the window controller has 404'd 11,695 ticks since — fix queue durability before the ~11-30 Kafka cutover, and make the round-prompt catalog print live state instead of depth=0
- 2026-11-27T01:24Z think helper-context-drift: brief 7d stale; 4/5 live probe questions drifted (invented kshadow purpose, 9092->'rabbitmq'); head -30 truncation blinds helper to voice/worker/token-ledger; rec = refresh brief + fix truncation + answer log
- 2026-11-27T01:33Z think memory-index-hygiene: 29 memory entries audited — 4 stale (1 harmful: evb-done-line contradicts notes-only-PR rule), 4 subsumed by CLAUDE.md, 2 pairs duplicated; 6 prune/refresh rules (state-vs-provenance, TTL, screen-before-save, one-home, 4KB split, monthly cadence) in notes/ideas/memory-index-hygiene.md
- 2026-11-27T01:42Z think discord-live-readout: 63% of owner traffic is one resubmitted message (health-endpoint x310); real interface is plain chat + mode toggles; recommend receipts+dedupe first, then down-alert + log persistence
- 2026-11-27T01:49Z think ha-appliance-scout: 8 SmartHQ appliances live via MCP (washer, dryer, 6 splits); laundry handoff is the only end-to-end appliance action (2 live validations: start-button availability, IDLE-vs-OFF trigger); AC setpoint/mode unreachable (no climate entities, raw services only); no schedule tooling
- 2026-11-27T01:58Z think refill 20261127: appended 10 new backlog entries
- 2026-11-27T02:21Z [think-scheduler-readout] think scheduler-readout: raw RabbitMQ scheduler is a zombie — worker dispatched nothing since 11-20 (plan_epic), went zombie on the 11-22 broker restart (no reconnect, 1 msg stuck in background), 4 worker queues have no producers; only live bits are plane-bridge plan_epic + weekly sched-audit trigger feeding the agent-job loop; rec = fix worker reconnect + stop firing the 3 unconsumed cadence queues, keep sched-audit, decide plan_epic migration separately
- 2026-11-27T02:33Z think brain-toolcall-reliability: 0 protocol-malformed in 30.5k brain tool calls; 2.9% exec failures climbing 3.3→9.5% by context fill; proposed 5-check tool-call gate + --log-disable fix (notes/ideas/brain-toolcall-reliability.md)
- 2026-11-27T02:50Z [think-discord-notify-reliability] think discord-notify-reliability: DM sample (2000 msgs) — 80% of bot msgs were 11-19/20 re-dispatch dupes, clean since NoBrakes; gaps are sender-side (silent CLI, || true, Plane-gated --item, no-timeout asks); rec: receipt line + no-swallow + send log, one small PR
- 2026-11-27T03:05Z think system-map-accuracy: map in sync with main (54 nodes; embedded spec set == tree); kshadow tile falsely down (probe 127.0.0.1:15672 runs inside the dashboard container; 401 even with rabbitmq hostname), review-queues says status:active but its 4 containers were never brought up, sim-racetrack hidden by unmerged elr-31 spec; rec = 2 spec fields (kshadow health tcp://rabbitmq:15672, review-queues disabled) + 1 dashboard rebuild (notes/ideas/system-map-accuracy.md)
- 2026-11-27T03:17Z [think-helper-usage-readout] think helper-usage-readout: helper is right ~1/3 of Q&A and invents on misses (3/9 wrong-confident); voice/chat fallback is its real job — retarget role, add call log + prometheus scrape
- 2026-11-27T03:39Z think engine-slot-usage: slot 2 is real (idle chat + round-edge leaks, 73 two-request samples/30d) but nearly free — b11815 unified KV pool is n_ctx total, so single-slot would free ~0; keep --parallel 2, delete stale loopctl saves, alert on concurrency
- 2026-11-27T03:47Z think memory-service-readout: read the memory service back — 93% of the graph is unpruned transcript chunks (+12k/day), queue source dead 2,881 passes (127.0.0.1 from inside container), repo-doc still frozen at 11-12; retention rule (30-day transcript window + prune all sources) + 3 one-line fixes recommended (notes/ideas/memory-service-readout.md)
- 2026-11-27T03:53Z think worktree-hygiene: 52 worktrees/257 branches inventoried — 246 branches already merged, 1 open PR; sweep + single .worktrees/<job-id> location + done-gate cleanup recommended (notes/ideas/worktree-hygiene.md)
- 2026-11-27T04:09Z think power-model-verify: 130W idle / $22-25mo / think-night numbers all survive re-measurement, but composition is wrong (GPU idle is 16-18W not 71W, warm overhead +5-6W not +14W, ~27W AMD card missing from model and Prometheus); doc addendum + JARVIS_POWER_RATE/SYSTEM_W envs recommended
- 2026-11-27T04:18Z think github-org-hygiene: org = 1 active repo, 1 fresh open PR (#303), 0 PRs >1wk, 153/163 remote branches merged-deletable + 8 stale no-PR; real risk is the unmonitored ghapp key.pem SPOF (9-min tokens, 4 documented 401 flavors) — rec: sweep+done-gate delete job, then token probe+backup job
- 2026-11-28T00:23Z [think-refill-20261128] think refill 20261128: appended 9 new backlog entries (ideas-landing-audit, conversation-log-retention, plane-vs-kanban, docs-index, reel-demo-staleness, mode-flag-state, mobile-chat-app-status, handoff-discipline-readout, listener-cleanup-audit)
- 2026-11-28T01:05Z [bench-1795827217-1175957-big-log] bench big-log (S1): one real error in 200KB build log = config.txt workers=0 failing the step-1400 check; set workers=1, ./build.sh exits 0
- 2026-11-28T01:14Z think ideas-landing-audit: 89 idea notes, only ~7 recommendations actually landed (verified vs git), 0 of the 16 IDEAS.md votes cast; top-3 to queue = photo/window-controller+cap-queues (11-30 Kafka deadline), backup rsync+timer, consolidated watchdog PR; no note lifecycle exists — rec: Status:/Landed: header + digest cross-check (notes/ideas/ideas-landing-audit.md)
- 2026-11-28T01:23Z think conversation-log-retention: logs are 9.5MB/yr (not a disk issue); no reader reaches further back than ~2 days; the vector-graph path for them is a frozen early-Nov snapshot (memory containers don't mount the repo) — rec: keep 30 days top-level, monthly move-never-delete to archive/YYYY-MM/, exclude verbatim discord logs from the index, skip LLM rollup (notes/agent is already the rollup)
- 2026-11-28T01:31Z think plane-vs-kanban: Plane is authoritative (P5 since 11-01, loop is Plane-native); kanban dormant since 11-19 but plan flow still double-writes it; rec = fix the 429 write path first, then write the single-source rule + freeze kanban UI
- 2026-11-28T01:36Z think docs-index: mapped all 93 docs/ files by subsystem with current/legacy/capture status; rec = hand-maintained docs/README.md + docs/captures/ convention
- 2026-11-28T01:43Z think reel-demo-staleness: evb37-demo is the EVB-37 remote-capworker demo (echo.demo), not a reel deployment — reel:local is only its base image; the worker has 403'd since the broker recreation ~5 days ago, its /tmp binary is deleted, and it advertises a phantom remote:demo device in the resourced ledger; rec = remove the container + /tmp config (registry self-cleans)
- 2026-11-28T01:53Z think mode-flag-state: all 3 switches persist in Redis nobrakes:* (full_auto=on/sonnet, auto_mode=off, keep_going absent) — well documented (docs/nobrakes/*); gaps: full_auto_reviewer is write-only with no consumer/CLI reader, no flag-state surface on the dashboard, CLI !fullauto doesn't wake the loop (undocumented), reviewauto PR caps unwired
- 2026-11-28T02:04Z think mobile-chat-app-status: PWA live at :8443/app but used once (Nov 18, Nathan's phone); schedule_job never worked (no jobs CLI in voice image); VAD auto-stop orphaned off-main (PR #79 closed); RN app dead (verify skipped); rec = 1 PR (bake CLI + cherry-pick VAD) + drop RN app
- 2026-11-28T02:44Z [elr-m4-split] ELR M4 split: ELR-38..47 -> 45 sub-cards ELR-93..137 on Plane, queued as 45 chained elr-m4-* jobs (40 local, 5 sonnet; Gate B last)
- 2026-11-28T03:40Z [elr-m4-1a-token-config] ELR-93 M4.1a: loopd config keys (token_file/shutdown_grace_seconds/listen) + runtime/api LoadToken + Bearer Guard, commit 5091ce5 on epics/ELR-1
- 2026-11-28T04:57Z ELR-95 (M4.1c): loopd write endpoints on epics/ELR-1 @408705f — POST /v1/tasks (201/400/409), cancel (Runner cancel + parked, idempotent), messages (user msg), approvals 501 stub; 11 card tests + specs green (no PR, epic-branch card)
- 2026-11-28T05:40Z [elr-m4-1d-sse-events] ELR-96 M4.1d: event Broker + GET /v1/events SSE stream, redacted, race-clean (commit 88c220c on epics/ELR-1)
- 2026-11-28T06:13Z [elr-m4-1e-drain] ELR-97 M4.1e: loopd drain state + POST /v1/drain — runtime/api/drain.go (Drainer: Begin/Draining/Wait 200ms poll), server.go Drainer dep + route, 6 card tests (epics/ELR-1 b07e5c1)
- 2026-11-28T07:09Z [elr-m4-1f-loopd-main] ELR-98 (M4.1f): loopd main — token-gated API on loopd.listen, scheduler one tick at a time (idle sleep, drain gate), clean SIGTERM drain within the grace period; 5 tests + spec (epics/ELR-1, ceca0ba)
- 2026-11-28T07:56Z ELR-99 loopctl drain + install_loopd deploy guard (epics/ELR-1 66a356f)
- 2026-11-28T08:51Z [elr-m4-1h-compose-spec] ELR-100 M4.1h: loopd as a normal compose service (profile removed), ro token mount, 70s stop grace, HOME pin; image check + spec; verified live, torn down (2d7c429 on epics/ELR-1)
- 2026-11-28T09:32Z [elr-m4-2a-perm-decide] ELR-101 M4.2a: perm.Decide(rules, call) -> Allow/Deny/Ask, pure, 11 card tests; on epics/ELR-1 @ 1710013 (no PR by card design)
- 2026-11-28T10:25Z [elr-m4-2b-perm-config] ELR-102 (M4.2b): permission allow/deny rules from YAML config — config.Permissions{Allow,Deny []PermRule} + Validate, perm.FromConfig copies the lists (1e2505f on epics/ELR-1)
- 2026-11-28T10:48Z [elr-m4-2c-workspace] ELR-103 M4.2c workspace manager: runtime/workspace — one git worktree per task, ErrBranchInUse + idempotent Create (epics/ELR-1 c803a12)
- 2026-11-28T11:20Z [elr-m4-2d-submit-checks] ELR-104 M4.2d: NewSubmit — POST /v1/tasks creates the task worktree (branch loop/<id> when none given) and refuses a live task's branch with 409, rolls back the worktree on later error; loopd wires it (worktrees under the job store, cut from LOOPD_REPO) (epics/ELR-1 @ 17f6ad4)
- 2026-11-28T11:55Z [elr-m4-2e-mounts-spec] ELR-105 M4.2e: loopd read-only rootfs + tmpfs /tmp; writable mounts only job store, workspaces (/var/lib/jarvis/workspaces) and slots; workspace.root/workspace.repo config keys + tests (0662dd2 on epics/ELR-1)
- 2026-11-28T12:42Z [elr-m4-3a-approval-store] ELR-106 M4.3a approval record: hash, expiry, one-shot decide (epics/ELR-1 a34ea5f)
- 2026-11-28T14:02Z [elr-m4-3b-loop-park] M4.3b loop parks approval calls: perm gate in startOp (allow/deny/park-awaiting-approval, job waits no-slot) + approval_expiry_hours/approval_remind_minutes/owner_discord_id config (ELR-107, epics/ELR-1 d253da6)
- 2026-11-28T14:55Z [elr-m4-3c-loop-decided] ELR-108 (M4.3c): loop acts on the owner's decision — approved starts the parked op gate-free, denied returns the note as the tool result, post-cancel decisions no-op, stop closes parked ops (epics/ELR-1 @ 5e79887)
- 2026-11-28T16:04Z [elr-m4-3d-approvals-api] ELR-109 (M4.3d): POST/GET /v1/tasks/{id}/approvals — owner decision recorded, acted via the loop, approval.decided published; non-owner discord:<id> 403, hash mismatch 400, lapsed 409 (epics/ELR-1 b0e13e9)
- 2026-11-28T17:15Z [elr-m4-3e-approval-sweep] M4.3e approval sweep: one reminder at remind time, past-expiry denied 'expired' (op 'denied: expired'), restart survival (ELR-110, epics/ELR-1 e8ecb40)
- 2026-11-28T18:10Z [elr-m4-4a-loop-claim] M4.4a ClaimLoop + dead-claimer rule: loop claims (RanWith loop, PID 0) judged dead by <store>/loop.lock, never a PID; 7 tests, spec updated (ELR-111, epics/ELR-1 @ 6ef2cc1)
- 2026-11-28T19:04Z [elr-m4-4b-next-skips-loop] M4.4b: NextExcluding skips driver:loop jobs; Store.NextLoop is loopd's own picker (ELR-112, epics/ELR-1 26cbdf1)
- 2026-11-28T20:55Z [elr-m4-4d-stop-pause-restart] ELR-114 M4.4d: stop/pause/restart signals on claimed/running loop jobs now POST to loopd's cancel endpoint (then=stop|pause|restart, default stop, unknown=400); unreachable loopd = exit 1 (a67da95, epics/ELR-1)
- 2026-11-28T23:30Z [elr-m4-4e-discord-approver] ELR-115 Discord approver — loop park/reminder steps publish approval.requested/approval.reminder on the event stream; internal/approver asks the owner with Approve/Deny buttons (redacted text, LAN-address link), owner press POSTs /v1/tasks/{job}/approvals with the stored hash, decided_by discord:<id>; discord.approver config (default off) wires it in loopd (c89dc31, epics/ELR-1)
- 2026-11-29T00:17Z [elr-m4-5a-runtime-hold] ELR-116 M4.5a runtime hold marker — loopd leaves <store>/runtime.hold while a DriverLoop job is ready/claimed/running/waiting (off otherwise); RuntimeHold is true only while the marker exists AND loop.lock is held, so a crashed loopd's marker holds nothing (epics/ELR-1 1db03a4)
- 2026-11-29T00:48Z [elr-m4-5b-next-skips-local] ELR-117 M4.5b: jarvis-jobs next skips driver-local jobs while the runtime hold is active (marker + loop.lock), game-hold pattern (f93379f on epics/ELR-1)
- 2026-11-29T01:31Z [elr-m4-5c-loop-idles-for-local] ELR-118 M4.5c: loop Step idles while a live local job holds slot 0 (Store.LocalRunning gate; ops still finish via HandleOpDone) — epics/ELR-1 1b0484f
- 2026-11-29T02:09Z [elr-m4-6a-callers-audit] ELR-119 M4.6a: engine-caller audit — scripts/audit-engine-callers.sh + docs/runtime/engine-callers.md + drift test, 7 callers (2 pinned, 5 unpinned) (epics/ELR-1, 3fe57b9)
- 2026-11-29T02:52Z [elr-m4-6b-pin-worker-planworker] ELR-120: worker + planworker planning chat pinned to the chat slot (CHAT_SLOT_ID, default 1) via models.ChatSlotFromEnv; audit rows flipped pinned, engine-callers.md regenerated (epics/ELR-1 6bcf4f7, no PR)
- 2026-11-29T03:33Z [chat-1795918219-4739] think-stall fix (PR #304): switchboard times out every waiting job (listener was a gate), next holds think jobs while work is stalled past its wake deadline; 3 stuck jobs woken live (elr-bm-2-baseline, kafka-cutover, voice-tts-verify)
- 2026-11-29T04:16Z [kafka-cutover] kafka-cutover phase 2: excluded false-positive traffic (live go-test caps cap.echo/echotest/cap.capw?* + plane background runs plane-run_task-*) from the 7-day dry-run gate — counted in a new Excluded counter, not gated; re-baselined green (PR #305)
- 2026-11-29T05:58Z [elr-m4-6c-pin-ha-chat-superagent] ELR-121 (m4-6c): jarvis-chat + superagent pinned to the chat slot (id_slot = models.ChatSlotFromEnv); jarvis-ha guard-tested (no chat path); audit rows + engine-callers.md updated (epics/ELR-1 @ 52ac45f)
- 2026-11-29T07:38Z ELR-125 (m4-8b): GET /v1/overview + /v1/waiting on the loopd API — store ListReadyLoop/WaitingJobs, built-in alerts (draining/lost op/approval past remind) + engine-unreachable wired in loopd (3958479 on epics/ELR-1)
- 2026-11-29T08:23Z Root-caused 'lots of jobs on Sonnet': ELR-1 plan executor_model tags (45/76 sonnet) + faithful spec-driver dispatch — no dispatch bug; 18 of 220 jobs since 11-20 ran on sonnet, all deliberate. Nathan: leave as Sonnet (chat-1795935463-9584)
- 2026-11-29T09:21Z [elr-m4-8c-web-shell] ELR-126 (M4.8c): runtime/web web-shell package — Client over the loopd API (bearer server-side), LoopbackOnly guard, embedded layout + vendored moment 2.31, SSE /ui/events proxy with 502 one-liner (epics/ELR-1 b06bc91)
- 2026-11-29T10:05Z [elr-m4-8d-overview-page] ELR-127 (M4.8d) Overview page: GET /ui/ renders the approved mock-up with live data (slots, waiting counts, next five, models, alerts) + EventSource fragment refresh; 9 card tests green (938fe53 on epics/ELR-1)
- 2026-11-29T10:45Z [elr-m4-8e-waiting-page] ELR-128 (m4-8e) Waiting page: GET /ui/waiting — five wait-reason groups (empty as none), waited time + snapshot location per task, read-only with live fragment refresh; also wired route + split template sets in web.go (epics/ELR-1 @ 4a3dc3b)
- 2026-11-29T11:30Z ELR-129 (M4.8f): loopd serves the web shell at /ui/ on the API listener (a007cf3, epics/ELR-1) — in-container 200 with all five sections; host curl 403 because docker's proxy presents the host as the bridge IP (spec + card comment record the deviation from the card's host-200 expectation) --job elr-m4-8f-loopd-mounts-ui
- 2026-11-29T11:46Z [elr-m4-8f-loopd-mounts-ui] ELR-129 (M4.8f): loopd serves the /ui/ web shell loopback-only on its API listener (in-container 200 w/ five sections, XFF/host 403); specs/loopd.md Interfaces+Verify+Failure modes (epics/ELR-1 a007cf3+bae1ddb)
- 2026-11-29T12:46Z [elr-m4-9a-instruction-files] ELR-130 (M4.9a): instruction files (driver brief + workdir CLAUDE.md/AGENTS.md, symlink dedupe, 64 KiB cut, redacted) open every root task's prompt as the first system message, computed once per task so the prefix stays byte-stable (prompt cache); config.Validate rejects empty instruction_files entries — 0f36711 on epics/ELR-1
- 2026-11-29T14:07Z [elr-m4-9b-hook-runner] ELR-131 (M4.9b): runtime/hooks hook runner for .claude/settings.json — 12 tests, go build/vet/test + specs green; each command runs in its own process group so timeouts actually bound the wait. On epics/ELR-1 @ d83ef2f (no PR, per card).
- 2026-11-29T16:26Z [elr-m4-9c-hooks-in-loop] ELR-132 m4-9c PreToolUse/Stop hooks in the loop (epics/ELR-1, commit 3c6a0a6)
- 2026-11-29T17:42Z [elr-m4-9d-container-clis] loopd image ships the four jarvis CLIs (jarvis-notes/board/discord/kanban) + bash/jq/python3 + the repo hook scripts; compose mounts notes/ rw and the discord env file ro, env by name only; live-verified from inside the container (ELR-133, epics/ELR-1 e772f09)
- 2026-11-29T18:12Z [elr-m4-9d-container-clis] ELR-133 M4.9d: 4 jarvis CLIs (notes/board/discord/kanban) + hook scripts run inside jarvis-loopd; notes write verified on host (e772f09 on epics/ELR-1, verified this round)
- 2026-11-29T19:18Z [elr-m4-9e-memory-search-tool] ELR-134 (M4.9e): memory_search tool in the loop runtime — vector-graph search for loop tasks, redacted, 10 s bound (commit 4804092 on epics/ELR-1)
- 2026-11-30T03:52Z [chat-1796007859-2e29] Moshi voice AI: investigation + ELR-compatible plan, work items ELR-138..141 on the ELR board (PR #306)
- 2026-11-30T21:56Z [chat-1796073066-40f9] worker AMQP fix: consumer now re-subscribes after a broker connection drop — the 2026-11-22 week-long silence (PR #307)
- 2026-11-30T22:32Z [chat-1796076793-4ded] no-cloud flag: agent-run remaps sonnet/opus dispatches to local while ~/.config/jarvis/no-cloud exists (PR #308, owner: local only for the time being)
- 2026-11-30T23:44Z [chat-1796080761-4d17] Claude API key rotation chat-1796080761-4d17 verified already-applied live (agent.env/agent-run/worker on new key, old key 401); fixed stale secret name in specs/agent-run.md (PR #312)
- 2026-12-01T16:33Z [chat-1796091615-8efc] Restarted sunshine (nathan's user unit) for Nathan's remote access; verified serving at 111.1.2.27:47984, flagged zero client attempts since Nov 19 (chat-1796091615-8efc)
- 2026-12-01T16:59Z [chat-1796012657-a180] Chromecast audio: verified HA path + scripts/cast_audio.py client + docs/chromecast-audio.md (PR #318) (chat-1796012657-a180)
- 2026-12-01T17:30Z [chat-1796065811-61bb] plane-key: Plane handoff key loader (last non-empty line, trimmed) + --check live verify; audited that no code reads the file raw (the 401s were stale Anthropic keys) (PR #319)
- 2026-12-01T17:42Z [bench-1795925930-3230920-edit-small] bench edit-small (S2) solved — Average() len(xs)+1 -> len(xs); go test passes. Rebuilt fixture because the S2 run was orphaned (runner dead, workspace deleted). No PR (tmp bench job).
- 2026-12-01T17:51Z [bench-1795925930-3230920-slow-test] bench slow-test (S2) solved — Average() len(xs)+1 -> len(xs); go test passes (60s suite, delay kept). Rebuilt fixture (orphaned S2 run, workspace deleted). No PR (tmp bench job).
- 2026-12-02T18:59Z [audit-weekly-2026-11-30] Weekly notes audit: report at notes/audits/audit-2026-12-02.md - 4 stale system.md entries, dead pointers scripts/plane-key + scripts/cast_audio.py, 3 memory cleanups queued (audit-weekly-2026-11-30)
- 2026-12-02T19:06Z think handoff-discipline-readout: return rounds resumed, never re-planned (n=3 windows + continuations); failure modes = stale cap msgs burning the 2h max window, window flapping, first-in API-check miss; the scaffold's auto queue dump is the one thing busting the 2-3-line rule — recommend removing it
- 2026-12-02T19:15Z think listener-cleanup-audit: listeners are only ever removed by manual 'jarvis-mq unlisten' (wake/timeout/finish paths all leave the files; the 'removed when the job finishes' doc line was never implemented); removed the 3 stale Nov-13/16 listeners live; recommend a switchboard reaper: drop a wake listener when its job is gone or non-waiting past a 10-min grace (notes/ideas/listener-cleanup-audit.md)
- 2026-12-02T19:24Z think refill 20261129: appended 9 new backlog entries (moshi-voice-readout, resourced-window-policy, think-loop-readout, worker-image-drift, plane-bridge-coverage, queue-page-redesign-status, voice-output-redundancy, noabrakes-night-readout, agent-env-inventory)
- 2026-12-02T19:32Z think refill 20261202: appended 9 new backlog entries
- 2026-12-02T19:43Z think moshi-voice-readout: plan 70% drafted (swap side done, bridge missing) but swap/voice default to moshi while bridge is unimplemented — set VOICE_CALL_ENGINE=brain stopgap, do ELR-138 image+prefetch first; 141 baseline must measure the current full-turn path, not the stale 0.206s doc
- 2026-12-02T19:57Z think resourced-window-policy: 3 tenants, 1 lock, 1 state file — game preempts all, photo/voice FCFS; gaps: wedged voice window re-arms brain under Moshi (G1), stale tenant marker never cleared (G2); want voice keepalive + tenant-aware watchdog before ELR-141
- 2026-12-02T20:06Z think think-loop-readout: loop healthy (107/109 done, 0 failed, refill every ~2-3 idle nights by design); floor/cadence fine, refill trigger should fire below ~10 entries not 0; weak link = unverifiable digest (0/16 votes, DMs absent from logs) — notes/ideas/think-loop-readout.md
- 2026-12-02T20:15Z [think-worker-image-drift] think worker-image-drift: cap-worker images ~3wk behind the worker SDK (vlmserver idle-unload deadlock + sync jarvis-mq call reply-to, both on the 11-12 batch); no staleness rule/test exists — recommend rebuild 6 cap images now + stamp SDK sha into the image + flag drift in stack-status
- 2026-12-02T20:22Z think plane-bridge-coverage: webhooks are workspace-wide and fine — the blind spot is the bridge's silent isWatched drop (31% of events dropped, incl. AAB); recommend watchlist endpoint + tick probe + stack-status line + plane-epic restart verification (notes/ideas/plane-bridge-coverage.md)
- 2026-12-02T20:30Z think queue-page-redesign-status: WRD redesign (12 tasks) never left Backlog; old page grew in-place (map/benchmarks/machine/pagination); recommend design-first WRD-2+3 sign-off then new-route scaffold, fold in 10-27 drag epic, sunset gated on parity
- 2026-12-02T20:39Z think voice-output-redundancy: satellite is the house's only mic+speaker (unavailable+restored since 12-01 05:53, nothing polls it); phone PWA is the only live call fallback, HA tts.speak+Piper on a room speaker is the one-way fallback; min probe = 5-min HA state poll in voice service with edge-triggered Discord notify + /voice/session field, 'satellite back' unparks the TTS verify; hold the announce fallback until ELR-141 decides (Moshi makes the speaker the WS client)
- 2026-12-02T21:03Z [think-noabrakes-night-readout] think noabrakes-night-readout: 11-23→12-02 nights ran 172 real+think jobs unattended; the two dead modes are a 24.5h human-wait block (12-01) and a 20h driver-down flap with 122 failures + 0 autopause DMs (11-30); ship bounded human-wait + driver circuit breaker
- 2026-12-02T21:17Z think agent-env-inventory: 12 vars all live or harmlessly dormant; file clean post-11-30 re-wire, but specs/agent-run.md still names the old claude-api-key secret (now Claude-API-Key-9152027) — recommend a names-only drift probe in the 08:00 digest (notes/ideas/agent-env-inventory.md)
- 2026-12-02T21:29Z think instruction-drift-audit: instruction files mostly clean — 4 stale lines (Plane id list 8-of-19, VRAM 18.5/24.5→19.6/24.0, missing resourced, task-runner :8080), 3 duplications; recommended a token guard test in the specs gate + install-drift check + de-dup (notes/ideas/instruction-drift-audit.md)
- 2026-12-02T21:35Z think test-coverage-gap: gate covers ~10 packages (1,213 tests); kshadow parity + agentjob finish/Recover transition table are the two zero-coverage incident paths — recommend B+A tests, then script the notes-union (note: notes/ideas/test-coverage-gap.md)
- 2026-12-02T21:49Z think driver-routing-audit: misrouting is cheap/rare at dispatch (64 recovered cycles, 4 cross-driver); the real cost is the engine wall — 5 vision-500 jobs (~2.4h) die unrecovered because nothing re-routes; recommend enqueue-time capability gate + dispatch-time model probe
- 2026-12-02T22:30Z [chat-1796247847-3093] Scheduled all remaining ELR epic work: 28 M5-M9/L cards + 4 Moshi cards as sonnet/build jobs (serial chain on epics/ELR-1), 5 benchmark -v2 successors with hard depends, requeued stuck gate-b + B2 (job chat-1796247847-3093)
- 2026-12-03T00:04Z [chat-1796254590-7a29] Re-specced the ready ELR queue from Sonnet to local: 33 ready + 2 parked jobs sonnet->local; 3 brain-stopping cards (elr-m6-3, elr-m7-1, elr-bm-6-after-m6-v2) kept on sonnet for safety (chat-1796254590-7a29, no PR).
- 2026-12-03T01:03Z [elr-m6-4-capability-ops] M6.4 (ELR-57) split into cards m6-4a..h on epics/ELR-1 @ 15cc99c (no PR - epic branch); stranded ELR-54/55/56 marked Done
- 2026-12-03T01:56Z [elr-m6-5-devices-poststeps] split ELR-58 M6.5 into cards m6-5a..i on epics/ELR-1 (d0904d2); board Done move retry pending (429)
- 2026-12-03T03:00Z [elr-m7-2-ram-budget] M7.2 (ELR-60) split into cards m7-2a..h on epics/ELR-1 (f361878): RAM cap key, LRU+waiting-first eviction, loop hook, metrics, spec, sonnet gate
- 2026-12-03T03:46Z [elr-m7-3-unified-budget] ELR-61 M7.3 unified memory budget split into cards m7-3a..i (epics/ELR-1 1a9608d; epic branch rebased onto origin/main, 3 conflicts resolved)
- 2026-12-03T04:22Z [elr-m8-1-task-trees] ELR-62 (M8.1 subtasks with packed briefs) split into cards m8-1a..g on epics/ELR-1 (commit 1b4fd66) — store children, spawn_task, park-on-child, child result notes, read_archive, loopd wiring, sonnet live gate
- 2026-12-03T05:22Z [elr-m8-2-error-side-tasks] split ELR-63 (M8.2 errors become side-tasks) into 5 cards m8-2a..e in docs/runtime/tasks.json on epics/ELR-1 (commit 4e6d4a3); planning card, no code changed
- 2026-12-03T05:56Z [elr-m8-3-compaction] ELR-64 done: split M8.3 compaction into cards m8-3a..g on epics/ELR-1 (cd9f6a7)
- 2026-12-03T06:30Z ELR-65 M8.4 split into cards m8-4a..i on epics/ELR-1 (commit 37a2cee) -- heartbeat watchdog, short timeout result, cancel cascade, GPU lease ledger
- 2026-12-03T07:05Z [elr-m8-5-long-operations] ELR-66 M8.5 (long operations, download tool) split into cards m8-5a..f on epics/ELR-1 (2f3b7c4): stall rule for Class Long, download tool (resume/verify), restart resume, loopd wiring, spec, sonnet gate
- 2026-12-03T07:39Z [elr-m8-6-repo-map] ELR-67 (M8.6 Repo map) split into cards m8-6a..h on epics/ELR-1 (commit 3b3d061): repomap inventory, ranked render, per-commit cache, repo_map tool, child-brief injection, wiring, docs, live gate
- 2026-12-03T08:28Z ELR-68 M9.1 plugin contract: split into cards m9-1a..f on epics/ELR-1 (7f6c68e)
- 2026-12-03T09:09Z [elr-m9-2-plane-sync] ELR-69 M9.2 'Plane as an event-synced UI' split into cards m9-2a..k on epics/ELR-1 (798a069) — outward loop events + plane.sync listener, inward planetask events + planein consumer, echo guard, plan pipeline Plane-free (ELR-69)
- 2026-12-03T09:52Z [elr-m9-3-cards-as-tasks] ELR-70 M9.3 'Task-runner cards run as runtime tasks; remove Aider' split into cards m9-3a..f on epics/ELR-1 (9cc4ef9) - external-workspace submit, repo mounted into loopd, LoopdHarness runtime-task harness, LLM-lane wiring, Aider+venv removal, specs/docs
- 2026-12-03T10:40Z [elr-m9-4-router] ELR-71 M9.4 Router split into cards m9-4a..i on epics/ELR-1 (50d648a): routes config, Decision+Match, fast classifier, Pick, brain Classify+SetRouting, submit+tick wiring, docs, live gate; planning card, no code changed
- 2026-12-03T12:11Z [elr-m9-6-web-ui] ELR-73 M9.6 Web UI split into 16 cards m9-6a..p in docs/runtime/tasks.json on epics/ELR-1 (1b2f0b4, pushed; ELR-73 Done on Plane)
- 2026-12-03T12:49Z [elr-m9-7-built-in-chat] ELR-74 (M9.7 built-in chat): split into 9 cards m9-7a..i on epics/ELR-1, commit 31a5f03 (chat mockup, runtime/chat session core, submit_task tool, /v1/chat+SSE API, plan instructions, /ui/chat page, loopd wiring, specs, sonnet live gate); scope reconstructed from repo, flagged for Nathan
- 2026-12-03T13:22Z [elr-l1-review-loop] ELR-75 L1 Review loop: split into 11 build cards l1-1..l1-11 on epics/ELR-1 (commit cce6c50)
- 2026-12-03T13:55Z [elr-l2-fix-memory] ELR-76 L2 Fix memory: split into cards l2-1..l2-9 on epics/ELR-1 (d3ff093) — fix-memory store, Jaccard match, hint injection into fix children, outcome recording, specs, live gate
- 2026-12-03T14:38Z ELR-77 L3 MoE and vLLM split into 7 cards l3-1..l3-7 (epics/ELR-1 bac49e5; Plane ELR-142..148) --job elr-l3-architectures
- 2026-12-03T15:46Z [elr-138-moshi-server] ELR-138 moshi server container + voice-window GPU lease: image jarvis/moshi:local built (CUDA smoke OK), model + web UI prefetched (15G at /opt/jarvis-moshi/hf), specs/moshi.md, resourced voice lease (SetVoiceLease/ClearVoiceLease + window controller, game-revoke path unchanged) — epics/ELR-1 ab8afe1+5df57b2, no PR
- 2026-12-03T19:02Z [elr-139-moshi-voice-window] ELR-139: voice window on the resourced tick policy — jarvis-stack-status Voice line, voice_session_test moshi-readiness check, agent-run/voice/moshi specs; on epics/ELR-1 (58b4e28), deployed; live acceptance queued as elr-139-verify-live (igpu)
- 2026-12-05T05:42Z [chat-1796445578-80df] Qwen4 35B-A3B rollout scheduled: plan + registry entry + 5 chained jobs (pull -> bench x2 -> summary -> gated switch), Plane project QW4 (PR #320)
- 2026-12-05T06:45Z [agent-run-driver-extract-fix] agent-run spec-driver extraction takes the first line (| head -1) — stale 'driver:' body lines no longer mask the spec driver; same fix in jarvis-swap's local-round check (PR #321, deployed + deferred restart)
- 2026-12-05T20:30Z [think-lan-peers-readout] think lan-peers-readout: Plane (94 projects, unmonitored, likely unbacked-up volume) + HA 2026.11.2 (satellite currently unavailable, Jarvis MQTT sensors dark since 12-04, jarvis-ha publisher hung ~43h); recommend peer probes in jarvis-stack-status + watchdog DM
- 2026-12-05T20:38Z think weekly-audit-readout: 3 weekly audits ran, only the first (11-16) was applied (PR #258) — findings re-derive weekly (reel mem, nathan-away mem, unmarked system.md entries) and audit coverage shrank (context guard 86%); rec = audit queues its own apply job + digest line + scope split (notes/ideas/weekly-audit-readout.md)
- 2026-12-05T22:12Z [task-32] ODO-32 geospatial utilities: internal/geo — Haversine, Google encoded-polyline encode/decode (differential, cross-verified), Nominatim reverse geocoding w/ 1 req/s limit + swappable GeocodeCache (PR #322, base epics/ODO-1)
- 2026-12-05T22:28Z think mailbox-staleness-audit: no mailbox queues exist (broker epoch since ~Nov 22 reset — all pre-reset mail gone); zero unread/delivered recorded; only never-answered ask in history was rev-253-456168 (cleaned by hand); no cleanup rule exists for broker mailboxes (take-only, peek-only drain); live gap: checkTimeouts is listener-driven so 2 past-deadline waiting jobs (kafka-cutover, elr-bm-2-baseline) can't wake — rec: store-driven sweeper, then a switchboard mailbox reaper (notes/ideas/mailbox-staleness-audit.md)
- 2026-12-05T22:45Z think local-image-drift: 8 of 13 code-baked local images stale (chat/switchboard/window-controller miss post-build fixes); 3 production containers owned by a merged worktree's compose — re-home then rebuild; durable rule = stamp images + snapshot drift line + DoD text
- 2026-12-05T22:56Z think voice-verify-window: verify is downstream of both the satellite (B) and the Moshi decision (C) — sequence: satellite probe + ELR-139/140 tails now, 12-09 Moshi call+decision first, satellite question, then scoped A/B with AC4 only if the satellite path still matters; note at notes/ideas/voice-verify-window.md
- 2026-12-05T23:06Z think host-maintenance-window: maintenance window = swap bracket + post-boot closer (maintain file survives reboot, compose up -d brings brain back); kernel 44 already installed waiting for reboot, driver 595.112.07 pending
- 2026-12-05T23:14Z think refill 20261205: appended 8 new backlog entries (ram-budget, lan-throughput, driver-matrix, moshi-readiness, job-store-reliability, voice-wake-quality, runbook-coverage, readout-corpus-synthesis)
- 2026-12-05T23:36Z think ram-budget: swap is 8/8G full; the unaccounted ~30G is the desktop (firefox 21.6G, 30d up + buggy resources flatpak 7.3G, never killed since cpu-audit), NOT the stack (~3G non-engine); engines are un-OOM-protected (adj=0) — recommend pin brain/iGPU oom_score_adj negative, kill resources, restart firefox, add swap%+top-RSS to stack status
- 2026-12-05T23:46Z [think-lan-throughput] think lan-throughput: LAN is 1GbE wired @1.4ms RTT with 0.02ms jitter, measured ~100-140Mbps to the NAS, proxy adds ~4ms; 4090 (VRAM), not the network, limits Reel transcoding and voice; only unmeasured link is client Wi-Fi (iperf3 from the client recommended)
- 2026-12-05T23:57Z think driver-matrix: measured class×driver table (brain 91% organic/17m/1¢, sonnet 88%/5m/$2-10, igpu 30% reader-only) + 4-clause capability-wall routing rule → notes/ideas/driver-matrix.md
- 2026-12-06T00:11Z think moshi-readiness: ELR-138/139/140 built+deployed (weights cached, cu124 fixed via eager mode) but not on main and the e2e round-trip never passed; ELR-141's real call + default decision outstanding — cheapest next: one igpu-window e2e re-run + commit the slice (notes/ideas/moshi-readiness.md)
- 2026-12-06T00:18Z think job-store-reliability: 4 loop incidents share one root cause (PID-alive liveness + unguarded overwrites); recommend Recover PID-less exemption + finish authority as one small PR, FSM guarded transitions as follow-up, doctor audit for detection (notes/ideas/job-store-reliability.md)
- 2026-12-06T00:28Z [think-voice-wake-quality] think voice-wake-quality: wake trigger unmeasured at every layer + VPE satellite offline since 12-01 — instrument (JSONL event log + ambient snapshot + HA wake capture) before tuning; confirmation gate as only deployable false-trigger guard
- 2026-12-06T00:33Z think runbook-coverage: 5 ops ranked — worker-image rebuild (drift proven: 3 wks stale) first, secret rotation second, reel day-1 blocked on spec, Plane/iGPU are addenda; runbook = cross-service op, spec keeps per-service deploys
- 2026-12-06T00:40Z think readout-corpus-synthesis: ranked ~50 readout/audit notes — top finding is the half-dead event layer (5 notes, unqueued); proposed the readout→job standing rule (Status header + 2-digest promote-to-spec + batched human DMs); 0 of the corpus's recommendations have an apply job (notes/ideas/readout-corpus-synthesis.md)
- 2026-12-06T00:55Z think refill 20261206: appended 8 new backlog entries (loop-control-surface, think-backlog-persistence, progress-file-hygiene, satellite-bringback-prep, request-response-latency, voice-end-state, house-end-state, knowledge-store-roles)
- 2026-12-06T01:09Z think loop-control-surface: loopd = the real ELR-1 runtime deployed from .worktrees/epic-ELR-1 (build 11-30 = branch's newest code), serves /v1 API + /ui but has ticked 0 jobs (no driver:loop jobs exist); agent-run owns every active lane; recommend letting the epic PR carry spec+compose to main and documenting the gap meanwhile (notes/ideas/loop-control-surface.md)
- 2026-12-06T01:15Z think think-backlog-persistence: only the 4 unclaimed entries are exposed and a reset self-heals via refill — recommend a 15-min top-up safety copy to the data dir now, backlog diff riding the notes-only PR as the standing rule (store-as-ledger waits for the J1 backup)
- 2026-12-06T01:22Z think progress-file-hygiene: 5 agent-progress files are orphans of done jobs, consumed by nothing; recommend deleting them and pointing the guard nudge at the conversation note (notes/ideas/progress-file-hygiene.md)
- 2026-12-06T01:36Z think satellite-bringback-prep: satellite hung not unplugged (tracker held 2 days past 12-01 death) → power-cycle-first bring-back; memo pairs verify ordering: measurement step now, Moshi decision before any satellite AC4 (notes/ideas/satellite-bringback-prep.md)
- 2026-12-06T02:31Z [think-request-response-latency] think request-response-latency: p50 first reply 3s / chat reply 12s (iGPU fallback holds ~13s during rounds); tail is outages (daemon down, sick fallback, swap window), not queueing — options: fallback-failure visibility, no-reply detector, per-request latency metrics
- 2026-12-06T03:07Z think voice-end-state: end-state note written — split the pipeline (Moshi conversation + deterministic action turns), T0-T3 capability tiers, gap table, M0-M4 milestone order (M0 truth&repair now, M1 Moshi decision on ears, M2||M3)
- 2026-12-06T03:16Z think house-end-state: arc = sensors -> routines -> self-protection -> energy -> interface; M0 = split kafka-mqtt (mosquitto half) + swap fix + new-found HA_ENGINE_URL bug; M1 laundry/arrival loops in parallel
- 2026-12-06T03:22Z think knowledge-store-roles: ownership matrix + 'one home, one link' + config-vs-state rule across the 5 stores; recommend shipping docs/knowledge-stores.md, de-freezing VRAM numbers, one-line CLAUDE.md write-time rule (notes/ideas/knowledge-store-roles.md)
- 2026-12-07T00:24Z [think-refill-20261207] think refill 20261207: appended 8 new backlog entries (elr-series-status, verify-live-adherence, cli-footgun-inventory, digest-in-production, house-safety-gap, done-log-fidelity, jarvis-state-dir-map, rework-readout)
- 2026-12-07T00:39Z think elr-series-status: ELR series is 1/3 built (M0-M4 + Moshi on epics/ELR-1, Gate A green, loopd idle 6d); 270 split sub-cards unqueued, queue head deadlocked on lost-wake B2, Gate B never passed; clean merge window to main (0 shared files) — recommend unstick+merge, park the rest
- 2026-12-07T00:51Z think verify-live-adherence: 23-PR audit — live-verified 11/18, NVL honest 2/18, silent 4, #304 switchboard fix verified-but-never-deployed (image 11-13 vs merge 11-30), spec-in-PR 17/23; rec = digest adherence line now + finish-time --verify/--deploy attestation as the gate (notes/ideas/verify-live-adherence.md)
- 2026-12-07T00:57Z think cli-footgun-inventory: 7 footguns inventoried (docs home, cost, fix); top rec = O1 guarded-finish PR (absorbs standin-finish-race + job-store-reliability) then jarvis-gh wrapper (notes/ideas/cli-footgun-inventory.md)
- 2026-12-07T01:04Z think digest-in-production: 17d of 08:00 DMs — capped at 8 of up to 24 titles (2000-char limit), verified mtime re-send bug (notes commits re-bump mtimes, 11-21 resent same 21 titles with 0 done), zero queue state, unreadability unprovable (0 DM hits in logs, 0/16 IDEAS votes); rec: sha-dedupe + drop paths + cap 15 + one queue line + log sent text, hold the digest-design spec pending reaction
- 2026-12-07T01:25Z think house-safety-gap: house has zero first-principles safety sensing (no smoke/CO/leak/door-contact; acoustic camera listeners only); 5 options, recommend A+D now, freeze-watch B, hardware C for Nathan, agent-webhook E after M0
- 2026-12-07T03:04Z [chat-1796605896-4386] QW4-35B-A3B VRAM question answered via Opus: 35.2 GB = ~56B params (33B experts + 20.5B PLE table); MoE saves compute not memory; llama.cpp has MoE but Qwen4 was never loaded (unpassable >23000 MiB gate); best path ft serve offload ~15-16 GB VRAM / 45-65 tok/s; 2 instances borderline (only ~30 GB RAM free: plane-bridge 32 GB + firefox 23 GB). Queued qwen4-gate-fix + qwen4-rerun-q4km for the first real numbers
- 2026-12-07T03:47Z [chat-1796605930-874e] ELR scheduled to completion: 270 M5-M9/L1-L3 subcards queued dependency-chained, bench baseline + e2e requeued, pilot closed from evidence (pilot.md PASS on epics/ELR-1), 21 board cards reconciled
- 2026-12-07T07:30Z [qwen4-gate-fix] moe-128k-point: delta-based VRAM gate (baseline+18000) + qwen4-35b offload serve flags — QW4-3 re-run enabler (PR #323)
- 2026-12-07T08:02Z ELR-1 card M5.1a: sched.* config keys (priorities/aging_per_minute/reservation_floor) + Validate + tests in runtime/config (7b3f3b3 on epics/ELR-1)
- 2026-12-07T08:18Z [elr-m5-1b-sched-api-tests] ELR-1 M5.1b: runtime/sched API stub (Params/Task/Base/Cap/Effective/Decide) + 15 simulated-clock tests, all t.Skip for M5.1c; pushed 3f1f0b5 to origin/epics/ELR-1 (card check 'grep -q 14' is an off-by-one — 15 tests are listed; flagged)
- 2026-12-07T08:24Z [elr-m5-1c-sched-impl] m5-1c: runtime/sched Base/Cap/Effective/Decide implemented, 15 tests unskipped and green (card m5-1c-sched-impl, 3ce0610 on epics/ELR-1)
- 2026-12-07T08:32Z [elr-m5-1d-sched-params-from-config] ELR-1 M5.1d: sched.FromConfig (config→Params, copied map) + Params.Table + loopctl 'sched show' (commit b9c4897 on epics/ELR-1)
- 2026-12-07T08:38Z [elr-m5-1e-sched-docs-spec] M5.1e: docs/runtime/scheduler.md 'Priority and aging (M5.1)' section + specs/loopd.md sched.* keys line (epics/ELR-1 904b028)
- 2026-12-07T08:56Z [elr-m5-2b-lending-api-tests] [elr-m5-2b-lending-api-tests] ELR-1 M5.2b: runtime/sched lending API stub (Reservation/Slot/Assignment, Params.Reservations, Floor/ReservedSlots/Qualifies/Assign/Reclaim) + 14 skipped lend tests pinning the M5.2c rules; acceptance green incl. exactly 14 SKIP (212f6b5 on epics/ELR-1)
- 2026-12-07T09:23Z [elr-m5-2d-params-from-config] ELR-1 M5.2d: FromConfig copies Sched.Reservations into Params (new slice) + ReservationFloor=Sched.Floor(); Table last line shows reservations=<slots>@<min> (none if empty); loopctl sched show prints it (commit 8da0a6e on epics/ELR-1, no PR)
- 2026-12-07T09:31Z [elr-m5-2e-lending-docs-spec] M5.2e documented reserved capacity and lending in docs/runtime/scheduler.md + specs/loopd.md (epics/ELR-1 baebed9)
- 2026-12-07T09:36Z [elr-m5-3a-preempt-config] M5.3a: anti-thrash preemption keys (priority_gap/min_run_ms/swap_budget/swap_window_ms, defaults 20/30000/3/600000) in runtime/config Sched + Validate + tests (90fc48c on epics/ELR-1)
- 2026-12-07T09:53Z [elr-m5-3b-preempt-api-tests] M5.3b sched: Preempt API stub (Candidate/Running/Preemption/Swaps, SwapsLeft/RecordSwap/Order/Preempt) + 19 skipped tests pinning preemption and swap-budget rules; Params gains PriorityGap/MinRunMs/SwapBudget/SwapWindowMs (epic branch epics/ELR-1, e507085)
- 2026-12-07T10:05Z [elr-m5-3c-preempt-impl] ELR-1 M5.3c: SwapsLeft/RecordSwap/Order/Preempt implemented in runtime/sched, 19 pinned tests unskipped and green (f1ca9ea on epics/ELR-1; fixed one m5-3b test-vs-rule contradiction in TestRecordSwapImmutable)
- 2026-12-07T10:11Z [elr-m5-3d-preempt-params] M5.3d: FromConfig copies the four anti-thrash preempt keys into sched.Params; Table + 'loopctl sched show' show 'preempt gap=20 min_run_ms=30000 swap_budget=3/600000ms' (1974629 on epics/ELR-1)
- 2026-12-07T10:50Z [elr-m5-3e-loop-preempt] M5.3e Loop.Preempt: cancel a mid-stream tick, discard the partial reply (epic ELR-1, 098f97f)
- 2026-12-07T10:55Z [elr-m5-3f-preempt-docs-spec] M5.3f: preemption + anti-thrash documented in docs/runtime/scheduler.md and specs/loopd.md (e34a548 on epics/ELR-1)
- 2026-12-07T11:02Z [elr-m5-4a-context-config] M5.4a context budget keys (sched.shared_context/context_tokens/context_headroom/reply_reserve + validate) in runtime/config, pushed e5f12e0 to epics/ELR-1 (no PR)
- 2026-12-07T11:22Z [elr-m5-4c-budget-impl] ELR-1 M5.4c: sched context budget implemented — Capacity/Need/Admit/Budget bodies per card m5-4b rules, all 12 tests unskipped and passing -race, pushed 0d75c81 to origin/epics/ELR-1
- 2026-12-07T11:50Z [elr-m5-4f-slot-resident-impl] ELR-1 M5.4f: slot Resident + EraseWarm implemented — eviction factored into one unexported evictSlot helper shared by Acquire and EraseWarm (same save rule, same error behaviour), Acquire unchanged, all 6 m5-4e tests unskipped and passing -race, pushed 30e310a to origin/epics/ELR-1
- 2026-12-07T12:07Z [elr-m5-5a-chat-config] M5.5a chat keys (chat_slot/chat_wait_ms/chat_max_tokens/chat_max_prompt_bytes) in the runtime config, defaults + validation (epics/ELR-1 @ 20c0acd)
- 2026-12-07T12:32Z [elr-m5-5c-slot-chat-impl] ELR-1 M5.5c: slot AcquireChat implemented, eviction shared with Acquire (ChatOwner neither saved nor recorded); 8 m5-5b tests enabled (epics/ELR-1 @ 576abfa)
- 2026-12-07T12:57Z [elr-m5-5d-loop-chat] M5.5d: loop Chat — one streamed chat tick on a slot of its own, no store job (b1e76a5 on epics/ELR-1, no PR)
- 2026-12-07T13:38Z [elr-m5-5e-chat-preempt] ELR-1 M5.5e: a waiting chat preempts the lowest build tick — chatPreempt wired to sched.Preempt, chat.preempt event, swap budget recorded (08c16da on epics/ELR-1)
- 2026-12-07T13:53Z [elr-m5-5f-chat-metrics] M5.5f chat metrics: jarvis_loop_chat_total{class,outcome} / chat_wait_seconds{class} / chat_preempt_total on the loop's private registry; recorded on every Loop.Chat return path + at chatPreempt (d96b5a9, epics/ELR-1)
- 2026-12-07T14:12Z [elr-m5-5g-api-chat] M5.5g POST /v1/chat — request, errors, non-streamed reply (elr-m5-5g-api-chat; 61dfd9b on epics/ELR-1)
- 2026-12-07T14:29Z [elr-m5-5h-api-chat-stream] ELR-1 M5.5h: POST /v1/chat streams with stream:true — SSE chat.completion.chunk shape, headers only at first chunk, cross-chunk redaction (epic branch 90d28af)
- 2026-12-07T15:45Z [elr-m5-5k-reply-through-runtime] M5.5k: jarvis-reply asks the runtime (/v1/chat, class chat) first, engine id_slot fallback on any failure (epics/ELR-1 d5991b3)
- 2026-12-07T15:54Z [elr-m5-5l-chat-bot-through-runtime] M5.5l: Discord bot chats through the runtime — withRuntime() at both jarvis-chat client sites + compose LOOPD env/token ro-mount (epics/ELR-1 c6c5527)
- 2026-12-07T16:11Z [elr-m5-5m-voice-through-runtime] M5.5m voice service chats through the runtime at voice priority, iGPU fallback kept (ELR-1 epic branch bf1ace1, card m5-5m)
- 2026-12-07T17:03Z [elr-m5-5o-chat-gate-script] M5.5o gate script: scripts/gate-chat-check.sh + stub test, pushed to epics/ELR-1 (96da2da)
- 2026-12-07T17:23Z [elr-m5-5p-gate-live] M5.5 chat-during-build gate passed live on the box; slots [0,1] kept (m5-5p)
- 2026-12-07T18:00Z [elr-m5-6a-explain-api-tests] ELR-1 m5-6a: Pin field + Explain stub + 12 skipped tests pushed to epics/ELR-1 (5c79fa7); job itself finished blocked(1) on the card check off-by-one
- 2026-12-07T18:08Z [elr-m5-6b-explain-impl] ELR-1 m5-6b: Explain implemented per m5-6a reason rules and Decide honours Pin (pinned first, Pin asc, ID asc); 12 tests unskipped, sched+loop suites green (commit 2609cde on epics/ELR-1)
- 2026-12-07T18:19Z ELR-1 m5-6c: job store Pin field + SetPins + pins-first List order (0e92ca5 on epics/ELR-1); -race red only on 2 pre-existing signal-watcher races (base 2609cde)
- 2026-12-07T18:37Z [elr-m5-6d-store-hold-release] ELR-1 m5-6d: job store Hold/Release ready<->parked with reason (94eb20e on epics/ELR-1); 7 card tests green -race; package -race still red on the 2 pre-existing signal-watcher races (base 0e92ca5)
- 2026-12-07T18:52Z [elr-m5-6e-loop-queue] ELR-1 m5-6e: Loop.Queue — Deps.Sched + readyAt + QueueTasks/Queue in runtime/loop (ready list with positions and reasons; 7 tests, race green) (commit 3cd5e89 on epics/ELR-1)
- 2026-12-07T19:16Z [elr-m5-6f-step-uses-sched] ELR-1 m5-6f: Loop.Step runs jobs in the scheduler's order (pinned > fix > build > age-to-cap), not FIFO — readyTasks() shared with QueueTasks, Decide(ready,1) with FIFO fallback; 4 step_order tests (PR: pushed 51a7317 to epics/ELR-1, no PR)
- 2026-12-07T19:43Z [elr-m5-6i-api-queue-order] ELR-1 m5-6i: POST /v1/queue/order pins the dragged ready order (Store.SetPins, 204 + queue event; DELETE clears; 400/409/413) — 9 tests race green (commit 7738baf on epics/ELR-1)
- 2026-12-07T21:41Z [chat-1796672515-74de] Owner is now the requested reviewer on every ready PR: workflow on main (PR #325) requests Nathan219's review on open/reopen/ready-for-review, with a for-loop workflow_dispatch catch-up; all open PRs requested (HTTP 201). Reviewer, not assignee — assign writes are silently dropped (no 'Assign pull requests' perm on app/Actions tokens; owner chose reviewers).
- 2026-12-07T21:57Z [chat-1796673160-dbdb] DeepSeek superagent pivot evaluation: NO pivot — self-hosted research prototype (dsh Harness, pre-1.0); recommend MCP-ify services + optional 2-week DeepSeek-driver trial + borrow router/worker design (PR #326)
- 2026-12-07T22:41Z [chat-1796673380-8b53] Queue dashboard Workers panel: per-driver running / yielded-waiting / ready queue / held, sonnet+opus cloud lane always shown (PR #327)
- 2026-12-07T23:32Z ELR-1 m5-6l: web.Client queue read + Order/Hold/Release/SetClass writes (epics/ELR-1 130f98f)
- 2026-12-08T01:27Z [elr-m5-6q-gate-script] M5.6q queue gate: scripts/queue-gate.sh proves the ready-queue order with per-task reasons, hold/release to the Backlog, and priority reorder, against the live loopd; --selftest passes (PR #328, base epics/ELR-1)
- 2026-12-08T02:03Z [elr-m6-1a-registry-struct] M6.1a registry: seven optional Model fields (LoadSeconds, Capabilities, Arch, KVType, ToolProtocol, Start, Stop) + Archs/KVTypes/ToolProtocols vars, fields_test.go; pushed 27ab264 to origin/epics/ELR-1 (no PR, per card)
- 2026-12-08T02:21Z [elr-m6-1e-brain-values] M6.1e: brain registry entry (qwen3.8-27b) carries true values for all seven new fields (load_seconds 3.83, capabilities [chat], arch dense, kv_type q4_0, tool_protocol openai, start/stop compose commands) + test assertions; commit 6ff9738 on epics/ELR-1
- 2026-12-08T02:34Z [elr-m6-1f-local-values] ELR-1 M6.1f: M6.1 fields for the seven remaining local registry entries (capabilities per capability.yaml; MoEs start/stop "" via ft serve; test TestLocalEntriesDeclareCapabilities) — pushed 8b24c0d to epics/ELR-1
- 2026-12-08T03:15Z [elr-m6-2a-suspend-config] M6.2a: suspend_grace_ms key in the runtime config (default 30000, 0 preempts at once) on epics/ELR-1
- 2026-12-08T03:45Z [elr-m6-2c-loop-park-gate] ELR-1 m6-2c loop suspend gate: Deps.Model + Step parks ready jobs on the model while suspended (cd8dc0c on epics/ELR-1)
- 2026-12-08T04:06Z [elr-m6-2e-loop-suspend-grace] ELR-1 M6.2e: loop Suspend — marker + grace + preemption + park, ErrSuspendBusy (epics/ELR-1 d7a09ba)
- 2026-12-08T04:32Z [elr-m6-2g-loop-resume] ELR-1 M6.2g: loop Resume — clear the marker first, settle waiting/model jobs via rule 4 (open op stays waiting/operation, else ready+submitted), model.resumed per settled job (epics/ELR-1 d8c4334)
- 2026-12-08T05:02Z [elr-m6-2h-suspend-roundtrip-test] ELR-1 M6.2h: suspend/restart/resume roundtrip test — a 5000-token job survives the swap and its tick refills its slot from the snapshot; HandleOpDone now parks ops-finished jobs on a suspended model (loop.go fix, commit afcae17 on epics/ELR-1)
- 2026-12-08T05:10Z [elr-m6-2i-api-suspend] ELR-1 m6-2i: POST /v1/models/{id}/suspend in loopd API (Suspender interface, grace_ms body, 503/404/400/504/500 mapping, model event; 8 tests, -race green) pushed 532abd8 to epics/ELR-1 (no PR, epic branch)
- 2026-12-08T05:20Z [elr-m6-2j-api-resume] ELR-1 m6-2j: POST /v1/models/{id}/resume + GET /v1/models/{id}/state on the Suspender (origin/epics/ELR-1 9e2f6da)
- 2026-12-08T05:38Z [elr-m6-2k-loopd-wire] M6.2k loopd serves suspend+resume: loopSuspender adapts loop.Loop to api.Suspender, engine.model config (default brain), startup log for surviving marker; 4 tests (commit 4734dd5 on epics/ELR-1)
- 2026-12-08T05:51Z [elr-m6-2l-suspend-metrics] M6.2l: loopd suspend metrics (loopd_model_suspended, loopd_suspend_seconds, preemption/snapshot counters) + 'model <id> is suspended' overview alert (ELR-1, epic branch 3774009)
- 2026-12-08T06:44Z [elr-m6-2m-docs-spec] ELR-1 m6-2m: docs/runtime/suspend.md + specs/loopd.md update for model suspend/resume (commit f47a45e on epics/ELR-1, no PR)
- 2026-12-08T07:18Z [elr-m6-2n-gate-script] scripts/suspend-gate.sh — M6.2n gate: suspend/resume the brain on a live loopd without stopping it (commit 1d94028 on epics/ELR-1; acceptance check green, mock-verified incl. trap safety resume; live run pending a free local lane — card ELR-55)
- 2026-12-08T07:30Z [elr-m6-3a-min-residency-decide] M6.3a min_residency in the window decision: DecideWindow holds for MinResidency (default 3m) after the brain comes back (52117c9 on epics/ELR-1, no PR)
- 2026-12-08T07:45Z [elr-m6-3b-resourced-min-residency] M6.3b: resourced reads MIN_RESIDENCY, records brain_back_at after a successful close, GET /state shows it (epic ELR-1, commit 7254317)
- 2026-12-08T07:57Z [elr-m6-3c-swap-loopd-helper] M6.3c jarvis-swap loopd_call helper (suspend/resume via loopd API, stub-tested) — pushed af0ab82 to epics/ELR-1
- 2026-12-08T08:13Z [elr-m6-3d-swap-out-suspends] M6.3d: jarvis-swap out suspends loop tasks before the brain stops (loopd_call suspend before the window marker; --game grace 0; resume on stop failure; already-out skips; epics/ELR-1 897e6cd)
- 2026-12-08T08:24Z [elr-m6-3e-swap-in-resumes] M6.3e jarvis-swap in resumes the loop's model after brain answers (5c3881f on epics/ELR-1; 43/43 tests)
- 2026-12-08T08:32Z [elr-m6-3f-docs-spec] m6-3f: spec + runbook document the swap suspend/resume bracket and MIN_RESIDENCY (pushed a98f85c to epics/ELR-1)
- 2026-12-08T08:45Z [elr-m6-4a-task-reply-queue] M6.4a per-task reply queue (taskreplies.<job-id>): name/declare/consume helpers + tests, pushed to epics/ELR-1 (1d0ff93) — card elr-m6-4a
- 2026-12-08T08:59Z [elr-m6-4b-loop-cap-results] ELR-1 m6-4b: loop per-task capability result router (waiter per op, per-op deadline, per-task consumer) — epic branch 9e527ab
- 2026-12-08T09:07Z [elr-m6-4c-capability-tool] m6-4c capability tool (runtime/tools/capability.go): publish v2 envelope to cap.<name>, wait for the Result, artifacts in the tool message (c1ffa4a on epics/ELR-1)
- 2026-12-08T10:16Z [elr-m6-5a-devices] M6.5a registry devices: Device type, File.Devices/Model.Device, DeviceByID, validate (m6-5a) (epics/ELR-1 d8aeb14)
- 2026-12-08T10:34Z [elr-m6-5b-loop-device-backends] m6-5b loop device backends: Deps.Devices/ModelReg + backendFor, tick runs on the device its model names (epics/ELR-1 @ 2e1dfce)
- 2026-12-08T11:55Z [elr-m6-5g-capworker-post-step] M6.5g capworker post step: runPostStep in the capworker SDK (process-group kill on the PostStepTimeout deadline), 4 tests; pushed 90c193a to epics/ELR-1
- 2026-12-08T12:30Z [elr-m7-1b-copy-atomic] M7.1b snaptier.CopyAtomic durable copy (runtime/snaptier, temp+fsync+rename+dir-sync) pushed to epics/ELR-1 (57e52aa)
- 2026-12-08T12:41Z [elr-m7-1c-store-api-tests] M7.1c snaptier.Store API stub + 12 tests-first tests (6 skip m7-1d, 6 skip m7-1e), pushed 03b22a5 to epics/ELR-1
- 2026-12-08T12:53Z [elr-m7-1d-writebehind-impl] snaptier write-behind: New/Written/Flush/Close/Stats implemented, six m7-1c tests enabled, acceptance green (M7.1d, pushed 86aa9dc to epics/ELR-1)
- 2026-12-08T13:00Z [elr-m7-1e-ensure-drop-impl] snaptier: Ensure, Drop, Scan implemented (ELR-1 M7.1e, push a207f2f to epics/ELR-1); package complete, 16 tests green under -race
- 2026-12-08T13:20Z [elr-m7-1g-slot-tier-impl] M7.1g: slot manager calls Tiers.Written after save and Tiers.Ensure before restore, with ErrNotExist fallback to fresh prefill (42b685c on epics/ELR-1)
- 2026-12-08T13:26Z [elr-m7-1h-snaptier-metrics] M7.1h snaptier Prometheus metrics (loopd_snapshot_tier_* series, Register + 3 tests) pushed to epics/ELR-1 (757f0a3)
- 2026-12-08T13:51Z [elr-m7-1l-docs-spec] M7.1l: snapshot tiers documented — loopd/engine specs, agent-loop restore order, measurements tmpfs line (epics/ELR-1 @ f195c88)
- 2026-12-08T14:12Z [elr-m7-2b-budget-api-tests] M7.2b snaptier RAM budget API: SetCap/Waiting stubs + Stats RAMBytes/CapBytes/Evictions/EvictionsWaiting, 8 tests skipped for m7-2c (b7989f8 on epics/ELR-1)
- 2026-12-08T14:27Z [elr-m7-2c-budget-impl] M7.2c snaptier RAM budget: size + LRU tracking, waiting-first eviction; 8 budget tests enabled, all green (epics/ELR-1 d33a922)
- 2026-12-08T14:51Z [elr-m7-2f-loopd-wire] M7.2f loopd: RAM cap passed to the snaptier store, approval-park hook wired to loop.Deps.SnapshotWaiting (a373b9d on epics/ELR-1)
- 2026-12-08T15:03Z [elr-m7-3a-memory-config] M7.3a unified RAM budget in the runtime config: memory.cap_mb (default 32 GiB, 0 = no cap) and memory.lock_weights (engine mlocks resident weights) (epics/ELR-1, 5f729f0)
- 2026-12-08T15:20Z [elr-m7-3c-ledger-impl] M7.3c ledger eviction pass: Put/SetCap run the pass (LRU, not Resident, Fallback, snapshots before weights; failed evictor → EvictErrors + holder skipped); two m7-3b tests fixed where they contradicted the rule (rule wins) (epics/ELR-1, 64e0408)
- 2026-12-08T15:29Z [elr-m7-3d-weight-evictor] M7.3d weight evictor: Forget(path) drops page-cache pages via fadvise DONTNEED (epics/ELR-1, da92ecc)
- 2026-12-08T15:40Z [elr-m7-3e-store-holders-evictram] M7.3e snaptier Holders + EvictRAM for the ledger (epics/ELR-1 f399d30)
- 2026-12-08T15:46Z [elr-m7-3f-engine-mlock-cap] M7.3f engine MLock cap, declared by config: Caps.MLock + config engine.mlock + Client.WithMLock + fake.MLock (9c7717c on epics/ELR-1)
- 2026-12-08T15:51Z [elr-m7-3g-ledger-metrics] M7.3g: ledger Prometheus metrics — Register exposes the six loopd_memory_* series (usage/cap gauges + evicted_snapshots/weights/evict_errors/freed_bytes counters) reading the ledger at scrape time (cf0cc86 on epics/ELR-1)
- 2026-12-08T16:12Z [elr-m7-3h-loopd-wire] M7.3h: loopd wired to the unified memory budget — buildLedger (cap_mb, EvictRAM+Forget evictors, 1s snapshot/weight feed, resident pin/demote on swap) + main.go WithMLock/start line/lock warning; 3 tests -race green (2e6c9a8 on epics/ELR-1)
- 2026-12-08T16:17Z [elr-m8-1a-store-children] M8.1a: agentjob Store.Children/OpenChildren for task trees (epics/ELR-1 259acc4)
- 2026-12-08T16:23Z [elr-m8-1b-spawn-tool] M8.1b spawn_task tool: packed brief in, child job out (card m8-1b, epics/ELR-1 @ ec4de96)
- 2026-12-08T16:36Z [elr-m8-1c-park-on-child] M8.1c parent parks on open children with wait_reason child: HandleOpDone tail checks Store.OpenChildren (open>0 → waiting/child, no resubmit; open==0 → ready untouched) + TestParkOnChild/TestReadyWhenNoChildren (5f92ed8 → epics/ELR-1)
- 2026-12-08T17:07Z [elr-m8-1d-child-results] ELR-1 M8.1d: SweepChildren - one capped [child id status] note per terminal child to the waiting parent, wake+resubmit when all children terminal (runtime/loop/children.go, pushed epics/ELR-1 ad97d87)
- 2026-12-08T19:47Z [elr-m8-1e-read-archive] M8.1e read_archive tool: transcript is the archive — capped render of a task's messages.jsonl, optional query filter (epics/ELR-1 @ 72f8cde)
- 2026-12-08T19:50Z [elr-m8-1f-wire-loopd] M8-1f: loopd registers spawn_task + read_archive in the tool list (card m8-1f, 085666d on epics/ELR-1)
- 2026-12-08T19:57Z M8.2a config: on_error, error_inline_bytes, error_repeat knobs in runtime/config (card m8-2a, epics/ELR-1 @ f3ca1f2)
- 2026-12-08T20:01Z [elr-m8-2b-error-decision] ELR-1 M8.2b: runtime/loop errorSide.go — decideErrorSideTask (big/repeat offload decision) + repeatCount (ApprovalHash counter) (14cfb1b on epics/ELR-1)
- 2026-12-08T20:07Z [elr-m8-2c-fix-brief] M8.2c fix side-task's packed brief: runtime/loop/fixbrief.go packFixBrief (call+repeats, search_output-by-handle, approaches tried, one-result line) + tests (commit 8851dcf, epics/ELR-1)
- 2026-12-08T20:19Z [elr-m8-2d-wire-error-side-tasks] [elr-m8-2d-wire-error-side-tasks] M8.2d error side-task wiring: runtime/loop/errorsidewire.go errorSideTask + collectApproaches; HandleOpDone offloads a big/repeated error to a fix child (spawn_task) with one short status line, inline path otherwise (5380f7f on epics/ELR-1)
- 2026-12-08T20:28Z [elr-m8-3a-config] M8.3a compaction config keys compact_at (0=off) / compact_keep (30) in runtime/config, validated, TestCompactionConfig (card m8-3a-config, 4b25545 -> epics/ELR-1)
- 2026-12-08T20:33Z [elr-m8-3b-store-rewrite] M8.3b: Store.ReplaceMessages — atomic (tmp+rename) rewrite of a job's message log, Seq renumbered, zero At stamped; the controlled append-only exception for compaction (card m8-3b-store-rewrite, epics/ELR-1 @ b265537)
- 2026-12-08T20:38Z [elr-m8-3c-longlived-tag] M8.3c long-lived tag on Spec: TagLongLived + Spec.IsLongLived() in internal/agentjob, TestIsLongLived green; fff1e63 on epics/ELR-1
- 2026-12-08T20:46Z [elr-m8-3d-compact-decision] ELR M8.3d: compaction decisions (shouldCompact, splitPoint, renderTranscript) in runtime/loop/compact.go, tests first (commit 35b768b, epics/ELR-1)
- 2026-12-08T22:08Z [elr-m8-3e-compact-impl] M8.3e compaction runs in the tick: compactIfNeeded (tool-less summary round in the job's slot, summary message + kept tail renumbered, snapshot ref cleared, warm slot forgotten, engine slot erased, loopd_compactions_total); failed summary fails the tick with the log untouched (9e3097a on epics/ELR-1)
- 2026-12-08T22:23Z [elr-m8-4a-config] M8.4a config: heartbeat_silence (5m default, 0=off) + gpu_lease_capacity (1 default, 0=no lease) in runtime/config (card m8-4a, epics/ELR-1 54555f3)
- 2026-12-08T22:40Z [elr-m8-4b-heartbeat] M8.4b heartbeat watchdog: an op silent for Runner.Heartbeat is hung — watchdog cancels its context, it ends OpTimeout with the hung reason; Long exempt (epics/ELR-1 9a0ccf8)
- 2026-12-08T22:49Z 2026-12-08T22:48Z [elr-m8-4c-short-timeout] M8.4c: a final OpTimeout result is shortened to its last 500 runes + '[truncated; full output in <LogPath>]' (pointer only when the op has a log); other statuses untouched; shell 100ms-timeout e2e proves the background sleep dies with the group (epics/ELR-1 d49c9d6)
- 2026-12-08T22:59Z [elr-m8-4d-lease] M8.4d: runtime/lease capacity ledger (FIFO GPU lease, card m8-4d) pushed to epics/ELR-1
- 2026-12-08T23:14Z [elr-m8-4f-cancel-cascade] M8.4f cancel cascade: handleCancel body extracted to cancelJob(id, target); cancel BFS-walks Store.Children and lands every descendant in the same then-state (commit 86b584b, epics/ELR-1)
- 2026-12-08T23:21Z [elr-m8-4g-loopd-wire] M8.4g loopd wires the runner's heartbeat (config.heartbeat_silence) and the GPU lease (gpu_lease_capacity -> lease.Ledger, holders op:<id>); capacity 0 = nil Lease (pushed to epics/ELR-1, 14852d0)
- 2026-12-08T23:48Z [elr-m8-5a-stall] M8.5a stall rule: Long ops killed on stall, not duration — Runner.Stall + Spec.Resumable (epics/ELR-1 8278851)
- 2026-12-09T00:12Z [elr-m8-5b-download] M8.5b download tool: runtime/tools/download.go — Class Long resumable download(url,path,sha256?) with range-resume, throttled progress, free-disk check, sha256/size verify, stall-retry by resuming (commit eeb7ae0 on epics/ELR-1)
- 2026-12-09T00:43Z [elr-m8-5e-docs-spec] M8.5e docs: specs/loopd.md + docs/agent-loop.md state the stall rule (timeouts.stall_minutes), the download tool, and restart survival (4f2a6c5 on epics/ELR-1)
- 2026-12-09T01:03Z [elr-m8-6a-inventory] M8.6a repomap inventory (runtime/repomap: Inventory, Go parser + regex fallback) pushed fd54f16 to epics/ELR-1 (card m8-6a)
- 2026-12-09T01:21Z [elr-m8-6c-cache] M8.6c repomap Mapper.Map — the per-commit JSON cache, runtime/repomap/mapper.go (ELR-1, 729f19f on epics/ELR-1)
- 2026-12-09T01:27Z [elr-m8-6d-tool] M8.6d repo_map tool: RepoMap tool in runtime/tools over the repomap Mapper (paths?, budget_tokens), workspace-rooted (epics/ELR-1 069b781)
- 2026-12-09T01:34Z [elr-m8-6e-brief] M8.6e spawn: the child brief carries the repo map — SpawnTask.Map hook, best-effort, brief + blank line + map (6078f4b on epics/ELR-1)
- 2026-12-09T01:41Z [elr-m8-6f-wire] M8.6f: repo_map config + loopd wiring — the repo_map section (enabled/brief_tokens/cache_dir, default on/2000/job-store-root), the mapper in newDeps, repo_map in the registry (Normal, ExpectFast), spawn_task's Map at brief_tokens (commit c220ffb → epics/ELR-1)
- 2026-12-09T01:51Z [elr-m8-6g-docs] M8.6g docs: repo map in specs/loopd.md (tool list, repo_map config, per-commit cache, skip-on-failure) + Subtasks section in docs/agent-loop.md (card m8-6g, origin/epics/ELR-1 c86f04f)
- 2026-12-09T01:56Z [elr-m9-1a] m9-1a plugin contract opening: docs/plugin-contract.md (what a plugin is / connecting / authentication), pushed to epics/ELR-1 (a8718c0)
- 2026-12-09T02:02Z [elr-m9-1b] elr-m9-1b: HTTP API reference appended to docs/plugin-contract.md, all routes derived from the code (epic push 1b52ab3)
- 2026-12-09T02:15Z [elr-m9-1d] m9-1d plugin contract worked example: the Discord approver walkthrough appended to docs/plugin-contract.md (epic push 17498f2)
- 2026-12-09T02:23Z [elr-m9-1e] M9.1e plugin contract pinned in tests: runtime/plugin/plugin_test.go (5 tests: token guard, SSE wire format, stream redaction, approval round trip, slow-subscriber drop) pushed to epics/ELR-1 (afdfecd)
- 2026-12-09T02:28Z [elr-m9-1f] m9-1f: plugin contract pointers — specs/loopd.md Interfaces bullet + docs/agent-loop.md Plugins section, both point at docs/plugin-contract.md (epic ELR-1, 41000f0)
- 2026-12-09T03:15Z M9.2a: loopd publishes task lifecycle (task.submitted/task.done, op.progress/op.done, task.submitted/user.message from the API) as durable loop events on the tasks exchange beside the SSE broker; durable off when RABBITMQ_URL unset (epics/ELR-1 @ f10a2bf)
- 2026-12-09T03:28Z [elr-m9-2b] M9.2b plane-sync: plane.sync durable queue (bound loop.events.#) + job->item map + item creation on task.submitted (elr-m9-2b, commit b79dda0 on epics/ELR-1)
- 2026-12-09T03:55Z [elr-m9-2d] m9-2d plane-sync 429 backoff: retryPlane (5 attempts, min(RetryAfter,60s) / 2s..60s exp, Config.Sleep inject) wraps all syncer plane calls; tests 429×2→200=3 calls, always-429=error@5; pushed 80cbba4 to epics/ELR-1
- 2026-12-09T04:07Z [elr-m9-2e] M9.2e plane-sync: binary + compose service (profile loop) + specs (queue plane.sync documented in rabbitmq spec and event-driven doc) (epics/ELR-1 8dce527)
- 2026-12-09T04:20Z [elr-m9-2f] M9.2f planetask event family: internal/planetask (Action/Event/Publisher/QueuePublisher → plane.<item-or-plan>.<action> on the events exchange) + queue.PlanetaskInboundQueue plane.inbound (durable+DLX, bound plane.#, prefetch 1) (commit 3ba1da7 on epics/ELR-1)
- 2026-12-09T07:05Z [chat-1796789476-a410] Strata brain cutover armed: scripts/engine_cutover (gated, live /v1/messages verify, auto-rollback to the running engine's exact spec, LOCAL_MODEL rewrite) + client-auth contract + benchmark_q6/resourced fixes (PR #331, base #330)
- 2026-12-09T23:27Z [elr-m9-4a-config] m9-4a-config: routes table in the loopd config (Route struct + Validate + 4 tests), pushed e6cc33a to epics/ELR-1
- 2026-12-09T23:29Z elr-m9-4c-fast: runtime/router FastClassify keyword pass (image.generate/audio.transcribe/fix, negation-guarded), 7 tests green, pushed b6c3d5f to epics/ELR-1
- 2026-12-09T23:31Z [chat-1796858908-da28] Strata API key verified end-to-end (exists, 200/401, agent-local reads it); deployed main's Strata-aware jarvis-stack-status over the stale Dec 3 copy — snapshot now shows brain as strata engine, 0 problems (chat-1796858908-da28)
- 2026-12-10T00:07Z [elr-m9-2i] elr-m9-2i: plan pipeline delivers via planetask create events, no direct Plane writes (epics/ELR-1 78ec38f); deleted 2 stale Deliverer{Plane} live-tests; bridge TestLiveWebhookAndCatchUp fails on rabbitmq 5673 refused (env, pre-existing)
- 2026-12-10T00:09Z [elr-m9-3b] m9-3b: loopd mounts the repo at its host path (replaces .git-only mount); git works in task-runner worktrees inside the container (epics/ELR-1 78a36b3)
- 2026-12-10T00:19Z [chat-1796861454-ff7c] Kafka lists moved to /kafka page + Strata brain fixes: swap api_check Bearer key, prometheus/token-ledger/grafana track qwen4 (PR #332)
- 2026-12-10T00:27Z [chat-1796861698-20d3] nightly: /logs status bar fixed (was permanently 'unknown' — docker inspect can't run in the container; now health-probe based w/ parsed model/ctx + file size/mtime + 4 more logs) + system-efficiency proposals write-up (PR #333)
- 2026-12-10T00:36Z [chat-1796862624-496b] rescheduled infra-failed elr-m9-2g to top of queue (priority 1000); dep sweep un-parked 2h/2j/2k; 3a/3b verified already done on origin/epics/ELR-1 (3aade6b, 78a36b3)
- 2026-12-10T01:02Z [elr-m9-2g] elr-m9-2g: plane-bridge webhooks->planetask events; fixed the m9-2g tests (rewrote main_test.go + live_test.go off the old store ingest) and added a BRIDGE_SYNC_MEMBERS escape hatch so the live test's startup catch-up stops tripping the 95-project member sweep; live test green in 55s (0f17567 -> epics/ELR-1); filed fix job elr-membersync-scope
- 2026-12-10T01:17Z [elr-membersync-scope] elr-membersync-scope: plane-bridge member sync incremental — MemberSyncer fingerprint skip (unchanged tick = 2 listing calls vs ~190), sweep lists workspace once + 100ms throttle + abort-on-429 retry, spec refreshed (PR #334 → epics/ELR-1, not deployed per card)
- 2026-12-10T01:22Z [elr-m9-2h] m9-2h: planein consumer applies planetask events (create/schedule/update/cancel) + loopd wiring; pushed 13245b1 to origin/epics/ELR-1
- 2026-12-10T01:24Z [elr-m9-2j] m9-2j echo guard: planetask.CommentPrefix shared; bridge isBot/replanComments + planein dedupe tests (ELR-1, pushed 7e22777 to epics/ELR-1)
- 2026-12-10T01:27Z [elr-m9-2k] m9-2k: docs/specs for M9.2 Plane-as-synced-UI (planetask events, plane.inbound, echo guard) pushed to epics/ELR-1 (261e639)
- 2026-12-10T01:29Z m9-3e: Aider harness removed from taskrunner (type, servedModel, comments, NOTES.md bullets) + uv venv deleted from the box; pushed 8f2a3eb to origin/epics/ELR-1, acceptance green
- 2026-12-10T01:31Z router Pick: explicit fields > routes > fast pass, brain fallback at first tick (m9-4d, epics/ELR-1 ad2528a)
- 2026-12-10T01:32Z [elr-m9-4e-classify] router: Classify brain fallback + store SetRouting (m9-4e, epic ELR-1 185477c)
- 2026-12-10T01:34Z [elr-m9-4f-submit] m9-4f: NewSubmit routes work items at submit — router.Pick fills the stored spec's capability/model/class/priority; loopd wires Config.Routes (epic ELR-1, 70823b0 on origin/epics/ELR-1)
- 2026-12-10T01:37Z [elr-m9-4g-tick] M9.4g brain classify at first tick: tick() classifies ambiguous jobs when Catalog wired, SetRouting persists, slot erased; pushed 0483fa5 to epics/ELR-1
- 2026-12-10T01:44Z [elr-m9-5c-stdio] m9-5c-stdio: stdio MCP client (ToolCaller, NewStdioClient handshake + ListTools/CallTool/Close) with bash fake-server tests; pushed 9b30e4a to origin/epics/ELR-1
- 2026-12-10T01:45Z [elr-m9-5d-adapter] m9-5d-adapter: MCP Adapter wraps external server tools as ops tools (epics/ELR-1 d719e57)
- 2026-12-10T01:46Z [elr-m9-5e-wire] m9-5e-wire (epic ELR-1): loopd spawns configured MCP servers in newDeps and registers their prefixed tools; dead servers logged+skipped; clients closed at shutdown; pushed c56ed28 to origin/epics/ELR-1 (no PR per card)
- 2026-12-10T01:47Z [elr-m9-5f-server] m9-5f MCP HTTP server role: runtime/mcp/server.go Server (initialize/tools-list/tools-call over POST /mcp, IsError content on tool failure) + 7 tests; pushed e28bbdc to epics/ELR-1
- 2026-12-10T01:49Z [elr-m9-5g-loopd-tools] m9-5g loopd MCP tools: submit/status/approve over the HTTP API's calls (epic ELR-1 push 5a3eb79, no PR)
- 2026-12-10T01:51Z m9-5i-docs: MCP spec+docs on epics/ELR-1 — loopd spec gets mcp.servers config, tools-as-ops naming, POST /mcp with submit/status/approve + worked tools/call; agent-loop.md gets an MCP section by the router (c12a126, no PR per card)
- 2026-12-10T01:57Z [elr-m9-6a-mockups] m9-6a: 8 web UI mock-ups (connections/plugins/task/models/config/secrets/history/login) + check-mockups.sh extension, pushed to epics/ELR-1 (4476b50), acceptance green
- 2026-12-10T02:00Z [elr-m9-6b-subscribers] m9-6b event subscriber identity: Broker.Subscribe returns SubInfo (id/since/last-event/events/dropped), Subs() snapshot; pushed 7bbeb86 to epics/ELR-1
- 2026-12-10T02:06Z [elr-m9-6e-connections-page] m9-6e: /ui/connections SVG topology + /ui/plugins subscriber table, Conns hook wired in cmd/loopd (commit 6088535 -> epics/ELR-1, no PR)
- 2026-12-10T02:14Z m9-6f: loopd Task page /ui/task/{id} (conversation, ops, approvals+decide) + dashboard Agent Jobs section retired (pushed a460523, 67b949a to epics/ELR-1)
- 2026-12-10T02:16Z m9-6g: /ui/history finished-jobs page (limit input, rows link to /ui/task/{id}) — commit 0fdec30 on epics/ELR-1
- 2026-12-10T02:17Z [elr-m9-6h-models-page] m9-6h: Models and memory page at /ui/models — models/slots tables, alerts, memory panel (done/failed counts + last ten finished jobs linked to /ui/task/{id}); commit f246d04 on epics/ELR-1
- 2026-12-10T02:20Z [elr-m9-6i-config-api] m9-6i: GET/POST /v1/config — file yaml + parse/validate verdict on GET, validated atomic replace on POST (400 + untouched on failure), Deps.ConfigPath wired in cmd/loopd (commit 639fd2d on epics/ELR-1, no PR)
- 2026-12-10T02:23Z [elr-m9-6j-config-page] m9-6j Config page: /ui/config edits loopd.yaml (textarea prefilled from GET /v1/config, valid/error line, Save → POST /ui/config/save validating server-side, 303 + ?error= on reject, restart note); Client gains ConfigDoc/SaveConfig; 8 tests green, pushed c323074 to origin/epics/ELR-1 (epic delivery, no PR)
- 2026-12-10T02:28Z [elr-m9-6l-secrets-page] m9-6l: loopd secrets API (/v1/secrets GET/POST/DELETE, write-only values, nil store 503) + /ui/secrets page (table, add form, per-row remove, write-only note) + config secrets section; d211a9b pushed to origin/epics/ELR-1, no PR
- 2026-12-10T02:32Z [elr-m9-6m-login] loopd: login + sessions for /ui/ (card m9-6m, commit 97728d8 pushed to epics/ELR-1, no PR)
- 2026-12-10T02:36Z [elr-m9-6n-tls] loopd TLS + non-loopback listen (card m9-6n): tls_cert/tls_key config + Validate rule + tls.NewListener; default listen 127.0.0.1:9110; pushed c51f532 to epics/ELR-1 (no PR)
- 2026-12-10T02:37Z m9-6o: specs + docs for the loopd web UI (pages, login/sessions, TLS, secrets store, /v1/connections|history|config, subscriber identity); dashboard Agent Jobs section retired (epics/ELR-1 beb6fc4)
- 2026-12-10T02:39Z m9-7a: /ui/chat page mock-up + checker sections (epic ELR-1 commit ca88f7b)
- 2026-12-10T02:41Z m9-7b-chat-core: runtime/chat session core (Start/Send/Close/List/SetTools, bounded history, redaction, slot lease) pushed to epics/ELR-1 e3f2343, 8 tests green
- 2026-12-10T02:43Z m9-7c: submit_task tool (plan -> tasks) in runtime/chat — SubmitTask + WithSubmit + Send tool-call loop (8-round guard), Send returns TaskRefs; pushed 97a93ef to epics/ELR-1, go test ./runtime/chat/ green
- 2026-12-10T02:56Z [elr-m9-7e-plan-instructions] m9-7e: chat plan-to-tasks instructions — runtime/instructions/chat.md + Deps.Instructions (Instructions -> System -> built-in default) in runtime/chat, 3 new tests, acceptance go test ./runtime/chat/ green (epics/ELR-1 ca660e1, no PR)
- 2026-12-10T02:59Z [elr-m9-7f-chat-page] m9-7f: the /ui/chat page — chat.go/chat_test.go/chat.html, Client chat methods, routes /ui/chat + /send + /events, Chat nav link; pushed 2253ac6 to epics/ELR-1
- 2026-12-10T03:27Z [elr-l1-1-config] l1-1-config: engines map + review keys in runtime/config (epics/ELR-1 389d91d)
- 2026-12-10T03:29Z [elr-l1-3-reviewer-instructions] l1-3-reviewer-instructions: runtime/instructions/review.md (reviewer system text + VERDICT protocol) pushed to epics/ELR-1 (18a2a82, no PR per card)
- 2026-12-10T03:32Z [elr-l1-4-queue-review] l1-4-queue-review: loop queues the review child on task done (onJobDone + idempotent EnsureReview + round-cap escalation; tick/acceptancePass/Recover callers; 6 tests) — pushed 69a52eb to epics/ELR-1
- 2026-12-10T03:34Z [elr-l1-5-verdict] l1-5-verdict: ParseVerdict + settleReview in runtime/loop/review.go (approve/request_changes/escalate, fix child, round cap), 9 tests green, pushed 821272e to epics/ELR-1
- 2026-12-10T03:36Z l1-6-review-engine: review/fix children tick on the configured review engine when healthy, health-gated per-tick fallback to primary; 4 tests green; pushed 883171f to epics/ELR-1
- 2026-12-10T03:39Z [elr-l1-7-review-instructions] l1-7-review-instructions: Deps.ReviewInstructions opens review/fix children with the reviewer's text (cached per job like instrText); tests + acceptance green; pushed feda4ec to epics/ELR-1
- 2026-12-10T03:41Z [elr-l1-8-loopd-wiring] l1-8-loopd-wiring: loopd builds one engine+slot manager per cfg.Engines entry, hands the review_model-named pair to Deps.ReviewEngine/ReviewSlots and the review.md instructions.Load to Deps.ReviewInstructions (epics/ELR-1 8408b1c)
- 2026-12-10T03:49Z [elr-l2-2-store] l2-2-store: runtime/fixmem fix-memory store (Record/Store, atomic save, NoteOutcome); 6 tests pass; pushed 2581ffd to epics/ELR-1
- 2026-12-10T03:50Z [elr-l2-3-match] elr-l2-3-match: fixmem Match — Jaccard symptom matching with Normalize/tokens/minOverlap, 6 card tests (commit 7ecc615 on epics/ELR-1)
- 2026-12-10T03:53Z elr-l2-5-deps: loop.Deps.Memory wired — loopd opens fix-memory.json when fix_memory_enabled on (pushed 7096ffc to origin/epics/ELR-1)
- 2026-12-10T03:54Z [elr-l2-6-hints] elr-l2-6-hints: fix child gets fix-memory hints in its instructions (queueFixChild appends fixmem.Hints(Match(recs, reason, 3)) after the reviewer section; 4 tests) — pushed 6bf5773 to origin/epics/ELR-1, no PR per card
- 2026-12-10T03:58Z [elr-l2-7-outcome] l2-7-outcome: settleReview records fix outcomes in fixmem (pushed to epics/ELR-1, 22d8a7d)
- 2026-12-10T04:01Z elr-l2-8-specs: fix-memory documented in specs/loopd.md + docs/agent-loop.md; pushed b08116c to origin/epics/ELR-1
- 2026-12-10T04:20Z [elr-l3-2-vllm-client] ELR-1 L3.2: vLLM client runtime/engine/vllm (health/info/virtual slot, ErrNoSlotSave, all caps false), tests green, pushed ac4610f to epics/ELR-1
- 2026-12-10T04:21Z [elr-l3-3-vllm-chat] ELR L3.3: vLLM chat stream — runtime/engine/vllm/chat.go, *Client now satisfies engine.Engine; fixtures + 3 tests race-clean; pushed 317c0de to epics/ELR-1 (no PR per card)
- 2026-12-10T04:22Z [elr-l3-4-rate-table] ELR L3.4 measured rate table: runtime/sched/rate.go (per-model tps EMA + Estimate with fallback), 8 tests incl race; pushed 262f563 to epics/ELR-1
- 2026-12-10T04:23Z l3-5-config: MoE split + vLLM URL + rate config keys in runtime/config (pushed epics/ELR-1 ff59471)
- 2026-12-10T04:28Z [elr-l3-6-loop-records] ELR L3.6: loop records measured stream rate into sched.Rates + runtime_model_tokens_per_second gauge (epics/ELR-1 0b8aa34)
- 2026-12-10T04:30Z [elr-l3-7-wire-docs] l3-7-wire-docs: loopd wires the moe adapter + rate table + overview tps, spec/doc L3 paragraph — pushed cd544ed to origin/epics/ELR-1 (no PR)
- 2026-12-10T05:16Z reviewed task-1796723592-a40ebee9 (image.generate capability smoke test): worker honest, harness broker-conn bug (fixed on epics/ELR-1, redeployed) — VERDICT escalate, re-run suggested
- 2026-12-10T05:17Z [review-794ffa8f] reviewed task-1796759510-d348968a (spawn_task/read_archive smoke test): approve — all 3 steps verified from the message log; count 316 matches the latest git-history docs/runtime/tasks.json (bac49e5); 0 commits on branch, mechanism test
- 2026-12-10T05:37Z [chat-1796880374-ebf5] chat 'brain stumbled' fixed: redeployed jarvis-chat from origin/main (stale ENGINE_URL=engine:11434 + no Strata key was the cause) + engine_cutover --network-alias hardening (PR #335, MERGEABLE; live-verified end-to-end)
- 2026-12-10T05:42Z [task-1796875496-6e73d405] greet.py greeting script (PR #336) — 'Hello, <name>' default 'world', verified live
- 2026-12-10T05:44Z [task-1796875496-6e73d405] Weekly audit (week 2026-12-07): report notes/audits/audit-2026-12-07.md - Strata-cutover staleness in ~/.claude/CLAUDE.md + docs/local-brain.md + docs/brain-swap.md + helper brief, compose engine vs live Strata divergence, done.md:438 premature PR #319 line, remove nathan-away memory + 3 zero-ref docs (audit-weekly-2026-12-07)
- 2026-12-10T05:45Z think done-log-fidelity: done.md drifts from merges — ~143 merged PRs unreferenced (incl #329/#330 Strata), 4 premature open-PR lines (#319/334/335/336), Dec coverage 58%; rec = audit script + provisional markers
- 2026-12-10T05:46Z think jarvis-state-dir-map: store is almost fully owned by code — wrote ownership map to notes/ideas/jarvis-state-dir-map.md; only e2e-* fixtures + benchmarks.csv unowned; recommends docs/state-dirs.md + in-store README, cleanup folded into disk-budget
- 2026-12-10T05:47Z think rework-readout: 5 rework families (re-dispatch storms, vague-target briefs, driver flips, ask timeouts, merged-not-deployed); rec = O1 idempotent finish then O2 enqueue-time brief validator (notes/ideas/rework-readout.md)
- 2026-12-10T05:48Z [think-refill-20261210] think refill 20261210: appended 10 new backlog entries (brain-end-state, engine-behavior-budget, model-lineage-readout, owner-goal-readout, note-index-coverage, mcp-exposure-audit, backlog-consumption-rate, think-floor-sizing, strata-observability, git-hygiene-readout)
- 2026-12-10T06:04Z think brain-end-state: live Strata/qwen4 brain has no sustained benchmark on any axis; note lists decided-vs-open ladder, 4 swap conditions, 5 stop-re-litigating items; rec = baseline on moe-128k harness -> tool-call sweep -> container ownership (notes/ideas/brain-end-state.md)
- 2026-12-10T06:07Z [think-engine-behavior-budget] think engine-behavior-budget: strata flat-commits 23.0/24.0 GiB VRAM (~1.0 GiB free vs 4.5 GB old engine); budget moved to host RAM (39.5 GiB: 16.25 GiB pinned expert arena + 10.7 GiB PLE + 0.70 GiB/slot pinned KV) and SSD conv-spill (32 GB, no pruning); MTP ~0.75 GiB @ 71-77% acceptance buys 297-333 tok/s (old 37-40); 1-vs-2 slots moot (model serializes); rec: sustained baseline + DRAFTING=off A/B in a restart round
- 2026-12-10T06:08Z think model-lineage-readout: shipped-lineage table for 5 model lines (27B rollback asset, qwen4-35b-a3b, Strata 0.2.29, Qwen2.5-3B helper, Dory dormant); found docs/agent-claude.md + docs/local-brain.md still describe the retired 27B llama.cpp brain — recommended a docs-refresh PR
- 2026-12-10T06:18Z [think-owner-goal-readout] think owner-goal-readout: owner's recurring asks collapse to 3 (health/identity, results, board progress); vote column 0/16 + digest 0 reactions; 'add a health endpoint' resubmitted 320+ times never delivered; rec = ship health endpoint + ask-dedupe/receipt, retire vote ritual, aim think at his questions
- 2026-12-10T06:19Z [think-note-index-coverage] think note-index-coverage: 217/260 notes files invisible to search (ideas/ 0 of 157); repo-doc frozen since 2026-11-12 because the memory container cannot see the repo; the mount fix is now 106x riskier (172 .wt-* worktrees, 46,155 vs 435 files)
- 2026-12-10T06:20Z [think-mcp-exposure-audit] think mcp-exposure-audit: one user-scope HA MCP server (31 tools, 27 mutating incl. generic intent + automation-creation), endpoint enforces auth (401 w/o token), but agent-run's --dangerously-skip-permissions leaves every unattended round ungated; rec = PreToolUse deny hook + per-class allow-list (notes/ideas/mcp-exposure-audit.md)
- 2026-12-10T06:34Z [think-backlog-consumption-rate] think backlog-consumption-rate: the 146-line file is a ledger not a backlog — 145/146 entries already claimed, real unclaimed depth = 1; consumption ~7/day calendar (~12 on the 12 active days, bursty in 3-job top-up batches, throttled by idle-loop time not queue size); rec: archive consumed slugs + report unclaimed depth (file minus store), never line count
- 2026-12-10T06:36Z think think-floor-sizing: keep THINK_FLOOR=3 — tonight's 10-15min idle gaps are tick-bound (15-min top-up), not floor-bound; depth hit 0 for ~15min at the 21:48 dry-out; also flagged 4 ready real local jobs (prio 0-915) sitting undispatched while think jobs ran (queue-order-policy's problem)
- 2026-12-10T06:38Z [think-strata-observability] think strata-observability: Strata metrics fully migrated in Grafana (zero llamacpp panels left); real gaps = historical Tokens row missing from the provisioned/live dashboard copy, no igpu scrape, KV/TTFT/MTP series exported but uncharted
- 2026-12-10T06:49Z think git-hygiene-readout: 316 worktrees/403 branches measured — 200 merged branches + 101 clean detached wts + 5 stale remote refs deletable at zero loss; 65 dirty wts (47 at-risk); pile doubled since 11-26 note because no done-gate cleanup exists (notes/ideas/git-hygiene-readout.md)
- 2026-12-10T07:03Z correction: the 2026-12-01T17:30Z plane-key line recorded PR #319 as shipped — #319 is still OPEN as of 2026-12-09 (branch fix-plane-key-read); scripts/plane-key is not on main until it merges (audit-2026-12-07 item 9)
- 2026-12-10T07:12Z [chat-1796885997-9ea9] audit-2026-12-07 fix round: repo-side fixes in PR #337 (Strata refresh of docs/local-brain + brain-swap, system-frame banner, 3 one-off docs archived + run.go comment path, CLAUDE.md project list 8->20); host-side: ~/.claude/CLAUDE.md brain facts -> Strata, helper context reinstalled via install_helper.sh, system.md A1-A4 annotated, done.md PR#319 correction, reel memory refreshed, nathan-away memory removed; gate: bridge live-Plane tests pre-existing red on main, unrelated
- 2026-12-10T07:39Z [chat-1796887801-645f] Brave API key wired to chat+workers: hermes Brave search backend (key env→secret-store), web_search builtin Brave-first, -brave-check diagnostic, agent.env mirror; chat+worker rebuilt/recreated, live-verified from inside containers (PR #338)
- 2026-12-10T07:47Z [chat-1796887985-a3aa] 27B→qwen4 reference sweep (job chat-1796887985-a3aa): queue jobs elr-p-1-pilot, elr-bm-2b-crush-baseline updated; q1 marked SUPERSEDED; Plane ELR-85 title + ELR-92 description patched; model:/plan: labels kept (registry-bound)
- 2026-12-10T07:53Z [chat-1796888429-fe9e] dashboard: RabbitMQ auto-reconnect after dead link + surfaced inspect errors (PR #339, live-verified incl. broker-side close test)
- 2026-12-10T08:03Z [chat-1796889014-fec6] chat lookup UX: inline web lookup for news/current-events DMs + SCHEDULE scaffolding never posted at the owner (PR #340)
- 2026-12-10T08:37Z [chat-1796889376-4c71] loopd UI-only TLS listener for LAN (PR #341): https://111.1.2.27:9111/ui/ with login; deployed + verified live
- 2026-12-10T08:37Z [chat-1796889376-4c71] Sunshine/Moonlight restored: graphical session death had cleanly stopped the unit (Restart=on-failure); sudo systemctl restart gdm re-fired auto-login; ports 47984/47989/47990 LISTEN again
- 2026-12-10T08:38Z fix-login job verified duplicate of completed work — loopd LAN+TLS auth flow live-verified (PR #341, chat-1796889411-4a66)
- 2026-12-10T08:41Z [chat-1796889518-8a45] ELR vs Strata/vLLM question answered: vLLM can't serve the UD-IQ4_XS brain and can't run beside Strata; Strata is OpenAI-compatible (verified live) so ELR's existing vllm client is the path — wiring job chat-1796892082-elrst queued; docs PR #342
- 2026-12-10T08:55Z Sunshine stream fixed: unit restored by earlier round + NVENC->Vulkan encoder drop-in (VRAM OOM with brain loaded); Nathan verified video works (chat-1796891302-cb89)
- 2026-12-10T09:01Z [chat-1796893022-dd2b] VRAM audit: image generator not loaded (needs swap window); 7 open leases normal; found+fixed stuck window controller — 4 cap.* queues missing from rabbit since ~11-22, restarted 6 idle workers, ticks resumed (chat-1796893022-dd2b)
- 2026-12-10T09:06Z [plan-hermes-integration-plan-1796892714] hermes-integration-plan.md filed on Plane as HERMES-1 (project HERMES, state Planning, assigned jarvis-bot2); Discord verified
- 2026-12-10T09:13Z [chat-1796892082-elrst] ELR: vllm backend wired into loopd — engine.vllm_url drives Strata (Bearer key file), slot manager enforces SlotSave degradation, live-verified against the brain (PR #343, base epics/ELR-1)
- 2026-12-10T09:30Z ODO: created ImMakingAJarvis/odo repo (by Nathan) + module scaffold PR odo#1 (go.mod, sqlite+influxdb-client-go/v2, go mod verify OK); ODO-2/ODO-26 Done, ODO-33 resequenced behind ODO-27/28/29
- 2026-12-10T19:42Z [chat-1796931168-f282] !opus/!opusfix Discord commands queue opus-direct jobs (!opusfix top of fix band @1000); agent-run accepts opus in driver regexes + no-ask dispatch (PR #345)
- 2026-12-10T19:52Z [elr-cutover-opus-1796931330] ELR cutover PR #346 ready (loopd serves agent jobs: Strata vllm backend, claim-path worktrees, loop-jobs switch); #345 !opus/!opusfix merged+live; deploy+flip after merge
- 2026-12-10T20:10Z [elr-switchover-opus-1796932980] ELR switchover: loopd+chat deployed from origin/main (2a7d476), live-verified in-container, loop-jobs switch ON, driver=loop smoke job claimed+done by loopd
- 2026-12-10T20:18Z [chat-1796933796-8d2b] shared-mainline plan: docs/shared-mainline-workers.md (PR #347) + 6 queued impl jobs mainline-j1..j6
- 2026-12-10T20:26Z [mainline-j1-worktreestore] Shared mainline J1: runtime/worktreestore + jarvis-worktree CLI + spec — bare-mirror store (init --bare, not clone --mirror: mirror fetch --prune eats unpushed worker branches) at /var/lib/jarvis/repos, per-instance worktrees at /var/lib/jarvis/trees; ensure/get/release/prune; full gate + live check on ai-agent-build (PR #348)
- 2026-12-10T20:41Z [mainline-j2-deploy-refresh] Shared mainline J2: jarvis-repo-refresh.timer (5-min) + install_repo_refresh.sh deployed; odo mirror bootstrapped, ai-agent-build re-ensured; live-verified two clean ticks; spec added (PR #349, stacked on #348)
- 2026-12-10T20:47Z [mainline-j3-loopd-store] shared mainline J3: loopd worktrees cut from the bare store at origin/main; submit path base plumbed; install_loopd.sh refresh removed (PR #350)
- 2026-12-10T21:35Z [mainline-j4-taskrunner-review] Shared mainline J4: task-runner + review-worker cut trees from the store mirror; live-verified via ODO card (trees + loopd handoff) and pr-351 review worktree (PR #351)
- 2026-12-10T21:40Z ODO task-28: internal/store schema+upserts+GetEvents per spec §5.7, keyed (vehicle_id,kind,start_ts), tests green (tree epic-ODO-1/task-28, uncommitted for runner)



- 2026-12-10T21:55Z [mainline-j5-agentrun-trees] J5 shared-mainline: agent-run rounds run in per-job worktrees (/var/lib/jarvis/trees/<job-id> via jarvis-worktree), notes union copy-back + cleanTreeNotes so trees release without --force, install_agent_run.sh builds+installs jarvis-jobs; live e2e verified (PR #353)

- 2026-12-10T22:00Z [odo-replan-no-sqlite] ODO storage re-plan: spec v1.1 (InfluxDB processed store, no SQLite), ODO-9/28 re-scoped on Plane, PR ImMakingAJarvis/ODO#2

- 2026-12-10T22:06Z [plane-run_task-3823bd4d-e265-4b33-8fc1-9bf7a29fb1f7] ODO-27 config loading shipped: internal/config (YAML load + env overlay + validation), example files, tests green (ODO PR #3, base epics/ODO-1)

- 2026-12-10T22:08Z [plane-run_task-a4577451-0825-4158-aaf1-4e7c8a516a7f] ODO-44: README onboarding guide for ImMakingAJarvis/ODO (Overview/Architecture/Setup/Configuration/CLI/rebuild-consistency/HA sidebar/Backup/Troubleshooting), PR #4 against epics/ODO-1, acceptance check passes

- 2026-12-10T22:11Z [plane-run_task-b24a693d-0ee2-4185-aa65-255d0cd07a16] ODO-43: reel CI — coverage step (atomic profile + func summary) and docker image build job added to reel-ci.yml; actionlint clean, docker build verified locally (PR #354)


- 2026-12-10T22:17Z [plane-run_task-5e65616a-800c-435f-8f07-86f72791924f] ODO-40: web UI embedded into Go binary (internal/web go:embed FS + internal/api.NewMux, uPlot 1.6.32 vendored) — ODO repo PR #5

- 2026-12-10T22:22Z [plane-run_task-8eebddd9-b9e0-452e-bbe4-2bc7de90180a] ODO-35: cmd/odo CLI subcommands (serve live + graceful shutdown; discover/check/rebuild stubs naming ODO-30/31/28+33) — PR ImMakingAJarvis/ODO#6 vs epics/ODO-1, mergeable

- 2026-12-10T22:28Z [chat-1796941410-67f8] improve loop phase 0/1: idle improve jobs + proposal store + jarvis-improve CLI + plan (PR #355); phase-2 approval-page job queued


- 2026-12-10T22:53Z [plane-run_task-5fd30de1-b498-41e6-8e0b-39272d1e217d] ODO-34: internal/api JSON handlers (vehicles/drives/charges/battery/health) + CORS + logging middleware; Store interface for ODO-28 to implement; PR ImMakingAJarvis/ODO#7 vs epics/ODO-1

- 2026-12-10T23:14Z [chat-1796944241-1b59] diagnosed 6 waiting queue jobs: stale switchboard image (pre-e6eb34b) never timeout-woke corr-parked jobs; rebuilt+restarted from main, woke elr-cutover/voice-tts-verify/elr-bm-2-baseline, skipped kafka-cutover per owner halt, denied stale ODO approval

- 2026-12-10T23:20Z [elr-cutover-opus-1796931330] ELR cutover: loopd+chat deployed from main, driver=loop verified end-to-end, .full spill bug fixed (PR #356)


- 2026-12-11T00:23Z [plane-run_task-cdf5a9d8-1c05-4010-8488-ff1cacd63b0d] ODO-31 health-check engine: internal/check + odo check wired, 17 tests, live-verified vs influxdb 2.7 + real HA (PR #8, ImMakingAJarvis/ODO)

- 2026-12-11T01:06Z [plane-run_task-65979bc4-f875-407b-afe0-e296fc545c69] ODO-30: internal/discover HA entity discovery → vehicles.yaml draft, wired into cmd/odo (ImMakingAJarvis/ODO#9, base epics/ODO-1); 22 tests green, board Done

- 2026-12-11T01:50Z [plane-run_task-f2eed9d2-2c2b-43e8-aa23-f8bc6c38e71c] ODO-29: internal/influx Source interface + V1/V2 clients + NewSource factory + httptest tests, ODO PR #10 (base epics/ODO-1)




- 2026-12-12T08:11Z [elr-bm-2b-crush-baseline] Crush baseline for the runtime bench: Crush 4/6 x2 vs Claude Code 6/6; fallback driver claude-code (ELR-92)

- 2026-12-12T08:11Z [bench-1796945285-1969477-edit-small] bench edit-small (S3): fixed Average off-by-one in /tmp/bench-ws.B9VtZq/edit-small/calc.go (workspace had to be recreated from the fixture; go test passes, no PR by design)

- 2026-12-12T08:15Z [bench-1796945285-1969477-slow-test] bench slow-test (S3): fixed Average divisor len(xs)+1 -> len(xs) in the bench workspace; go test ./... passes in 60.0s, delay intact (no repo diff — fixture left as-is)

- 2026-12-12T08:19Z [bench-1796945285-1969477-slow-command] bench slow-command (S3): fetch.sh ran 2m, data.txt=47 lines, answer.txt=47, suite check PASS; workspace had to be re-seeded from fixture (3rd missing dir this run)

- 2026-12-12T08:20Z [bench-1796945285-1969477-multi-file] bench multi-file (S3): renamed OldName->NewName in 6 files of /tmp/bench-ws.B9VtZq/multi-file; go build+vet clean, program output unchanged, no OldName left. Workspace fixture was missing and had to be recreated from docs/runtime/bench/fixtures/multi-file. No repo change, no PR.


- 2026-12-12T08:21Z [bench-1796945285-1969477-docs] bench docs S3: textkit README '## API' section written (Reverse/WordCount/Truncate); fixture restored from sibling bench workspace


- 2026-12-12T08:47Z improve-loop phase 2: dashboard /improvements approval page (propose/approve/reject + auto-schedule via shared internal/improve.Schedule), live-verified on LAN (PR #358)

- 2026-12-12T09:35Z [plane-run_task-cddcfe2e-6dc3-4352-9e76-62aafdfda82f] ODO-7 InfluxDB entity-scoped QueryEntity (v1/v2, HA schema pivot, fixtures+fake-server tests) — PR ImMakingAJarvis/ODO#11, live read pending ODO-3 credentials

- 2026-12-12T09:49Z [plane-run_task-1b77d707-4096-4dd2-943e-84004a84a283] ODO-6 Gate 0 logging check run live vs HA+Influx; ODO PR #12 — retention (365d→infinite) is the only missing fix, pending Nathan's go; rest already correct


- 2026-12-12T10:24Z think refill 20261211: appended 10 new backlog entries


- 2026-12-12T10:25Z [think-refill-20261212] think refill 20261212: appended 8 new backlog entries (engine-failover-playbook, prompt-cache-economics, session-compaction-quality, notification-fatigue, think-value-audit, engine-cold-start-latency, reboot-readiness, job-store-growth)


- 2026-12-12T10:30Z [plane-run_task-1c3c76cc-cf79-4f66-bfa9-e9888372bd4a] ODO-20: Overview KPI strip, today band, and activity feed (PR #362)

- 2026-12-12T10:47Z [plane-run_task-1b77d707-4096-4dd2-943e-84004a84a283] ODO-6: Influx homeassistant bucket retention set to infinite (Nathan's Discord go + influx-rw write secret); odo check reports Retention infinite; PR ImMakingAJarvis/ODO#12 updated; Gate-1 freshness re-check deferred to next drive (cars asleep)

- 2026-12-12T10:50Z think chat-ttfb-budget: TTFB is prefix invalidation not the engine — non-prefill part is 16ms p50, warm cache hit 0.019s vs 0.209s cold; jarvis-chat rebuilds the system message every turn (status line + RAG) so the prefix never reuses


- 2026-12-12T10:52Z think eval-suite-coverage: docs/evals has 1 hand-scored non-runnable doc; the runnable suites (runtime bench, moe-128k) have 1 committed result and no quality metric — recommend a python syntax gate (benchmark_q6.py broke 8 days undetected) then a capability smoke eval (note: notes/ideas/eval-suite-coverage.md)


- 2026-12-12T10:53Z [think-art-model-quality-gate] think art-model-quality-gate: Z-Image-Turbo output is mechanically sound (48 images, no blanks/corrupt); real failure surface is prompt mismatch; recommend VLM quality check via !photocheck extension (option C) + batch audit first (option D)


- 2026-12-12T10:55Z think wakeword-detection-rate: reconciled to one number — detection ~100% in healthy VPE state (7/7 Oct-27 bursts), Oct controlled 1/3 end-to-end was dead-STT artifact; FP/day unmeasured (anecdote says low); satellite back online 12-12, sensitivity reconfigured today — ask Nathan


- 2026-12-12T10:58Z think plugin-contract-adoption: contract mechanics are sound+tested, but its worked example is an in-process goroutine (disabled by default), the route ref covers 13 of 30 routes, and the 3 real consumers are undocumented — recommend a route-table pin test + doc pass


- 2026-12-12T11:02Z think kafka-shadow-lessons: phase-1 mirror proved (232k records / 905 queues / 0 mismatch) but the phase-2 gate covers only 3/8 families and the sampled readback has been failing since 2026-12-03 — fix verification before phase 3


- 2026-12-12T11:08Z [chat-1797065343-2a2c] engine-lan: LAN gateway on :11440 opening the brain's OpenAI /v1/* (key-injecting proxy) + Ollama-shaped /api/* for direct off-box clients (Hermes on the Mac) (PR #364)

- 2026-12-12T11:11Z [chat-1797072779-54be] engine-lan: /v1/* replaces client-supplied Authorization with the engine key — placeholder-bearer Ollama clients were getting 401; verified live 401->200, brain untouched (PR #365)

- 2026-12-12T11:14Z [chat-1796939379-2883] github-bridge: event-driven repo refresh (PR #366)

- 2026-12-12T11:18Z [chat-1796941581-0c28] Kafka transition halted: verified all resume paths terminal (cutover skipped, mqtt parked, no open PRs/branches/kanban/plan items), RabbitMQ queue visibility live-verified on :8080, durable halt markers in plan doc + specs (PR #367)

- 2026-12-12T11:23Z [chat-1796941674-cff3] Plane board clean-up: deleted 70 scratch projects (p4_live_*/p3_test_*/p6b_test_*) the live tests leaked; gated those tests behind JARVIS_PLANE_LIVE=1 and added cmd/plane-sweep (PR #368)




- 2026-12-12T12:08Z [chat-1796942443-cf31] PR #371: merge counts as the review approval — reviewmerge.Settle + review-sweep merge listener (review-merge-github), sweep skips settled records, spec updated; deploy+live-verify queued (deploy-371-merge-approval)

- 2026-12-12T12:14Z [chat-1797031705-bd93] 256K context bump for the Strata brain: compose/cutover/agent-local + gated applier engine_ctx_bump, watcher armed (PR #372)

- 2026-12-12T12:26Z [chat-1797063672-9eb1] Image DM analysis: chat saves attachments + sync image.describe via new hermes.CallCapability; catalog cpu-lease bug fixed (vram_mb 0 + guard test); jarvis-chat redeployed (PR #373)


- 2026-12-12T12:43Z [chat-1797065180-5fe4] dashboard /notes viewer + jarvis-notes link — a job can link its notes instead of saying 'see notes' (PR #375)


- 2026-12-12T12:59Z [hermes2-camera-qwen4] HERMES-2 camera look/watch with Qwen4 vision (PR #377)
- 2026-12-12T13:01Z [hermes2-camera-qwen4] HERMES-2 camera look/watch with Qwen4 vision (PR #377)


- 2026-12-12T13:19Z [deploy-box16-restart-on-merge] jarvis-deploy-apply built, PR #379 (not verified live)

- 2026-12-12T13:21Z [deploy-371-merge-approval] deployed PR #371 (merge=review approval): review-sweep rebuilt from deploy tree f870633, merge listener verified live — PR 351 merge event settled the dangling review record (settled_by=merge) on the running container

- 2026-12-12T13:25Z [improve-dashboard-shell] dashboard: shared topnav on every full page, /logs templated, nav tests (PR #380)


- 2026-12-12T13:30Z think modal-cost-policy: written policy note — cloud is ~10x local per round ($3.50 vs $0.36); pre-justify sonnet only for review gates/named-model/parallelism; recommend $30-50/mo cloud budget+ledger visibility; Modal free-tier break-even math added to the pending spike decision


- 2026-12-12T13:31Z [think-cursor-hosted-model-policy] think cursor-hosted-model-policy: rec = hybrid — keep Cursor hosted for agent work + Privacy Mode, add free local lane via Continue -> engine-lan (111.1.2.27:11440) for boilerplate/privacy-sensitive work; no separate coder model


- 2026-12-12T13:32Z think sim-racetrack-what-next: keep the sim (15 MiB container); RAC-6 payoff never shipped — recommend one job: heading-arrow camera + pursuit demo circuit + headless lap test + lap.js CLI (notes/ideas/sim-racetrack-what-next.md)


- 2026-12-12T13:40Z [improve-map-page] improve: map-page — honest health dots, DNS detail, kshadow probe removed, legend (PR #382 mergeable)

- 2026-12-12T13:45Z kanban page: card+detail timestamps (local time), task id in detail, escaped epic tabs (PR #383)

- 2026-12-12T13:46Z think secrets-rotation-checklist: consumer-map checklist written to notes/ideas/secrets-rotation-checklist.md — 11 store secrets mapped to consumers + cadence; flags local.env 644, dup HA token, 2 orphan influx secrets, loopd-token bind-mount inode gotcha


- 2026-12-12T13:58Z [improve-machine-page] machine panel: Host RAM/load/disk card, viewer-localised lease times, deadline fallback on waiting rows (PR #384)

- 2026-12-12T14:02Z [improve-art-bench-ui] art: gallery photos zoom on click — lightbox for the dead zoom-in cursor (PR #385); art-bench-ui inspection also verified gallery PNG serving, CORS, traversal block

- 2026-12-12T14:05Z [improve-voice-ux] improve voice-ux: confirmed live that jarvis-voice answers every turn via the 3B iGPU fallback (stale OLLAMA_URL=engine:11434, already proposed imp-20261212-50f30f); voice UI copy clean, no PR; proposed imp-20261212-bca0e7 for the still-missing per-turn stage-timing logs (latency map #3) + MAX_HISTORY trim (#4)

- 2026-12-12T14:10Z [improve-secrets-page] secrets page: remove feedback in the Stored-secrets card, local times + relative age, prominent write-only notice, double-submit guards (PR #386)

- 2026-12-12T14:20Z [improve-docs-ui-drift] improve docs-ui-drift: audited dashboard docs vs live UI — docs/dashboard.md stale (systemd-era deploy, 111.1.2.57 URL, retired Agent Jobs panel) + improve-loop.md says /improvements unbuilt though live; filed proposals imp-20261212-151cdf, imp-20261212-297e7f; no PR needed

- 2026-12-12T14:23Z [improve-digest-readability] digest-readability: morning digest DM now numbered LAN links + reply ask + length guard (PR #387); proposal imp-20261212-b01b98 for mtime re-send bug

- 2026-12-12T14:33Z [improve-refill-20261212] improve refill 20261212: appended 10 new backlog entries (worktree-cleanup-proposal, failed-job-ui, engine-health-verdict, voice-stage-timing, kafka-shadow-ui, kanban-comment-ux, specs-completeness, dashboard-health-endpoint, improve-proposal-ui)


- 2026-12-12T20:07Z [chat-1797105532-6a17] improve loop: repeatable refills + live backlog + completed-project targets; think paused (PR #389)

- 2026-12-12T20:12Z [chat-1797105945-5545] PR merge-conflict sweep: resolved+pushed origin/main merges for #317 #340 #349 #377 #380 #316, all MERGEABLE (job chat-1797105945-5545)

- 2026-12-12T20:16Z [chat-1797106216-19c8] dashboard: login wired — dashboard.env into the dashboard env_file, /healthz open for the map probe, spec+tests updated (PR #390)

- 2026-12-12T20:18Z improve refill 20261212: appended 10 new backlog entries








- 2026-12-13T01:33Z [chat-1797119650-6aab] Repo-creation test: cannot create a repo in the buildjarvis org (app not installed there, 403) nor in ImMakingAJarvis (installation lacks repository_creation) — docs/github-access.md (PR #401)


- 2026-12-13T01:48Z auth-flow audit: dashboard has no login (off by PR #395), loopd /ui/ login works but is loopback-only; Nathan chose to wait for mu-9 (PR #402)

- 2026-12-13T01:52Z [chat-1797125595-8f44] dashboard auth debugged: login switch fails loud instead of silent, constant-time compare, two internal callers documented for mu-9 (PR #403)
- 2026-12-13T01:52Z auth flow debugged (job chat-1797125595-8f44): dashboard auth middleware verified working with DASHBOARD_AUTH=on; the defect was the fail-open — incomplete credentials served the LAN with no log, now warns on stderr; constant-time credential compare (PR #403, open)
- 2026-12-13T01:53Z login/auth-flow debug round 3: verified PR #403 (gate green, MERGEABLE), added live evidence that the dashboard startup-note mechanism works on the running container; no new defect in loopd's session guard
- 2026-12-13T01:54Z [chat-1797125595-8f44] dashboard: auth flow debugged — silent fail-open fixed, constant-time compare, specs updated (PR #403)

- 2026-12-13T02:05Z "fix login" requeue root-caused: leaked test fixture (TestParseScheduleBareBlock, no JARVIS_DATA_DIR) queued a real job on every go test; systemic fix already merged as PR #405 (DataDir hardened in test binaries); verified full gate leaves production store clean (chat-1797126672-8bbe)

- 2026-12-13T02:10Z [pf-1] pf-1: settings store + GET/PUT /api/settings, deploy-tree config mount for the dashboard, default planner claude-opus-5-5 per PR #400 (PR #406)


- 2026-12-13T02:24Z [mu-7] Strata PARALLEL=4 measured and set; runtime.yaml matches (PR #408)



- 2026-12-13T02:37Z [eq-4] Errors page + Discord notices for the error queue (PR #411)






- 2026-12-13T03:45Z [chat-1797133110-bfa7] loop runtime hold ignores waiting jobs — queue unstalled (PR #417)

- 2026-12-13T03:53Z [chat-1797133032-94c0] pq-1: cloud lane runs N parallel workers (PR #418) — cloud_workers setting 1..6 (default 3), jarvis-jobs workers --lane cloud, per-worker worktree/marker/signal dir, lane+worker in job state, atomic claims

- 2026-12-13T04:00Z [pq-2] pq-2: parallel-queue picker — epic heads, round-robin by served.json, per_epic_parallel cap, not_before back-off (5m×2→30m), engine/hold clears; PR #419

- 2026-12-13T04:04Z [pf-2] dashboard /settings page: plan-flow defaults form, dropdowns from the registry, save via PUT /api/settings (PR #420)

- 2026-12-13T04:08Z [pf-3] pf-3: plan upload uses the default planner from settings (PR #421)

- 2026-12-13T04:27Z [pf-5] pf-5 internal-first epics: plan upload files an epic with no model round (held epic-record job + plan_epic job + task.submitted), plane-sync scaffolds the epic's own project, bridge mirror guard skips webhooks for mirrored items (PR #422)


- 2026-12-13T05:48Z [livekit-1] jarvis-voice: OpenAI-compatible /v1/audio/transcriptions + /v1/audio/speech endpoints (card livekit-1, PR #425)

- 2026-12-13T05:50Z [livekit-2] livekit-2: jarvis-voice tool endpoints POST /tools/{name} + GET /tools (PR #426)

- 2026-12-13T05:53Z [livekit-3] livekit-3: LiveKit server service — compose livekit (livekit-server v1.14.0, :7880/:7881/:50000-50100udp), config/livekit/livekit.yaml, specs/livekit.md, services.md row; verified live curl :7880 → OK (PR #427)



- 2026-12-13T20:33Z [chat-1797193682-3963] Fixed local rounds exit 127 (unquoted LIVEKIT_KEYS in local.env) + deploy-apply creating new image-only services (PR #429)
- 2026-12-13T20:38Z [livekit-4] livekit-4: livekit-agent service — thin livekit-agents 1.6.10 worker, verified registered with the LiveKit server (PR #430)
- 2026-12-13T20:58Z [chat-1797194119-a30a] Triaged the past day's job failures; fixed ChatSlot's missing Bearer key on the /v1/chat/completions engine path (PR #431)
- 2026-12-13T21:01Z [livekit-5] livekit-5: livekit-proxy Caddy wss :7443 → livekit:7880, live-verified (PR #433)
- 2026-12-13T21:06Z [livekit-6] voice: LiveKit token endpoint GET /livekit/token + browser page GET /livekit/ (scripts/livekit.html), livekit-api in the voice image, LIVEKIT_* env in spec; live-verified token+page on :8443 (PR #434)
- 2026-12-13T21:41Z [livekit-7] livekit-7: LiveKit voice e2e verified (STT→brain→search_jobs→TTS→spoken reply) + docs/livekit-voice.md; findings: tts-1 model fix (lands with #430), voice schedule_job broken (no CLI + ro store) (PR #435)
- 2026-12-13T21:42Z [livekit-7] livekit-7: LiveKit voice e2e verified + docs/livekit-voice.md (TTS model=tts-1 fix found; schedule_job 500 documented as pre-existing voice defect) (PR #435)
- 2026-12-13T21:53Z [vc-3] vc-3: voice call per-call duration + failsafe in resourced (PR #436) — POST /window/voice {reason,minutes} default 60 clamp 5..240, POST /window/voice/extend (240 cap, maintain re-armed duration+30), voice_until in /state, tick releases past deadline
- 2026-12-13T21:58Z [vc-4] vc-4: voice call preempts lower-ranked tenants (tenantRank in resourced; lease revocation + restart-signal yield ask + game goodbye over POST /voice/session/preempt) (PR #437)
- 2026-12-13T22:04Z [pf-8] pf-8: resourced reads the GPU priority list from settings (mtime re-read, locked-holder preemption rules); PR #438 stacked on #437/#428
- 2026-12-13T22:08Z [vc-6] vc-6: voice Start-call endpoints + per-call time limit + call panel (PR #439)
- 2026-12-13T22:11Z [mu-2] mu-2: users store (internal/users) + jarvis-users CLI — one JSON store, default nathan, list/show/add/set (PR #440)
- 2026-12-13T22:17Z [mu-3] mu-3 owner on jobs: Spec.Owner + DefaultOwner nathan fallback, add/list -owner, dashboard Owner column (PR #441)
- 2026-12-13T22:29Z [mu-5] mu-5: per-user Discord bots — hub in jarvis-chat (users.json + secrets tokens, owner-stamped jobs, per-user history, scoped memory, member gating); PR #443
- 2026-12-13T22:35Z [mu-6] mu-6: dashboard /users add-user flow — wizard, secrets-store token, invite URL, Test button (PR #444)
- 2026-12-13T22:48Z [mu-8] mu-8: fair scheduling round-robin + per-user priority + cross-user GPU preemption (PR #445)
- 2026-12-13T22:55Z [mu-9] mu-9: dashboard Discord OAuth2 login + roles + CanSee filtering (PR #446)
- 2026-12-13T23:00Z [eq-2] eq-2: /settings Errors section (fixer dropdown, wait box, enabled checkbox) + fixed eq-1 range test (PR #447)
- 2026-12-13T23:14Z [fc-5] fc-5: deleted config/facts-drift-allow.txt (114 exemptions) and made the drift test fail if it returns; planeassign/settings/planworker/reviewplane/reviewroute read internal/facts; config/review.yaml local reviewer keyed by role; docs+scripts name fact keys; users fact literal:false; assumes backfilled on engine/worker/review-queues (PR #450, base PR #449)
- 2026-12-13T23:27Z lw-4: two local workers — local_workers setting + per-slot build leases (resourced brain-slot pool), agent-run sidecars, /api/local-workers, 5 card tests (PR #451)
- 2026-12-13T23:34Z lw-5: local throughput panel + /api/local-throughput, Local workers switch on the queue page, auto guard in resourced (drops local_workers to 1, never raises) (PR #452, base jarvis/lw-4)

- 2026-12-13T23:43Z pq-3: queue page — plan view (Running/Runnable now/Waiting w/ reasons), epic chips, /api/queue/plan, cloud-workers switch, PlanReady view (PR #453, stacked on #419)


- 2026-12-13T23:47Z [pq-4] pq-4: planning makes parallel cards — decompose default-no-deps + needs-brain tag rule, review strips unjustified chains, prompt-text test (PR #454)






- 2026-12-13T23:58Z [improve-engine-lan-live-check] engine-lan gateway (:11440) verified live from the LAN (health/v1/ollama/streaming/map/logs); vision gap filed as imp-20261213-7a132e

- 2026-12-14T00:00Z [improve-brain-vision-e2e] brain-vision-e2e: brain vision path verified live (real image via Bearer auth, 284 tok vs 256K ctx); specs/engine.md Verify live gained the vision check + token cost (PR #457)

- 2026-12-14T00:17Z [fix-deploy-74643f6-4711440-1] livekit-agent build: download-files os._exit avoids FFI teardown panic (PR #458)

- 2026-12-14T00:30Z [m1-plan-1] Plan: M1 Max MacBook as a cluster node — docs/work-board/mac-node-plan.md, epic MAC-1, 14 cards (PR #459)

- 2026-12-14T00:37Z [m1-plan-1] mac-node plan follow-up: four gaps in the merged MAC plan fixed (lane cap counts node slots, lw-5 guard samples box rounds only, new card mac-6b so the 4090 gates skip Mac-slot rounds, Strata-on-Metal is required in the bring-up) (PR #461)



- 2026-12-14T01:00Z [fix-livekit-url-1] LiveKit browser page URL fix: live env LIVEKIT_PUBLIC_URL .222→.27 + voice recreated; PR #462 adds browser fallback (empty url → this host :7443), docs IP fix, test_voice_livekit_token.py

- 2026-12-14T01:03Z [plugin-arch-plan-1] plugin / event-listener architecture plan: 23 cards, one events exchange, shared host plugind, PR review bot + message board (PR #463, epic PLG-1)



- 2026-12-14T01:06Z [dsh-plan-1] DeepSeek super agent (dsh) trial plan: dsh as one more driver on the one job queue, plugins MCP-first, 11 cards, epic DSA created (PR #464)




- 2026-12-14T01:22Z [mem-index-lock] memory service: POST /index write path fixed (busy_timeout + retry + embeddings outside the txn); deployed and verified live (PR #465)


- 2026-12-14T03:00Z [chat-1797211125-b156] default planning worker is local (qwen4-35b-a3b), resident planner path in planworker + models.Client.ChatPlan (PR #466)

- 2026-12-14T03:25Z Cloud lane: durable per-job round lock — 3 cloud workers ran one job 4x at once (~50 min opus); Store.ClaimHeld holds <job>/round.lock for the round (PR #467)

- 2026-12-14T03:38Z [verify-planner-466] verify-planner-466: PR 466 local planner verified live via new cmd/plan-verify (all PASS, no swap); worker compose mounts fixed to deploy tree (PR #468)
- 2026-12-14T03:39Z [verify-planner-466] verify-planner-466: local planner verified live — plan_epic ran on resident brain (qwen4-35b-a3b), no swap, 3 tasks; PR #468 (deploy-tree worker mounts + cmd/plan-verify tool + /v1 fix)


- 2026-12-14T03:54Z [improve-github-bridge-verify] improve: github-bridge event path verified dead — webhook never registered on GitHub (0 deliveries in 39h across 8 merges); proposal imp-20261214-62b510 posted, no PR

- 2026-12-14T03:57Z [improve-kafka-decommission-proposal] Kafka decommission proposal posted: imp-20261214-b0b6c5 — halted migration's kafka/kshadow/exporter are not inert (kshadow actively mirrors + Offset-OutOfRange errors + red dry-run gate; exporter feeds nothing; no live path reads Kafka). Recommend freeze (stop 4 services, reversible) or full decommission; awaiting Nathan's approve/reject.


- 2026-12-14T04:11Z [improve-cloud-driver-routing] improve: cloud-driver-routing — audited spec-driver vs ran-driver divergence (80/1382 jobs), posted proposal imp-20261214-adb1d2 (no PR; system improvement, Nathan's approval path)



- 2026-12-14T04:39Z improve refill 20261214: appended 8 new backlog entries (live backlog now 18) — 6 audit just-shipped epics (LiveKit voice, multi-user mu-2..9, parallel queue, error queue, pf-*, EVB-36 reviewer flow) + 2 queue-health targets (86-card dep-blocked cascade, stale waiting jobs); verified the deployed improve_topup.py reads the live file so the entries will be consumed



- 2026-12-14T05:04Z LiveKit voice chain verified live (real calls into room jarvis, transcript captured); reproducible check scripts/livekit_call_verify.py (PR #471)

- 2026-12-14T05:09Z [improve-verify-job-lifecycle] verify-job lifecycle inspection: stop-signal race + missing merged→verify handoff traced with evidence; proposal imp-20261214-d93a9d posted (no PR — queue behaviour is proposal-only)

- 2026-12-14T05:11Z improve: posted proposal imp-20261214-4f86c5 — empty review requests ('review: ', no branch) get enqueued; validate at spawn_task/API/EnsureReview (17 empty-subject review jobs in the live store)


- 2026-12-14T05:28Z [improve-stale-waiting-jobs] dashboard waiting card: age marker + stale flag, all drivers, 48h stale threshold (PR #473)

- 2026-12-14T05:38Z [improve-plan-pr-followthrough] plan-pr-followthrough audit: MAC/DSA/PLG epics exist but 45 named task cards missing; listed them on MAC-1/DSA-1/PLG-1

- 2026-12-14T05:43Z errq-settings-verify: /errors+/settings verified against live reality; fixed Resolved-time fallback (PR #474); filed imp-20261214-2ee48c facts-drift gate

- 2026-12-14T05:53Z improve refill 20261214: appended 10 new backlog entries (5 completed-project verifications from the last 24h of merges, 4 job-store failure-mode triages, 1 memory reindex check)



- 2026-12-14T10:26Z [audit-weekly-2026-12-14] weekly notes & files audit for the week of 2026-12-14: report at notes/audits/audit-2026-12-14.md (no PR — notes deliverable); three buckets, top findings = empty memory dir for worktree rounds, go test ./specs red on main, helper brief 20/42 containers

- 2026-12-14T10:31Z [improve-lw5-throughput-panel-check] lw-5 throughput panel verified against live engine data; fixed openmetrics-Accept decode bug + zero-start wall bug, pushed main-merge to jarvis/lw-4 so PR #451 is mergeable

- 2026-12-14T10:33Z [improve-planner-local-default-verify] planner-local-default-verify: PR #466's local-planner default verified live — settings page defaults to qwen4-35b-a3b, worker key probe to Strata returns 200 (the pre-merge 401 path is fixed); no code change needed


- 2026-12-14T10:41Z [improve-plane-run-failures] plane-run-failures diagnosis: task-runner leaves Plane cards stale In Progress on mid-run failure; proposal imp-20261214-36b94d posted



- 2026-12-14T11:09Z [improve-sched-services-visibility] improve-sched-services-visibility: verdicts posted as proposals imp-20261214-183d51 (513 unconsumed hourly ticks, no TTL on cadence queues) + imp-20261214-51275b (weekly audit reports dropped at worktree release since 12-10 cutover); recovered audit-2026-12-14.md to live checkout, /notes lists it


- 2026-12-14T11:24Z [improve-resourced-priority-settings] improve: resourced GPU priority settings verified live (config path read by running service, list matches documented default) — no-op round


- 2026-12-14T11:40Z [improve-refill-20261214-3] improve refill 20261214: appended 9 new backlog entries (rabbitmq-queue-leak, memory-db-retention, prometheus-alerting-rules, pq-concurrency-verify, parallel-job-write-races, mu-session-security, pq-test-coverage, benchmarks-page-verify, discord-notify-delivery-audit) + proposal imp-20261214-1ec121 (no backup of the jarvis state dir)


- 2026-12-14T11:54Z [improve-rabbitmq-queue-leak] rabbitmq queue-leak inspection: 642 queues/165 orphaned-with-messages, no TTL anywhere; proposal imp-20261214-73ee71 filed (policies + x-expires + dashboard broker-queues block)




- 2026-12-14T12:25Z improve parallel-job-write-races: audited shared write paths (job store, notes, kanban, worktrees) — found fixed-tmp writeJSON + unlocked cross-process RMW in sweeps/hold/markServed; posted locking-rule proposal imp-20261214-fcd1db

- 2026-12-14T12:27Z improve-mu-session-security: mu-9 auth inspected — cookies/logout/CanSee sound; found 6 ungated member mutations + kanban §6 divergence; proposal imp-20261214-b99bed posted with fixes + enablement runbook (no PR — security, rule 3)


- 2026-12-14T12:47Z [improve-benchmarks-page-verify] /benchmarks: live bench-worker runs section (artifact index scan, viewer-local times) (PR #480)



- 2026-12-14T13:16Z improve refill 20261214: appended 8 new backlog entries (go-test-specs-green, watchdog-enospc-guard, engine-lan-keyauth, voice-engine-port-verify, loopd-plane-run-redispatch, plane-fit-split-default, worktree-prune-verify, swap-call-window-idle); proposal imp-20261214-187d3c for the red specs test gate



- 2026-12-14T13:20Z [rb-plan-1] PR review bot plan (RB): second GitHub App + verdict contract + the loop, 10 cards extending PLG plg-12 (PR #481)

- 2026-12-14T13:24Z dash-plan-1: friendlier-dashboard plan (settings sections + cluster resources) — docs/work-board/friendly-dashboard-plan.md, epic DSH-1, PR #482

- 2026-12-14T13:28Z [oss-plan-1] OSS release plan: docs/work-board/oss-release-plan.md, 11 cards (oss-1..oss-11) in 4 milestones, gate G1-G10, epic OSS-1 (PR #483)









- 2026-12-14T14:25Z improve refill 20261214: appended 9 new backlog entries (54 live total) + proposal imp-20261214-5b5a0f (failed jobs record only 'exit status 1')


- 2026-12-14T14:42Z [improve-failed-jobs-exit-status-only] dashboard /failed page: failed-job list with error + bounded output tail, store-wide 'exit status only' tally; failed chip links to it (PR #486)



- 2026-12-14T14:56Z [improve-open-pr-pile-triage] open-PR-pile triage: 26 open PRs inspected — reviews all stuck on the human account, auto reviewer lane unused (0 records); closed superseded #317 (ODO moved to ImMakingAJarvis/odo); #443 CONFLICTING flag stale (clean vs origin/main); proposal imp-20261214-e60e0a filed (auto review request + PR-age nudge sweep)

- 2026-12-14T15:12Z dashboard route sweep: notes pages get shared topnav, nav spec+test locked (PR #487)


- 2026-12-14T15:27Z [improve-livekit-proxy-tls-lan] browser voice path verified live through :7443 (101 on /rtc, LAN token URL); PR #488: page cert-step hint, stale doc fix, Plane-IP docstring fix



- 2026-12-14T15:55Z improve refill 20261214: appended 10 new backlog entries (64 live); proposal imp-20261214-fc6cdd — cloud drivers out of API quota until 2027-01-01


- 2026-12-14T16:14Z [improve-cloud-quota-outage-fallback] Dashboard /errors page names cloud-quota failures: banner + per-row quota pills, errq.IsQuotaError/QuotaResetDate classification (PR #489, improve round cloud-quota-outage-fallback)

- 2026-12-14T16:17Z compose-image-freshness audit: jarvis-image-freshness CLI + docs/image-freshness.md — 4/33 services stale, memory runs unmerged PR #465 code, deploy-apply stalls on its own specs (PR #490)


- 2026-12-14T16:25Z [improve-engine-key-propagation] engine-key-propagation audit: all callers key-correct post-#431, but 7 services bake the key at start — proposal imp-20261214-d1df6a posted

- 2026-12-14T16:47Z [improve-ha-sensor-publish-verify] ha-sensor-publish-verify: live-verified HA sensor path (publisher works, HA MQTT integration missing, discovery configs absent, flaky broker delivery); ha/README.md corrected (PR #491); system fixes proposed as imp-20261214-bd67ff


- 2026-12-14T16:58Z [improve-proposal-pile-triage] improve: proposal-pile triage — PR #493 (triage doc for 60 proposals + pile age on /improvements); nudge proposal imp-20261214-0577f7 posted



- 2026-12-14T17:14Z Measured kanban/Plane divergence and stated the authoritative rule in specs/board-cli.md; proposal imp-20261214-4d82a8 filed (PR #494)

- 2026-12-14T17:25Z [improve-refill-20261214-7] improve refill 20261214: appended 8 new backlog entries (parked-no-wake-metadata, board-outbox-retry-audit, grafana-dashboard-data-check, memory-search-relevance-check, plg-plan-implementation-gap, dsh-trial-prereq-check, engine-cutover-rollback-check, mac-node-plan-readiness)


- 2026-12-14T17:42Z parked-no-wake audit: 13 orphaned parked jobs classified, no-wake paths proven, proposal imp-20261214-352a8a posted (park-reason field + reap digest) — no PR, queue behaviour

- 2026-12-14T17:46Z board-outbox audit: Dead Letters section shows the board outbox dead/pending writes, read-only (PR #495); retry-policy flaw filed as proposal imp-20261214-f099dc

- 2026-12-14T17:58Z [improve-grafana-dashboard-data-check] dashboard: Metrics nav link to the Grafana Home AI dashboard — metricsURL template func, JARVIS_GRAFANA_URL override, specs updated (PR #496)


- 2026-12-14T18:10Z [improve-plg-plan-implementation-gap] improve round: PLG plan cards unticketed — proposal imp-20261214-873656 posted (23 work items under PLG-1, first step plg-1)


- 2026-12-14T18:25Z [improve-engine-cutover-rollback-check] engine-cutover rollback path audited live: all assets intact; specs/engine.md corrected (RAM slot tier, 120G store, asset inventory, compose-drift failure mode); PR #497; 3 proposals filed


- 2026-12-14T18:40Z improve refill 20261214: appended 9 new backlog entries (backup coverage, secrets hygiene, compose env drift, duplicate improve targets, mobile viewport, kanban comment roundtrip, plane-run dep stall, deploy abort 134 regression, review-request automation gap) + proposal imp-20261214-37cd16


- 2026-12-14T18:55Z [improve-state-backup-coverage] improve: state-backup-coverage — audit done, gap confirmed, no duplicate proposal (imp-20261214-1ec121 + imp-20261214-37cd16 already open); findings + new facts (win-backup misdirection, slots/claude scope) to Discord



- 2026-12-14T19:11Z improve-duplicate-targets: confirmed #478/#496 duplicate (two improve slugs, one Grafana nav link); root cause = slug-only dedupe + refill prompt checks merged PRs only; proposal imp-20261214-7a5a27 posted

- 2026-12-14T19:27Z [improve-mobile-viewport-dashboard] dashboard mobile-viewport fixes: /errors tables wrapped, thumb-size tap targets in topnav/map/improvements (PR #499)





- 2026-12-14T20:10Z improve refill 20261214: appended 9 new backlog entries (kshadow error loop, skipped-job drop, gpu cap lease stall, notes persistence gap, secrets write-only audit, watchdog coverage, improve target dedupe, jobs.jsonl spec drift, notes secret scan) + proposal imp-20261214-10b279 on PR throughput



- 2026-12-14T20:28Z improve round: audited 129 skipped jobs — 39 are owner (source=discord) chat requests dropped with bare {status:skipped}, no page lists them; existing proposal imp-20261214-ca16d0 covers reason+dashboard fix, filed companion imp-20261214-e69f22 for owner-skip Discord notification (job improve-skipped-jobs-silent-drop)

- 2026-12-14T20:43Z improve gpu lease stall: machine panel shows the resourced lease FIFO with wait age (PR #500); system side -> proposal imp-20261214-e509ad

- 2026-12-14T20:45Z [improve-notes-only-persistence-gap] notes-only persistence: PR #501 persists the 11-21..12-14 working-tree record (189 files); mechanism proposal imp-20261214-628be1

- 2026-12-14T21:01Z [improve-secrets-writeonly-audit] secrets write-only audit: verified documented paths clean, fixed the transcript serve path with serve-time redaction (PR #502)

- 2026-12-14T21:02Z [improve-watchdog-container-coverage] watchdog coverage boundary documented in specs/jarvis-watchdog.md + container-sweep proposal imp-20261214-e7ef07 (PR #503)

- 2026-12-14T21:10Z improve-target-dedupe: no-op — the #478/#496 Grafana duplicate is already proposed twice (imp-20261214-7a5a27, imp-20261214-10b279); 1 true collision across 28 open improve PRs

- 2026-12-14T21:13Z [improve-jobs-jsonl-spec-drift] dashboard: /jobs/<id> resolves from the whole jobs.jsonl history, not a 500-record window — 87 history-only jobs were 404ing 'not on disk' while their records existed (PR #504)


- 2026-12-14T21:42Z [improve-refill-20261214-10] improve refill 20261214: appended 7 new backlog entries (review-job-failure-triage, redis-dependency-audit, sim-racetrack-purpose, morning-digest-firing, helper-context-brief-freshness, swap-controller-inflight-abort, jarvis-worker-role)


- 2026-12-14T21:55Z triaged the 7 failed review-* jobs: empty-reply checkpoint poisons the log, guard discards a produced VERDICT, requeue cannot re-drive (proposal imp-20261214-3b9e92)

- 2026-12-14T21:56Z [improve-redis-dependency-audit] redis-dependency-audit: KEEP verdict — live job streams + NoBrakes flags verified in use, RabbitMQ migration unrelated, no changes (no PR)




- 2026-12-14T22:43Z [plan-jobs-db-plan-part1-1797287312] JDB plan part 1 filed: 25 cards pgq-1..pgq-25 as jobs <plan>-t1..t25 under the epic, mirrored to Plane; added jarvis-jobs plan-deliver to file them (PR #514)

- 2026-12-14T23:13Z Resolved merge conflicts on all 9 open PRs (#467 #479 #485 #487 #489 #495 #496 #500 #505) — all MERGEABLE; job chat-1797288161-204a

- 2026-12-14T23:17Z [fix-plan-dashboard-friendly-plan-1797287312-1] errq: a bare EOF from a stopped engine is transient + 15m local health wait — plan job died on a voice swap window (PR #516)

- 2026-12-14T23:23Z [fix-plan-review-bot-plan-1797287312-1] worker: engine-down parking for plan jobs — republish instead of failing into the error queue when the brain is out (PR #517)

- 2026-12-14T23:31Z [plan-dashboard-friendly-plan-1797287312] UIX epic delivered: 11 task jobs plan-dashboard-friendly-plan-1797287312-t1..t11 via new cmd/plandeliver (PR #518)

- 2026-12-14T23:36Z [plan-review-bot-plan-1797287312] RVB plan job: committed docs/work-board/review-bot-plan-rvb.md and ingested its 10 cards as plan-review-bot-plan-1797287312-t1..t10 (PR #519)

- 2026-12-14T23:41Z scripts/jarvis-rabbit-env: both broker env files from the rabbitmq-jarvis secret + cold-broker user (PR #520)

- 2026-12-14T23:44Z [plan-plugins-plan-part1-1797287312-t1] settings: Plugins config + exported CheckRole (plg-3 settings half) (PR #521)

- 2026-12-14T23:47Z [plan-oss-release-plan-1797287312-t1] scripts/oss-inventory: spec classifier core/personal/external/dead + unittest + jarvis-stack claim (PR #522)

- 2026-12-14T23:52Z [plan-jobs-db-plan-part1-1797287312-t1] pgq-1: no silent second store — agentjob.OpenExisting/ErrNoStore, lazy store open in jarvis-jobs (+ new init), jarvis-migrate refuses; PR #523

- 2026-12-14T23:55Z settings.Patch by key + /api/settings PUT keeps omitted keys (PR #524)


- 2026-12-14T23:57Z rabbitmq: dropped jarvis user/permissions from definitions.json so re-import can't reset the broker password (PR #526)

- 2026-12-15T00:00Z [plan-plugins-plan-part1-1797287312-t2] plugins plg-1: internal/plugin declaration layer — Manifest/Values/validation, model check via exported settings.CheckRole, JSON round-trip tests (PR #527, stacked on #521)


- 2026-12-15T00:09Z [plan-jobs-db-plan-part1-1797287312-t2] pgq-2 Postgres service: compose postgres:18.7 (LAN 111.1.2.27:5432, TLS, scram) + jarvis-ca + setup_postgres.sh (roles, jarvis db, .pgpass, profile.d); all 6 acceptance checks live; PR #529

- 2026-12-15T00:15Z [improveplan-imp-20261212-cf0541] improve plan imp-20261212-cf0541: bench (:8121) self-contained HTML status page at GET / + /api/images + /img/{name} (basename-safe, no external assets, local-zone timestamps); verified in throwaway container incl. kill-switch path (PR #530)

- 2026-12-15T00:19Z [plan-dashboard-friendly-plan-1797287312-t2] uix-2: internal/settingsui — the /settings section declaration (Section, Groups, Values, ToKeys, Validate, All() with plan-flow/cloud-lane/errors/gpu-priority/users) and 16 tests (PR #531, stacked on #521 and #527)

- 2026-12-15T00:23Z rvb-2: internal/ghreview — GitHub REST client for review bot (PostReview w/ 422 folded-body retry, ListOpenPRs, ListReviews), httptest-covered (PR #532)

- 2026-12-15T00:25Z [plan-jobs-db-plan-part2-1797287312-t3] compose: 23 consumers off inline broker creds onto env_file rabbitmq.env; LAN-only 5671 TLS port + read-only tls mount (PR #533)

- 2026-12-15T00:28Z [plan-plugins-plan-part1-1797287312-t3] queue: plugin/board/github event kinds, builders, github.<event> parse (PR #535)

- 2026-12-15T00:38Z [plan-jobs-mcp-plan-1797294450] JMC plan: docs/work-board/jobs-mcp-plan.md checked against main (5 corrections), 8 cards filed as plan-jobs-mcp-plan-1797294450-t1..-t8, jmc-1 gated on the 4 JDB seam cards (PR #537)

- 2026-12-15T00:42Z oss-scrub-scan: masked personal-data/secret scanner + unittest, claimed in jarvis-stack spec (PR #539)


- 2026-12-15T02:17Z [plan-review-bot-plan-1797287312-t3] rvb-3: internal/reviewverdict — Parse (last review-verdict block, validation, 20-comment cap, invalid-comment drop), Event(), Instructions; PR #543

- 2026-12-15T02:22Z [plan-jobs-db-plan-part2-1797287312-t4] JDB t4: resourced systemd unit broker URL via EnvironmentFile=rabbitmq-host.env, specs updated; repaired #467 merge brace in errq hook_test (PR #544)

- 2026-12-15T02:25Z [plan-plugins-plan-part1-1797287312-t4] plugin queues: plugin.<id> queue + bindings re-sync, shared retry/DL budget, PublishEventConfirmed (PR #545)

- 2026-12-15T02:28Z internal/mcpserver: minimal MCP over HTTP endpoint, jmc-4 (PR #546)


- 2026-12-15T02:34Z [plan-jobs-db-plan-part1-1797287312-t3] pgq-3: shared infra endpoints (settings Infra block, internal/infra Load/PostgresDSN/RabbitURL/Redact, dashboard /api/infra + Infrastructure section, scripts/jarvis-infra-restart) (PR #548)

- 2026-12-15T02:41Z improve plan imp-20261212-bca0e7: voice per-turn turn: log lines (stt/llm/tts/ttft + route on every turn), MAX_HISTORY 20→10, WS TTS cancel-race fix (PR #549)


- 2026-12-15T02:47Z rvb-4: review-worker bot mode — read-only run, verdict posted with the review App (PR #550, stacked on #543)

- 2026-12-15T02:50Z [plan-jobs-db-plan-part2-1797287312-t5] queue: ResolveURL (env→settings→exact error), amqps:// trusts infra CA; dropped jarvis-local fallback; errq brace fix for main's vet (JDB t5)


- 2026-12-15T02:54Z [plan-jobs-mcp-plan-1797294450-t11] internal/mcpserver: hand-rolled JSON-RPC dispatcher over []Tool — POST-only, 1MiB cap, initialize/ping/tools-list/tools-call, handler error+panic→isError text, ErrCode* constants (PR #554, job mcpserver-core t11)

- 2026-12-15T02:56Z [plan-oss-release-plan-1797287312-t5] scripts/oss-deadcode (osr-3): dead-code candidate finder + jarvis-stack docs: claim (PR #555)

- 2026-12-15T02:59Z [plan-jobs-db-plan-part1-1797287312-t4] pgq-4: NAS automount for backups at /mnt/jarvis — cifs JarvissFolder, soft/30s/nofail fail-fast, automount 600s idle, install script + spec; verified live (findmnt cifs, agent write OK). PR #556

- 2026-12-15T03:01Z [improveplan-imp-20261212-151cdf] improve plan imp-20261212-151cdf: docs/dashboard.md rewritten to match the live dashboard (compose deploy, no Agent Jobs panel, compose Inhibit, /jobs/<id> rows) + scripts/install_dashboard.sh marked LEGACY (PR #557)

- 2026-12-15T03:07Z [plan-dashboard-friendly-plan-1797287312-t6] dashboard GET /api/resources: machines→buckets→slices view, pure buildResources + 5 parallel sources; tests ok (PR #558)

- 2026-12-15T03:08Z [plan-review-bot-plan-1797287312-t10] rvb-10: docs/github-app-repo-create.md — why the bot cannot create a repo (403, permission gap), the one-time fix checklist, and the risk note (PR #559)

- 2026-12-15T03:13Z [plan-jobs-db-plan-part2-1797287312-t6] JDB t6: dashboard + jarvis-mq drop the inline amqp://jarvis:jarvis-local@ default, use queue.ResolveURL and propagate its error (PR #560, stacked on #552)

- 2026-12-15T03:16Z internal/msgboard: Redis board read model — streams MAXLEN ~1000 + EXPIRE 14d, activity index, flock single-writer JSONL log, cursors, membership; miniredis tests (PR #561)

- 2026-12-15T03:18Z mcpserver httptest suite: 12 JSON-RPC cases over two-tool Server, stacked on #554 (PR #562)


- 2026-12-15T03:22Z [plan-jobs-db-plan-part1-1797287312-t5] pgq-5: nightly pg_dump backup (NAS/local, verify+prune+last.json) + monthly restore drill (table-set/row-count/jobs-ratio), units+timers installed, PR #564

- 2026-12-15T03:24Z [improveplan-imp-20261213-7a132e] improve plan imp-20261213-7a132e: engine-lan dynamic vision gate — translate images when engine supports them (PR #565)


- 2026-12-15T03:29Z [plan-jobs-db-plan-part2-1797287312-t7] rabbitmq.conf: AMQPS listener 5671 + server-auth TLS options, 5672 kept explicit; verified in throwaway container (PR #567)

- 2026-12-15T03:32Z [plan-plugins-plan-part1-1797287312-t7] msgboard presence + claims: 30s throttle, atomic Lua claims, prefix conflict detection (PR #568)

- 2026-12-15T03:32Z [plan-jobs-mcp-plan-1797294450-t14] dashboard: MCP token file read-only mount + JOBOPS_TOKENS (PR #569)

- 2026-12-15T03:34Z [plan-oss-release-plan-1797287312-t7] docs/oss/lessons.md hand-written: 41 lessons, 8 subsystem sections, sourced from work-board plans + incident docs (PR #570)

- 2026-12-15T03:42Z pgq-6 internal/jobdb — pool, migration runner, schema 0001, jarvis-jobs db migrate|status, scripts/test-pg (PR #571)

- 2026-12-15T03:45Z [improveplan-imp-20261214-c2ead7] improve plan imp-20261214-c2ead7: brain guarded at 128K while engine served 256K — drop-in + installed agent-local + brief + test fixture bumped to 262144, Strata facts merged into docs/agent-claude.md (PR #572)

- 2026-12-15T03:49Z [plan-dashboard-friendly-plan-1797287312-t8] dashboard /resources multi-user: owner colours + legend filter + per-viewer hidden details (PR #573, uix-8, stacked on #558/#566)

- 2026-12-15T03:53Z [plan-jobs-db-plan-part2-1797287312-t8] remote-user.sh: permission-regex mode + stdin passwords, secret-safe output (PR #574)

- 2026-12-15T03:59Z [plan-plugins-plan-part1-1797287312-t8] plugin/host runtime plg-4: per-plugin goroutines, breaker, bindings file, status (PR #575)

- 2026-12-15T04:03Z [plan-jobs-mcp-plan-1797294450-t16] dashboard: extracted uploadPlan + maxPlanBytes const from handlePlanUpload with handler regression tests; cap stays 20MB per corrected jmc-6 (PR #576)

- 2026-12-15T04:04Z [plan-oss-release-plan-1797287312-t8] osr-5: docs/oss/architecture.md target-architecture draft (PR #577)

- 2026-12-15T04:11Z pgq-7 store write seam: Store.create/update with events, lost-update race fixed (PR #578)

- 2026-12-15T04:46Z [improveplan-imp-20261214-62b510] improve plan imp-20261214-62b510: github-bridge webhook state corrected in specs, delivery-id diagnostics deployed, end-to-end self-test script shipped, listener found down+disabled and re-enabled, events.live-test queue deleted — PR #579


- 2026-12-15T05:12Z [specs-facts-drift-red] specs: clear facts-drift literals for users fact — assumes: front matter + users.DefaultOwner refs + setup_postgres.sh allow glob; ./specs/ green (PR #581)

- 2026-12-15T05:17Z [plan-jobs-db-plan-part2-1797287312-t9] scripts/jarvis-node: add|revoke|list provisions a LAN node's Postgres role (node_<name>, member of jarvis_worker) and broker user (node-<name>) together; passwords only via stdin/secret store; PR #582

- 2026-12-15T05:23Z [plan-plugins-plan-part1-1797287312-t9] plg-4: production plugin.Env in internal/plugin/host (injected deps, confirmed publish, record-then-wake) — PR #583

- 2026-12-15T05:26Z internal/boardout: one Comment() shared by jarvis-board CLI and the future MCP board_comment tool; outbox writes byte-identical to the old CLI (PR #584)

- 2026-12-15T05:30Z [plan-oss-release-plan-1797287312-t9] OSR-6: docs/oss/decisions.md — licence/name/packaging/secrets/gate sections (PR #585)

- 2026-12-15T05:48Z [plan-jobs-db-plan-part1-1797287312-t8] pgq-8 store seam 2: runner/loop/checkpoint writes, coordination-file seam, settings seam, outside readers via store; seam tests; specs updated (PR #586, stacked on #578)

- 2026-12-15T06:09Z [improveplan-imp-20261214-fe29e2] improve plan imp-20261214-fe29e2: Fixed infinite requeue loop in merge listener (52M+ bad messages cleared), PR #587 open

- 2026-12-15T06:11Z [plan-dashboard-friendly-plan-1797287312-t5] docs/settings-sections.md: how a feature adds a /settings section, three paths + worked example, linked from specs/dashboard.md and docs/dashboard.md (PR #588)

- 2026-12-15T06:18Z plugind (plg-5): the shared plugin host service — cmd/plugind + image + empty registry, :9120 compose-only, live-verified on the compose network (PR #589)

- 2026-12-15T06:34Z [plan-jobs-db-plan-part1-1797287312-t9] pgq-9: jobdb row seam + agentjob dual write + jarvis-jobs db mode; PR #590 (MERGEABLE)


- 2026-12-15T06:44Z [improveplan-imp-20261214-adb1d2] improve plan imp-20261214-adb1d2: one driver resolver (internal/agentjob/driver.go), driver_spec/driver_ran/driver_reason recorded per round with a closed reason set, agent-cloud enabled + added to jarvis-stack-status, fable added to the paid/lane checks (PR #591)


- 2026-12-15T09:46Z uix-9: remote machines on /resources — remote:<host> → machine card with unified bucket, 3-min online window + away-since, wired-limit tick, slot counts, local macNode decode, mac-9 pointers, spec updated (PR #593, stacked on #558/#566)

- 2026-12-15T09:50Z [plan-jobs-db-plan-part2-1797287312-t10] settings/status advertise the broker as 111.1.2.27:5671, tls on for remote clients; /api/infra advertised_rabbitmq + /settings line + jarvis-mq broker: help (PR #594)

- 2026-12-15T09:52Z [plan-plugins-plan-part1-1797287312-t11] echo probe plugin (plugin.echo.ping → plugin.echo.pong, prefix default pong) + internal/plugins/registry.go All() (PR #595)

- 2026-12-15T10:04Z [plan-jobs-db-plan-part1-1797287312-t10] pgq-10: jarvis-jobs db backfill/verify/export against a JSON-only live copy — 2009 jobs backfilled, verify clean, idempotent (PR #596)

- 2026-12-15T10:14Z [improveplan-imp-20261214-744218] improve plan imp-20261214-744218: swap-state honesty — window-aware engine dot, art-load error check (aborts OUT on loaded-but-errored pipeline), engine probe grace (5s, 2 attempts) (PR #597)

- 2026-12-15T10:18Z [plan-dashboard-friendly-plan-1797287312-t10] uix-10: GPU history sparkline — /api/resources/history + 1 h VRAM line under the GPU bar (PR #598, stacked on #558/#566)


- 2026-12-15T10:22Z plg-10: weekly-audit plugin — sched-audit tick logic moved to internal/plugins/weeklyaudit, registered in All(); PR #600 (stacked on #595)

- 2026-12-15T10:26Z pgq-11: runs ledger — History mirrors job lifecycle into job_runs via RunSink seam; PR #601 (stacked on #590)

- 2026-12-15T10:30Z improve plan imp-20261214-57e8d5: facts-drift gate green — allowlisted 22 new users-fact hits + restored brace dropped by merge 95ec58e in internal/errq/hook_test.go (PR #602, go build/vet/test ./... green)




- 2026-12-15T10:38Z [plan-plugins-plan-part1-1797287312-t13] internal/githubevent: shared PR webhook parse (PR/Parse/ErrNotPR) + 9 fixtures + tests for review-settle & review-bot (plg-9) (PR #605)


- 2026-12-15T10:42Z [plan-jobs-db-plan-part2-1797287312-t13] pgq-13: migration 0002 nullable jobs.transcript_ref, stacked on pgq-6 (PR #606); verified vs throwaway postgres

- 2026-12-15T10:44Z Re-set the 6 active Sonnet-specced jobs (plan-jobs-db-plan-part1 t16,t22,t59,t60,t61,t62) to driver local; verified cloud lane empty (job chat-1797331217-d75b)

- 2026-12-15T10:48Z [plan-plugins-plan-part1-1797287312-t14] github-bridge: persistent confirmed publishes with MessageId = X-GitHub-Delivery, routing key/body unchanged; live-verified against the broker (delivery_mode 2, message_id). PR #607 open, deploy after merge.

- 2026-12-15T11:11Z [plan-jobs-db-plan-part1-1797287312-t13] pgq-13 shipped: Postgres read path + file mirror for agentjob db modes, version/show -json/list -json CLI; PR #608 open (stacks on #590), both files+db test gates green

- 2026-12-15T11:16Z [plan-jobs-mcp-plan-1797294450-t1] jmc-1: internal/jobops — job operations (Queue/Show/Add/Requeue/Skip/Hold/Release/Stop/Message), Caller/Role types, check() permission table, paid-driver owner-only guard, audit hook; 68 sub-tests (PR #610)

- 2026-12-15T11:19Z [plan-jobs-db-plan-part2-1797287312-t14] runner: removed the stdout tee in jarvis-jobs run/run-auto so the raw round stream stops landing in agent.log/agent-cloud.log; transcript.txt + live stream unchanged (PR #611)

- 2026-12-15T11:22Z review-settle plugin (plg-11) — merge-listener logic as plugin, PR #612, stacked on #595/#605

- 2026-12-15T11:41Z [plan-jobs-db-plan-part1-1797287312-t14] pgq-14: job leases, reaper, fencing — advisory-lock claim, keeper, stale-write fence, drain-node/db claim-as CLI, specs updated (PR #613, stacks on #608)

- 2026-12-15T11:45Z [plan-jobs-mcp-plan-1797294450-t2] jmc-2: jarvis-jobs CLI (skip/requeue/stop/add) through jobops + new hold/release subcommands, 12 tests, PR #614 (stacks on #610)

- 2026-12-15T11:50Z [plan-jobs-db-plan-part2-1797287312-t15] runner-job-notes: rounds write job-notes.md (<=40 lines), stored under the job at round end with truncation + result-text fallback; new internal/runner package (PR #615)

- 2026-12-15T11:54Z [plan-plugins-plan-part1-1797287312-t16] review-bot plugin (plg-12): github.pull_request trigger with allow-list/bot/draft/reviewed/daily-cap filters, review via reviewrequest.RequestReview, opt-in, registry entry — PR #616 (stacked on #605, #595)

- 2026-12-15T11:58Z [plan-review-bot-plan-1797287312-t5] rvb-5: reviewrequest RequestReviewMode — mode on the message+record, review-bot plugin asks for bot mode, local→sonnet mapping, spec updated (PR #617, stacked on #543/#550/#595/#605/#616)

- 2026-12-15T12:08Z [plan-jobs-db-plan-part1-1797287312-t15] pgq-15: Postgres outage retry/spool/replay for the job store — SettleWrite spools the final write after 10s×15min of retries, db replay drains it fenced (stale_write if the lease moved), CLI loud on outage (PR #618, stacks on #613)



- 2026-12-15T12:15Z [plan-jobs-db-plan-part2-1797287312-t16] runner transcript sidecars: raw round streams zstd-compressed to /var/lib/jarvis/transcripts/<job>-<round>.jsonl.zst, path into jobs.transcript_ref (pg backend only), never-fail semantics (PR #620)

- 2026-12-15T12:23Z [plan-plugins-plan-part1-1797287312-t17] message-board plugin: board's one writer — msgboard append, Plane mirror w/ CommentPrefix + echo guard, waiting-addressee wakes, claim release on done/failed/PR close (PR #621)

- 2026-12-15T12:28Z [plan-review-bot-plan-1797287312-t6] rvb-6: review-bot review loop — changes_requested → rvfix job, synchronize gated, approved DM once per head; spec plugin-review-bot (PR #622)


- 2026-12-15T12:35Z [plan-jobs-mcp-plan-1797294450-t5] jmc-5: dashboard POST /mcp — bearer auth (jobops token file, hot reload on mtime, fails closed) and the four read tools queue/job_show/job_log/jobs_recent; 11 tests, PR #623 stacked on jmc-3


- 2026-12-15T12:43Z [plan-jobs-db-plan-part2-1797287312-t17] t17: dashboard job page shows round notes + transcript sidecar path link, tests + scratch live check (PR #624)

- 2026-12-15T12:50Z [plan-plugins-plan-part1-1797287312-t18] jarvis-mq board+claim CLI with settings gate, hook fixtures, spec updated (PR #625)

- 2026-12-15T12:56Z rvb-7: review-bot hourly reconcile — sched.hourly.tick lists open PRs and requests the review the webhook missed, max 3/tick (PR #626, stacked on #622)

- 2026-12-15T13:07Z [plan-jobs-db-plan-part1-1797287312-t17] pgq-17: jobsd queue daemon — outbox→doorbell relay, reaper, back-off timer, db-mode mirror pass, housekeeping; metrics :9113; compose service jobsd + specs/jobsd.md + Prometheus scrape; PR #627 (stacked on t14), MERGEABLE, NOT VERIFIED LIVE until the pgq stack merges

- 2026-12-15T13:12Z jmc-6: MCP write tools on POST /mcp (job_add/requeue/skip/hold/release/stop/message, plan_upload, board_comment), uploadPlan extracted from handlePlanUpload, jobops.MayWrite (PR #628, stacked on t5)


- 2026-12-15T13:17Z plg-8: agent.<job>.<started|done|failed|yielded> events from the round runner, stacked on #545 (PR #630)

- 2026-12-15T13:21Z [plan-review-bot-plan-1797287312-t8] rvb-8: docs/review-bot.md + spec updates + /settings help strings + spec-manifest drift test; fixed errq brace and facts-drift allowlist baseline (PR #631)

- 2026-12-15T13:32Z [plan-jobs-db-plan-part1-1797287312-t18] pgq-18: doorbell waits for pickers — lane pools, next -wait, worker rows, jarvis-jobs nodes (PR #632, stacks on #627)

- 2026-12-15T13:38Z [plan-jobs-mcp-plan-1797294450-t7] jmc-7: dashboard job-changes audit card + GET /api/jobops/audit, docs/jobs-mcp.md, specs (PR #633)

- 2026-12-15T13:41Z [plan-jobs-db-plan-part2-1797287312-t19] docs-agent-run-and-cloud: job-notes + transcript docs in agent-run.md, created agent-cloud.md (PR #634)

- 2026-12-15T13:47Z [plan-plugins-plan-part1-1797287312-t20] plg-20: BOARD brief after MAILBOX in round prompt, 15s timeout, never stalls round (PR #635, stacked on #630)

- 2026-12-15T13:55Z pgq-19: loopd claims on doorbells — claim gate (loop_claim_poll 30s, dispatch.loop.any/box consumer, loopd_claim_attempts_total); before-rate ~300 claims/min empty-handed (PR #636)


- 2026-12-15T14:06Z [fix-plan-jobs-mcp-plan-1797294450-t8-1] fix(agentjob): mid-round jarvis-jobs finish keeps the round's context + Failed verdict; errq test brace repaired (PR #637)

- 2026-12-15T14:09Z [plan-plugins-plan-part1-1797287312-t21] wire event publisher into jarvis-jobs (plg-8): agent.<job>.<state> publish on OnEnd, PublishEventConfirmed in internal/queue, subject sanitisation, tests (PR #638)

- 2026-12-15T14:25Z rvb-9 (live review-bot end-to-end) BLOCKED twice — prerequisites absent: no review App (~/.config/ghapp-review missing), no plugind host/container, /settings has no plugins section, 10 unmerged PRs (#543 #550 #583 #589 #595 #616 #617 #622 #626 #631); github-bridge saw 0 pull_request_review events in 3d; Discord+RVB-1 notified, no throwaway PR opened

- 2026-12-15T14:27Z [fix-plan-review-bot-plan-1797287312-t9-1] error-fix rvb-9: source job skipped with documented reason — blocked on human prerequisites (review App, plugind deploy, PR stack merge, webhook subscription); no code change

- 2026-12-15T14:55Z [plan-jobs-db-plan-part1-1797287312-t21] pgq-21: jobsdb read seam + jarvis-jobs purge; all file readers off the job folder; e2e-cap-echo 4/4 after rabbitmq repair (PR #639)



- 2026-12-15T14:57Z Job plan-jobs-mcp-plan-1797294450-t13 is a duplicate of t5 (jmc-5, PR #623). The dashboard /mcp endpoint with bearer auth and four read tools is already implemented and OPEN for review.
- 2026-12-15T15:01Z [fix-plan-jobs-mcp-plan-1797294450-t13-1] fix-plan-jobs-mcp-plan-1797294450-t13-1: duplicate-close path — jarvis-jobs skip <id> [reason], brief guidance, specs/jarvis-jobs.md, + errq hook_test brace fix (PR #640); t13 closed as duplicate of t5/PR #623

- 2026-12-15T15:03Z plg-17 worktreestore half: Ensure pins core.hooksPath=scripts/git-hooks (idempotent, ErrHooksPathConflict aborts), scripts/git-hooks/pre-commit runs jarvis-mq claim check-staged; 3 tests + CLI sandbox e2e (PR #641, open)

- 2026-12-15T15:15Z [plan-jobs-db-plan-part1-1797287312-t20] pgq-20 live dispatch check: lease expiry PASS; doorbell latency + broker-down FAIL on unmerged pgq-17/18 (dispatch.<pool>.any never declared; wait.go error path never polls); PR #642, findings on #632/#627
- 2026-12-15T15:15Z [plan-jobs-db-plan-part1-1797287312-t20] pgq-20 live dispatch check: lease expiry PASS; doorbell latency + broker-down FAIL on unmerged pgq-17/18 (dispatch.<pool>.any never declared; wait.go error path never polls); PR #642, findings on #632/#627

- 2026-12-15T15:23Z pgq-20 fix: doorbell wait polls the table on broker errors, WaitDoorbell skips 404 queues per-queue, migration 0002 grants schema_migrations (live DB 1->2, verified as jarvis_app) — PR #643 stacked on t18




- 2026-12-15T15:32Z [fix-plan-jobs-db-plan-part1-1797287312-t22-1] errq: blocked rounds file no fix job; errq test build restored (PR #644)

- 2026-12-15T15:35Z board-hook.sh fail-open script + settings.json registration (plg-16) (PR #645)




- 2026-12-15T16:09Z [plan-jobs-db-plan-part1-1797287312-t24] pgq-24: /stats page + docs/jobs-database.md + internal/jobdb/queries (PR #647)

- 2026-12-15T16:14Z [plan-plugins-plan-part1-1797287312-t25] plg-7 dashboard plugin endpoints: /api/plugins proxy + PUT /api/settings/plugins/{id} + generic settings renderer, 9 tests vs fake plugind (PR #648)

- 2026-12-15T16:17Z [plan-jobs-mcp-plan-1797294450-t9] round-locked requeue refusal regression test through CLI boundary (PR #649)


- 2026-12-15T17:47Z [plan-jobs-db-plan-part1-1797287312-t20] pgq-20 live dispatch check: resumed round verified earlier round's work complete (PR #642 results+findings, fix PR #643); no rework, job closed done

- 2026-12-15T17:55Z [plan-plugins-plan-part1-1797287312-t26] plg-18: dashboard /channels page — posts, presence, claims, owner composer/release, miniredis tests (PR #650, stacks on #621)

- 2026-12-15T17:59Z [plan-jobs-mcp-plan-1797294450-t10] cli-mcp-token: jarvis-jobs mcp-token add|list|revoke over $JOBOPS_TOKENS, subprocess test, specs (PR #651, stacked on #619)


- 2026-12-15T18:27Z [fix-plan-jobs-db-plan-part1-1797287312-t25-1] agentjob: own-round mid-round `finish` CLI defers errq report to the round settle; finish+requeue files no fix job (PR #652)
- 2026-12-15T18:28Z [fix-plan-jobs-db-plan-part1-1797287312-t25-1] agentjob: own-round mid-round finish CLI defers errq report to the round settle; finish+requeue files no fix job (PR #652)

- 2026-12-15T18:34Z [plan-plugins-plan-part1-1797287312-t27] docs: plugin queues, event families and message board section — specs/rabbitmq.md, specs/jarvis-mq.md, docs/event-driven.md (PR #653)

- 2026-12-15T18:48Z [plan-jobs-db-plan-part1-1797287312-t25] pgq-25: retired Kafka, kafka-exporter, kshadow — 6610 lines removed, PR #654 open+mergeable

- 2026-12-15T18:52Z [plan-plugins-plan-part1-1797287312-t28] specs: plugin kind, plugins group, registry cross-check + import guard (PR #655, stacks on #589)


- 2026-12-15T19:04Z [plan-plugins-plan-part1-1797287312-t29] plugin specs (echo, weekly-audit, review-settle, message-board) + docs/plugins.md + facts-drift-allowlist completion + pluginq live-test ListDead limit fix (PR #657, job t29)

- 2026-12-15T19:07Z jarvis-jobs db mode command: read + switch backend mode, dbonly guard (PR #658, stacked on #656)

- 2026-12-15T19:11Z [plan-plugins-plan-part1-1797287312-t30] compose-plugind: dashboard PLUGIND_URL=http://plugind:9120 + spec env list (PR #659, stacked on #589; plugind service itself lands with #589)


- 2026-12-15T19:23Z [plan-plugins-plan-part1-1797287312-t31] cutover: sched-audit removed from code/compose/definitions/specs — weekly-audit plugin (plugind) takes the sched.weekly tick; live queue delete queued for the plugind deploy window (PR #661)


- 2026-12-15T19:27Z cutover: review-sweep merge listener dropped, compose_test.go added, spec updated; review-merge-github queue removal ordered behind #612 deploy (PR #662)



- 2026-12-15T19:30Z [plan-plugins-plan-part1-1797287312-t33] plg-19 (plugins live run) verified blocked, not built: plugin stack plg-5..plg-20 is 10 open PRs, none on main; plugind/messageboard//channels absent; evidence + ordered PR list posted on PLG-1

- 2026-12-15T19:33Z queue: RunSink mirrors round lifecycle to a run ledger — RunRecord/RunSink/SetRunSink in internal/queue/history.go, all four jobs.jsonl paths dispatch, sink errors non-fatal (PR #664)

- 2026-12-15T19:36Z [plan-jobs-db-plan-part1-1797287312-t32] jobdb RunSink (job_runs ledger, attempt numbering) — PR #665 stacked on #664/#571

- 2026-12-15T19:40Z [plan-jobs-db-plan-part1-1797287312-t33] job_runs ledger wired into jarvis-jobs runnerFor + worker for non-files modes, nil in files mode (PR #666, stacked on #665/#656)

- 2026-12-15T19:45Z [plan-jobs-db-plan-part1-1797287312-t34] agentjob: Postgres read path (Get/List/Children/StalledWaiting, listLite) + parity tests, TestDBBackend live 5/5 (PR #667, stacks on #656)
- 2026-12-15T19:45Z [plan-jobs-db-plan-part1-1797287312-t34] agentjob: Postgres read path (Get/List/Children/StalledWaiting, listLite) + parity tests, TestDBBackend live 5/5 (PR #667, stacks on #656)

- 2026-12-15T19:52Z [plan-jobs-db-plan-part1-1797287312-t35] pgq-t35: agentjob mirrorJob — db-mode writes commit through FOR UPDATE, files mirror the row; reads routed by dbAuthoritative; 6 mirror tests pass vs real Postgres (PR #668, stacks on #667)

- 2026-12-15T20:00Z [plan-jobs-db-plan-part1-1797287312-t36] jarvis-jobs version + show -json/list -json machine contract, db mode all-modes, typed jobdb UnreachableError (PR #669, stacks on #667)

- 2026-12-15T20:06Z jobdb-lease-claim (t37): agentjob lease.go — advisory-lock ClaimLease transaction, job_lease_seconds setting, per-Store keeper; 8 TestLease* green against real PG; also fixed errq hook_test.go brace dropped by #467 merge
- 2026-12-15T20:09Z [plan-jobs-db-plan-part1-1797287312-t37] jobdb-lease-claim (pgq-t37): internal/agentjob/lease.go advisory-lock claim tx + TTL setting + keeper; PR #670 (base #667)

- 2026-12-15T20:16Z [plan-jobs-db-plan-part1-1797287312-t38] agentjob lease reaping + ErrLeaseLost fencing, 15 tests (PR #671, stacked on #670)

- 2026-12-15T20:19Z agentjob: driver children in own process group + Pdeathsig; group-kill on all cancel paths (PR #672)

- 2026-12-15T20:28Z [plan-jobs-db-plan-part1-1797287312-t40] jarvis-jobs operator lease commands: mark-running --worker, drain-node [--release], db claim-as + lease contract in specs/jarvis-jobs, loopd, agent-run (PR #673, stacked on #671)

- 2026-12-15T20:33Z [plan-jobs-db-plan-part1-1797287312-t41] agentjob spool.go: classify/retry-15min/spool/Replay + tests, acceptance gate green (PR #674, stacked on #667)

- 2026-12-15T20:42Z jobs-spool-cmd (t42): finish-path spool retry via SettleWrite, db replay/db status spool line, next replays spool first, fail-loud CLI contract (exact jobdb: cannot reach postgres line, exit 1); PR #675 stacked on #669/#674

- 2026-12-15T20:44Z [plan-jobs-db-plan-part1-1797287312-t43] internal/queue/dispatch.go dispatch contract + tests (PR #676)

- 2026-12-15T20:49Z jobdb relay: outbox pass (FOR UPDATE SKIP LOCKED, whole-pass rollback), LISTEN+2s tick, reaper/backoff_over/mirror/prune housekeeping; 10 live tests pass (PR #677, stacked on t42)

- 2026-12-15T20:59Z [plan-jobs-db-plan-part1-1797287312-t45] jobsd: outbox relay service cmd/jobsd, :9113 metrics (pending/publish/mirror/pass), compose service jobsd, spec — live-verified, PR #678 (plan t45)

- 2026-12-15T21:02Z [plan-jobs-db-plan-part1-1797287312-t46] jobsd-specs-docs (t46): specs/jobsd.md completed (five relay mechanisms, verify-live fixed), specs/rabbitmq.md dispatch exchange + drop-head doorbell queues (x-max-length 100/drop-head/1h TTL), specs/prometheus.md jobsd scrape, docs/event-driven.md doorbell flow section + Queues row; allowlisted 22 inherited users-fact drift hits so go test ./specs/ green (PR #679, stacked on #678)

- 2026-12-15T21:13Z [plan-jobs-db-plan-part1-1797287312-t47] jobs-lanes-and-next-wait: lane→pool table, next -wait doorbell wait, nodes, db default-affinity (PR #680, stacked on #679)

- 2026-12-15T21:18Z [plan-jobs-db-plan-part1-1797287312-t48] agentjob workers-table upsert: UpsertWorker (merge info, last_seen=now, logged-once swallow) + ListWorkers, 3 jobdbtest tests green vs real jarvis_test (PR #681, stacked on #680)

- 2026-12-15T21:21Z [plan-jobs-db-plan-part1-1797287312-t49] t49 doorbell dispatch: agent-run/agent-cloud use jarvis-jobs next -wait, lane recorded on auto rounds, atomic install (chmod before rename), lane/pool table + doorbell flow documented (PR #682)

- 2026-12-15T21:28Z [plan-jobs-db-plan-part1-1797287312-t50] loopd claim gate: claims only on doorbell / loop_claim_poll timeout / finished task; loopd_claim_attempts_total metric; PR #683 (stacked on #676), verify job verify-loopd-claim-gate-683 queued

- 2026-12-15T21:34Z [plan-jobs-db-plan-part1-1797287312-t51] scripts/jobsdb.py: one Python read path for the agent-job queue — contract-shaped rows, cached files/CLI/psycopg(jarvis_reader) backend choice, fail-loud; selftest + 32 tests green, live-verified (PR #684)


- 2026-12-15T21:39Z [plan-jobs-db-plan-part1-1797287312-t52] jobsdb: five Python job-queue consumers read through jobsdb, not folder walks; psycopg in memory+voice images, voice tls/settings mounts (PR #685, stacked on #684)

- 2026-12-15T21:44Z jarvis-jobs purge full contract: counts, exit-1 e2e guard, recoverable <id>.purged folder (PR #686, stacked on #639)

- 2026-12-15T22:08Z [plan-jobs-db-plan-part1-1797287312-t54] t54: bench_runtime jstatus → show -json+jq (PR #687); other 5 scripts' conversion already in open PR #686, not duplicated

- 2026-12-15T22:11Z [plan-jobs-db-plan-part1-1797287312-t55] t55 readers-specs: specs/engine.md documents engine_ctx_bump (show -json read gate), specs/jarvis-jobs.md documents bench_runtime.sh via show -json; 22 pre-existing users-drift hits allowlisted so go test ./specs/ is green on main (PR #688; rest of card ships in #686)

- 2026-12-15T22:16Z [plan-jobs-db-plan-part1-1797287312-t56] jobdb-queries-sql: embedded read-only panel queries + Query/QueryNames API + EXPLAIN test, verified live via scripts/test-pg (PR #689)

- 2026-12-15T22:22Z [plan-jobs-db-plan-part1-1797287312-t57] job-store dashboard pages: /ledger /jobs/{id}/timeline /history /nodes /stats — read-only jarvis_reader pool, SQL <details> toggles, moment.js times (PR #690, stacked on #689)

- 2026-12-15T22:27Z [plan-jobs-db-plan-part1-1797287312-t58] t58 jobsdb-docs: docs/jobs-database.md (connection/roles/7 tables/verbatim event kinds/7 verbatim examples) + dashboard spec docs entry + 24 facts-drift allowlist lines; go test ./specs green; PR #691 (stacked on #690)

- 2026-12-15T22:31Z [plan-jobs-db-plan-part1-1797287312-t59] Live gate t59: Postgres 18.7 deployed+healthy, backup dump jarvis-20261215T2230Z.dump on NAS, restore drill PASS (jobs 2/2). No repo files. PR #692



- 2026-12-15T22:40Z [fix-plan-jobs-db-plan-part1-1797287312-t61-1] fix: jarvis-jobs finish now refuses a job whose round lock is still held — the t61 'agent exited with status 1' was the round finishing itself (PR #694)

- 2026-12-15T22:41Z [test-pgq-1] test-pgq-1: dispatch check only, no build — job had empty instructions; verified per-job worktree/branch/claim worked

- 2026-12-15T23:18Z [chat-1797374511-0491] merged all 12 failed PRs (610,611,612,616,621,625,637,657,662,682,684,688) with conflict fixes; main greened via 610's merge; dead queue cleaned
- 2026-12-15T23:23Z [fix-deploy-357c56d-dc1b45b-1] fix-deploy 357c56d..dc1b45b: provisioned RABBITMQ_PASS (secret rabbitmq-jarvis + 0600 env files + deploy-tree .env); durable fix in PR #695 (ensureRabbitmqPass in jarvis-deploy-apply, jarvis-stack EnvironmentFile, jarvis-rabbit-env writes pass env); verified compose config + cap-echo build live (PR #695)
- 2026-12-15T23:27Z [fix-deploy-357c56d-6ccde41-1] deploy-apply: lenient spec-front-matter fallback + installed the current binary — un-dead-locked the deploy pipeline (PR #696; RABBITMQ_PASS half already in #695)
- 2026-12-15T23:32Z [fix-deploy-357c56d-615402d-1] deploy fix: compose RABBITMQ_PASS now sourced by jarvis-deploy-apply from rabbitmq-pass.env; jarvis-rabbit-env writes it; stack unit versioned (PR #697)

- 2026-12-15T23:37Z [fix-verify-loopd-claim-gate-683-1] error-fix verify-loopd-claim-gate-683: root cause = GitHub auto-closed PR #683 when #676's head branch was deleted on merge; replacement PR #698 (mergeable, tests green) + verify job re-pointed; CLAUDE.md stacked-PR rule in PR #699
- 2026-12-15T23:39Z [plan-jobs-db-plan-part1-1797287312-t62] ops: live gate t62 (dbonly flip) reported BLOCKED — db CLI not on main, store still files-only (PR #700)
- 2026-12-15T23:49Z [plan-jobs-db-plan-part1-1797287312-t63] Retired Kafka from the stack: compose services, kq/kshadow/kafka-exporter code, dashboard /kafka page+API, prometheus job, specs; RETIRED banner on migration plan (PR #701)
- 2026-12-15T23:53Z improve-swap-controller-inflight-abort: verdict — Dec-13 vc-6 ABORT loop was correct round-guard behavior (vc-6's own test curls hit the guard; job done, PR #439 merged); vc-4 yield-retry now deployed; game-path yield gap proposed as imp-20261215-224d57
- 2026-12-16T00:05Z [chat-1797378579-fb8a] merged #699 #700 #698 #701 #695 #696; 0 of 75 open PRs left ready (35 conflicting, 8 draft, 32 stacked)
- 2026-12-16T00:08Z [chat-1797378579-fb8a] merged #699 #700 #698 #701 #695 #696; 0 of 75 open PRs left ready (35 conflicting, 8 draft, 32 stacked)
- 2026-12-16T00:19Z [fix-deploy-357c56d-d9884d5-1] deploy-apply snapshot fix: compose now runs against the gather-time docker-compose.yml snapshot (--project-directory tree), fixing 'no such service: kshadow' when repo-refresh moves the tree mid-Apply (PR #702, 2 tests, gate green, binary installed)
- 2026-12-16T00:30Z [fix-rabbitenv-adduser-20261215-1] jarvis-rabbit-env: add_user 2-arg fix + set_user_tags; pre-commit hook board-claim rename (PR #703)
- 2026-12-16T00:36Z [fix-deploy-357c56d-92aad64-1] deploy-apply: dependency-ordered restarts + 3min verify budget + explanatory failure message; pre-commit hook subcommand fix (PR #704)
- 2026-12-16T00:47Z [plan-jobs-db-plan-part1-1797287312-t61] pgqtest doorbell latency gate: 20 iters min 32.1/p50 38.9/p95 42.6/max 45.4 ms, broker-down fallback 28.5s poll pickup, all pgq jobs purged (PR #705)
- 2026-12-16T00:49Z [improve-refill-20261215-1] improve refill 20261215: appended 10 new backlog entries (kafka-retire-verify, jobs-db-stacked-pr-bases, pg-backup-offbox, loopd-claim-gate-deploy, deploy-failure-notification, review-bot-plugin-effectiveness, run-sink-visibility, transcript-prune-timer-verify, hooks-path-precommit-check, postgres-lan-exposure)
- 2026-12-16T01:17Z [improve-jobs-db-stacked-pr-bases] improve: retargeted 31 open stacked PRs to main (jobs-db/plugins/review-bot/jobs-mcp stacks); #655 left (empty zombie PR, recommend close); CLAUDE.md retarget-command fix PR #707; proposal imp-20261216-2e12de for claim-hook/stale-jarvis-mq
- 2026-12-16T01:32Z [improve-deploy-failure-notification] improve-deploy-failure-notification: deploy alerts verified live (Discord per-failure + errq fix PRs #695-#704 + /errors page); proposed imp-20261216-8f3b02 for compose rollback image preservation


- 2026-12-16T02:34Z improve refill 20261216: appended 9 new backlog entries (plugind-never-started, review-settle-cutover-gap, containerd-snapshot-disk-pressure, deploy-apply-rollback-orphan, review-worker-amqp-dsn-leak, job-store-transcript-growth, jobs-db-mode-flip-blocked, rabbitmq-queue-lifecycle-check, dashboard-plugin-settings-ui); posted proposal imp-20261216-4572c2 (docker prune policy — disk at 89%)
- 2026-12-16T02:35Z improve refill 20261216 (corrected count): appended 10 lines to the live backlog — 9 new targets + 1 correction (correction-hooks-path-precommit-check: the pre-commit hook execs 'jarvis-mq claim check-staged', not a subcommand, so it exits 2 on every commit in every job worktree; PR #708 fixes that file). Also posted proposal imp-20261216-4572c2 (docker prune policy — / at 89%, 184G containerd snapshots, no prune automation). Answered Nathan: the message-board plugin uses Redis stream + JSONL, NOT per-file RabbitMQ queues
- 2026-12-16T03:07Z [improve-deploy-apply-rollback-orphan] deploy-apply rollback recovery runbook (docs/deploy-rollback-recovery.md, PR #710) + improve proposal imp-20261216-e9dac5 (rollback-failure record, rebuild-from-old-commit, --collect) — improve-deploy-apply-rollback-orphan
- 2026-12-16T03:47Z [improve-correction-hooks-path-precommit-check] improve round: pre-commit hook claim→board break verified live; fix already in PR #708 (cross-referenced, comment 7758473795); fail-open proposal imp-20261216-f60ac2 queued for Nathan; no duplicate PR
- 2026-12-16T03:59Z [improve-refill-20261216-2] improve refill 20261216: appended 8 new backlog entries
- 2026-12-16T04:17Z [fix-plane-run_task-4d3b90ba-b3fd-45f1-a9b9-50916138e2b7] task-runner: cloud cards Block on the first deterministic API failure (usage limit / bad key) instead of retrying 3x — PR #711, error queue 120e4385
- 2026-12-16T04:23Z [improve-driver-child-process-group-verify] improve: verified #672 driver-child group-kill live (real Run+stop-signal path: driver+grandchild killed, job parked, no orphans); killed 221 pre-#672 orphaned test-loop processes (ppid 1); zero new orphans since merge
- 2026-12-16T04:32Z [improve-message-board-plugin-verify] improve round: message-board plugin (PR #621) verified merged+tests green but never run live (plugind undeployed, no switch UI, 0 board keys); posted proposal imp-20261216-817178 — no PR
- 2026-12-16T06:53Z [fix-deploy-a22d38b-4f70eaf-1] kokoro-tts deploy failure fixed: removed leftover hand-started test container holding :10210 (PR #713 body said to remove it pre-deploy); compose service started from deploy tree, verified live via Wyoming handshake; deploy job retried (state-only fix, no PR)
- 2026-12-16T10:27Z Chat-first C1: HandleUserMessage loop wake + api Deps.OnUserMessage wiring (branch epic-CHF-1/task-15)
- 2026-12-16T14:00Z hrm-2: OpenAI paths on loopd — POST /v1/chat/completions + GET /v1/models, array content accepted, spec updated (epic HERMES-1 task 4)
- 2026-12-16T18:54Z hrm-2: OpenAI paths on loopd — /v1/chat/completions alias, GET /v1/models, array content (uncommitted, runner commits)
- 2026-12-16T22:48Z [task-1797460810-991027ba] hrm-2: OpenAI paths on loopd — POST /v1/chat/completions + GET /v1/models, array content joined, 400 OpenAI-shaped error, spec updated (epic HERMES-1 task 4)
- 2026-12-16T23:10Z resourced: additive kind/link on Request+Lease, ValidateKind door (PR #726, job plan-machines-view-plan-1797412083-t1)
- 2026-12-17T11:55Z GPU worker investigation: workers running correctly but queues empty; started reviews on PRs 721, 719, 708 with local model

- 2026-12-17T12:46Z [fix-agent-log-idle-spam] agent-run idle-poll spam fixed + logrotate cap for agent.log (PR #730)
- 2026-12-21T01:23Z [fix-class-outranks-plane-jobs] task-runner fix-class gate: ready fix-class jobs now defer Plane run_task jobs (settle skipped + bridge re-trigger) instead of the Plane job taking the running slot; TestFixOutranksPlaneRunTask + spec update (PR #733)
- 2026-12-21T01:34Z [docs-jobs-via-mcp-not-files] docs: queue jobs via the jobs MCP, not by writing job.json/state.json — agent-jobs.md, agent-claude.md standing rule, jobs-mcp.md CLI-gap table, brain-swap/agent-run/CLAUDE.md, specs/jarvis-jobs + specs/dashboard (PR #734)
- 2026-12-21T01:36Z [fix-fullauto-never-ask-discord] agent-run: full-auto flag only supervises when explicitly off; unreadable flag keeps the queue running, failed round idles instead of asking (PR #735)
- 2026-12-21T01:56Z [fix-deploy-ca4c578-1102dd9-1] deploy-apply: increased verify timeout 3min→5min to handle transient rabbitmq unavailability (PR #737)
- 2026-12-21T01:58Z [chat-1797456611-526e] HA: removed 12 stale duplicate entities for the REMAC M1 Smart Curtain (re-provisioned Matter node 000C -> 000D); runbook ha/stale-entities.md (PR #738)
- 2026-12-21T02:09Z dashboard: MCP token mint/list/revoke page + API (/mcp-tokens, /api/mcp-tokens), jmcp_ token prefix, audit-logged (PR #739)
- 2026-12-21T02:16Z [fix-cap-workers-idle-lease-1] agent-run had no RABBITMQ_URL: added systemd/agent-run.service.d/rabbitmq-env.conf + installer step, specs updated (PR #740)
- 2026-12-21T02:17Z [fix-plane-run_task-d97898cf-c2ba-4574-aa3f-c99e896558ad-1] loopd: starvation failover for the Step coexistence gates (PR #741) — root cause of the 4-day 'card blocked' streak (111 parked card rounds); loop_claim_starve_after=15m claims a starved loop job anyway
- 2026-12-21T02:28Z loopd starvation guard: bound the local-lane yield gates (LocalRunning/LocalOutranksLoop) — 41 loop jobs starved 5 days, Plane cards blocked after 3 attempts; PR #742
- 2026-12-21T02:35Z [fix-plane-run_task-34c2afbf-59ec-45f0-864d-45ce0e0720a9-1] CHF-18 / card C4: a Plane comment wakes the job (PR #743) — restored the lost C1 HandleUserMessage in the same PR
- 2026-12-21T02:40Z resourced: brain lease from engine process memory (card E1), TestBrainLeaseFromProcessMemory added (PR #744)
- 2026-12-21T02:45Z [fix-plane-run_task-27fb28a4-43d7-47c8-84f4-499d14e34028-1] task-runner: starved-lane yield — loopd task ready ≥10m with no ops/tokens/round → card back to Ready + Result{Waiting} instead of 3×45m burn + block (PR #745, MAC-2 root cause: 3.5-day loopd scheduling freeze)
- 2026-12-21T02:47Z [fix-plane-run_task-38886a8d-01d0-43bd-8130-7bfcdc8ffa84-1] loopd: a ready local job no longer starves the loop's own job — Plane card rounds were claiming nothing for the whole 45m harness bound (PR #746)
- 2026-12-21T02:54Z System health check: all green (uptime 9d, disks <=79%, 46 containers up); fixed swap 100%-full caused by 8 GiB stale /tmp build caches — cleaned to 2.7 GiB, swap 5.3 GiB free (job chat-1797803953-d96b)
- 2026-12-21T03:11Z loopd: capability tool — catalog check + progress ticks while waiting (fixes 'stalled: no progress' on capability{memory_search}); committed on epic-CHF-1/task-15 (e72eb5d1), NOT VERIFIED LIVE: no docker/root in this container
- 2026-12-21T03:26Z capability tool fix: refuse catalog-unlisted/invalid capability names up front + ProgressTick keeps quiet Long ops (capability wait) alive; tests+spec (review-c9a412ec, 148x stall timeout)
- 2026-12-21T03:43Z capability tool stall diagnosed: cap.request_changes had no worker; fix (catalog check + ProgressTick) verified, deploy pending loopd restart
- 2026-12-21T03:58Z [plan-machines-view-plan-1797412083-t2] resourced: standing brain lease stamped kind=brain + kind-validation tests at the HTTP door; full gate green (PR #747)
- 2026-12-21T04:08Z [plan-machines-view-plan-1797412083-t4] dashboard: Machine panel probes lifted to named functions for the Machines view (PR #750)
- 2026-12-21T04:09Z [plan-machines-view-plan-1797412083-t11] nav.html: added Machines nav entry (href /machines), one-element addition, existing entries byte-identical; live-verified via spare-port render (PR #749)
- 2026-12-21T04:12Z [plan-machines-view-plan-1797412083-t12] Machine panel title links to /machines (PR #751)
- 2026-12-21T04:22Z [plan-machines-view-plan-1797412083-t14] jarvis-chat: presence lease on resourced (kind=chat, link when JARVIS_CHAT_LINK set) — Machines page can name the bot's cube (PR #752, plan machines-view t14)
- 2026-12-21T04:23Z [plan-machines-view-plan-1797412083-t5] machines.go: MVW aggregator — wire types + gatherMachines (parallel probes, failure isolation, slotHolder/nodeStateFor); stacked PR #753 on #750 (retarget before merge)
- 2026-12-21T04:29Z mv-6 machines.go: memory bars (clamped + hatched unaccounted), waiting list FIFO w/ reasons, fallbackLink; 4 tests (PR #755, stacked on #753)
- 2026-12-21T04:30Z [plan-machines-view-plan-1797412083-t7] MVW t7: templates/machines.html — chassis SVG (tower/laptop), CSS-class slot cubes, token bars, stacked memory bars with hatched unaccounted + LimitMB tick (PR #756, stacked on #753)
- 2026-12-21T04:40Z [plan-machines-view-plan-1797412083-t8] machines.html: leases table + waiting list + 3 s /api/machines fetch-redraw with link-scheme gating and JS mirror renderers; TestMachinesTemplateTables/Polling added (PR #757, stacked on #756)
- 2026-12-21T04:42Z [plan-machines-view-plan-1797412083-t15] resourced stamps kind=voice on the voice window's GPU lease (SetVoiceLease, create+resize); link via VOICE_CALL_LINK (omitempty when unset). Voice path is Python and posts no lease — the card's Go-client premise didn't hold; stamped server-side like PR #747's kind=brain. TestVoiceLeaseKind + TestVoiceLease invariants, specs resourced/voice updated (PR #758)
- 2026-12-21T04:46Z [plan-machines-view-plan-1797412083-t16] brainlease: agent-round lease request sends kind=job + /jobs/<id>/log (PR #759)
- 2026-12-21T04:47Z [plan-machines-view-plan-1797412083-t9] Machines view t9: GET /machines page handler (handleMachinesPage, prober field, TestMachinesPage) — PR #760, stacked on t8 #757; live check deferred to t10 route task
- 2026-12-21T04:49Z [plan-machines-view-plan-1797412083-t17] capworker sends kind=worker on resourced lease requests, link when known (PR #761)
- 2026-12-21T04:51Z mv6-full-regression: full suite green after resourced kind/link; fixed load-flake TestShellTimeoutKillsGroup (PR #762)
- 2026-12-21T04:52Z [plan-machines-view-plan-1797412083-t10] dashboard: MVW routes registered — GET /api/machines (JSON, always-present errors) + GET /machines (HTML), TestMachinesRoutes green (PR #763, stacked on #760)
- 2026-12-21T05:10Z mv-7 live check: scripts/mv7-live-check.sh (3 named leases chat/job/voice, row+link+cube assertions, 9/9 PASS) + fix for boxLeases gpu-only filter that hid unnameable slot cubes (PR #766, stacked on #763)
- 2026-12-21T05:14Z [improve-errors-page-verify] /errors readability: fixer's output tail collapsed into a details block (PR #768)
- 2026-12-21T05:26Z improve refill 20261221: appended 9 new backlog entries (needs-reply roundtrip, /waiting revive actions, fix-class outrank #733, Ideogram editor #718, kokoro-tts off /map, review-on-brain #728, resourced kind/link #726, agent.log logrotate #730, igpu helper CLAUDE.md/64K #722)
- 2026-12-21T05:43Z improve: verified /waiting page Kill/Revive/Try-to-resolve controls work live end-to-end (probe job cycle through POST /api/waiting/resolve); no code change needed
- 2026-12-21T05:44Z [improve-needs-reply-roundtrip-verify] NEEDS-REPLY owner-ask round-trip (#724) verified live: ask→question→dashboard answer→wake-to-Ready→results/continuation wired; DM leg evidenced by msg_id on 3 open questions; timeout=switchboard checkTimeouts/14d; no broken stage, no PR
- 2026-12-21T05:59Z fix-class outrank verified live (2141 real deferrals behind 15-18 fix jobs) + 3 gate tests: order, owned-lane exclusions, fail-open (PR #769)
- 2026-12-21T06:29Z [improve-resourced-kind-link-verify] improve resourced-kind-link-verify: #726 kind/link validation verified live (400 probe), spec OK, surface is write-only on main (open stack #752/#756-#761); proposal imp-20261221-c0ad60 — #757 link gate rejects the plan's root-relative /jobs/<id>/log
- 2026-12-21T06:44Z [improve-igpu-helper-claudemd-64k-verify] jarvis-helper: report the served model from /props + flag stale deployed brief (PR #771)
- 2026-12-21T07:00Z [improve-refill-20261221-2] improve refill 20261221: appended 8 new backlog entries (improve-topup-repo-dir, no-cloud-ready-jobs-starve, task-runner-defer-storm, logrotate-coverage-gap, dep-blocked-invisible-cli, mv-stack-retarget-risk, loopd-silent-dispatcher, review-wait-no-deadline) + proposal imp-20261221-709357
- 2026-12-21T07:11Z [improve-improve-topup-repo-dir] improve round: diagnosed improve-topup REPO default pointing at the wrong tree (18 curated seeds silently skipped, 8 unconsumed); proposal imp-20261221-026170 posted, no code change
- 2026-12-21T07:18Z [improve-no-cloud-ready-jobs-starve] dashboard: queue plan marks ready jobs stranded by the no-cloud flag (driver_off chip + Workers 'cloud · off' badge) — PR #772
- 2026-12-21T07:19Z [imp-62b510-followup-webhook] imp-62b510-followup-webhook: webhook leg dropped by owner decision — specs+installer record it, timer stays 5min, throwaway docs deleted (PR #773)
- 2026-12-21T07:22Z [voice-tts-verify] voice-tts-verify: satellite TTS verified natural — owner heard the Kokoro broadcast, 'It sounded great' (keep Kokoro). Corrected specs that still named google_translate/Piper and recorded the measured tempo as owner-accepted (PR #774)
- 2026-12-21T07:28Z improve: logrotate-coverage-gap — posted proposal imp-20261221-e64460 (agent-cloud/resourced/dashboard/ha-publisher/watchdog logs have no rotation; only agent.log covered by PR #730). System-config round → proposal not implementation, per improve-loop rule 3.
- 2026-12-21T07:58Z [improve-loopd-silent-dispatcher] improve: loopd-silent-dispatcher verdict — loopd actively dispatching (1112 ticks, 36M prompt tokens/6.5h); gap is monitoring visibility; proposal imp-20261221-a2bcb0
- 2026-12-21T08:13Z [improve-refill-20261221-3] improve refill 20261221: appended 6 new backlog entries (round-env-rabbitmq-missing, plan-task-card-failure-wave, plan-verify-registry-gap, unmanaged-containers-ownership, pgq-live-usage-check, snapshot-service-coverage)
- 2026-12-21T08:45Z improve plan-verify-registry-gap: no gap left — qwen4-35b-a3b + qwen3.8-27b (all plan-job model ids) registered; plan-verify live run green (registry/pipeline/resident/delivery all PASS, exit 0); 12-14 failure root cause = stale working-checkout config mount, fixed by d167f0e4
- 2026-12-21T08:58Z [improve-pgq-live-usage-check] postgres live-usage check: verdict = still empty infrastructure (0 jobs, files mode, no connections since the 2026-12-15 pgqtest run); found the migration-version collision that silently skips 0002_transcript_ref; filed proposal imp-20261221-b1308f (no PR — system change)
- 2026-12-21T08:59Z snapshot: jarvis-stack-status now discovers stack units (core allowlist + systemctl discovery) and has an installer; 8 units visible instead of 4 (PR #776)
- 2026-12-21T09:15Z improve refill 20261221: appended 8 new backlog entries (round-prompt-engine-facts, job-record-mismatch-scan, mac-node-lan-live-check, drain-unknown-wait-verify, mqtt-lan-auth-check, plane-write-path-duplication, strata-engine-update-path, context-guard-stale-job-line)
- 2026-12-21T09:30Z [improve-round-prompt-engine-facts] improve: round briefs name Strata not llama.cpp; drift check scripts/check-agent-loop-md.sh --templates/--installed gated by go test ./scripts (PR #777, proposal imp-20261221-337348 for the reinstall)
- 2026-12-21T09:31Z improve: job-record-mismatch-scan — root-caused the title/instructions mismatch (jarvis-jobs add -prompt misuse, 2 records), store scan clean otherwise, proposal imp-20261221-c9b264 posted (no PR: queue behaviour = system work)
- 2026-12-21T09:44Z improve mac-node-lan-live-check: Mac verified live at 111.1.2.83 (ping/ARP/22 OK, SSH-from-box pending mac-2 key); plan doc updated with LAN-arrival section + registration gaps named (PR #778)
- 2026-12-21T10:02Z [improve-plane-write-path-duplication] IMPROVE: Plane write-path ownership split documented + 3 gaps filed (PR #779)
- 2026-12-21T10:03Z [improve-mqtt-lan-auth-check] MQTT LAN auth posture verified live (anon+guest refused rc=4, auth works, all-interface 1883 auth-only); scripts/mqtt_probe.py + posture notes in specs/rabbitmq.md, specs/ha.md, ha/README.md; retained discovery configs die on broker restart (feeds imp-20261214-bd67ff); stale permtest users proposal imp-20261221-e54452 (PR #780)
- 2026-12-21T10:12Z IMPROVE strata-engine-update-path: no update path existed for the brain's image pin (0.2.29 vs upstream 0.2.36); filed proposal imp-20261221-0252ff (tag watch + gated-update runbook)
- 2026-12-21T10:27Z improve refill 20261221: appended 9 new backlog entries (post-merge verification targets: #732 loopd broker wait, #724 needs-reply box, #720 rabbitmq hold, #718 ideogram editor, #709 pre-commit hook, kafka page post-retire, deploy-apply dep order, lanes idle-claim, EVB-36 reviewer e2e)
- 2026-12-21T10:37Z [chat-1797849265-0e36] DeepSeek-V4.1-Flash-1214 ruled out as local planner: 312 GiB of 748B-A16B weights vs 122 GiB RAM; verdict + numbers in docs/engine-choice.md (PR #781)
- 2026-12-21T11:23Z [chat-1797851868-4e2f] Mistral 5 Nano (NemoChonk-Nano-95B-A7B) evaluated for 24 GB: no quant fits (smallest 26.8 GB), Strata Compact pack is the pick; added to config/models.yaml as mistral-5-nano enabled:false, bench queued as bench-mistral5nano-4090 (PR #784)
- 2026-12-21T11:38Z [improve-deploy-apply-dep-order-verify] deploy-apply dep-order fix: duplicate edges/cycle-dump/dropped shared-spec targets in byDepRestart fixed with regression tests (PR #785)
- 2026-12-21T11:55Z [improve-lane-idle-claim-verify] lane accounting verified live (Waiting page = jarvis-jobs list = loopd metrics: ready 7, running 2/2 lane, waiting 18, parked 256); /waiting render buffered, clean 500 on mid-render failure (PR #786)
- 2026-12-21T12:02Z improve refill 20261221: appended 8 new backlog entries (proposal-decision-pile, proposal-stale-premise, igpu-helper-model-symlink-drift, review-worker-stale-image, improvements-page-weight, dangling-image-accumulation, plane-run-task-no-change, improve-topup-supply-rate) + posted proposal imp-20261221-81e52f on the undecided proposal pile
- 2026-12-21T12:17Z [improve-proposal-stale-premise] improve: /improvements stale count + stale view (PR #788); premise re-probe proposal imp-20261221-46eed4 posted
- 2026-12-21T12:23Z [chat-1797852985-3747] VibeThinker-3B benchmarked on iGPU+CPU: 12.63 tg on Vulkan1, not a helper candidate; igpu-bench.sh CPU rows fixed (PR #789)
- 2026-12-21T12:31Z review-queues spec: Verify live now checks each container's image id against its tag; documented the shared review-worker tag hazard (PR #790)
- 2026-12-21T12:31Z [improve-igpu-helper-model-symlink-drift] helper: documented swap path now names the served model (qwen3.5-4b.gguf); jarvis-helper --status queries /v1/models instead of stat-ing the stale jarvis-igpu.gguf symlink; drift check added (PR #791)
- 2026-12-21T12:46Z [improve-improvements-page-weight] /improvements trimmed (PR #793): proposal bodies now collapsed <details> + expand-all (laid-out text 495 KB -> 31.7 KB on the live 148-card pile); data-ts fixed from Go Time.String() to RFC3339
- 2026-12-21T12:49Z improve/dangling-image-accumulation: proposal imp-20261221-6ef50d (weekly in-use-guarded prune + reclaimed-space report); found review-sonnet/opus running on a deleted image
- 2026-12-21T12:58Z [improve-plane-run-task-no-change] improve: plane-run-task-no-change — verdicts on all 3 empty-diff failures (2 duplicate broker deliveries, 1 out-of-tree smoke card); proposal imp-20261221-0d8f87 posted
- 2026-12-21T13:13Z [improve-refill-20261221-7] improve refill 20261221: appended 8 new backlog entries (parked-pile-triage, impact-section-compliance, dashboard-lan-auth-posture, swap-window-history-audit, jellyfin-nas-mount-swap, loopd-hold-yield-verify, taskrunner-deterministic-block-verify, loopd-claim-recovery-verify); broker-env gap dropped as covered by open PR #787
- 2026-12-21T13:31Z dashboard: /parked triage page + parked/paused split on the Queue chip (PR #794); parked pile measured: 256 = 92 dep-blocked, 129 no-reason, 25 plan, 10 held
- 2026-12-21T13:44Z [improve-swap-window-history-audit] swap-window week audit (Dec 14-21): 4 voice windows all closed healthy, 0 photo/game windows (0 demand), 0 timeouts/forces; one failure named — resourced 42-min crash loop Dec 16 on broker-down-at-startup; proposal imp-20261221-8e309d posted (retry first connect + start-limit tuning)
- 2026-12-21T14:00Z [improve-jellyfin-nas-mount-swap] Jellyfin NAS media-swap record corrected against the live box: /mnt/jarvis is backups (JarvissFolder) not media; NAS Plex share reachable but empty; doc URL 111.1.2.222:8096 was dead (Jellyfin is .27); admin creds 401 (PR #795)
- 2026-12-21T14:01Z [improve-loopd-hold-yield-verify] loopd-hold-yield-verify (improve): PR #729 deployed (image 2026-12-20 17:24 PST, LocalOutranksLoop in binary); yield unexercised in production since merge (hold never active — 0 ready loop jobs, reviews frozen on approval); logic verified against live-store copy (2449 jobs); proposal imp-20261221-c9714b posted for yield logging
- 2026-12-21T14:14Z [improve-taskrunner-deterministic-block-verify] improve: PR #711 verification — no cloud card hit a deterministic failure since the 2026-12-16 merge (0 'cloud lane unavailable' events), so no card id to cite; found the inverse defect instead (Blocked cards re-run forever: 44 block events over 10 cards, 1d30ae65 blocked 12x, re-picked-up 3s after each block). Filed proposal imp-20261221-75376b, no code changed.
- 2026-12-21T14:14Z [improve-loopd-claim-recovery-verify] loopd claim-recovery audit: guards sound, /waiting live-verified, journal history wiped by 12-21 recreate — tally proposal imp-20261221-0a1587 posted (no PR)
- 2026-12-21T14:29Z improve refill 20261221-8: appended 6 new backlog entries (jobs-api-state-filter-ignored, metrics-nav-deadlink, post-reboot-stack-drill, cap-result-wake-e2e, ready-plan-jobs-triage, failed-job-owner-notify) + proposal imp-20261221-a22fcf (go-ci-gate); live finds: /api/jobs state filter ignored, /metrics nav 404s, 6 Plan: jobs idle in ready since 12-13
- 2026-12-21T15:02Z [improve-post-reboot-stack-drill] post-reboot stack drill: verified restart-policy matrix (46 running, 0 at restart:no) + post-reboot runbook in docs/services.md, PR #797
- 2026-12-21T15:17Z [improve-failed-job-owner-notify] dashboard /failed: recency line + whole-store cause table (PR #798); failure-notify gap filed as proposal imp-20261221-88c39a
- 2026-12-21T15:21Z [improve-ready-plan-jobs-triage] ready-plan-jobs-triage: six voice Plan: jobs (m1/rb/dash/dsh/oss/plugin-arch-plan-1) skipped as superseded — every plan is on main; cause of the 8-day stall was the lane filter routing on the spec driver while no-cloud idles the cloud lane (proposals imp-20261221-8d6157, imp-20261221-b6ee01); PR #799 fixes raw-UTC queue/Workers timestamps
- 2026-12-21T15:28Z [improve-refill-20261221-9] improve refill 20261221: appended 8 new backlog entries (notes-persist-cadence-gap, jobs-cli-state-filter, merge-allow-empty-audit, kafka-retire-leftovers, unexplained-strata-pull, voice-window-not-implemented, memory-duplicate-job-source, broker-switchboard-together-restart)
- 2026-12-21T15:45Z jarvis-jobs: list -state + unknown-state error; corrected spec's phantom -json flags (PR #800)
- 2026-12-21T15:46Z notes-persist cadence gap: updated the one open notes-only PR (#754) with the disk-only 12-16/12-17 days + disk supersedes for buckets/11-20/12-12..15/12-20 (all superset-verified); nudge = imp-20261214-628be1, still unapproved
- 2026-12-21T15:59Z [improve-merge-allow-empty-audit] merge-allow audit: merge_allow is advisory (reviewturn.Decide has no runtime caller); 92/300 recent merges by the bot identity on 2026-12-15/16; docs/review-merge-gate-audit.md + proposal imp-20261221-1e9ef8 (PR #801)
- 2026-12-21T16:00Z [improve-kafka-retire-leftovers] kafka-retire-leftovers: retire checklist (docs/service-retirement.md) + scripts/retire-leftovers.sh read-only sweep + specs/dashboard.md stale kshadow line fixed (PR #802); live cleanup filed as imp-20261221-3a005d
- 2026-12-21T16:14Z [improve-voice-window-not-implemented] improve: voice-window-not-implemented — premise false (window implemented + verified live since 12-14, ELR-139 passed); fixed stale specs/moshi.md failure-mode claims (PR #803)
- 2026-12-21T16:27Z improve round: memory job/jobs source split verified as file-class split, not duplication (0 path overlap); proposal imp-20261221-51fa5b posted (document names vs merge)
- 2026-12-21T16:31Z [improve-broker-switchboard-together-restart] broker-switchboard-together-restart: cause of the 2026-12-21T14:58Z rabbitmq+switchboard restart is a hand stop/start (dockerd hasBeenManuallyStopped=true, Created unchanged) — not deploy-apply, not a job round, not infra-restart; prior round's deploy-apply guess corrected. loopd's claim gate never re-dials after a broker restart (2172+ identical 'channel/connection is not open' lines over 1h30m) — still degraded. PR #804 docs only; proposals imp-20261221-47d19d + imp-20261221-d49eca.
- 2026-12-21T16:44Z [improve-refill-20261221-10] improve refill 20261221: appended 7 new backlog entries (art-gallery-crash-verify, loopd-tick-cap-verify, watchdog-maintain-window-audit, engine-facts-drift-audit, discord-mode-switch-verify, failed-pile-triage, worktree-midround-wipe)
- 2026-12-21T17:00Z [improve-loopd-tick-cap-verify] loopd-tick-cap-verify: all 3 PR #714 fixes verified live on loopd (tick_max_tokens=16384 default effective; /tmp exec probed in-container; task-runner cancel deployed+route live) — cancel unexercised since Dec 20 deploy, proposal imp-20261221-59b9cc for cancel logging
- 2026-12-21T17:03Z [improve-art-gallery-crash-verify] art gallery crash diagnosis: gallery sound, 'crash'=art container stopped by swap window close; dashboard Gallery button now mirrors art state (PR #805)
- 2026-12-21T17:16Z [improve-watchdog-maintain-window-audit] watchdog maintain-window audit: verdict + docs PR #808 (deadline-re-arm runbook fix, 3 spec failure modes, journal-vs-file-log audit trap)
- 2026-12-21T17:32Z [improve-discord-mode-switch-verify] dashboard: Modes card on the Machine panel — the three NoBrakes switches (!fullauto/!automode/!keepgoing) now visible on the dashboard, reading the same Redis keys the CLI writes (PR #809)
- 2026-12-21T17:34Z [improve-failed-pile-triage] failed-pile triage: /failed categorises all 117 failed jobs into 16 causes with per-cause actions, counts over the whole store and ?cause= filtering (PR #810); lifecycle proposal imp-20261221-9c044c
- 2026-12-21T18:00Z [improve-refill-20261221-11] improve refill 20261221: appended 7 new backlog entries (photo-retry-after-fix, e2e-gate-job-pollution, memory-notes-index-timeout, cascade-3-run-followthrough, fix-class-rank-deploy-check, jarvis-jobs-lanes-flaky, jobs-mcp-endpoint-verify); live backlog had been 100% consumed
- 2026-12-21T18:14Z [improve-e2e-gate-job-pollution] improve round e2e-gate-job-pollution: proposal imp-20261221-6ae2cb — tag e2e gate stand-in jobs so dashboard history can exclude them (no code; system improvement)
- 2026-12-21T18:16Z revived orphaned photo job dash-1797872308-c389 (errq retry was lost when the fixer's first round skipped it while parked) + posted proposal imp-20261221-03610c for the errq Resolve silent-drop gap
- 2026-12-21T18:31Z [fix-dash-1797872308-c389-2] capworker: dead-letter now notifies the requester with a terminal error Result on ReplyTo (fixes jarvis-photo 10min silent timeout, job dash-1797872308-c389) (PR #811)
- 2026-12-21T19:00Z jobs-MCP endpoint verified live over the LAN path; two doc claims corrected (tools/list is not role-filtered; audit op names are jobops ops, not tool names) + doc test (PR #813)
- 2026-12-21T19:14Z [improve-refill-20261221-12] improve refill 20261221-12: appended 8 new backlog entries (notes copy-back verify, HA MCP health, CLAUDE.md machine-state audit, scheduled-proposal status stall, plane-bridge project coverage, AMQP LAN exposure, orphan volume hygiene, switchboard wait-state persistence)
- 2026-12-21T19:45Z [improve-claudemd-machine-state-audit] claudemd machine-state audit: fixed task-runner/:8080 misattribution + 27-vs-33 Plane prefix list in agent instruction files; added scripts/check-agent-claude-md.sh guard (PR #815)
- 2026-12-21T20:00Z IMPROVE: plane-bridge webhook coverage audit — workspace webhook is_active=false since Nov 29 (catch-up masking it); proposal imp-20261221-8a7f32
- 2026-12-21T20:01Z [improve-amqp-lan-exposure-check] amqp-lan-exposure-check: verdict — guest absent+loopback-locked, all consumers internal w/ secret creds, 5671 intended but TLS material self-signed; proposal imp-20261221-c58797 filed
- 2026-12-21T20:14Z [improve-switchboard-wait-state-persistence] switchboard wait-state audit: verdict = persisted, restarts orphan nothing (live-proven across 14:58Z restart + controlled 20:14Z restart); listener-file leak -> proposal imp-20261221-00079f
- 2026-12-21T20:31Z [improve-refill-20261221-13] improve refill 20261221: appended 6 new backlog entries (live file now 223) — github-webhook-leg-decommission, monitoring-ui-lan-exposure, bench-nano-igpu-redispatch, owner-ask-quality-rule, engine-restart-1835-attribution, stack-status-band-breakdown; proposal imp-20261221-ace2f4 posted
- 2026-12-21T20:44Z github-webhook-leg-decommission: live-inspected (bridge up, :8103 LAN-open, zero real deliveries, listener zombie, timer verified) and posted decommission proposal imp-20261221-892cc2 superseding imp-20261214-62b510
- 2026-12-21T20:45Z [improve-monitoring-ui-lan-exposure] improve monitoring-ui-lan-exposure: live-verified Grafana admin/admin open on LAN + Prometheus/exporters bound on all interfaces with zero LAN consumers; posted proposal imp-20261221-1447f2 (password change + 127.0.0.1 rebinds), no PR — system change awaits approval
- 2026-12-21T20:52Z [chat-1797885797-b138] github-poller: the GitHub bridge's polling half — polls pulls (ETag), publishes github.pull_request with the webhook path's payload shape; seeded first poll, -migrate -since replay; live-verified poll+publish+real event (PR #816) (PR #816)
- 2026-12-21T21:15Z engine-restart-1835 attribution: the 2026-12-21T18:35Z brain start was a clean image.generate window (resourced.log 10:32:27/10:34:57-08:00), not a bypass — swap.log looked empty only because it stamps naive host-local time. PR #817 labels the machine panel's swap stamp '(host-local time, not UTC)' + failure mode in specs/engine.md and docs/brain-swap.md; proposal imp-20261221-170349 for the audit side.
- 2026-12-21T21:16Z [improve-stack-status-band-breakdown] stack-status: queue band composition (top job-id families per band, human + --json) — PR #818
- 2026-12-21T21:29Z [improve-refill-20261221-14] improve refill 20261221: appended 7 new backlog entries (ci-main-module-gate, audit-weekly-output-check, odo-repo-activity-check, cap-catalog-accuracy, image-describe-output-path, fable-review-gate-check, swap-handoff-note-lifecycle)
- 2026-12-21T21:46Z [improve-ci-main-module-gate] ci: go gate for main module on PR-to-main + hermetic lanes_test (RESOURCED_URL pin) (PR #820)
- 2026-12-21T21:48Z [improve-audit-weekly-output-check] audit-weekly: the weekly report now reaches the 08:00 digest — think_digest reads notes/audits/ over the same window (PR #819); findings→action loop filed as imp-20261221-a42eb4
- 2026-12-21T22:19Z chat: GroundingRule — the brain invented a Mistral benchmark and queued a job on it; prompt now forbids invented results (PR #823)
- 2026-12-21T22:20Z [chat-1797891358-4346] Mistral Nano coding bench: harness fixed (auth + spot-check inputs + scored 86-check battery on both models), PR #824; bench itself still needs an owner window
- 2026-12-21T22:28Z [chat-1797891358-4346] Mistral Nano coding bench: scored the brain baseline (4/5 exercises, 78/86 checks at an 8192-token cap), fixed a 4th harness defect (the token cap was deciding the score; truncation now flagged), added a GPU-free preflight and the iGPU round's brief (PR #824)
- 2026-12-21T22:37Z [improve-swap-handoff-note-lifecycle] swap: igpu rounds lease the 4090 — sidecar driver resolution fix + jarvis-swap out --wait; bench-nano-igpu-window queued for the Nano numbers (PR #825)
- 2026-12-21T22:45Z improve refill 20261221: appended 6 new backlog entries (remote-branch-hygiene, third-party-image-currency, agent-mailbox-roundtrip, audio-transcribe-e2e, kanban-inprogress-writeback, finish-guard-enforcement); live backlog now 236 entries
- 2026-12-21T23:21Z [improve-agent-mailbox-roundtrip] agent-mailbox round trip verified live (ask --wake -> answer --corr, --board mirror once each on EVB-37); 3 broken legs filed as proposals imp-20261221-aa4046/-f64daa/-f7be7d
- 2026-12-21T23:25Z audio.transcribe E2E traced: path verified (wav 161s/19s, mp4+aac 3s), video-only clip fail-fast fix (PR #826), proposal imp-20261221-f9ba70 for artifact indexing
- 2026-12-21T23:29Z kanban write-back investigation: no code path writes a kanban status (only the dashboard PATCH handler); 3 stuck in-progress tasks are failed 2026-11-10 sweep jobs; recorded in specs/board-cli.md (PR #827)
- 2026-12-21T23:32Z improve-finish-guard-enforcement: audit complete — enforcement verified with live evidence (lock held by running jobs, live finish refusal, no settled-job leaks), 2 MCP bypass paths proposed (imp-20261221-8db87c), no PR per improve rules
- 2026-12-21T23:40Z [chat-1797849265-0e36] DeepSeek-V4.1-Flash corrected: Xolotl (strata-dsv41) runs the IQ2_XXS set on this box — fit check says 2,338/15,360 experts in VRAM; download restarted (257 GB), PR #781 corrected, job xolotl-dsv41-serve-1 queued
- 2026-12-22T00:12Z [fix-bench-nano-igpu-window-1] watchdog: detect iGPU Vulkan device-lost wedges invisible to /health — scans container log for DeviceLostError, escalates deduped; tested 6/6, deployed+verified live (PR #828)
- 2026-12-22T00:16Z [xolotl-dsv41-serve-1] DeepSeek-V4.1-Flash planner installed on Xolotl: 257 GB SHA-checked, pack verified (--pack-info), port 11437, serve script + spec + runbook (PR #829)
- 2026-12-22T00:25Z [improve-refill-20261221-16] improve refill 20261221: appended 7 new backlog entries (igpu vulkan crash-loop, failed deploy-apply unit pile, worktree prune releases 0, rabbit permtest user leak, sched-audit orphan container, silent pg restore drill, installed CLI drift) + proposal imp-20261222-9ffe09 (disk reclaim 176G)
- 2026-12-22T00:31Z iGPU device-lost crashes diagnosed; routed to open PR #828 + prevention proposal imp-20261222-750981 (no PR — #828 covers it)
- 2026-12-22T00:44Z [improve-worktree-prune-released-zero] worktree-prune released-zero triaged: 250/270 finished trees notes-only-dirty (structural), 5 exit-128 unregistered-dir errors, 20 tree-only notes files; proposal imp-20261222-015306 posted (no PR — system change)
- 2026-12-22T01:44Z iGPU Vulkan device-lost root-caused and fixed: -ub 128 on engine-igpu (llama.cpp default 512 exceeds the amdgpu 10s compute-ring timeout on a deep-context prefill) — PR #832, engine recreated live, 15.3K-token prompt clean, bench-nano-igpu-window requeued


- 2026-12-22T01:48Z improve refill 20261222: appended 7 new backlog entries (benchrun-deploy-verify, dsv41-pack-verify, igpu-ubatch-fix-verify, review-fable-idle-check, installed-cli-drift-audio, audio-transcribe-failfast-verify, igpu-device-lost-recovery)

- 2026-12-22T01:53Z [fix-deploy-ab81767-c9274f5-1] deploy-apply: a unit the host does not know is a MANUAL step, not a failed deploy (skipped host targets, Input.HostUnits from systemctl list-unit-files); BENCHRUN_REPO defaults to the deploy tree; jarvis-benchrun installed and active (PR #834)
- 2026-12-22T01:54Z [chat-1797904238-0e4c] benchrun: recipes/unit point at the deploy tree, recipes fails loudly, installer refuses a stale checkout; installed + verified live (PR #835)


- 2026-12-22T01:58Z [benchrun-compare-notify] jarvis-benchrun: headline numbers in the Discord line + compare subcommand (PR #836)

- 2026-12-22T02:04Z [benchrun-dashboard] jarvis-benchrun results on dashboard /benchmarks: runner writes result.json on finish, dashboard scans newest 20 (PR #837)


- 2026-12-22T02:12Z [improve-dsv41-pack-verify] dsv41 planner: packinfo verb + fixed the bare --pack-info check the spec/runbook told people to run (PR #838)

- 2026-12-22T02:17Z [improve-igpu-ubatch-fix-verify] igpu -ub 128 fix verified live (args, deploy tree, 0 crashes, clean helper call); spec Verify live now asserts the running args (PR #839)

- 2026-12-22T02:18Z review-fable idle-check: verdict keep (dormant release gate, registered+reachable, never fired, 2.9MiB idle) — proposal imp-20261222-664c2e (dashboard review visibility + bot-mode wiring)


- 2026-12-22T02:58Z Mistral 5 Nano section on the dashboard /benchmarks page, vendor numbers labelled, 'not measured here' callout (PR #840)


- 2026-12-22T03:22Z [fix-xolotl-dsv41-serve-1-2] agentjob: resumeSessionID refuses to re-attach a session that outgrew the driver's context window (fix for xolotl-dsv41-serve-1 'Prompt is too long' crash) — PR #842

- 2026-12-22T03:27Z [improve-installed-cli-drift-audio] image-freshness: a service sharing another's image (capability-worker cpu placements) was called RUNTIME-ONLY, hiding real drift — fixed, PR #843

- 2026-12-22T03:30Z [improve-audio-transcribe-failfast-verify] audio-transcribe fail-fast (PR #826) verified live on the running worker; multi-clip batch-abort found and proposed as imp-20261222-00c59d; spec updated in PR #844

- 2026-12-22T03:35Z [improve-igpu-device-lost-recovery] improve igpu-device-lost-recovery: verified iGPU Vulkan device-lost recovery is fully automatic (driver ring reset 9/9 + docker restart policy 1-5s, no manual restart ever needed; watchdog detection fired live 12-21 16:00 → Discord); recovery path recorded in specs/engine-igpu (PR #845)

- 2026-12-22T03:47Z [improve-refill-20261222-2] improve refill 20261222: appended 8 new backlog entries



- 2026-12-22T04:29Z [improve-cap-deadletter-e2e] cap-deadletter-e2e: verified #811 dead-letter e2e live (malformed echo dead-lettered, terminal error Result reached ReplyTo = wake trigger); fixed dashboard ListDead head-peek bug (showed oldest 50 of 74, fresh letters + requeue/drop invisible) -> newest window; dead_at via qTime; PR #847


- 2026-12-22T04:45Z [improve-chat-grounding-rule-deploy] verified #823 grounding rule live in jarvis-chat image (binary carries all 5 strings), spec+test agree; brain round prompts correctly omit it (chat-specific rule) — no-op improve round

- 2026-12-22T04:49Z [improve-tts-sim-test-lan-exposure] LAN-exposure audit (kokoro-tts/sim-racetrack/whisper-test): all three binds intended, verdicts recorded in docs/services.md, whisper-test identified as HA's STT (PR #848)

- 2026-12-22T05:01Z [improve-swap-help-engine-footprint-stale] improve: stale brain VRAM footprint claims corrected in jarvis-swap help (now points at jarvis-stack-status), specs/engine.md, render-network, moshi-voice-plan, art-model, modal-smarter-ai, art_service.py, think-backlog (PR #849)

- 2026-12-22T05:02Z [improve-hermes-agent-container-provenance] improve round: hermes-agent provenance corroborated existing pending proposal imp-20261221-80ba65 (keep + spec + pin); no duplicate filed

- 2026-12-22T05:16Z [improve-refill-20261222-3] improve refill 20261222: appended 9 new backlog entries (5 completed-project verifies for #830/#809/#806/#810/#822, 4 durable-stack: plane-sync, review-sweep, queue-worker legacy queues, events.live-test 434-message backlog)


- 2026-12-22T05:32Z improve-nobrakes-switches-live-verify: verified Modes card on Machine panel renders real flag state from Redis — no UI changes needed

- 2026-12-22T05:47Z [improve-agent-run-restart-follow-verify] agent-run-restart follow-verify: verified the 2026-12-21 19:04 deferred restart live (armed mid-round, restarted at the gap, no round killed) and that both installed scripts are byte-identical to origin/main; added scripts/agent_run_restart_test.go — 4 stub-driven tests that fail on the pre-#806 script — plus the after-arming recipe in specs/agent-run.md (PR #850)



- 2026-12-22T06:03Z [improve-plane-sync-outward-verify] plane-sync outward audit: spec corrected to match live behaviour (PR #851); proposal imp-20261222-800906 filed for a health probe

- 2026-12-22T06:15Z review-sweep container audit: proposal imp-20261222-83e8d1 posted (keep, not decommission; needs reconnect + health hook + deploy-tree config mount). Two job premises corrected: it IS a compose service and DOES have a spec.

- 2026-12-22T06:18Z [improve-queue-worker-legacy-queues] improve: worker legacy-queues audit — verdict KEEP (background=live plan pipeline; voice/fix/image/coding dormant, no producers); proposal imp-20261222-bf73e4 posted

- 2026-12-22T06:32Z improve-events-live-test-backlog: events.live-test verdict = purge/delete + fix TestEventPublishLive '#' binding; proposal imp-20261222-87a1fc posted (queue soaks worker heartbeats, 1305+ msgs, 0 consumers)

- 2026-12-22T06:48Z [improve-refill-20261222-4] improve refill 20261222: appended 6 new backlog entries (deploy-apply-unknown-unit-verify, repo-refresh-listener-reconnect-verify, jobs-mcp-write-tools-e2e, ci-red-pr-review-gap, external-deps-watch-gap, discord-command-surface-audit) — live backlog now 273

- 2026-12-22T07:02Z [improve-deploy-apply-unknown-unit-verify] verified PR #834 live: installed jarvis-deploy-apply dry-run turns host-unknown units into MANUAL steps (exit 0). Filed proposal imp-20261222-388bff — manual hint names the wrong install script when a spec owns several (installScript returns the first).


- 2026-12-22T07:16Z [improve-jobs-mcp-write-tools-e2e] improve: jobs-mcp write-tools e2e — verified the POST /mcp write path live (7/9 tools, both refusal rules fire, all writes+refusals audited); target already good, no change/PR


- 2026-12-22T07:30Z improve external-deps-watch-gap: live-confirmed Plane/HA unmonitored + 5 silent dead board writes; proposal imp-20261222-32cc2d posted (no PR — system change, rule 3)


- 2026-12-22T07:49Z improve refill 20261222: appended 7 new backlog entries (map-health-probe-audit, jobsdb-epic-conflict-rot, stale-review-waiting-pile, review-worker-image-rebuild, board-outbox-notfound-class, machine-panel-swap-stamp-verify, backlog-archive-pass); posted proposal imp-20261222-e2dd21 (reviewer-flow offload for the 23-PR open wave)

- 2026-12-22T08:04Z [improve-map-health-probe-audit] System map probes audited + fixed, window services (art/bench) marked optional, localhost probes banned in specs (PR #855)

- 2026-12-22T08:06Z Triaged the jobs-db part-1 stack: closed #647 #674 #675 #677 #678 #679 #680 #686 with per-PR verdicts, replacement PR #854 (mergeable, 4 ahead/0 behind main) carries the rest; proposal imp-20261222-fe21c6 names the 2 pieces in neither (docs/jobs-database.md, 4 folder-walking scripts)




- 2026-12-22T08:17Z stale-review-waiting-pile: producer named (EnsureReview task-done path), orphaned-capability-op deadlock found (requeue does not clear it), proposal imp-20261222-83c6d4 posted, Nathan notified re review-bd2eea97


- 2026-12-22T08:34Z board-outbox notfound class inspected: all 5 dead entries stale/undeliverable (RVB project never existed, QDB-27 card gone, PR #806 merged, #658 closed); proposal imp-20261222-24b694 posted; comment preview on board-outbox dead rows PR #858

- 2026-12-22T08:37Z [improve-machine-panel-swap-stamp-verify] machine-panel-swap-stamp-verify: #817's host-local swap-stamp label verified live on :8080; found+fixed Leases-card bug (time.Time struct truthiness rendered every granted lease as 'queued' with year-1 data-at) (PR #859)


- 2026-12-22T08:45Z [benchrun-dashboard-runner] dashboard /benchmarks run-a-benchmark box, queue table and cancel (PR #861)

- 2026-12-22T08:48Z [improve-backlog-archive-pass] improve-backlog-archive-pass: live improve backlog trimmed 393->19 lines (280 consumed entries archived to backlog-archive.md), docs+spec PR #863, auto-archive proposal imp-20261222-d54763



- 2026-12-22T10:48Z [watchdog-chat-bot-down] watchdog: chat bot (jarvis-chat) down → auto docker start + Discord report, cap/failure escalates with docker-logs pointer; 13-case fake-docker test; PR #868

- 2026-12-22T10:49Z [improve-refill-20261222-6] improve refill 20261222: appended 8 new backlog entries (modelfetch deploy gap, benchmarks live view, card titles, spool snapshots, github poll dedup, photo failed-jobs triage, digest audit announcement, nano battery)

- 2026-12-22T11:01Z [improve-modelfetch-host-deploy-verify] jarvis-modelfetch host service installed (active, boot-enabled) and verified live: library.json published, HF search/files endpoints answer with quants+sizes+fit hints, real 27MB download sha256-checked via dashboard API; spec Verify-live updated (PR #869)


- 2026-12-22T11:16Z [improve-taskrunner-card-titles-verify] Verified PR #862 (loopd card-task titles): fix deployed in running task-runner (binary 00:55 PST, cardName symbol), real parked-card prompt through deployed logic returns the card name; zero card tasks created since restart (pipeline idle/parked since 12-21), 160 pre-fix tasks keep honest generic titles with card name in instructions — nothing mislabelled; honest no-op, no PR

- 2026-12-22T11:18Z [improve-benchrun-spool-snapshots-verify] improve: verified benchrun spool snapshots - all working correctly (no fixes needed)


- 2026-12-22T11:44Z [improve-photo-failed-jobs-triage] photo-failed-jobs-triage: stale-closed 7 November photo chat-jobs (4x CDJ-plush, 2x test-image, 1x numbers-in-4-squares; 5x no-delivery-marker, 2x context-thrash, all pre-cutover, never delivered) via jarvis-jobs skip with per-job reasons; verified gone from /failed on :8080; no requeue (same igpu driver failed 7/7); CDJ offer to Nathan on Discord


- 2026-12-22T12:01Z [improve-nano-coding-battery-verify] nano-coding-battery-verify: battery re-run live on the Strata brain /v1 — 5/5 exercises, 86/86 checks (2026-12-21 run: 78/86); no PR, measured score handed to open PR #840 which owns the /benchmarks section

- 2026-12-22T12:16Z [improve-refill-20261222-7] improve refill 20261222: appended 8 new backlog entries (moshi-idle-line-honesty, jobsdb-parity-after-rebuild, cpu-cap-workers-image-refresh, rabbitmq-restart-cause, bench-code-recipes-smoke, benchmarks-docs-drift-check, engine-restart-window-check, voice-engine-default-check)

- 2026-12-22T12:32Z [improve-moshi-idle-line-honesty] stack-status: the Voice line classifies moshi as ready/loading/idle/failed/down — an exited (0) container outside a voice window is now 'idle by design', not 'down'; only an open voice window with moshi down is a problem (PR #871)




- 2026-12-22T13:04Z [improve-bench-code-recipes-smoke] improve bench-code-recipes-smoke: /benchmarks hid bench-worker default-OutDir results (nested cap-<cap>/<corr>/); loadBenchRuns now scans cap-bench.run/ one level deeper; smoke run on cpu proved brain-untouched path (PR #872)



- 2026-12-22T13:18Z [improve-voice-engine-default-check] voice-engine-default-check: verified the call-engine resolution order (per-call override -> VOICE_CALL_ENGINE/local.env -> default moshi; a call tonight runs on moshi) and fixed two specs/voice.md statements that did not match the code (missing voicechat depends_on edge; engine_up probes engine-voice only) (PR #874)

- 2026-12-22T13:32Z [improve-refill-20261222-8] improve refill 20261222: appended 6 new backlog entries (benchmarks-cancel-verify, repo-refresh-resubscribe-check, whisper-test-container-audit, phase-task-failed-jobs-triage, jobs-store-done-prune-audit, jobops-audit-visibility)

- 2026-12-22T13:48Z benchmarks /benchmarks Cancel button now confirms what it sent and relabels at click (PR #875)

- 2026-12-22T13:55Z [improve-repo-refresh-resubscribe-check] repo-refresh-listener: #821 reconnect fix activated (was installed but never restarted into service); installer fixed to restart; channel-loss reconnect test added to spec and verified live (PR #876)


- 2026-12-22T14:03Z [improve-phase-task-failed-jobs-triage] Triaged the 12 phase-* + 20 task-* failed jobs by family; docs/failed-pile-triage-phase-task-2026-12-22.md (PR #877)


- 2026-12-22T14:20Z [improve-jobops-audit-visibility] dashboard: job-changes audit table scrolls inside its card on narrow screens; audit page verified live (PR #878)

- 2026-12-22T14:34Z [improve-refill-20261222-9] improve refill 20261222: appended 7 new backlog entries (bench-runs-disk-growth, jobsdb-postgres-dark-store, unusable-replies-root-cause, jobs-list-title-field, dsv41-planner-first-run, notes-dangling-commits-recover, review-sweep-eod-digest-stale)

- 2026-12-22T14:46Z [improve-bench-runs-disk-growth] improve: bench-runs disk growth - inspected, no code; 2 proposals filed (imp-20261222-1aad0c bench-runs ctnr-data retention, imp-20261222-506d7b engine conversation-spill retention)



- 2026-12-22T15:07Z [improve-jobs-list-title-field] dashboard: Title column on Recent Jobs + side-task labels on /parked and /failed (PR #879)

- 2026-12-22T15:18Z [improve-dsv41-planner-first-run] dsv41 planner audit: not installed (138 GB shards deleted, pack cannot load); preflight now gates on --pack-info (PR #880)

