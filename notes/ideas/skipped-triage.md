# skipped-triage — 89 skipped = 1 open ask worth requeueing, 3 to confirm with Nathan, ~84 archive

Think job 2026-11-23. The skipped pile is 100% pre-2026-11-12: 37 chat-era
jobs (Oct 23 → Nov 12), 39 from the original TASKS.md build plan
(phases 2–7 + bootstrap + nice-to-haves), 4 voice-era, 3 temp probes, 5
stragglers. I verified each category against the live machine, not memory.

## Categories (verified)

- **Build plan (39) — deliberate prune, superseded.** The plan assumed
  Ollama + 5 hand-written phases; the actual build diverged (llama.cpp
  brain, compose stack, RabbitMQ, dashboard, Prometheus/Grafana, token
  ledger all exist). Nothing in the pile is missing capability — the
  cost-estimate/approval-gate items are subsumed by the capability cost
  catalog + token-ledger + opt-in cloud models. → **Archive all 39.**
- **Chat-era (37) — 35 closed, 1 mode toggle, 1 open ask.**
  - PRs 53/55/76/144 are all **merged** (verified via gh) → the four
    "fix merge conflicts / fix pr 144 / pr76-app-verify" jobs are dead.
  - Dashboard template error, kanban epics not saving, kanban link gone,
    voice 404/reconnecting/ScriptProcessorNode, "chatbot died/broken",
    vector-graph-in-prompt, GLaDOS remnants (it is now a deliberate voice
    TTS profile), image-gen-not-unloading-VRAM (swap-window controller,
    EVB-27), Ollama/HF Qwen downloads (brain is GGUF on llama.cpp now),
    context-overflow question (context-guard hook + docs/context-window.md),
    duplicate-listener/duplicate-enqueue cluster (chat stack fully
    replaced by jarvis-chat + switchboard), "two systems responding"
    (same rebuild), worker-stream-json (answered with the live view page,
    10-28 notes), Qwen2.5-3B CPU-vs-iGPU bench (done 10-29,
    docs/igpu-model-handler.md), two-helpers question (answered in
    notes/helper-model-options.md). → **Archive.**
  - "Enable Auto Mode" (chat-1793850317) — mode change is a switch, not a
    job; the skip was correct. → **Archive.**
  - **Open:** "make yourself a discord avatar" (chat-1794474399-e223,
    Nov 12). Asked twice — the first attempt (chat-1793743290-cc0a)
    **failed**, the re-ask was skipped. No evidence an avatar was ever
    applied. → **Requeue** — cheap now (image.generate in the swap window,
    one capability round) and it is the only unmet fun ask in the pile.
- **Voice-era (4) — 2 probes ("delete me"), 2 open asks.**
  - "Add settings page to dashboard" (voice-1793088003-9f95): no settings
    page exists (grep of internal/dashboard). → **Confirm with Nathan** —
    open ask, never answered.
  - "Weekly Report" (voice-1793088044-eb57): nothing builds a weekly
    report (only the nightly sched code matches "weekly"). The 08:00 think
    digest is daily; a weekly rollup over notes/agent + the job store is a
    small job. → **Confirm with Nathan.**
- **Probes (3 + 2 voice) — deliberate.** gate-test, gate-test2,
  test-probe-123, both "voice tool probe (delete me)". → **Archive.**
- **Stragglers (5):**
  - `s5.2` "Pause only when there's no room" (plan: idle-unloader policy)
    — superseded by the always-resident brain + iGPU helper + swap-window
    design. → **Archive.**
  - `r1.5b` "Front-desk replies (small always-on model)" — delivered as
    `jarvis-helper` (Qwen2.5-3B on the iGPU, always on). → **Archive.**
  - `openrgb-boot` — **90% done**: OpenRGB 0.9 is installed
    (`/usr/bin/openrgb`, verified). The "disable RGB on boot" half is
    unverifiable headless (no autostart unit, lighting state lives in the
    hardware). → **Archive**, with a 10-min follow-up only if the case
    still lights up: small oneshot unit running `openrgb --set-mode 0`.
  - `plan-glm53-flash-vram-sweep…3` (sweep pt 2/6) — the MoE 128K ladder
    is 0/12 (moe-128k-readout.md) and, per modal-brain-policy, the ladder
    can't move as-is (target models don't fit A100-80GB). This point
    belongs to the old ladder. → **Archive**; if Nathan reopens the MoE
    question it comes back as a fresh job on the reframed ladder.
  - `plane-run_task-509c8cfd` (CTX-4 "create MoE 128K bench script") — the
    script exists and has run (3 executed runs died at preflight; the
    point is tracked in CTX-5…16 + the readout note). Stale trigger. →
    **Archive.**

## Bottom line

- **Requeue (1):** the discord avatar — the only owner ask asked twice and
  never delivered.
- **Ask Nathan (3):** dashboard settings page, weekly report, whether the
  RGB is actually off at boot. If he drops them, they archive too.
- **Archive (~84):** everything else is verified closed, superseded by the
  rebuilt stack, or a deliberate prune (probes, mode toggle, stale MoE
  trigger).
- The pile is **not** hiding live work: no skipped job references a
  currently-broken service; every "it's broken" chat job has a live
  counter-check today (dashboard up, voice running 4 days, kanban epics
  stored, PRs merged).

Suggested mechanic (for the digest, not doing it here): `jarvis-jobs skip`
already exists — a bulk `jarvis-jobs archive <status>` or re-skip-with-
reason would let the queue count stop carrying 89 dead entries.
