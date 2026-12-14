# kafka-shadow-lessons — the mirror works; the gate that was supposed to prove the cutover does not

**Think job, 2026-12-12.** No code, no PR. Evidence below is from the live
machine (kshadow logs, `jarvis-kq parity`/`depth`, the two kshadow state
files under `~/.local/share/jarvis/kshadow/`, the RabbitMQ mgmt API, the
Kafka broker's own segment files) plus `specs/kshadow.md`,
`specs/sched-audit.md` and `docs/kafka-migration-plan.md`.

## What the shadow run proved

**Phase 1 (the mirror) is the real result, and it is a strong one.**

- `kshadow-state.json` (mirror up since 2026-11-22T10:42:01Z): **905
  queues tracked, 232,108 records mirrored, `Mismatch: 0`.**
- `jarvis-kq parity` exits **0** (ok) — the three independent counts
  (RabbitMQ mgmt baselines, `source=amqp` records on the topic, kshadow's
  own write count) agree.
- Per-queue watermarks are landing on `kq.watermark` at the 5s throttle,
  with the shutdown flush. That is the rollback path from plan §7 and it is
  intact.
- The tap design paid off exactly as planned: `kq.mirror` bound `"#"` on
  the `tasks` and `events` exchanges, **zero publisher changes**. The
  routing-key attribution in `internal/kshadow/attribution.go` correctly
  fans 905 heterogeneous queues out to ~900 per-queue topics plus the
  `events` aggregate, and the mirrored headers carry
  `amqp-exchange`/`amqp-routing-key`/`amqp-message-id`/`seq`/`ts`.

**One structural fact worth recording:** the `events` aggregate carries
**225,110 of the 232,108 records — 97% of the traffic**, and it is almost
entirely worker heartbeats
(`{"kind":"worker","subject":"image.describe@gpu/…","state":"heartbeat"}`).
Everything else combined is ~3% (jobs.cpu 3,562, jobs.igpu 1,058,
sched.hourly 477, cap.echotest 104, cap.echo 82, sched.daily 20,
kq.test.rollback 7). Any phase-3 plan that starts with the `events`
cutover is, in practice, starting with "stop the heartbeat storm."

**Phase 2 (the dry-run gate) has been reporting "ok" since
2026-11-29T04:03:04Z.** That is true and I am not disputing it. The problem
is what is behind the "ok".

## What the shadow run did *not* prove

### 1. The byte-for-byte readback verification has been dead for ~9 days

`cmd/kshadow/main.go` samples every 25th write (`sampleEvery := 25`, plus
the first write per queue) and fetches the record back to compare it with
what was written. In the live log:

- **4,748** lines of `mirror: readback <topic> p0 @<offset>: seek: [1]
  Offset Out Of Range` — distributed events 4,734, jobs.cpu 10,
  cap.echotest 3, jobs.igpu 1, cap.echo 1.
- First seen **2026-12-03 15:16:40**, still recurring **2026-12-12
  10:57:53** (roughly every 1-2 minutes).
- **`MISMATCH` never appears once** — because the readback never completes,
  so the comparison never runs.

So "0 mismatch" is currently evidenced by the three-count parity and the
watermarks, **not** by readback. The verification that was supposed to prove
the bytes on the topic are the bytes off the queue has been failing 100% of
its samples for over a week, and nothing alerted.

**Root cause: unresolved — I could not pin it down this round, and I am not
going to guess.** What I ruled out by measurement:

- *Retention / log compaction.* `jarvis-kq depth events` → FIRST 64613,
  LAST 225628; a failing offset (225597) sits comfortably inside.
  `jarvis-kq depth jobs.cpu` → FIRST 3264, LAST 3562; first failure @3324,
  also inside. The broker's own segment files agree (events-0
  `0000000000064613.log`, jobs.cpu-0 `…3264.log`).
- *A stale connection.* I read successfully from the host at offsets 225590
  and 64613 while the mirror was failing on neighbours.

