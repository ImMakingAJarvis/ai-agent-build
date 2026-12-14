# kafka-migration-review — shadow is green on mirroring, but the dry-run gate is measuring a metric that doesn't exist yet

Reviewed 2026-11-23 (think job). State: phase 0+1 done (kafka up, kshadow mirroring),
phase 2 dry-run running since 00:06 UTC today (kshadow rebuild, 8 families), `kafka-cutover`
parked waiting for the Discord approval question. Live evidence: `jarvis-kq parity` (exit 0),
the kshadow state files, the full mirrored `events` topic (15.5k records), task-runner journal.

## What the shadow period must prove — and where each stands

1. **Completeness / no-loss (mirror).** Every AMQP message lands on Kafka. The three-way
   parity (mgmt API vs `source=amqp` scan vs kshadow's own count) has had **zero mismatch
   across all ~100 queues for 27 h** (topic history starts Nov 22 02:42 UTC). ✅ Proven so
   far; the phase-1 gate asks for 48 h — the current deployment only has 27 h of provable
   history (kafka container up 27 h), so let it run the full window or verify the original
   48 h predates the restart.
2. **Lag.** Three layers, three meters:
   - *mirror lag* (AMQP publish → Kafka record): seconds; parity's <5 m gate is green. ✅
   - *dry-run lag* (mirrored record → would-do, stale windows 30 m / 4 h): **red, but for
     the wrong reason** — the 12 stale would-dos are waiting on real-side events that never
     exist (see below), not on slow Kafka.
   - *consumer lag* after cutover: `jarvis-kq lag` per group/topic must sit at ~0
     (single consumer, prefetch 1). Not yet measurable — no family is cut over.
3. **Ordering.** Single-partition topics preserve per-queue order (INVERSIONS counter: 0 so
   far). The one real semantic change is **priority routing** (p10 → default poll order,
   plan §3.2) and it is *not yet proven at volume*: the worker queues had almost no traffic
   in the shadow window (the queue is nearly empty — that's why think jobs exist). Cutover
   needs either real traffic or a deliberate p10+default probe pair on the worker family.
4. **Replay / idempotency.** The consumer must skip re-seen message ids (plan §7.2) — what
   makes seek/replay/rollback safe. **Not yet proven**: no explicit replay test has run
   (replay a log slice into a second consumer group and verify no double work), and the
   `jarvis-kq rollback <family>` watermark-purge path has only been exercised on the
   `kq.test.rollback` test topic.
5. **Consumer failure.** Two things to drill, neither drilled yet:
   - *kshadow itself*: Kafka down → nack-requeue, depth climbs on `kq.mirror`, recovers on
     return (the designed no-loss path). One controlled `docker stop kafka` proves it.
   - *post-cutover*: consumer dies mid-message → offset uncommitted → redelivery →
     idempotent skip. Each family's 24 h watch should include one controlled restart.
   - DLX/janitor: 1 dead record was in the baseline (`dead_base=1`), **zero new** since the
     dry-run start; the TTL janitor is simulated in dry-run only (`would_expire`: 0) — it
     isn't built yet.
6. **Watermark freshness.** 5 s throttle + final flush; state file healthy. ✅ (verify via
   the rollback drill in 5.)

## The finding: the dry-run gate depends on events the stack never emits

The gate is "7 days, every would-do matches a real `job.*`/`agent.*` lifecycle event." But
across the entire 27 h topic, **all 7 `job.*` and 15 `agent.*` records are test probes**
(`job.test.ping`, `c1test.*`, `b1test.*` from the live suite). Real traffic produces none:

- **`agent.*` has no production emitter at all.** `AgentEvent` is defined and parsed
  (`jarvis-mq`), but no code anywhere calls it. The `flow` and `agent.*.inbox` (mailboxes)
  families use `matchAgent` — they can *never* match, and their would-dos will all go
  stale.
- **`job.run_task.*` (task-runner):** code exists, the deployed binary (Nov 19) contains
  it, the journal proves the three 01:49-UTC plane runs were picked up, the publisher is
  not disabled, no publish errors logged — yet not one `job.run_task` event exists in the
  topic. Root cause unknown.
- **`job.<cap>.*` (capworker):** the cap-echo container binary contains the emit path, the
  worker's logs prove it processed the exact requests the dry-run marked stale (00:58 /
  01:55 / 02:32 UTC, "done in 30.001s"), no error logs — yet their `job.echo.done` events
  are absent. The in-process *test* emitter works (its events are in the topic), so the
  exchange→tap→Kafka path is fine; something shared is wrong with the production emitters.
- The 6 stale `cap.echotest` entries are probes aimed at a capability **with no worker** —
  they can never match by design (they should age out to `dead`, which the dry-run counts
  separately).
- The 3 stale `jobs` entries are real, and exposed a *stack* bug: two of the plane tasks
  livelock — `180046cb` re-published every ~33 s ("model claude-sonnet-5-5 is not an
  enabled executor"), `509c8cfd` re-picked-up waiting on `update-models-yaml`. AMQP-side
  behavior, unrelated to Kafka, but a blocked job that re-publishes forever is a would-do
  that never matches.

## Options / next steps

1. **Fix the correlation before the 7-day clock starts (recommended).** The gate measures
   "Kafka would do what AMQP did" — it can't measure that when AMQP's observable trail is
   empty. Either (a) add the missing emitters: `agent.*` in the switchboard/agent-run
   round lifecycle, and a debug pass on why task-runner/capworker emits vanish (one live
   probe — submit an `echo` request, `jarvis-mq tail events` — would settle it in minutes),
   or (b) re-point the match modes: `cap` against the Result envelope on `cap.<cap>`,
   `jobs` against the agent-job store status transition, `flow`/`mailboxes` against the
   mailbox Result — all observable today. (b) is faster and arguably a *better* signal
   (it checks the actual outcome, not an event that could be dropped). Either way, start
   the 7-day gate only once the metric is live.
2. **Run the four drills before the first flip** (each is an hour or less, all on the
   shadow path — nothing live changes): replay-into-second-group idempotency test;
   `jarvis-kq rollback` on a test family; the kafka-down/no-loss drill; the p10+default
   priority probe.
3. **Fix the two stack bugs the shadow surfaced** (not Kafka, but they'll pollute every
   future gate): the `claude-sonnet-5-5 not an enabled executor` block-loop, and the
   re-pickup loop for waiting tasks (a waiting run_task should park, not re-publish).
4. **Don't cut over a family with zero traffic.** The observation window must contain real
   (or deliberately sent, clearly-labeled) messages — otherwise the 24 h watch proves
   nothing about ordering or idempotency.

## Cutover go/no-go checklist

*Global (all must hold before the first family):*
- [ ] parity exit 0 for a full 48 h on the current deployment (27 h now)
- [ ] dry-run gate metric fixed/live (option 1 above); 12 current stale entries classified
- [ ] replay + rollback + kafka-down + priority drills passed (option 2)
- [ ] Nathan's plan approval (the `kafka-cutover` job's parked first step)

*Per family (flip `KQUEUE_<FAMILY>=on`, in plan §5 order, worker family last):*
- [ ] family's mirror traffic green; Kafka consumer group up, `jarvis-kq lag` ≈ 0
- [ ] ≥24 h with a meaningful message count (not an empty queue)
- [ ] one controlled consumer restart during the window (redelivery → idempotent skip seen)
- [ ] no dead-letter spike; no double-processed ids (spot check)
- [ ] then stop the family's AMQP consumer; rollback = env off + watermark purge (seconds)

**Recommendation:** NO-GO for cutover as specified today — not because Kafka is failing
(it is not; the mirror is clean), but because the phase-2 gate is unmeasurable (missing
lifecycle events), replay/rollback/failure drills haven't run, and the 48 h window isn't
complete. One small fix job (option 1b) plus the four drills would make the gate honest,
and the 7-day clock can start clean.
