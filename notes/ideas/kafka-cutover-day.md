# kafka-cutover-day — cutover-day memo: per-family pre-checks, switch order, rollback, the consumer-kill drill, what to watch

Written 2026-11-25 (think job). The waiting `kafka-cutover` job (phase-2 dry-run +
per-family switchover after the 7-day gate) has no runbook; this is the memo.
Grounding: `docs/kafka-migration-plan.md` (§3/§5/§7),
`notes/ideas/kafka-migration-review.md` (the go/no-go checklist),
`notes/ideas/kafka-gate-readout.md` (day 1), live `jarvis-kq parity` + the kshadow
state file, origin/main.

## Day 3 of the gate — what I found

- Phases 0/1/tools merged (#290/#291/#292); the phase-2 dry-run has been live
  since 2026-11-23T00:06:54Z (#293). **The gate ends ~2026-11-30T00:06Z** (~110 h
  left). The window persists across kshadow restarts (state file `started_at`).
- Mirror (phase 1) is clean: every row published==mirrored==written, 0 mismatch,
  0 dropped. `events`: 15,145 records, 0 malformed, 0 inversions.
- The gate is **red for structural reasons, not Kafka**: `cap` 9/9 stale (6
  no-worker `cap.echotest` probes that can never match + 3 `cap.echo` whose
  production emitters never landed) and `jobs` 27/27 stale — **up from 3 on day
  1**: the AMQP-side livelock still re-publishes `plane-run_task-*` daily.
  `jarvis-kq parity` exits 1. The match-metric fix (review option 1b) has not
  landed (no kafka commits after #293); none of the four drills has run;
  Nathan's approval is still pending (the job's first step).
- **The phase-3 code does not exist**: `KQUEUE_<FAMILY>` appears only in the plan
  doc; `internal/queue` has no Kafka surface. The cutover job must first build
  the switch (a code job, deploy-gated by the default-off env).
- Dead topic: 1 arrival since gate start, currently empty (cleared).

## The cutover-day runbook

### 0. Global gate (all must hold before the first flip)

1. `jarvis-kq parity` exits 0 **and** the gate string is `ok`, for a full 7-day
   window (state file `started_at` + 7 d).
2. The four drills (§4) are done.
3. The `KQUEUE_*` switch is built + deployed, default off, no-op-verified
   (flip on/off on a test family, nothing changes).
4. Nathan's approval on Discord (again before the worker family).
5. No livelock traffic in the `jobs.*` dry-run (stale count flat, not climbing).

### 1. Per-family pre-checks (review checklist + family gotchas)

Every family, in plan §5 order — flip `KQUEUE_<FAMILY>=on`:

- [ ] family's mirror row green: published==mirrored==written, 0 mismatch/dropped
- [ ] ≥24 h of meaningful volume in the window (real or clearly-labelled probe —
      an empty queue proves nothing about ordering or idempotency)
- [ ] family's dry-run: unmatched=0 (or classified + fixed), inversions=0, malformed=0
- [ ] Kafka consumer group up; `jarvis-kq lag <group> <topics>` ≈ 0
- [ ] one controlled consumer restart during the window (redelivery → idempotent skip)
- [ ] no new dead letters; no double-processed ids (spot check)

Family-specific:

1. **events** — depth mode (well-formedness only). **Coupling: `sched.*` shares
   this same Kafka topic** (attribution puts the routing key in a header) — verify
   the flip isolates the sched consumer before flipping events alone; safest is to
   treat events+sched as one step and verify at the next boundary crossing.
2. **sched.\*** — small ticks; verify the first hourly/daily tick fires after the
   flip. (Pre-flip `sched.hourly` ready≈59 is the broker-restart counter artifact,
   not a leak.)
3. **review.\*** — single consumer, rare traffic → send a labelled probe
   (a review.local request) during the 24 h watch.
4. **mailboxes** (`agent.*.inbox`) — switchboard is the consumer. Caveat: `agent.*`
   has no production emitter, so the dry-run match is structurally weak — verify
   with a live ask/tell/answer round-trip instead.
5. **cap.\*** — verify with a `jarvis-mq call` round-trip; confirm the reply leg
   (plan §3.4 RPC) is on Kafka before flipping.
6. **flow.\*** — agent-driven round handoffs; same match-mode caveat as mailboxes;
   verify with a real yield/wake continuation.
7. **jobs.\*** — task-runner; the game-pause gate must keep working (game start →
   `jobs.gpu` paused); the livelock bugs must be fixed first (they are the jobs
   stale count).
8. **worker** (voice/fix/image/coding/background) — last; the p10 lanes are the one
   real semantic change → real or labelled p10+default probe pair during the watch;
   the inversion check runs on this family.

### 2. Switch order

Plan §5, lowest risk first: **events → sched → review → mailboxes → cap → flow →
jobs → worker**. Per family, four steps: (a) publishers dual-write (AMQP+Kafka) —
the family's AMQP copies accumulate while the Kafka consumer acts; (b) consumer
flips to Kafka via the env switch; (c) **watch ≥24 h** with a meaningful count;
(d) stop the family's AMQP consumer (its queue stays for rollback). One family in
flight at a time — no overlapping watch windows. Second Discord check before the
worker family.

### 3. Per-family rollback (seconds, in this order)

1. `KQUEUE_<FAMILY>=off` + restart the consumer's service
   (`docker compose up -d <svc>` — an env change needs the restart).
2. For each queue in the family: `jarvis-kq rollback <queue> --dry-run` (shows how
   many accumulated copies would be dropped), then without `--dry-run` — purges
   the AMQP queue to the mirror watermark so the restarted AMQP consumer never
   reprocesses what Kafka already acted on.
3. Verify: AMQP queue drained, Kafka group still healthy (lag ≈ 0), no
   double-processed ids. Idempotence by message id (plan §7.2) is the backstop for
   anything the purge boundary misses; the Kafka log keeps the records
   (retention), so nothing is lost.

Whole-broker rollback (Kafka itself dead): flip every family off — AMQP stayed in
step via the watermark purges.

### 4. The consumer-kill drill

- **Pre-cutover (shadow):** `docker stop jarvis-kafka` for ~2 min → kshadow
  nack-requeues (`kq.mirror` depth climbs, no loss), the dry-run resumes from
  persisted offsets when the broker returns. Pass: parity counts unchanged, zero
  mismatch.
- **Post-cutover (per family, inside the 24 h watch):** controlled
  `docker restart` of the family's consumer → the in-flight message redelivers →
  expect the idempotent skip (jobs: agent-job store re-add is a no-op; cap: corr
  dedupe). Pass: no double work, lag back to 0.
- The other two: replay a log slice into a second consumer group (no double work)
  and the p10+default priority probe (poll order high→low).

### 5. What the operator watches

- `jarvis-kq parity` — the single gate: exit 0 ok / 1 mismatch-or-unmatched /
  2 lag>5 m / 3 state unreadable; plus the gate string and per-family table.
- Dashboard :8080 — Kafka shadow tile (parity), queues page (Kafka
  topics/depth/lag), Dead Letters (`dead` topic).
- `jarvis-kq lag <group>` + `jarvis-kq groups` — per-family consumer lag ≈ 0
  (single consumer, prefetch 1); climbing lag = stuck consumer; committed offsets
  advancing.
- `docker logs jarvis-kshadow` — no error/nack/retry lines.
- `jarvis-kq dead` — stays empty (baseline: 1 arrival since gate start, cleared).
- During a flip: the family's AMQP queue READY count (accumulates in dual-write;
  purged at cutover-complete or rollback) — 15672 for not-yet-flipped families.

