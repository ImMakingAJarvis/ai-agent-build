# nobrakes-night-prep — the execution layer is ready; the night's risk lives in the net around it

Folded together: docs/nobrakes/safety.md (6/6 guarantees) + the four audit
notes (watchdog-coverage-audit, queue-hygiene-rules, nightly-schedule-review,
swap-window-review), all checked live 2026-11-23.

## What is true today (verified live)

- `nobrakes:full_auto = on` (since 2026-11-08, Discord `set_fullauto` log),
  `auto_mode = off`, `keep_going` absent (reads off), `running` held only by
  the current round. The nightly-gate audit log is empty — consistent, it
  only records auto_mode enqueues.
- So "on overnight" is **already the operating mode**: full_auto carries the
  think loop (docs/idle-work.md) — the machine has run unattended think
  rounds every night since the top-up landed. What "full unattended night"
  adds is expecting *real* work to run, and the machine to *handle a
  failure* overnight.
- The only overnight incident on record is **2026-11-19**: a hung round held
  a "running" job ~11 h while undebounced Steam detection flapped the game
  window — 127 DMs, ~11 h of "game gets the GPU" violated, queue stalled.
  Both root causes (hung round, no debounce) are still open.

## What the guarantees cover (safety.md)

1. At most one concurrent auto job — the `nobrakes:running` marker, stale
   takeover, no-Redis → refuse (exit 3 / fail loud).
2. Auto failure → both switches off + Discord DM (keep_going: DM + continue).
3. Manual override always works — `!automode`/`!fullauto`/`!pause`/`!restart`
   write Redis directly, mid-round.
4. Fail-safe reads — anything broken reads `off` / "no marker".
5. The invariant: degradation goes to "no auto work", never "two auto jobs"
   or "silently keeps running after a failure".

All six built and unit-tested. This layer is not where the night's risk is.

## What the guarantees do NOT cover — the net around them

