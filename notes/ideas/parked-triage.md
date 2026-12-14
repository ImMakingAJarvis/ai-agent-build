# parked-triage — 87 parked jobs = 5 dead chains + 2 live asks; 79 to skip, 7 to wake, 1 for you

Triaged all 87 parked jobs (store: `~/.local/share/jarvis/jobs/`, 2026-11-23 05:30).
**85 of 87 are `dep-blocked`** — parked because an upstream job never completed. The rest
are two owner chat-jobs with no deps at all. There are **no waiting-corr jobs and no stale
nightlies in the parked pool**: the two corr-waits (kafka-cutover PR #293, voice-tts-verify
PR #244) live in the separate `waiting` status and are tracked by the switchboard; the
audit-weekly jobs run on their own schedule (latest is fresh, 2026-11-23).

## The five dead chains (85 jobs)

| # | Chain | n | Age | Root (why it died) | Verdict |
|---|-------|---|-----|--------------------|---------|
| A | `j1* d0* e1* e2* d1* d2* r1* d3* d4* d5* d6* d7* d8* q1*` — Postgres store + events + Discord bot + Qwen swap plan | 59 | 32d (10-21) | `j1` blocked on **`j0-2:missing`** — that job was never created (`j0` exists and is done; `j0-2` doesn't) | **Skip/archive.** Superseded: the dashboard, jarvis-chat, the event-driven (EVB) messaging stack and the Qwen3.8-27B brain all exist now; the store is still JSONL by design |
| B | `plan-epic…-19..-23` — PLAN.md Phase C/D (run_task loop, escalation/Blocked, epic PR, metrics, MoE bench, adding-a-model doc) | 5 | 23d (10-30) | C1 (`-18`) failed 11-03: **"Prompt is too long"** after 5.5h on the local 128K | **Skip/archive** — the EVB series built the execution loop, Blocked states and board flow afterwards. One salvageable item: **D2 `docs/adding-a-model.md`** (doc does not exist; cheap fresh doc job) |
| C | `plan-jarvis-model-downloader…-4..-8` — t2i bench (runner, full run, voting UI, metrics, tally) | 5 | 24d (10-30) | `-2` failed 10-30: **"image input is not supported"** (brain engine has no mmproj — known limitation) | **Skip** — one-off eval; the `image.generate` capability exists now |
| D | `plan-jarvis-build-plan-open-s…-7..-16` — original Reel v1 chain (streaming, HLS, profiles, Android, Apple, Tailscale, field test) | 10 | 19d (11-03) | `-6` failed 11-21: image-input 500 — and the series was re-planned | **Skip/archive** — superseded by the new 16-job Reel series on `phase-reel` (PR #287 merged 11-21, -5..-16 in flight) |
| E | `moe128k-glm-100/150/200/250/300 + summary` — MoE 128K suite (Plane CTX-9) | 6 | **1–2d** (11-21) | `glm-400` failed 11-22: **autocompact thrashing** in the igpu 32K window while babysitting a 30–90 min script | **Wake** — the suite feeds the "good-coder decision" and is days old, not stale |

## The two parked chat jobs (2 jobs)

- `chat-1795122486-b174` "Debug and fix game startup failure" — **3d old**, ran 42s then
  crashed. A live owner ask that was never answered. **Wake.**
- `chat-1793872182-6ee3` "running RENDER: sign up for a wallet, rent out the GPU at
  night" — **17d old**, ran 1h49m then parked; no Plane entries exist, work not started.
  **Keep — your call.** It's a real request, but a big planning job, and the VRAM math is
  tight (brain holds ~18.5GB of 24.5 at idle; iGPU runs the helper). If you still want
  RENDER income, wake it; otherwise skip it.

## Recommendations (note only — nothing moved)

1. **Skip/archive chains A+B+C+D (79 jobs).** `jarvis-jobs skip` each (records stay in the
   store with status `skipped`), or better, a bulk rule — see #3. This shrinks "parked"
   from 87 to 8 and stops the dep-blocked count masquerading as live work.
2. **Wake E + the game job (7 jobs).** Re-issue `moe128k-glm-400` with a fixed brief: one
   blocking `Bash` call with the full timeout, *no log polling* (the thrash came from the
   round re-reading output in a 32K window). The five downstream points then unblock in
   order. Requeue `chat-1795122486-b174` as a normal local job. (Board side still wants it:
  the CTX ladder items sit in **Backlog**, e.g. CTX-8.)
3. **Scheduler hardening (future job, not queued):**
   - a dep that is **missing** should fail the chain immediately, not park 59 jobs for 32
     days (`j0-2:missing` is the only case, but the rule is general);
   - parked chat jobs store **raw stream-event JSON in `summary`** instead of a readable
     parking reason — both parked chat jobs are affected; fix the parking path to record
     the reason (this is what made this triage take longer);
   - the queue summary line should show dep-blocked grouped by root cause + oldest age.
4. **Optional salvage:** `docs/adding-a-model.md` (from chain B) as a small standalone doc job.

**Bottom line:** 79 skip, 7 wake, 1 (RENDER) for you. The parked pool is 91% dead plan
chains from October, not a backlog of wanted work.