## Options / next steps

1. **Fix the gate metric + restart the clock (the path).** Re-point match modes
   per review option 1b (cap→Result envelope on `cap.<cap>`, jobs→agent-job store
   transition, flow/mailboxes→mailbox Result — all observable today); age out or
   exclude the no-worker probes; fix the two AMQP livelock bugs. Then restart the
   7-day clock. Cutover day ≈ 2026-12-07 or later.
2. **Build the phase-3 switch now, in parallel with option 1.** The
   `KQUEUE_<FAMILY>` surface + per-family AMQP-consumer stop; rehearse
   flip/flip-back on a test family so cutover day is a config flip, not a code
   deploy. Safe to deploy early — default off is a no-op.
3. **Run the four drills in the window** (all shadow-side, ~1 h each, independent
   of the clock).
4. **events canary override** (needs Nathan's explicit sign-off): flip events+sched
   first while the rest waits for the gate — fire-and-forget, 15 k+ records proven
   green for 3 days, rollback is a seconds-long env flip + watermark purge.
5. When the cutover job runs, promote this memo into `docs/` (or the job's PR) and
   keep it current with drill results.

## Recommendation

Don't let the cutover job run on 2026-11-30 against the current gate: it is
structurally red (no-worker probes can never match, `agent.*` has no emitter, the
livelock still feeds `jobs`), and the phase-3 switch does not exist yet. Path:
option 1 (small fix job, ~1 day) and option 2 (the switch, deploy-gated by
default-off) in parallel, option 3 in the window — then cutover day is the first
day `jarvis-kq parity` exits 0 for a full window, running §0–§5 above one family
at a time. If Nathan wants live signal sooner, option 4 is the de-risking
override — events is the only family with green volume, and its rollback is
seconds.
