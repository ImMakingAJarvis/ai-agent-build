# ask-vs-queue-gap — Lost intake and dead chains: 70 of 87 parked jobs are dead weight

Reconciled `notes/agent/asked.md` (10-28 → 11-24) plus agent + Discord notes for
11-22 → 11-25 against the live queue (ready 4, waiting 3, running 1, parked 87).
Last verbatim Discord log is `discord-2026-11-22.md`; nothing logged since.

## A. Nathan asked — but nothing was (or is) queued

1. **"add a health endpoint" — asked 5× on 11-22** (01:37, 03:39, 15:36, 16:58,
   18:32Z). Each time the bot replied "On it. Queued agent job chat-…", but **all
   five job files are missing from disk** (`~/.local/share/jarvis/jobs/<id>/job.json`
   absent; 761-job store, zero matches). The ask was never worked. Target service
   is ambiguous from the surviving context (the surrounding thread is Plane rate
   limits). Two gaps: (a) the ask is unfulfilled — re-confirm which service with
   Nathan; (b) the chat→queue path **claims a queue that never persisted** — same
   window as the 11-22 23:41 rabbitmq AMQP connection-refused.
2. **MoE 128K GLM chain — ask alive** (11-18 "optimal MoE cache size at 128K";
   11-24 "!fix the iGPU"). The iGPU preflight fix (PR #300) is MERGED, but the
   chain head `moe128k-glm-400` is still failed, parking 5 GLM points + summary.
   The 11-24 note flags the point script's VRAM-freed check as suspect (22.5 GB
   free reported as "not freed"). No job exists to fix the check and re-run the head.
3. **Reel -6 (web UI) — work exists, job failed.** The React app + `ui_test.go` +
   docs sit uncommitted on the current branch (`reel/web/`, `reel/internal/web/`);
   -7..-16 (10 jobs) are parked behind it. The failure was the round 500-ing on an
   image Read (brain has no image input) — not missing work. No job to commit → PR.
   (Today's reel-first-viewer note recommends the same rescue.)
4. **ODO epic — 24 Plane tasks dep-gated on ODO-2** (repo scaffold, Blocked): the
   `ImMakingAJarvis/odo` repo does not exist and no job creates it.
5. **Plane auth on the shared key** — v1 keys 401/429 since ~11-22 (session API is
   the working path); two of today's readouts hit it. No job. (The 11-24 TCP flapping
   has recovered: Plane answers in ~10 ms now.)

## B. Jobs whose ask is long dead (70 of 87 parked)

1. **j0-2 chain — 59 jobs, parked 32 d**, rooted at phantom `j0-2` (done in old
   TASKS.md, never recorded; can't auto-unblock). Asks are superseded: Q1 = brain
   swap (brain *is* Qwen3.8-27B now), the D/E/R series (Postgres store, event
   dashboard, bot-daemon redesign) is replaced by the event-driven/switchboard/
   resourced architecture. Two earlier notes (dep-blocked-triage, backup-plan-status)
   already ruled it dead. Needs owner call: skip/archive the 59.
2. **t2i bench chain — 5 jobs** parked behind `plan-jarvis-model-downloader-…-2:failed`.
   Ask is 27 d old (10-29 "image-generator benchmarker"); photos work on
   Z-Image-Turbo and no follow-up ask came. Stale.
3. **work-board C3/D1/D2/D3 — 4 jobs** parked behind -19. Plan finished through B5
   (11-03); D1 (Flash-Next MoE bench) is superseded by the moe128k suite + /benchmarks.
4. **RENDER GPU rental** (chat-1793872182-6ee3, ~11-06) — parked, no follow-up ask;
   the render-deep-dive think entry partially covers it. Owner confirm.
5. **Game startup failure** (chat-1795122486-b174, 11-19) — "game not starting on
   the iGPU"; no live Steam install on the box (Windows mounts only). Likely dead.

The other ~17 parked are parked behind *live* asks (reel -7..-16, moe128k GLM 6) —
unblockable, not dead.

## C. Top items worth queuing (none are queued; note only)

Ranked by ask-alive × cost × unblocks:
1. **Unstick moe128k glm-400** — fix the VRAM-freed check, re-run the 400 point →
   unblocks 5 GLM points + summary (Nathan 11-24).
2. **Reel -6 → PR** — commit the existing web UI on phase-reel-web, LAN-verify,
   PR → unblocks 10 parked Reel jobs.
3. **ODO-2 scaffold** — create the odo repo, land ODO-2 → unblocks 24 Plane tasks.
4. **Chat-enqueue persistence bug** — reproduce the 11-22 lost-job path; the bot
   must verify the job file exists before saying "Queued".
5. **Plane shared-key auth fix** — session API is the proven path; v1 keys are dead.
(Backup rsync, the 19.4k RabbitMQ ready-backlog, the watchdog PR, the kafka gate
fix were all surfaced by today's readouts — the digest carries them.)

## Recommendation

The live band is healthy (ready 4 / waiting 3 / running 1 — all active asks: ELR
bench, alerting think, TTS verify). The gap is not missing asks; it is two failure
modes: **intake loss** (chat path claimed 5 jobs that never persisted → 1 ask
silently dead) and **chain-head rot** (one failed head parks a live ask
indefinitely — moe128k, reel, ODO — while dead asks are never garbage-collected,
70 jobs). Cheapest move: three small unstick jobs (C1–C3) + one bug job (C4), plus
an owner decision to skip/archive the 70 dead. Not queueing anything myself (per
brief); the 08:00 digest should surface A.1 (the lost health-endpoint ask — Nathan
likely still expects it) and B.1 (59-job archive decision) as questions for him.