1. **A hung agent-run round (biggest gap).** A round wedged on a tool call
   or API hang stays `running` indefinitely: the marker stays held (takeover
   can't help — the holder still reads *running*), the auto path idle-polls
   forever, and **nothing alerts**. The night silently produces zero work.
   No round-level deadline exists (watchdog audit #2). This is also the 11-19
   incident's root cause: it breaks guarantee 1's *availability* and
   guarantee 2's *usefulness* without breaking their letter.
2. **No backup.** `~/.local/share/jarvis/` (job store, kanban, memory db,
   secrets) is single-copy (nightly audit). An unattended night is exactly
   when an unwatched bad round can corrupt it; there is no rollback.
3. **Pipeline-stall components unwatched** (watchdog #1): switchboard down
   → waiting jobs are never woken (sit past their deadline, no alert);
   resourced down → photo windows never open.
4. **Disk full unprobed** (watchdog #3): would surface as restart-loops
   burning the 3/hour cap; escalations name the victim, not the cause.
5. **The watchdog itself is unwatched** (watchdog #5): no meta-watchdog, no
   timeouts on its docker/systemctl calls, Discord is its only escalation
   channel — and Discord is the *only* automated alert path in the whole
   stack (no Prometheus alert rules, no Alertmanager).
6. **Game-side flap** (swap audit): undebounced Steam detection; the
   measured source of the 11-19 damage. Photo side is fine as-is (MinWindow
   batching, zero photo demand since 11-14).
7. **Queue clutter** (hygiene audit): 150 dead jobs (63 failed, 87 parked —
   148 chain-dead, incl. the 59-job `j0-2:missing` chain). Not an execution
   risk (dead jobs are never picked) but it muddles `list`/dashboard/graph.
   `prune` is not built.
8. **Hung-brain variant** (watchdog #3): `/health` serves while slots are
   stuck; the log grep misses it.

## What must be true for a full unattended night

**Tier A — execution layer (done; verify, don't rebuild).**
1. `go test ./internal/nobrakes/ ./cmd/jarvis-jobs/` green.
2. Live smoke per safety.md: idle → no marker; held marker → exit 3
   (hermetic scratch store); one controlled failed auto job → pause + DM;
   `!fullauto` answers mid-round.
3. Deliberate flag state: `full_auto=on`, `auto_mode=off` (zero
   nightly-tagged jobs exist — enabling it changes nothing),
   `keep_going=off` for a first night: one failure stops the night safely,
   and the cost of pausing a think-only night is zero.
4. The Discord channel demonstrably works — it is the stack's only alert
   path (item 5 above).

**Tier B — the net (open; required before "unattended").**
5. **Stuck-round detection**: a `running` job >~2 h without transcript
   growth → cut via `~/.config/jarvis/restart-signal` + requeue (watchdog #2).
6. **Backup**: tar of `~/.local/share/jarvis/` → `/mnt/jarvis/backups/`,
   keep 14, with a restore check (nightly #2, `sched.daily` pattern).
7. **If Nathan plays Steam at night**: game-window debounce +
   stale-running sweeper (swap #1+2) — or knowingly accept the 11-19 shape.
8. Watch resourced + switchboard; disk probe (escalate-only); meta-watchdog
   timer with a heartbeat line (watchdog #1/#3/#4).

**Tier C — hygiene (open; not blockers).**
9. One-time clear of the 148 dead jobs (`jarvis-jobs prune --yes` once
   built, else hand-skips; the 59-job j1 chain first).
10. Leave `auto_mode` off until a real nightly-tagged job exists — the
    backup job (Tier B #6) is the natural first candidate.
11. TTL/janitor for orphan `sched.*` ticks (minor).

## First *supervised* night — checklist

Supervised = Nathan is around or his phone is within reach. The goal is
validating the failure paths, not yet leaving it alone.

**Before bed:**
- [ ] `jarvis-stack-status`: all healthy, both engines, queue = small
      active set, no stale `running`.
- [ ] `jarvis-jobs running`: no marker (or only the current round).
- [ ] `docker exec jarvis-redis redis-cli MGET nobrakes:auto_mode
      nobrakes:full_auto nobrakes:keep_going` → off / on / (empty).
- [ ] `jarvis-discord notify "night pre-flight: full_auto on"` — confirm the
      DM lands (proves the only alert path).
- [ ] `df -h /` > ~10 % free (manual stand-in for the disk probe).
- [ ] `jarvis-jobs list`: the ready set contains only what you would want
      running unattended (think jobs, or deliberately real ones).
- [ ] Steam client closed (until the debounce lands), or the flap risk is
      accepted.

**During the night (expected behaviour):**
- Think rounds run; done lines accrue; the 08:00 digest DMs the notes.
- A "NoBrakes: auto job … failed … paused" DM = the night stopped *safely* —
  the correct failure mode, investigate in the morning.
- The supervised part: run **one deliberately-failing throwaway job**
  overnight to see pause + DM fire end-to-end (item A2 made live).

**Morning:**
- [ ] `jarvis-stack-status` vs pre-bed: done count up, failed unchanged or
      explained.
- [ ] `jarvis-jobs running`: none.
- [ ] Read any pause DM; `jarvis-jobs show <id>` the failure; `!fullauto on`
      to re-arm.
- [ ] `tail ~/.local/state/jarvis/swap.log`: no unexpected window flaps.
- [ ] Think digest lists the night's notes.
- [ ] (once B6 ships) the backup ran and is restorable.

## Recommendation

The NoBrakes execution layer is production-ready and already in production —
full_auto has carried the think loop through every night since 11-08 without
a concurrency or pause failure. **Do not gate the night on rebuilding it.**
The gate to a full unattended night is the net, in order of leverage:

1. **Stuck-round detection** (watchdog #2) — closes the silent-dead-night
   mode and the 11-19 root cause.
2. **Backup** (nightly #2) — closes "unattended night = no rollback".
3. **Game debounce + stale-running sweeper** (swap #1+2) — only if he plays
   at night; otherwise accept the documented risk.
4. The rest of the watchdog round (resourced, switchboard, disk,
   meta-watchdog) completes the net but is lower urgency for a
   think-only night.

Run the supervised night with the checklist above — including the one
controlled failure — and keep `auto_mode`/`keep_going` off until it passes.
Only after that: first unattended night. Then tag the backup job `nightly`
as the first real auto_mode candidate.
