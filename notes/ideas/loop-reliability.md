# loop-reliability — the loop is alive most of the time; three events ate 28% of the idle

Measured from `~/.local/share/jarvis/jobs.jsonl` (1,623 agent rounds since Nov 9)
and `agent.log` / `swap.log` / `resourced.log`. All times local (PST).

## Run / idle timeline, last two weeks

| day | rounds | busy h | idle h | cover% | top gaps (min) |
|---|---|---|---|---|---|
| 11-09 | 60 | 4.5 | 20.7 | 17.8 | 308 192 166 |
| 11-10 | 55 | 2.5 | 19.3 | 11.5 | 246 122 118 |
| 11-11 | 2 | 0.0 | 25.8 | 0.0 | 1387 (23.1h) |
| 11-12 | 31 | 9.9 | 13.5 | 42.5 | 252 214 118 |
| 11-13 | 20 | 3.3 | 18.4 | 15.3 | 494 199 194 |
| 11-15 | 5 | 7.2 | 0.2 | 97.3 | 12 |
| 11-16 | 7 | 0.8 | 37.2 | 2.0 | 1983 (33h, crosses into 11-17) |
| 11-17 | 6 | 0.0 | 10.9 | 0.4 | 380 215 60 |
| 11-18 | 17 | 4.8 | 18.8 | 20.3 | 281 249 215 |
| 11-19 | 687 | 1.6 | 21.8 | 6.9 | 83 80 73 |
| 11-20 | 47 | 0.7 | 24.4 | 2.8 | 441 380 143 |
| 11-21 | 26 | 4.4 | 19.2 | 18.6 | 345 236 197 |
| 11-22 | 16 | 20.7 | 6.7 | 75.7 | 164 127 45 |
| 11-23 | 56 | 0.1 | 5.2 | 2.6 | (partial) |

~60.5h busy / ~242h idle over the window: the loop was running ~18% of the time.
Three single events — the 33h Nov 16→17 gap, the 23.1h Nov 11 gap, and the 11.3h
Nov 19 livelock — account for ~67h, roughly 28% of all idle. Everything else is
many 1–5h gaps (owner absent, nothing queued).

## What caused the idle

1. **33h phantom-queue gap (Nov 16 04:27 → Nov 17 13:36).** The loop was alive
   the whole time (1,960 idle-poll lines in agent.log) with full-auto on. The
   owner's "add a health endpoint" DMs got "On it. Queued agent job chat-…"
   confirmations from jarvis-chat, but the jobs never reached the shared store:
   no dirs, and (Ingest writes no event line, so) zero event-log trace. The gap
   ended exactly when the first job that *was* in the store arrived. The
   confirming chat container was replaced on Nov 20 — every chat-sourced job
   since has a dir in the store. So an old container's enqueue path was
   confirming jobs that landed somewhere the loop never looked. The loop did
   the right thing given an empty store; the failure is in the chat→store
   handshake, which also violates the "never tell the owner something was
   queued unless you saw it happen" rule.
2. **11.3h game-flap livelock (Nov 19 11:00–22:30).** Steam/Sunshine stream
   state pulsed started/ended every ~60–70s (started lasted ~2s). Each pulse:
   resourced `acquireForGame` fails brain-out (round in flight) → writes
   restart-signal → the running round dies in seconds → loop restarts the same
   job ~64s later → next pulse repeats. `chat-1795079297-e149` was killed 635
   times before the flapping stopped. Structural cause: the game-hold marker is
   only set *after a successful brain stop*, so an aborted preemption neither
   holds the GPU nor stops the loop from re-offering the local job — and there
   is no debounce on a ~2s "started" pulse.
3. **23.1h Nov 11 gap — unclassified.** No swap/resourced evidence; predates
   the think queue (built Nov 18–19). Likely owner-absent + empty queue, but
   not verified.
4. **Round health is poor either way:** 821 completed / 794 failed (49%). The
   livelock alone is ~635 of those; even excluding it the failure rate is
   ~27% — worth its own look, but not an idle cause by itself.

## What the think queue and switchboard fixed — and didn't

- **Fixed:** the "queue empty, idle-polling" state as a multi-day event. Both
  pre-think gaps (Nov 11, Nov 16→17) are the largest idles in the window; after
  the floor-3 top-up + 08:00 digest (first run Nov 20), no gap longer than 7.4h,
  and the best day (Nov 22, 75.7% cover) had a 2.75h top gap. The loop now has
  something runnable on waking most of the time.
- **Did not fix:** (a) the livelock — think jobs don't protect against
  resourced preemption; (b) the phantom-queue class — if the job never reaches
  the store, no floor helps; (c) a possible blind spot: the floor counts
  *waiting* think jobs as active, so a stalled think job can satisfy the floor
  while nothing is runnable (Nov 21/22 had 345/236-min gaps with the floor
  nominally met — hypothesis, not yet verified against the store).

## Options (cheapest first)

1. **Resourced: hold before you preempt.** Set the game-hold marker at stream
   *start* (before brain-out) and/or require "started" to persist N seconds
   before `acquireForGame` fires. Kills the 11.3h livelock class (the worst
   single idle) in a few lines in `cmd/resourced/stream.go`.
2. **Loop circuit breaker.** After N consecutive <5-min failures of the same
   job (a restart loop), park it and DM the owner "job X keeps dying — parked,
   requeue when ready." Cheap insurance against this and future livelock
   classes, in `scripts/agent-run` / the runner.
3. **Chat→store handshake check.** jarvis-chat should verify the job dir is
   visible at the shared path after Ingest before sending the confirmation
   (or the 08:00 digest should cross-check "confirmed since last digest: N,
   of which M never appeared in the store"). Protects the owner-trust rule
   directly. Needs the old-container incident as the repro; the container is
   gone, so start with the visibility check, not the forensics.
4. **THINK_FLOOR: count only ready/running** (one-line `think_topup.py`
   change) so a waiting think job can't mask an empty queue.
5. **Standing coverage metric.** A small script over jobs.jsonl → daily
   busy% + top-3 gaps, appended to the 08:00 digest. Turns this audit into a
   measurement and would have caught the 33h gap within a day.

## Recommendation

Do **#1** — it is the single cheapest change against the largest observed
single-idle cause (11.3h of the 67h, plus 635 wasted round-kills), and the
mechanism (preempt on aborted brain-out, hold set too late) is proven from
`resourced.log`. Add **#5** in the same round (it is one small script) so the
effect of #1 is visible in the digest. Keep **#2** as the cheap general safety
net. **#3** is the highest *value* fix (owner trust) but is a follow-up
investigation, not a blind patch.
