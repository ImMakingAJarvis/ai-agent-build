# think-floor-sizing — floor 3 is cheap insurance; tonight's idle gaps are tick-bound, not floor-bound

THINK job, 2026-12-09 ~22:35 PST. Sources: job store (`~/.local/share/jarvis/jobs/think-*`
state.json timestamps), `journalctl -u jarvis-think-topup.service`, `scripts/think_topup.py`,
`docs/idle-work.md`.

## 1. What the "three active think jobs" actually are right now

At the round-start snapshot (22:35 PST) there were only **two** active think jobs, not three:

- `think-think-floor-sizing` — **running** (this round; started 22:35:04, queued at the
  22:33:25 tick → waited ~1.5 min)
- `think-strata-observability` — **ready** (queued 22:33:25 → waited ~3 min so far)
- the third slot was empty: `think-backlog-consumption-rate` had just finished (22:35:03,
  after a 63 s round). The 22:48:25 tick refills to 3.

The job premise — "THINK_FLOOR=3 has kept three think jobs active continuously since the
backlog ran dry" — is **not what the logs show**. Reconstructed tonight (all PST):

| time | event |
|---|---|
| ≤19:02–21:33 | top-up logged "3 think job(s) active (floor 3); nothing to do" every tick (the three were done-log-fidelity, jarvis-state-dir-map, rework-readout) |
| 21:45–21:47 | those three finished → think depth **0** |
| 21:48:20 | tick: backlog empty → queued `think-refill-20261210` ("done: 1 active"); refill round ran 21:48:26–21:49:08 (**42 s**), appended entries (backlog now 146) |
| 22:03:21 | tick queued 3 (brain-end-state, engine-behavior-budget, model-lineage-readout); they ran 22:04–22:08 (47 s / 2 m26 s / 54 s) |
| 22:18:23 | tick queued 3 (owner-goal-readout, note-index-coverage, mcp-exposure-audit); ran 22:18–22:21 (36 s / 65 s / 46 s) |
| 22:33:25 | tick queued 3 (backlog-consumption-rate, think-floor-sizing, strata-observability); first ran 22:34–22:35 |

So tonight think depth hit **0 for ~15 min** (21:49→22:04) and had ~10–13 min gaps between
bursts (22:08→22:18, 22:21→22:34). Wait times for queued think jobs were short (minutes) —
the floor never gated dispatch tonight.

## 2. Is one or five the right floor?

The loop is **serial**: the floor adds no concurrency; it only keeps a ready buffer so
`jarvis-jobs next` has something when the real queue drains.

Effect on the machine's other duties — all neutral to floor size:

- **Game**: a running game takes the 4090 → brain down → think jobs cannot run anyway; they
  sit ready/waiting, and top-up counts them ACTIVE, so no churn or re-queue. Floor irrelevant.
- **Voice call**: the voice path (chat daemon → engine :11434) is independent of agent-run;
  serial dispatch means floor size doesn't change engine contention during a call.
- **Photo window**: the window opens between rounds; a running think round delays it by at
  most one round — tonight's rounds are 36 s–2.5 min, so the delay is small regardless of
  floor. During the window think jobs wait and top-up counts them active (no churn); when
  the brain returns the buffered jobs dispatch immediately — floor 3 is a good warm buffer.

What the floor actually trades:

- **Slow-round regime** (historical 8–26 min/round, e.g. vram-headroom-readout 26 min):
  floor 3 = 25–80 min of buffered work, covers 2–5 ticks. Floor 1 = one round of buffer; a
  single slow round plus an empty backlog starves the loop up to a tick per completion.
- **Fast-round regime** (tonight, ≤2.5 min): floor 3 drains in <5 min; the idle is
  **tick-bound** (10–15 min per 15-min cycle) no matter the floor. Floor 5 doesn't fix it —
  it just queues more notes per cycle (digest noise for the 08:00 mail).

**Recommendation: keep floor 3.** It is calibrated for the slow-round regime and costs
nothing in the fast one. Floor 1 makes the think machine fragile; floor 5 adds noise without
closing the gap. The lever for more think output per night is the **tick**, not the floor.

## 3. Floor × 15-min tick × swap-window interaction

- Top-up counts ACTIVE = ready/claimed/running/waiting think-tagged jobs; the refill job
  counts as one. After a dry-out the hole is **structural**: tick N queues the refill
  (depth 1) → refill runs ~1 min → depth 0 until tick N+1 queues 3. No floor value fixes a
  15-min hole; only a faster/event-driven trigger does.
- During a photo window or game (brain down) the buffered think jobs simply wait — the
  floor acts as a warm start buffer, which is its best property.
- Digest load is set by tick × round speed, not the floor: tonight ~10 think rounds in 3.5 h
  → ~10 notes. A bigger floor with an event-driven trigger could mean 20–30 notes/night.

## 4. Adjacent observation (NOT this job's scope — that is queue-order-policy)

"the real queue was empty" is false tonight: **four ready local-driver real jobs sat
undispatched** while think jobs ran — `kafka-mqtt` (prio 4, ready since 11-22),
`elr-p-1-pilot` (prio 915, since 12-02; a `job.json.bak-prio` suggests its priority was
touched), `elr-bm-2b-crush-baseline` (prio 908, 12-02), `elr-bm-3-after-gate-a-v2`
(prio 0, 12-02). All outrank think (-100). Either `next`/loopd considers them ineligible
(dep-block, hold) or dispatch skips them. Flagging for the queue-order-policy job — but it
makes the whole "think keeps the machine useful" framing suspect: the machine had real work
and wasn't running it.

## 5. Options / next steps

1. **Keep floor 3 + 15-min tick** (status quo). Cost: ~10–13 min idle per cycle in the
   fast-round regime; ~10 notes/night. Zero change.
2. **Event-driven top-up**: run `think_topup.py` on think-job completion (hook in
   `jarvis-jobs finish` for think-tagged jobs, or a loopd event) in addition to the timer.
   Kills the tick-bound gaps; the floor becomes a true depth cap. Small change. **Preferred
   if Nathan wants the loop genuinely busy at night.**
3. **Shorten the tick** (e.g. `OnUnitActiveSec=5min`): crude version of 2; top-up is a
   cheap no-op when full.
4. **Floor 5**: only worth it if slow rounds return and buffer depth matters; accept more
   digest noise. Not recommended now.
5. **Fix the dispatch anomaly first** (queue-order-policy): while four real local jobs sit
   ready and undispatched, floor tuning is decoration.

**Bottom line:** keep `THINK_FLOOR=3`. If the idle gaps bother anyone, do option 2 (or 3),
not a bigger floor — and resolve why ready real jobs aren't dispatching before tuning the
think floor at all.