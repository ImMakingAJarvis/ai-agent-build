# kafka-gate-readout — day 1 of 7: mirror is clean, gate line is red on the 12 known stale entries, NO-GO for cutover

Read 2026-11-23 ~15:25 UTC. Gate started 2026-11-23T00:06:54Z (PR #293, the
phase-2 dry-run deploy; ends ~2026-11-30) → **15.2 h of 168 h (~9 %)**.
Evidence: `jarvis-kq parity` (+ `--json`), `~/.local/share/jarvis/kshadow/kshadow-dryrun.json`,
`docker logs jarvis-kshadow`, `jarvis-kq dead/tail/groups/topics`, origin/main (no commits
after #293).

## Per-family numbers (gate window 00:06:54Z → 15:24Z)

Dry-run table (match modes: events/sched/review = depth; cap/jobs/worker = event; flow/mailboxes = agent):

| family  | seen  | matched | stale/unmatched | inversions | would_expire | malformed |
|---------|-------|---------|-----------------|------------|--------------|-----------|
| events  | 3 922 | 0*      | 0               | 0          | 0            | 0         |
| cap     | 9     | 0       | **9**           | 0          | 0            | 0         |
| jobs    | 3     | 0       | **3**           | 0          | 0            | 0         |
| flow / mailboxes / worker / sched / review | 0 | — | 0 | 0 | 0 | 0 |

\* events is depth mode — "matched" is not a metric there; all 3 922 records
well-formed, ~258/h, continuous (reader offset advancing 16 238→16 241 while I watched).

- **The 12 stale entries are exactly the 12 the review classified — none new in
  13.5 h** (all timestamps 00:58–02:32 UTC):
  - 6 × `cap.echotest` — probes at a capability **with no worker**; can never match.
  - 3 × `cap.echo` — the cap-echo worker *did* process them (review verified in logs)
    but the `job.echo.done` production event never landed on the topic (emitter bug,
    still unfixed — no commit after #293).
  - 3 × `jobs.*` — the two livelocked plane tasks (`180046cb` "not an enabled
    executor" re-publish loop, `509c8cfd` re-pickup loop). Same message id
    re-published → the dry-run's message-id dedupe held at one entry per id:
    **idempotency observed working on live data**, and no new would-do has appeared
    since 01:49 (either the loops stopped or dedupe keeps them at one each).
- **Mirror side (phase 1) is clean:** 86 rows, 0 body mismatches, 0 drops.
  `events` aggregate: published == written == 16 175, lag 0 s. The only odd rows are
  *negative* published — `jobs.igpu` (−6) and `sched.hourly` (−212): the rabbitmq
  restart (~11-22 15:17, container up 16 h) reset mgmt counters below kshadow's
  11-22 10:42 baselines. Not a loss (mirrored == written on both rows) but a
  measurement artifact — and kshadow's 00:06 restart did **not** re-baseline (state
  file persists), so it will sit there until the state file is deleted or kshadow
  gains a re-baseline-on-counter-regression path. The spec's "reboot kshadow to
  re-baseline" no longer holds.
- **Consumer failures so far: zero.** No error/nack/retry lines in kshadow logs;
  container up since the 00:06 deploy with no restarts; 0 malformed records;
  INVERSIONS 0 in every family. Dead letters: **zero new in the gate window** — the
  3 records on the `dead` topic are all 11-22 pre-gate test records (voice TTL,
  dashboard dead tests).
- Minor: `sched.hourly` shows ready=16 on the AMQP side — hourly ticks buffering
  since the broker restart with no current subscriber; by design for cadence queues
  (buffered until a service subscribes), not a leak (mirror side is 1:1).
- Lag note: the long "lag" values on bursty `cap.*/flow.*` rows are queue idle
  time, not mirror lag — PR #293 already fixed the gate to judge lag on the
  `events` aggregate only (0 s).

## Mid-gate checkpoint vs the kafka-migration-review checklist

*Global (all must hold before the first flip):*
1. ~~parity exit 0 for the full window~~ — ❌ 9 % elapsed; exit is 1 right now
   (new logic: any dry-run family with unmatched>0 or inversions>0 → exit 1).
2. *dry-run gate metric fixed; 12 stale classified* — ❌ classification is known
   (above) but no fix landed (nothing merged after #293).
3. *replay + rollback + kafka-down + priority drills* — ❌ none run.
4. *Nathan's plan approval* — ❌ `kafka-cutover` still parked.

*Per family for `events` (next in plan §5 order — fire-and-forget, first):*
- mirror traffic green ✅ (16 k+ messages, 0 mismatch, 0 s lag)
- ≥24 h meaningful volume ✅-in-progress (15.2 h, 3 922 records — volume will not be the constraint)
- one controlled consumer restart in the window ❌
- no dead-letter spike / no double-processed ids ✅ (and dedupe positively observed)

## The structural blocker (new)

As specified, **the 7-day gate can never go green on its own.** The 6
`cap.echotest` entries target a capability with no worker, so they can never
match; the aging path that should move them to `dead` (TTL janitor) is
simulated-only — `would_expire` is 0 and the review notes it "isn't built yet".
So the cap family keeps ≥6 unmatched forever → exit 1 forever → "gate green"
is unreachable → cutover blocked indefinitely by a probe, not by Kafka. The
3 `cap.echo` entries need the same kind of fix (missing production emitters, or
re-pointing the match mode).

## Options

1. **Fix the gate metric, restart the clock (recommended default).** Re-point
   match modes per review option 1b (`cap` → Result envelope on `cap.<cap>`,
   `jobs` → agent-job store transition, `flow`/mailboxes → mailbox Result —
   all observable today) and age or exclude no-worker probes. Then restart the
   7-day clock so the window measures a working metric. Run the four drills in
   parallel (all shadow-side, ~1 h each). Cutover after green — ~Nov 30 or later
   if the clock restarts.
2. **Canary override: cut over `events` now.** It is first in plan order,
   fire-and-forget ("nothing's work depends on it"), and is the only family with
   real volume in the window, green for 15 h. Run its 24 h watch with one
   controlled consumer restart; hold families 2–8 for the full gate. Rollback is
   env off + watermark purge (seconds). Requires Nathan's explicit sign-off —
   it overrides the plan's "starts only after the gate is green".
3. **Let the clock run unfixed.** Rejected: it burns 7 days proving nothing and
   ends red by construction (the no-worker probe).

## Recommendation

**NO-GO for the next family cutover today** — for process reasons, not Kafka
health (the mirror and the dry-run consumer are clean; the only red is the known
12 stale entries). Blockers in order: (1) the dry-run can't go green as
specified (no-worker probes + unaged TTL + missing emitters) — fix the metric;
(2) the four drills haven't run; (3) Nathan's approval is still pending.
Option 1 is the path; option 2 is a reasonable de-risking override if Nathan
wants live signal before day 7. Side fixes worth queueing either way:
re-baseline-on-counter-regression in kshadow (the −6/−212 artifacts), and the
two AMQP-side livelock bugs the shadow surfaced.
