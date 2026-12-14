# noabrakes-night-readout — the nights ran real work; the two dead modes are a blocked human-wait and a driver-down flap, and only the second ever made noise

Readout over the window since the checklist landed (2026-11-23 → 12-02), from
`~/.local/share/jarvis/jobs.jsonl` (the job-store event log),
`~/.local/share/jarvis/nobrakes/audit.jsonl`, `~/.local/state/jarvis/swap.log`,
`~/.local/state/jarvis/watchdog.log`, the Discord logs and the round notes.

## What the unsupervised nights actually ran

- **172 night completions** (22:00–08:00 PST): 90 real + 73 think on local,
  9 on sonnet, all through the agent-run loop. The checklist's premise —
  "the night is think-only, so pausing costs zero" — **was wrong from day
  one**. The ELR epic, MoE benchmarks and ESR chat work ran unattended
  overnight (11-25: 32 real + 33 think at night). A "first unattended night"
  never needed its gate: unattended *real* work has been the operating mode.
- **Watchdog re-arms: none.** The last three were 11-07 ×2 and 11-12
  (engine container stopped, watchdog restarted it). No swap windows since
  the 11-19 game-flap incident, no disk trouble (203 GB free), and zero
  marker/concurrency or pause-guard failures — the execution layer itself
  was silent for ten nights, exactly as safety.md promises.
- **NoBrakes audit log: empty** (auto_mode off, consistent — nothing was
  nightly-gate-enqueued).

## Incident 1 — the 11-29/30 billing storm (~20 h of driver-down flapping)

The Anthropic key/billing broke (credit balance → invalid key). The ready
sonnet job (ELR-137 Gate B) flapped for ~20.3 h (11-29 19:03 → 11-30 15:21
PST): **122 "restarted by owner" failure events at a ~10-min cadence** —
the loop's capped 600 s start-failure backoff, retrying a driver that
cannot start, forever. What made it:

- **Autopause never fired — 122 failures, 0 NoBrakes DMs.** The pause path
  requires the job to end `failed` through the loop's own `run` return; a
  restart-mediated failure puts the job back `ready`, and the loop reads
  that as "retry with backoff" with **notify-once-then-silence**. The
  guarantee "an auto failure tells the owner" has a hole exactly where the
  night is most exposed: a dead driver is not a failed job, it is a job
  that never starts.
- **The watchdog was the only voice.** logwatch saw the round deaths and
  escalated ~25 hourly DMs (11-29 19:58 → 11-30 15:17) with 99
  within-the-hour suppressions. It worked, but the escalation is boilerplate
  ("the engine may already be back, or the failure is elsewhere") with the
  real error ("Credit balance is too low") buried at the tail, and it
  false-positives twice in the window (11-23, 11-25: a healthy think round
  whose transcript merely *mentioned* `api_error`).
- Nathan saw the escalations, fixed the billing, the key was re-wired
  15:17 PST, storm over 15:21 PST. Net: caught, but by the meta-watchdog's
  noisiest path, not by the guard the checklist was written around.

## Incident 2 — the 12-01 24.5-hour silent block (the worse one)

`voice-tts-verify` round started 12-01 10:27 PST, asked Nathan a question
at 10:32 PST (satellite offline; "does it sound natural?" needed his ears),
and **the loop produced zero completions until his answer arrived 12-02
10:34 PST** — 24 h 18 m of a single round holding the serial loop, no
alert, and the 08:00 digest had *nothing* to report (marker unchanged since
11-30). The answer unparked it (deferred to 12-09) and the backlog cleared
fast after: weekly audit + 22 think jobs by 11:58 PST. Two facts matter:

1. This is precisely the checklist's Tier B #5 silent-dead-night mode —
   and the proposed detector ("running > ~2 h without transcript growth →
   cut") **would have caught it**, because the transcript genuinely stopped
   growing while the round waited on a human.
2. But a duration-based detector will also false-alarm: the event log
   recorded this round's duration as **1458 min** because `StartedAt` is
   never reset when a job parks and is woken. Any stall rule that reads
   `duration`/`started_at` from the store instead of transcript mtime will
   flag healthy parked-and-woken jobs.

## What the checklist got wrong (summary)

1. "Think-only night" — real work runs unattended; re-scope the gate.
2. The autopause guarantee does not cover the dominant night failure
   (driver down) — restart-mediated failures bypass both pause and DM.
3. The "one deliberately-failing throwaway job" supervised check would have
   passed while the real hole stayed open — test the *driver-down* path,
   not the job-failed path.
4. The "supervised night" checklist is stale: Nathan is out a week from
   12-02 10:34 PST. The next five or six nights are fully unattended, with
   `voice-tts-verify` parked on a 12-09 return deadline.

## Options / next steps

1. **Bounded human-wait (biggest lever).** A round must not hold the loop
   on `jarvis-discord ask` unboundedly: default timeout (~2 h) → park the
   job with one DM ("waiting on you since X; the loop is free meanwhile")
   and let the answer wake it. Kills the 24 h-block mode; cost is small.
2. **Driver-down circuit breaker.** A driver whose starts fail ≥3× in 15 min
   stops being retried: park its ready jobs, one DM naming job + driver +
   raw error, re-arm only by operator act. The 11-30 storm becomes one DM
   and a quiet night instead of 122 events + 25 boilerplate DMs.
3. **Night heartbeat in the digest.** Add "N jobs completed overnight
   (M think / K real), last completion HH:MM" to the 08:00 digest, so an
   empty night is visible at breakfast with no new alert path (the stack's
   only alert channel is still Discord).
4. **Stall-detection spec fix (for Tier B #5 when it ships):** measure by
   transcript mtime, not `duration`; reset `StartedAt` on wake/resume.
   Small agentjob + watchdog change.
5. **logwatch cleanup:** headline the extracted API error, not the
   boilerplate; match death signatures on the round's result event, not the
   whole transcript (fixes the two false positives).

## Recommendation

Ship 1 + 2 now — they close the two modes actually observed, and both are
small changes to the loop's failure path. 3 is a one-line digest add; 4 + 5
ride along when the stuck-round detector is built. No changes to the marker
layer or the flag defaults: `full_auto=on`, `auto_mode=off`, `keep_going=off`
stood up ten nights without a single concurrency or pause failure.

**Standing night-watch rule (replaces the supervised-night checklist):**
the nights are unattended; what must be true is (a) no round can hold the
loop on a human or a dead driver past a bounded time, (b) a failing driver
stops retrying and tells the owner exactly once, and (c) the 08:00 digest
reports the night's throughput so a dead night is visible without a phone.
