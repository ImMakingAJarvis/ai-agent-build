# switchboard-audit — the wake loop works, but waits can be orphaned and listeners never die

Audited 2026-11-23 from live state (listener store, job store, RabbitMQ,
Prometheus) + `docker logs jarvis-switchboard` (9 days) + the code
(`internal/switchboard`, `internal/agentjob/wait.go`).

## What the numbers say

- **Wakes vs timeouts (Prometheus, per-process counters):** 17 wakes +
  1 timeout in the first lifetime (11-09→11-14, almost all EVB eval/gate
  runs), then 1 wake + 1 timeout since the 11-14 03:00 restart. The only
  real production wake: PR #254 local review, 11-16 01:34, reason=all.
  The only timeout: EVB-36 11-14 07:54 — the sonnet reviewer died on a
  401 API key, the 2 h deadline fired on time and saved the job.
  **Timeouts are rare and the one that happened was exactly right.**
- **Wake latency:** S1 gate measured 6 ms artifact→wake (bar 5 s);
  worst case is bounded by the 250 ms poll. No latency metric exists —
  only counters, so the bar is only enforced when the e2e gate runs.
- **Dead letters:** 2 total, both `rejected` (MaxAttempts), both from
  `go test ./internal/capworker/` (`TestWorkerRetriesThenDeadLetters`,
  today 00:58 + 02:32 UTC). Zero production dead letters. The DLX
  machinery itself is working; the problem is the live tests leave their
  test queues (`cap.test.echo.*` ×3) and dead letters on the production
  vhost — every `go test` run grows `dead` by one.
- **Stale listeners: 3 alive, 7–10 days old**, all referencing finished
  jobs (EVB-34/36). One watches `agent.brain.inbox`, which no longer
  exists → a 404 Get every 250 ms, forever. `checkTimeouts` never
  removes listeners; only manual `unlisten` does.

## The two real defects

1. **Orphaned waits (live ×2).** `checkTimeouts` iterates *listeners*,
   not waiting jobs — a job that yields without a listener can never be
   auto-woken, deadline or not (`Store.Wake` is only called from the
   switchboard listener path or manual `jarvis-jobs wake`; `Next` never
   returns waiting jobs). Right now: `voice-tts-verify` (waiting on
   `nathan-tts-ears`, **3 d 3 h** past deadline) and `kafka-cutover`
   (waiting on `gate-phase2`, **9 h** past deadline). Both are invisible
   to the loop until someone notices. The 11-14 timeout proves the
   deadline works when a listener exists; these two prove it silently
   doesn't when one is missing.
2. **Log flood on unclaimed messages.** A message on a listened queue
   that no listener claims is peeked + requeued + logged **every 250 ms,
   forever**: the 11-14 `evb35-smoke` mailbox message produced
   **627,711 lines — 99.99% of the switchboard's 121 MB log — over
   43.6 h** at exactly the 4/s poll rate. Docker has no log rotation
   configured (no log-opts in compose, none in daemon.json), so the file
   grows unbounded. (Cosmetic: double prefix `switchboard: switchboard:`.)

## Verdict on the 2 h deadline and per-corr model

- **2 h default: keep it.** Capability waits run 30 s–2 min; the only
  production timeout (dead sonnet reviewer) fired at exactly the right
  moment; human-scale waits already use explicit `--wait-until`.
- **Per-corr wait model: sound.** All-corrs-arrived OR deadline→PARTIAL,
  priority bump on resume, continuation as precondition — all behaved in
  the EVB runs. All production waits so far were single-corr; multi-corr
  fan-out is still untested in the wild (fine, but worth one real fan-out
  job to shake it out). The weakness is not the model but the
  **coupling**: wait state (job store) and the listener (switchboard
  store) are two separate files held together by the 4-command
  convention — which is precisely how you get orphaned waits and stale
  listeners.

## Options

1. **Deadline sweep over waiting jobs** — in `checkTimeouts` (5 s tick)
   also list jobs with status=waiting and `Wake` any whose
   `WaitDeadline()` passed. Makes timeouts listener-independent, kills
   defect 1; a Discord notify on overdue-wait makes stuck waits visible.
2. **Reap stale listeners** — in the same pass, `Store.Remove` wake
   listeners whose job is no longer waiting (the API exists); add
   `switchboard_stale_listeners_reaped_total`. Kills the 404 churn.
3. **Log dedupe + rotation** — remember last unclaimed (queue, corr) per
   queue, log at most once/60 s; add `logging: max-size: 10m, max-file:
   "3"` to compose. Kills defect 2 and protects every container.
4. **Enforce the pairing at yield** — `jarvis-jobs yield --wait-on X`
   refuses when no listener matches X (or auto-creates it). Kills the
   convention entirely; CLI-contract + docs change, separate PR.
5. **Test isolation** — point the capworker live tests at a `test` vhost
   (or drop their own dead letters after the run). Cheap; same PR as 1–3
   or a follow-up.
6. **Wake-latency histogram** — `switchboard_wake_latency_seconds` from
   the AMQP timestamp in `doWake`, so the 5 s bar is observable, not
   gate-only. Nice-to-have.

## Recommendation

One small PR with **1 + 2 + 3 (+5)**: all inside `switchboard.go`,
`compose.yml` log opts, and the test file; the integration-test harness
and the e2e gate already cover the paths. Option 4 is the right
long-term fix but deserves its own PR (CLI contract, round-prompt docs).
6 folds in later.

Immediate cleanup (not done — think job): `jarvis-mq unlisten
agent.brain.inbox --corr rev-254-771620`; `jarvis-mq unlisten
flow.plan-plan-event-driven-brain-1794016330-34` (drops both); `jarvis-jobs
wake kafka-cutover` (9 h overdue — its continuation says what to check);
`jarvis-jobs wake voice-tts-verify` (Nathan is back — the woken round can
ask for his ears); drop the 2 test dead letters from the dashboard's
Dead Letters section.