Remaining hypotheses, cheapest first:
(a) `internal/kq.Writer.Send` recovers the offset as
`LastOffsets − 1` on the writer's own client; if that client is racing the
`RequiredAcks: RequireAll` ack, or is dialled on the other listener
(`KAFKA_BROKERS=kafka:9093` in-container PLAINTEXT vs the EXTERNAL
`127.0.0.1:9092` I used), the returned offset is not the offset of the
record just written.
(b) `Conn.Seek` is validating against a high-watermark cached at
`DialLeader` time, and rejects an offset at/after it.
Either way the fix is probably in `Writer.Send`/`Conn.Seek`, not in the
mirror — the mirror is doing the right thing and telling the truth about it.
**The lesson is the silence:** 4,748 failures of a named verification, in
the log, for nine days, with the gate green.

### 2. The 7-day gate is green largely because 5 of 8 families never ran

`kshadow-dryrun.json` holds counters for **three** families only:
`events`, `cap`, `jobs`. `sched`, `review`, `mailboxes`, `flow` and — the
one that mattered most — the **worker family** (one lane per base queue
polling `[X.pN, X]`, counting priority/FIFO inversion in a 5-minute
concurrency window, i.e. the proof of plan §3.2 priority routing) have
**no counters at all**. "ok" is partly "nothing was looked at".

And the three that did run are ~99% excluded:

| family | seen | matched | excluded |
|---|---|---|---|
| cap   | 162 | 2 | 160 (`ExcludeTopic`: cap.echo/echotest/capwp-/capws-/capwl-) |
| jobs  | 53  | **0** | 53 — 100% via `ExcludeID: plane-run_task-` |
| events| 76,562 | — | 0 malformed |

Those exclusions were the right call (they came after 90 false-positive
stales on the 2026-11-29 re-baseline: 63 cap + 27 jobs), but the effect is
that the event-matching semantics the gate exists to prove are exercised by
**two messages**.

### 3. The §3.3 TTL/janitor proof is vacuous

`would_expire = 0` while **39 dead-letter arrivals** landed since the gate
started (dead_base 10, dead_new 39). Thirty-nine real dead arrivals against
zero simulated expiries means the TTL model is not matching reality — the
janitor sweep every 30s is counting something that never happens.

### 4. Sprawl: 976 Kafka topics, 288 RabbitMQ queues, no cleanup

Kafka holds **976 topics** for 905 real queues, overwhelmingly test
artifacts — `flow.peek-test-*`, `flow.dlx-*`, `cap.capw*/capws*/capwl*/capwp*/capwr*`,
`cap.permtest*`, `cap.test.echo.*`, `kq.live.*`. This is why
`jarvis-kq parity` is unreadable: 100+ lines of dead queues with LAG values
of 300-480 *hours*, which buries the four rows that matter. It also inflates
broker metadata on a single-node KRaft broker.

