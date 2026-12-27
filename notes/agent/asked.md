# asked — what Nathan has asked about or decided
# One line per topic: `- <UTC ts> <topic / decision>`. Group by theme as they recur.
# These are the *themes*; the specific words and history live in the vector
# graph (job transcripts + Discord logs), searchable via the memory service.

- 2026-10-28T03:22Z [chat-1792998605-81b4] Nathan wants the agent to keep notes (done/system/asked) wired into the vector graph
- 2026-10-28T03:23Z Local brain / model choice — which model runs the agent; decision: Qwen3.8 27B as the brain, no separate coder model for now (revisit qwen3-coder-next only if the brain's coding proves insufficient).
- 2026-10-28T03:23Z Voice — wake-word detection, STT/TTS, and the mic path (PWA/HTTPS secure context, client-side VAD auto-stop, webm/opus decode); plus voice-chat tool calling to schedule jobs and search job history.
- 2026-10-28T03:23Z Queue & worker priority — the ordering jobs > fix > build > background, runtime re-prioritization of band order, and keeping the highest non-empty queue unpaused so fixes take priority.
- 2026-10-28T03:23Z Dashboard — a /logs page (engine status + log tails), in-progress / recently-finished job lists, and the drag&drop queue linked from the status bar.
- 2026-10-28T03:23Z Cost — measuring power cost: kWh and $ from GPU power draw for local jobs.
- 2026-10-28T03:23Z Mobile — the Jarvis Chat PWA (iOS + Android).
- 2026-10-28T03:23Z Conversation notes — keep notes from all conversations (agent rounds in git; Discord/voice verbatim, gitignored).
- 2026-10-28T03:23Z Memory — a local vector graph over the work logs so the agent/chatbot can recall what was done and what is queued next; this round: start keeping structured notes (done/system/asked) fed into it.
- 2026-10-28T03:23Z Recurring "is this clean?" checks — e.g. GLaDOS/Portal: is the branch present and the working tree clean. Expect similar verify-a-state checks; answer with evidence, not a guess.
- 2026-10-28T03:57Z Nathan wants FreeToken as second runner: install+verify now, then VRAM-spare benchmark (100/150/200/250/300 MB free) of qwen3.8-flash-next (job chat-1792976974-392b)
- 2026-10-28T04:21Z Voice chat app mic: 'permission denied, never asked, still denied with everything allowed' (chat-1793001320-4d10) — classic non-secure-context signature, not a settings issue
- 2026-10-28T04:39Z Nathan reported the Discord chatbot was 'stumbling' (replying 'Sorry, my brain stumbled'); wanted it fixed so it actually answers.
- 2026-10-28T05:36Z Nathan on PR #93: 'you have MCP access to HA — is it not in your tools?' — confirmed it is and works; corrected PR; Whisper-STT fix still to be applied on the HA box
- 2026-10-28T06:26Z Nathan: worker must check the kanban entry (kanban ID in job title) and read task+epic+comments before building; worker must be able to comment on the kanban with questions — CLAUDE.md gets that line once the comment system ships
- 2026-10-28T06:50Z Own voice channel bypassing Home Assistant: UniFi Protect camera mics (RTSP audio) as input, Sonos (S1 RCP announce) / Google Nest (Cast) / camera speakers (Protect talk) as direct output; future mics expected — built as kanban epic ed9ecd12, 12 tasks, design doc PR #96
- 2026-10-28T07:19Z Nathan asked (job chat-1793010774-0126) whether the Ryzen iGPU could serve as another model handler — investigated, PR #97, recommendation: keep disabled
- 2026-10-28T10:21Z Nathan asked (job chat-1793177028-8f95): a way to upload a md or other file with a plan, and a worker takes it and creates all the jobs around it — decided: dashboard upload enqueues the breakdown job; the actual job creation happens in the worker's round.
- 2026-10-28T20:11Z Nathan's repeated theme (Oct 26-28): fix jobs must always run before build, build before background — resolved by PR #64 + #74, original job 6cbc closed on evidence
- 2026-10-28T20:30Z Nathan (job chat-1793091300-027f): discord daemon should be able to trigger photo gen, and there should be a site displaying all generated images
- 2026-10-28T20:38Z Nathan: fix PR #97 (iGPU investigation) — it was CONFLICTING with main; wanted it mergeable for review
- 2026-10-28T22:37Z !photo posted no image — Nathan asked to debug the art/Discord posting path; also: he'll check jarvis-brain status next job if local chat feels off
- 2026-10-28T23:01Z Nathan (job chat-1793219773-c61e): service restart must be triggerable from jarvis-jobs interface or Discord even when the daemon is down
- 2026-10-28T23:26Z Nathan: always-on small model (CPU, or iGPU if accessible) as a helper for setup changes and self-restart — iGPU route adopted
- 2026-10-29T01:20Z Nathan wanted to watch the worker's thought process and progress live in a page; suggested Redis as the transport.
- 2026-10-29T02:05Z Live worker view re-queued as duplicate (chat-1793228762-fd2a); confirmed live on main via merged PR #104, Nathan said close it
- 2026-10-29T03:46Z Nathan wants worker logs human readable, not raw stream-json; he confirmed he was on the raw log page when he saw the json
- 2026-10-29T04:53Z Nathan asked for an output of running containers + currently loaded models; he suspected a qwen2.5 chatbot on the iGPU — confirmed: Qwen2.5-3B Q4_K_M on :11435 is the jarvis-helper model
- 2026-10-29T07:31Z Nathan (job chat-1793252684-1127): open PRs have merge conflicts — check and fix all open PRs' mergeability
- 2026-10-29T07:59Z Nathan asked to benchmark the Qwen2.5-3B helper model on the CPU against the iGPU (the CPU-offload trade-off)
- 2026-10-29T18:22Z Two helpers (CPU + iGPU)? other models for the box? — answered: deep helper = 30B-A3B on iGPU on-demand, CPU stays free (job chat-1793249102-d283)
- 2026-10-29T19:51Z Photo workflow: wanted the thinking mind to write much better image-generator prompts from casual requests, with special modes — photoassist for refining prompts with context, photocheck for iterating with the generator (job chat-1793252974-720f)
- 2026-10-29T21:11Z Nathan: schedule all of the kanban tasks for MOE benchmarking — the four vram-cache points of epic f4cf6031 (100/150/200/250 MB free VRAM, Qwen3.8-Flash-Next on FreeToken)
- 2026-10-29T22:29Z Nathan wants the smaller iGPU model as an option for running rounds/jobs (e.g. MOE benchmarks) that need the 4090
- 2026-10-30T00:33Z Nathan: which image gen model is active and does it support reference images (img2img)? — answer: Z-Image-Turbo, t2i only (job chat-1793307525-a7df)
- 2026-10-30T01:59Z research all t2i models we could run (even off-VRAM) with blurbs + time estimates; photo gen config check (Z-Image-Turbo, t2i only)
- 2026-10-30T02:48Z Nathan wants an image-generator benchmark to pick the new art model: 20 prompts (incl. reference-image, img2img, subject-consistency x4), blind Tinder-swipe voting site, full per-image metrics (time, it/s, VRAM, power), avg/best/worst per model, fast UI
- 2026-10-30T03:13Z Nathan re-sent the image-generator benchmarker design+plan ask (job chat-1793327656-30ec) — duplicate of the 02:48Z plan round; closed with evidence, no rework
- 2026-10-30T03:44Z Nathan (2026-10-29): t2i model benchmark plan — pick the new art model via 20 fixed prompts, blind Tinder-swipe voting, per-model metrics (plan job plan-jarvis-model-downloader-1793259146)
- 2026-10-30T07:07Z Grafana dashboard metrics were down (job chat-1793338721-45ee, 2026-10-30) — panels all showed no data
- 2026-10-30T23:28Z Nathan uploaded the Plane work-board plan (2026-10-27): self-hosted Plane CE on the NAS + plane-bridge on the AI box + 'plan:<model>' label-driven planning (Plan/Decompose/Review, approve in Plane, per-location gpu/cpu/igpu execution, one PR per epic); P1 NAS deployment is his manual step
- 2026-10-31T10:41Z 2026-10-31 Nathan provided the Plane key: first pointed at a NAS folder (unreachable - no NAS creds on AI box), then dropped /home/agent/planekey.txt in the agent home dir; env wiring (PLANE_URL/PLANE_API_KEY) is pending chat job chat-1793441273-bca6
- 2026-10-31T18:47Z Nathan: add Plane URL+key to the daemon env config (key handed via planekey.txt in the AI-box home dir, NAS folder itself unreachable); keep the key out of the repo and never print it
- 2026-11-01T02:03Z Nathan asked to audit last-24h camera logs and flag any process unexpectedly touching camera devices or producing audio artifacts (2026-10-31)
- 2026-11-01T02:24Z Nathan: hearing 'bonking noises' on a camera (10-31 22:13PDT) — asked for backdoor UniFi camera diagnosis incl. reconnect loops, audio track issues, processes writing to the stream
- 2026-11-01T03:09Z P5 decision (job plan-epic-planner-plan-with-m-1793259204-5): migrate open items only to Plane, not history; queue a follow-up if Nathan wants history. Open-item definition: every epic counts as open (old board has no closed state); task open = status != done.
- 2026-11-01T04:40Z P6 of the work-board plan: agent identity on the Plane board — model-prefixed comments on touched items, Discord status messages carry the board link.
- 2026-11-01T06:58Z one project per epic — Nathan's decision 2026-10-31, now the board standard (reorganize everything, put it in CLAUDE.md)
- 2026-11-01T07:27Z Nathan: fix PR 109 — it was CONFLICTING after main moved on (Plane/epic-projects rounds); resolved by merging main into the branch, all notes entries kept (job chat-1793508467-d4d3)
- 2026-11-01T09:05Z Enforce one Plane project per epic — convention file + sync scripts (chat-1793508833-9f69)
- 2026-11-01T09:27Z Nathan asked for work-board Phase A model registry: config/models.yaml with PLAN.md schema, planner role gates the selector, disabled entries hidden not deleted
- 2026-11-01T10:20Z Work-board plan Phase A continues per PLAN.md task order (A2 merged as PR #131 content, A3 shipped in PR #131); A4 next (VRAM/RAM fit check).
- 2026-11-02T05:49Z A6 (job plan-epic-planner-plan-with-m-1793259204-12): per-location queues jobs.gpu/cpu/igpu each with its own worker so CPU/iGPU jobs (e.g. audio transcription) run alongside the GPU job; game watchdog pauses only the GPU queue
- 2026-11-02T11:32Z B1 (plan_epic jumps the background queue): find and fix the root cause of the broker not honoring message priority. Resolved — it was the wrong queue-argument name (x-priority vs x-max-priority). B2 (worker model swap / cloud API) and B3 (Plan/Decompose/Review prompts + task schema) are next.
- 2026-11-03T00:19Z Work-board Phase B is done through B5 (approval + re-plan); Nathan's plan has Phase C next: run_task execution on a toy epic, escalation/Blocked, and auto-PR
- 2026-11-03T17:41Z Nathan noticed the Grafana token-per-second/decode panels weren't reporting correctly (job chat-1793680868-98b5) — wanted real engine throughput visible; decided fix = scrape the engine's own metrics endpoint instead of the worker's per-job counters.
- 2026-11-03T18:17Z Nathan: when the worker is deep in work, use the igpu or cpu model for communication/voice
- 2026-11-03T18:41Z Nathan uploaded the Reel plan (open-source Plex clone: Go media server on the 4090 box + web/Android/iPhone/Apple TV apps, Jellyfin as day-1 fallback) and wanted it queued as work items; open decisions for him at Gate 1 (scratch vs fork, MIT vs GPL, Apple dev account, users, name).
- 2026-11-04T00:46Z Nathan wants full auto mode: a flag that lets the agent run queued jobs at any point (any time of day), as long as there is work in the queue — not just the nightly window (job chat-1793749887-62af, PR #143)
- 2026-11-04T10:05Z Nathan: 'create a new agent based on the features of Deepseek's super agent' and integrate it into the existing system; round instruction !automode on (auto_mode set on)
- 2026-11-04T17:46Z Nathan: when the worker is done with a task it should update the PLANE task — tool + CLAUDE.md instruction (job chat-1793781308-8f20)
- 2026-11-04T17:57Z Nathan: enable the fullauto loop (17:35Z '!fullauto on'; the stale chat container queued it as a job — now fixed, the flag is on and the loop runs ready jobs at any time)
- 2026-11-04T18:54Z Nathan (Reel P0 round): NAS creds live in bootstrap.env — save in tools, use NAS for storing benchmark/results; clear the Steam library; mount 2TB Windows drive for NAS backup; format+use the empty 1TB SSD.
- 2026-11-04T19:48Z Nathan: fix PR #147 (was CONFLICTING after main moved); the round's 'Jarvissfolder is what I meant' was a NAS clarification (share name `Jarviss`, job chat-1793820896-38de) attached to this round, not a PR change
- 2026-11-04T20:01Z Nathan: stop the Steam Big Picture process and delete all of the Steam library for now (job chat-1793821235-c342)
- 2026-11-04T20:13Z Nathan wanted disk space of all drives visible in Grafana
- 2026-11-04T20:23Z Nathan: chatbot or flag listener cannot change nobrakes flags — fix it and enable fullauto (done same round; the loop now runs ready jobs unattended)
- 2026-11-04T20:34Z Nathan proposed adding 'save benchmark results to Jarviss' as a standing default for future jobs (job chat-1793820896-38de); confirmed yes — NAS is the durable store, the 1TB local is working space.
- 2026-11-05T03:43Z requeue all previously failed jobs within the day — scope = failures finished today (local), older failures left alone
- 2026-11-05T04:37Z Nathan: auto_mode + fullauto buttons on the Discord next-steps question, plus a keep-working-even-if-something-failed mode (job chat-1793831245-3eb6)
- 2026-11-05T06:07Z Nathan wants GLM 5.3 flash benchmarked alongside the MoE sweep: its own project, cache-amount tests, and a spot in the potential-models registry
- 2026-11-05T09:28Z Nathan: !full_auto on / !auto_mode on discord commands + buttons next to local/igpu; chatbots must not answer daemon commands, not tell him to run !build/!fix for a mode change, and not queue a job for one themselves
- 2026-11-05T11:43Z Nathan: when I reply to a message, the bot should take what I'm replying to in with the context (job chat-1793863563-afa2)
- 2026-11-05T14:57Z Nathan: 'the photo generation seems to be broken' (job chat-1793859813-fc82) — shipped the VRAM-wait fix (PR #164); open decision for him: how to partition the 4090 between the agent brain's KV and the art model (work-slot ctx size / duplicate Docker engine)
- 2026-11-05T16:33Z [chat-1793847447-ba6c] Nathan asked to 'relist' the bunch of jobs that failed in the last few hours — turned out to be a single connection-refused burst when the brain engine was briefly down (Nov 4 ~22:25 → Nov 5 ~00:01)
- 2026-11-05T17:15Z Nathan wants to steer a running worker from the job log UI: inject messages into its thought loop (Talk box) and stop its work (Stop work button, park + skip to next in auto/full-auto) — delivered in PR #161, verified live 2026-11-05
- 2026-11-05T21:53Z Nathan asked what the 'zombie engine' means (queue site, 2026-11-05): explained — docker container Up but on no network, unreachable, while the systemd unit serves the real brain. He wants the worker failsafe (this PR) and will need to pick the brain-deployment reconciliation option.
- 2026-11-05T22:38Z Nathan asked for a frame document: all discord commands + how the whole system works + every container/db/service and their connections (job chat-1793853777-c10e)
- 2026-11-06T00:07Z Nathan questioned the bot's 'agent-run is not running' status claim — bot status messages must be truthful
- 2026-11-06T02:20Z Nathan wants the brain to be able to pause, hand watching to the igpu helper, run photo jobs on the 4090, come back, and resume without re-planning — protocol now lives in tools + CLAUDE.md (job chat-1793860390-eb5b, PR #168)
- 2026-11-06T03:30Z Nathan wants an image generator queue above all queues except voice and fix — photo generation should almost always take priority
- 2026-11-06T04:48Z Nathan: audit 8 days of work logs, find where the model repeats the same questions or re-investigates machine state it should already know, and update tools/prompt/references to eliminate the repeated thinking.
- 2026-11-06T11:14Z Nathan asked how to get Plane board work to the agent: tags? set to ready? what's the holdup — answered in docs/plane-to-queue.md (Ready IS the trigger; no per-task tags; holdup was C1 unmerged + broker-restart gap, both fixed). Also asked (Discord buttons, 3am): start planning the ~35 Backlog epic tasks now / a few / later.
- 2026-11-06T15:25Z Nathan wanted the queue watcher itself to open/close the brain-swap window for photo work — pull a photo job → unload brain → load photo AI → run → put brain back — instead of the manual swap-out/swap-in job bracket
- 2026-11-06T23:09Z Nathan: photos need their own priority (below fix, above build/background); !photo should queue + batch rather than fail when VRAM is tight; !photonow / !photoassistnow go on a queue above fix and pause everything (swap out -> generate -> swap back -> brain resumes); sending images to Discord is welcome, not annoying
- 2026-11-06T23:47Z Nathan wanted the photo queue visible in the dashboard queue UI (it was buried in the build band) and a way to edit the text of queued work (PR #180)
- 2026-11-07T01:00Z Nathan: !photonow/!photo images were not being posted to Discord (root causes: un-restarted watcher + failed rounds marked done); also asked for a link on the queue dashboard to the page with all generated images.
- 2026-11-07T03:02Z Nathan: fix all open PRs to make them mergable (job chat-1794017962-5065)
- 2026-11-07T04:00Z Nathan: image generator tasks must show as in progress on the queue page with access to logs (queue page = JARVIS UI at :8080)
- 2026-11-07T11:34Z Nathan wanted the historical total tokens processed in Grafana, plus tokens per month and week (job chat-1794019399-8818)
- 2026-11-08T05:54Z Nathan: photo-tagged jobs must not ask brain/sonnet/igpu — they run on the image generator in the swap window. Follow-up job chat-1794102878-59c7: photo-queue visibility on the :8080 dashboard (loaded model, RAM, on-hold) and a Discord post when a photo finishes.
- 2026-11-08T07:18Z Nathan wants photo-swap insight on :8080 (loaded model, changes in flight, RAM, on hold) and photos posted to Discord when they finish — visibility fixed in PR #192; delivery path re-verified; live test = the 4 queued photos in the next swap window
- 2026-11-08T11:42Z [chat-1794106018-34cb] Nathan: prevent notes/docs PR merge conflicts — asked whether the same non-code file is written in most PRs and if I can stop (2026-11-08, job chat-1794106018-34cb)
- 2026-11-08T12:27Z Nathan: replying to a worker's Discord message must be ignored by the chatbot (never schedule a job), read+used by the worker, and acknowledged with a thumbs-up
- 2026-11-08T13:24Z Nathan: the igpu should have its own container and its own port, the worker should know the igpu container is different and how to reach it, and the igpu should stay alive almost the whole time — photo swap windows stop only the brain (job chat-1794122808-9116)
- 2026-11-08T13:50Z Nathan: the image gallery was showing a localhost address — fix it to the IP; standing rules: all links accessible by computers on the network (no localhost), all dates/times use moment, and show the correct timezone (job chat-1794123627-6324)
- 2026-11-08T15:02Z Nathan: image generation should not need any model (not even the iGPU helper) — pure code that stands up the generator, waits, generates, saves, DMs, galleries, and queues a follow-up with the image if the job asked for one; the job creator decides on follow-ups
- 2026-11-08T16:03Z 2026-11-08: Nathan asked for auto mode on (nightly gate). It was already on; confirmed. fullauto also on, keepgoing off.
- 2026-11-03T19:19Z Nathan: make NoBrakes the highest priority and start working on it next
- 2026-11-08T23:06Z Nathan: the image generator only did 1024x1024 — he wants landscape 16x9 (and by extension other shapes/sizes) (2026-11-08).
- 2026-11-08T19:57Z Nathan: EVB Phase 0 — merge cursor/dashboard-job-logs-5db6 with pagination, sweep stale notes/bench branches into one commit, resolve Reel branches per Gate 1 decisions; he merged PR #204 mid-round (active PR merging)
- 2026-11-08T21:28Z HomeAI TTS announcements: Nathan confirmed keep (yes-cherry-pick, 2026-11-08, EVB-6)
- 2026-11-08T22:13Z Nathan resolved the 2026-11-05 zombie-engine deviation: option A — compose container canonical (keep) (2026-11-08, EVB-7; recorded in notes/agent/system.md + PR #205)
- 2026-11-08T23:50Z EVB-8 build was a pure plan-task (no new Nathan decision). One open item for Nathan to confirm on PR #205: the plan wrote StartedAt/FinishedAt time.Time with no json tags; I added started_at/finished_at for wire-format consistency with the snake_case siblings.
- 2026-11-09T11:55Z Gallery URLs must not be localhost/127 — viewable from any device; the fix sat unmerged in PR #200 since 11-08, so loopback links were still being posted
- 2026-11-10T03:12Z Nathan: benchmark NVIDIA's Dory as iGPU+CPU models in parallel with the 4090 brain; switch iGPU (and later a CPU lane) if tok/s decent; asked whether cpu/igpu workers have their own RabbitMQ queues. Decision: no switch (iGPU tg 3.56 < 4 t/s gate and 3.8× slower than 3B; CPU 1.16 vs 22.9); lanes exist (jobs.cpu/jobs.igpu) but are empty — no models registered, no CPU engine → DRY project.
- 2026-11-10T04:30Z Nathan asked for a !fixnow action (2026-11-09): the fix-band analog of !photonow — interrupt whatever is running and do this fix first; it uses the same model so it takes over the slot; on cancel, save the interrupted work's context/output to Redis (~1 day TTL) so the task picks back up, and check Redis at the start of every work round.
- 2026-11-10T05:06Z Nathan wants a total redesign of the queue webpage: purple as anchor color (others welcome), graphics + moving features, mobile friendly, intuitive; build the new one beside the old ('don't break the old site'), sunset old after he's happy (chat-1794263128-a1f4)

- 2026-11-10T09:19Z Nathan queued the GLM 5.3 flash VRAM cache sweep plan (dashboard upload 2026-11-10) — GLM joins the MoE benchmark list with its own Plane project GLM and 6 cache points
- 2026-11-12T08:49Z Nathan is away from home for a week — real-device voice test of PR #241 deferred to the queued pr76-app-verify job; device-test checklist (Expo Go, Android first) left on Discord + in the PR
- 2026-11-11T03:56Z Nathan: add RabbitMQ cadence queues (hourly/daily/weekly/monthly) + a Dockerized cron publisher + a weekly subscriber that has the brain audit its notes/files and report still-needed / could-change / should-remove (chat-1794362317-f034, PR #235)
- 2026-11-10T22:24Z Nathan wants Claude Fable (claude-fable-5-1) available as a planner but strictly opt-in: plan work only, only when he explicitly picks it as the planner — never a default or fallback for the local planner
- 2026-11-10T21:05Z audio.transcribe clip source (EVB-22): 'use a downloaded clip for now' — real UniFi camera-clip E2E pending a Protect API token / NAS share
- 2026-11-12T12:17Z Nathan (10-27): make voice sound natural/conversational, not a bad GLaDOS imitation; 11-12 asked via Discord (timed out, away until ~11-19): give agent SSH to HA box / fix Piper add-on options himself / leave queued — he chooses the Piper access path
- 2026-11-13T19:23Z Nathan: Sunshine is desktop streaming only — must NOT stop the brain; a Steam game should (any game, intensity detection waived; STEAM_GAME_EXCLUDES is the opt-out)
- 2026-11-13T20:10Z Nathan wants a place to give the agent secrets (API keys etc.) that he can add/remove but never view back
- 2026-11-18T05:20Z Nathan delegates open-ended 'find work from Plane and do it' rounds — pick a Backlog Plane item, build it, PR + notify + move to Done (did T2I-3).
- 2026-11-18T13:06Z Nathan (Discord 11-18): wants the benchmark results surfaced — asked about the Qwen flash results, then asked for a website page with all MoE run metrics/results
- 2026-11-18T13:23Z Nathan asked for the Qwen 3.8 Flash Next VRAM sweep results summarized per memory config (100/150/200/250 MB free) — 2026-11-18; followed by the /benchmarks dashboard page (PR #260)
- 2026-11-18T17:21Z Nathan: find the optimal MoE cache size at 128K context for all MoE models, results to the benchmark page, install a model as thinker/planner/coder if it's a good coder; coding exercises as part of the benchmark
- 2026-11-18T18:12Z Nathan, home 2026-11-18: wants to test the voice chat (sent him PWA + /voice/chat URLs after the ffmpeg fix)
- 2026-11-20T22:29Z Nathan: is the 48" LG OLED TV (111.1.2.167) spying? Wanted an RE plan ('Reverse Engineering Anything'); plan delivered (PR #278), execution queued on his go
- 2026-11-21T02:42Z Nathan: check the prompt/context window continuously before each turn; add compressing and trimming unneeded context so work goes on for longer
- 2026-11-21T12:24Z Nathan: 'the grafana dashboards are broken' (2026-11-21) → chose anonymous viewer access; confirmed he'd been using the admin/admin login
- 2026-11-21T12:53Z Modal: Nathan wants to read ALL pros/cons before any decision; explicitly no auto-scheduling of follow-up work (2026-11-21, PR #286 §9 decision points)
- 2026-11-21T15:09Z JS race-car sim: arrow-key toy car on a B/W track + a fake camera feeding a logic-gate circuit that drives the car (Nathan's idea, planned 2026-11-21; RAC series)
- 2026-11-23T02:45Z Nathan: the RAC camera was meant to be a top-down view of everything — the circuit determines where the camera is (not the car's forward view)
- 2026-11-24T11:32Z owner 2026-11-24: fix the moe-128k iGPU runs — figure out what's going on and fix it so the iGPU can take over
- 2026-11-26T02:04Z ELR cards become queue jobs: driver from the card's runs-on tag (local brain vs sonnet), all set ready, scheduled strictly in card order
- 2026-11-28T02:24Z [chat-1795830917-bc0e] ELR epic progress check: 'there's more ELR jobs on Plane' — wants the backlog (M4+) moving; M4 needs sonnet split first
- 2026-11-28T02:44Z Nathan asked for the ELR M4 cards to be split and queued (via Discord, 2026-11-27): small cards, local model builds where it can, sonnet only for Gate B, the mock-up and docs.
- 2026-11-29T08:23Z Why so many jobs on Sonnet? (ELR-1 plan tags 45/76 cards executor_model=sonnet; dispatch runs spec driver faithfully) — decision 2026-11-29: deliberately tagged, so leave them on Sonnet
- 2026-11-30T03:52Z Nathan 2026-11-29: for this job 'implement' = build a plan + make jobs on Plane; the plan must be ELR-compatible and added into the ELR project (not a new project/epic)
- 2026-12-02T18:44Z [voice-tts-verify] Satellite TTS verify (voice-tts-verify) deferred by Nathan 2026-12-02: 'Work on that later, I'm gone for a week' — parked until ~12-09; the HA satellite is offline since 12-01 05:53 UTC
- 2026-12-03T00:04Z Nathan: the queued ELR jobs should run on LOCAL, not Sonnet (2026-12-02) — the Sonnet spec was a bulk over-spec at queue creation, not a per-card decision.
- 2026-12-05T20:56Z Nathan (2026-12-05): Qwen 4 bench chain — run ALL tasks on Sonnet, not igpu/local; the igpu 32K context can't hold a long download round
- 2026-12-07T18:00Z ELR-1 m5-6a card check off-by-one: check demands 13 SKIPs but the card lists exactly 12 tests - needs a one-digit card fix (13->12) or the 13th test named
- 2026-12-07T21:25Z Nathan219 wants himself added as requested reviewer on all current and future ready PRs (not assignee — assign is permission-blocked); workflow ships in PR #325, supersedes #324's assign approach.
- 2026-12-07T21:57Z DeepSeek superagent: pivot our harness to theirs and build plugins instead? (2026-12-07 — evaluated: no full pivot; it's an MIT research prototype)
- 2026-12-08T19:09Z Strata/llama.cpp brain swap (job chat-1796747809-0f49), decided INFEASIBLE 2026-12-08: Strata is MoE-only and cannot run our dense qwen35 brain. Nathan to choose (a) close-as-infeasible + queue 'MTP head on llama.cpp', or (b) re-scope brain to a MoE model. (docs-only PR #330; job parked)
- 2026-12-09T04:20Z owner (2026-12-08, on the Strata job chat-1796747809-0f49): use Strata with MTP enabled for all MoE models — dense Qwen3.8-27B brain stays on llama.cpp (MTP head via --spec-type draft-mtp is the near-term speed work); Strata+MTP is the path only if the brain becomes MoE
- 2026-12-10T00:24Z Nathan (2026-12-09): make sure the tokens/s metrics work on the new Strata brain — dashboard throughput panels + gauge fixed (strata:last_decode_tok_s) in PR #332
- 2026-12-10T00:34Z [chat-1796862284-10f9] Nathan decided (2026-12-09) the qwen4 brain stays at 128K context — asked whether to bump to 256K after finding native support is 1M; he chose to keep the tuned 128K default.
- 2026-12-10T07:03Z voice-tts-verify due (deadline was 2026-12-09T18:00Z): satellite assist_satellite.home_assistant_voice_09897c still unavailable since 12-01T05:53Z (re-checked 2026-12-10); the job is still waiting and its wake continuation re-parks; the Piper length_scale fix on the HA box still needs Nathan's 11-12 option (SSH / he fixes in UI / leave queued) — no re-queue while the speaker is offline
- 2026-12-10T20:18Z Nathan (12-10): all workers should spin up with a current mainline of their repo, non-destructively, multiple instances with own trees, minimal fetching from one shared mainline — plan PR #347, impl scheduled J1-J6; J5 (agent-run off live checkout) awaits his call
- 2026-12-10T20:27Z Nathan: chatbot must stay on qwen4 35B; qwen3-coder-next not needed unless a task explicitly names it as target model
- 2026-12-10T21:46Z Nathan (2026-12-10, queue-site reply to the ODO task-28 worker message): 'Why are we using SQLite?! We should have an actual database' — ODO store. Plan context: InfluxDB is the telemetry SOURCE (HA writes it, internal/influx reads it); SQLite is the local store for processed drives/charges/idles per spec 5.7 + task-28 card. Answered via Discord: nothing deviated; asked whether he wants the processed store server-side (InfluxDB write-back or Postgres) — that would re-plan the ODO epic store tasks.
- 2026-12-10T21:50Z ODO store decision (2026-12-10, owner via Discord, replying to the SQLite question): 'Everything should be in an actual database' — no SQLite in ODO; processed results (drives/charges/idles) re-planned onto InfluxDB (the stack's real DB, raw telemetry source) unless the owner names another (Postgres). Replan job queued: odo-replan-no-sqlite.



- 2026-12-10T21:53Z ODO database decision (2026-12-10, owner follow-up): processed data fits Influx — keep InfluxDB for drives/charges/idles (time-window aggregation, same-timestamp rewrite = upsert); Postgres only if ODO later needs SQL-grade analytics. Told the owner the caveats (no partial updates/transactions; joins clunkier).








- 2026-12-10T22:28Z Nathan 2026-12-10: idle time should inspect/improve the system and UIs instead of random thinking; system improvements need an approval page + auto-scheduling; thinking de-prioritized to last resort



- 2026-12-10T23:14Z Nathan: ELR benchmark must run now, not nightly (declined the nightly-schedule proposal); kafka transition work halted — rabbitmq stays if queue introspection is reliable.



















- 2026-12-12T09:49Z Nathan to approve InfluxDB homeassistant retention 365d→infinite (ODO Gate 0, needs go per spec §0). Unavailable Rivian charging/TPMS entities = gen2 hardware limit, report-only.























- 2026-12-12T11:18Z Nathan: stop all Kafka transition work; RabbitMQ stays unless queue inspection is unreliable








































- 2026-12-13T00:57Z [plane-run_task-03149c48-ad6e-4bed-965d-8bec4f162049] ELR-79 B2 baseline could not run 2026-12-12: brain swapped out by vc-1's voice spike loop, local lane held by 13 stale loopctl-* loop jobs (ELR-82 leftovers), 57 real jobs ready. Needs a quiet machine; procedure in docs/runtime/bench/baseline-local.md





- 2026-12-13T01:30Z [chat-1797122834-cdf4] Nathan: none of the jarvis websites should be password protected (stated 2026-12-12, job chat-1797122834-cdf4) — he then cancelled that run ('nevermind, cancel this run'), so nothing was changed; re-queue if he still wants it



- 2026-12-13T01:48Z 2026-12-13 Nathan: fix the login — on being shown the three auth surfaces he chose to wait for mu-9 (Discord OAuth) rather than build an interim password login






















































- 2026-12-14T00:30Z Nathan wants his M1 Max MacBook as a cluster node: extra brain slots on the one queue/scheduler, seen by resourced+dashboard with owners, come-and-go safe, plus an MLX voice model that runs well on M1 (2026-12-13)
- 2026-12-14T01:03Z Nathan (voice 2026-12-13): new behaviour arrives as a plugin on the event bus — declared events, settings schema, on/off switch, settings on /settings automatically, a spec each; Jarvis is an OS around the AI with one queue and slots anywhere on the network, so nothing gets a private queue or scheduler
- 2026-12-14T01:06Z Nathan (voice 2026-12-13): try DeepSeek's super agent as a plugin host despite the preview/breaking changes; framing = Jarvis is an OS around the AI, one queue, VRAM anywhere as slots, no private queue or scheduler
- 2026-12-14T03:00Z Nathan 2026-12-13: the default planning worker is local; cloud planners stay opt-in
- 2026-12-14T03:25Z Nathan enabled parallel cloud workers (pq cards) and saw workers interfering and the bill climb; he asked for investigation and a fix.
- 2026-12-14T13:28Z Nathan wants Jarvis turned into a clean open-source product under a new org and name (not Jarvis): big spec first, lessons kept, dead code and stale references out. Framing: an OS around the AI - one queue, slots for any VRAM anywhere, behaviour as plugins, no private queues or schedulers.
- 2026-12-14T18:10Z [improve-dsh-trial-prereq-check] DSA deepseek trial: plan (PR #464) merged 2026-12-13 but no dsa-* cards ever queued; proposal imp-20261214-24e05e posted 2026-12-14 — needs his approval + the dsa-3 GitHub-identity decision (one shared bot account / second account / stay on the App); no DeepSeek cloud key needed (plan default: local brain only)
- 2026-12-15T04:47Z Nathan asked (improve proposal): register the GitHub webhook manually on ImMakingAJarvis/ai-agent-build — app token gets 403; asked on Discord, awaiting



































- 2026-12-15T11:19Z Nathan's plan card runner-drop-stdout-tee: do not redirect the raw stream anywhere yet — the zstd transcript sidecar is a separate card.




























- 2026-12-15T13:48Z rvb-9 (live review-bot E2E) blocked and requeued 2026-12-15: needs merges of #616 #617 #622 #626 #631, plugind deployed with the reviewbot plugin, and Nathan's review-App step before the throwaway-PR test can run.



- 2026-12-15T14:06Z fix job for t8 done: mid-round jarvis-jobs finish context loss fixed (PR #637); t8 retry will re-hit its external blocker (eight unmerged JMC PRs)















- 2026-12-15T15:47Z Nathan: the jobs-db plan cards are being dispatched ahead of their blockers — pgq-23 was queued as runnable while pgq-6/11/13 are still open PRs. Queue ordering needs his call (merge the stack, skip until deps land, or build stacked anyway).











- 2026-12-15T18:23Z pgq-25 (retire Kafka/kshadow) stays gated on Nathan's Retire/Keep answer; the 2026-12-15 errq fix job was a false positive from the gated job's intentional finish-1, diagnosed, no code change.
- 2026-12-15T18:31Z Kafka/kafka-exporter/kshadow Retire-Keep question re-asked 2026-12-15 ~10:24 and timed out again (~8 min, no answer) — still pending from Nathan; pgq-25/t63 stay gated on it










































- 2026-12-15T22:22Z pre-existing red on main: go test ./... fails at internal/errq/hook_test.go:226 (syntax, from merge 95ec58e); go test ./specs/ has 22 facts-drift hits — needs a fix job, not part of any pgq PR



- 2026-12-15T22:33Z [plan-jobs-db-plan-part1-1797287312-t60] t60 db-mode live gate is a merge-gate: needs JDB part-1 PRs (#656-#692) merged and jarvis-jobs installed from main before backfill/verify/db mode can run



















































































- 2026-12-17T12:36Z Owner (2026-12-17, via queue site): capability workers (image-gen/llm-small/image-describe) must NOT load models or hold leases while their queues are empty — load only when work arrives; a loaded worker may stay alive ~5 min idle, then die.




























































- 2026-12-21T07:19Z Owner decision 2026-12-21 (q-467c51a6): drop the GitHub webhook leg — 'we're not opening our system'; port 8103 stays closed, jarvis-repo-refresh.timer (5min) is the permanent refresh path




- 2026-12-21T07:28Z [improve-task-runner-defer-storm] improve round: task-runner fix-gate defer storm inspected — posted proposal imp-20261221-b88cab (bounded defer + log dedup + worker heartbeat); awaiting approval
























- 2026-12-21T10:37Z 2026-12-21 Nathan wants DeepSeek-V4.1-Flash-1214 as the planner (q-060140e3 pending): it does not fit 122 GiB RAM — offered keep-the-brain vs arm qwen3.8-flash-next (93 GiB, pulled, disabled) on :11436 in a swap window; also asked whether to requeue the 6 ready opus plan jobs on the local planner
- 2026-12-21T10:43Z improve round: PR #732 verified live (image rebuilt post-merge, retry path bounded-tested); gap filed as proposal, not implemented






- 2026-12-21T11:23Z Nathan asked whether to bring Mistral 5 Nano in for coding; the two decisions parked with him are the Strata 0.2.36 upgrade and opening a manual swap window for the bench










- 2026-12-21T12:44Z Nathan (2026-12-21): benchmark and run Nvidia Cascade 3 30B (Nemotron-Labs-Cascade-3-30B-A3B) with a good quant, unsloth if possible — candidate brain; adoption decision after 4090 numbers.

























































- 2026-12-21T20:44Z Nathan 2026-12-21: drop the GitHub webhook leg (port 8103 stays closed, 5-min repo-refresh timer permanent); owner floated poller-conversion via queue site — proposal imp-20261221-892cc2 awaits his A/B pick



- 2026-12-21T21:00Z [improve-bench-nano-igpu-redispatch] Nathan answered the Mistral 5 Nano bench ask 'Give it to the iGPU' (2026-12-21T11:37:54Z) — meaning the igpu driver lane, not the 7800X3D iGPU hardware (2 RDNA2 CUs cannot run a 95B MoE; both pinned llama.cpp builds predate nemochonk, packs are Strata/CUDA format). The bench still needs an owner-opened swap window.











- 2026-12-21T22:20Z Nathan approved re-dispatching the Mistral Nano bench on the igpu driver; he was told the image-description result he acted on was fabricated















- 2026-12-22T00:27Z Nathan decided (2026-12-21, q-23e6e554): the DeepSeek-V4.1-Flash planner's first launch and verification run on the igpu driver, not the brain









- 2026-12-22T02:59Z Nathan wants the Mistral results posted; real bench blocked on the Strata 0.2.36 upgrade and an owner-opened swap window


- 2026-12-22T11:45Z improve job delegated stale-close-vs-requeue decisions per job; CDJ-plush photo request from Nov was never delivered - owner offered a fresh re-run instead of auto-requeue