RabbitMQ side: 288 queues / 2,475 ready messages / **5.35 GB on disk** (vs
Kafka's 186 MB of data). Three concrete leaks:

- `events.live-test` — **1,859 messages, 0 consumers.** Declared bound `#`
  on the events exchange by `internal/queue/events_test.go:113
  TestEventPublishLive`, which deletes it on close. It is not being deleted,
  and it is soaking up a share of every published event.
- `sched.hourly` — **464 messages, 0 consumers.** TTL-expired ticks that
  were never drained.
- `dead` — 49 messages, 0 consumers. Plus 208 `flow.*` queues.

### 5. Housekeeping that bit

- **ENOSPC episode:** kshadow logged `save dry-run state:
  /data/kshadow-dryrun.json.tmp: no space left on device` repeatedly from
  2026-12-12 03:22:03 to 03:24:33, ~49 min after the container started
  (02:33:03Z). Disk is fine now (395G free of 915G, 55% used, 4% inodes) —
  but the mirror and the dry-run share that directory, so the persisted
  offsets/counters may carry a gap. Treat "gate ok since 11-29" with that
  caveat.
- **The kafka work has no standing record.** PRs #290, #291, #292, #293,
  #305, #332 and ~11 commits (b8a96e8 … c4a2a2c) have **zero** entries in
  `notes/agent/done.md`, `system.md` or `asked.md`, and no conversation
  note in this worktree mentions kafka. The only record is the vector graph's
  job records and the PR bodies. Nobody reading the notes would know the
  shadow run exists, let alone that its verification has been failing.
- `sched-audit`: `sched.weekly` shows 3 mirrored with a 122h58m lag — that
  is a weekly cadence, not a failure. Its output (`notes/audits/audit-<date>.md`)
  was not checked this round.

## Options

**A. Fix the readback, then re-baseline the gate (smallest, highest value).**
Diagnose (a)/(b) above in `internal/kq` and make a failed readback *count* —
a `ReadbackErrors` field in the state file surfaced by `jarvis-kq status`, so
"verification is failing" can never again be invisible. Then restart kshadow
to re-baseline and let the three-count parity run again. Cost: one small PR
against `internal/kq` + `cmd/kshadow`, no deploy window beyond `docker
compose up -d kshadow`.

**B. Make the gate prove something before phase 3 (do this regardless).**
The 7-day clock should not be able to expire on three idle families. Two
mechanical changes: (i) a family with no counters does not satisfy the gate
— `jarvis-kq parity` should say "3/8 families active"; (ii) a small set of
synthetic-but-real probes so the worker/priority lane and the TTL janitor
actually get exercised (a `kq.test.*` job at several priorities, a short-TTL
probe queue). Without this, phase 3 is a leap of faith on §3.2 and §3.3.

**C. Clean the sprawl before, not after, cutover.** One job: delete the
test-artifact topics on the Kafka side (they are auto-created, `NUM_PARTITIONS=1`,
retention 168h — they will not come back), delete the leaked
`events.live-test` / `sched.hourly` / `dead` queues on the AMQP side, and
fix `TestEventPublishLive` so its queue cannot outlive the test. Then
`jarvis-kq parity` becomes a report you can actually read. Cheapest possible
win on the 5.35 GB.

**D. Decide the heartbeat question explicitly.** 97% of the mirrored volume
is `state=heartbeat`. If heartbeats are not going to be mirrored in phase 3
they should be filtered at the tap now, and the parity baselines re-taken
without them; if they are, the `events` topic needs a retention/partition
decision before it holds a week of heartbeats. Either answer is fine —
silence is not.

**E. Turn the mirror off, or keep it (the actual decision).** See below.

## Recommendation

**Keep the mirror running. Do not start phase 3 yet. Do option A, then B,
then C — in that order, and only then take the cutover decision.**

The mirror is cheap, proven at 232k records with zero loss, and it is the
only rollback path we have. There is no cost case for turning it off, and a
large one for keeping it while the question is open.

But the gate is not yet evidence. What we have proved is *"we can copy every
message from RabbitMQ to Kafka without losing or corrupting it."* What we
have **not** proved is *"consumers can run off Kafka with the same
semantics"* — the priority inversion (§3.2), the TTL/dead-letter janitor
(§3.3), the event/agent matching modes, or the mailboxes. Five of eight
families are idle, the two that ran matched 2 and 0 messages, and the
one verification that was supposed to catch corruption has been erroring
since 2026-12-03 without anyone seeing it.

If A and B are not done, the honest summary of this whole exercise is that
we spent six PRs building a very accurate copy of a system and then never
checked the copy. Fix the verification, make the gate able to fail, clean
the sprawl — and the cutover decision (including D) becomes a one-line
reading of `jarvis-kq parity` instead of a bet.

Two things I would do even if nothing else happens: put the kafka shadow
story into `notes/agent/done.md` and `system.md` (it is currently invisible
to anyone who reads the notes), and add a `ReadbackErrors`-style alert so a
silently-dead verification is impossible.