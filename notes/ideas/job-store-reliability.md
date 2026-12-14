# job-store-reliability — four incidents, one root cause: the store models liveness as "PID alive" and transitions as unconditional overwrites

## What I found

The store is three files under `~/.local/share/jarvis/`: `jobs/<id>/job.json`
(immutable spec), `jobs/<id>/state.json` (mutable status), and `jobs.jsonl`
(append-only lifecycle log, `internal/queue/history.go`).

**state.json has ~5 writer processes, one lock.** `writeJSON` is atomic per
file (tmp+rename), and `Store.Claim` takes a flock — but *only* Claim.
Everyone else writes via `setState`/`SetStatus` with no lock and no
from-status precondition: the agent-run loop (Recover + SweepDeps on every
~30 s tick via `NextExcluding`), the photo-window controller (`PhotoReady`),
the switchboard container (`Store.Wake`, switchboard.go:334), the
`jarvis-jobs` CLI (finish, mark-running, yield, requeue, …), and the
`Runner` itself. Last writer wins; a transition is whatever one process
decided from a possibly stale read.

**The liveness model is "PID alive". `alive(0)` is false** (store.go:428-434),
so a job in `claimed`/`running` with no PID is always "orphaned". That is the
root cause of all four observed incidents:

1. **Recover reaps PID-less Running** — `jarvis-jobs mark-running`
   (cmd/jarvis-jobs/yield.go:206) deliberately writes `running` with *no*
   PID: a stand-in round is a round, not a long-lived process. Recover
   (store.go:467) reaps it on the next tick, `list`, or PhotoReady. The
   dependency sweep *deliberately* exempts PID-less running jobs
   (store.go:546-548 comment) — Recover does not.
2. **finish on Ready keeps it Ready** — `Runner.finish` (run.go:1117)
   re-reads the current status and, seeing `ready`, treats the job as
   "restarted by owner" and **silently discards the round's exit code**.
   A finish that lands after a reap is indistinguishable from a
   legitimate `!restart`.
3. **Finished job re-dispatched** — 1+2 combined: the round finished (PR
   open), never reached `done`, stayed `ready`, and the loop ran it again.
4. **The mark-running race is the default, not a fluke** — any stand-in
   round outlives one 30 s tick, so it is always reaped unless it finishes
   inside the window.

Concrete record: `elr-m4-9e-memory-search-tool` (11-29, ELR-134) — worked
around by hand-writing `state.json` to `done`; the workaround is still the
only fix (notes/ideas/standin-finish-race.md, no commit to
`internal/agentjob` since 11-25).

**jobs.jsonl is not reconcilable.** Three processes append to it (agent-run
Runner at run.go:786, the worker, and the CLI's `finish` path at
cmd/jarvis-jobs/main.go:751). A CLI finish writes a *fresh* Start+Complete
pair for a round agent-run already recorded — there is no record id or
sequence to dedupe on, so one round can leave two lifecycle pairs. The
dashboard's `historyRecord` (joblog.go:207) just takes the first match in
the last 500 records. Nobody ever cross-checks state.json against the log.

**Invariants the store currently lacks:**
- *Liveness ≠ ownership:* "running without a PID" is a legal state
  (stand-in round), not an orphan.
- *A round's explicit result is authoritative:* a finish must never be
  silently dropped.
- *Terminal states are sticky:* the only paths out of done/failed/skipped
  are explicit requeue/refresh — true today, but only by accident of which
  setters happen to refuse.
- *Transitions are guarded:* from-status preconditions + one lock, not
  unconditional overwrites.

## Options

**A. Recover exemption + age guard (≈4 lines, fixes 1 and 4).** Recover
skips `claimed`/`running` with PID ≤ 0; a PID-less job *older than ~6 h* is
flagged or reaped (covers a reboot mid-stand-in, which is the only case
where a PID-less running job is genuinely orphaned).

**B. Finish authority (small, fixes 2 and 3).** A finish carrying an exit
code must be recorded. If the store no longer shows the job as
claimed/running, that is a race: apply the result (a live round's outcome
is the truth) — but if the job is claimed/running under a *different live
PID* (a fresh round owns it now), fail loudly with a non-zero exit instead
of overwriting. Either way "stay ready, restart" is no longer a possible
outcome of `finish`.

**C. Guarded transitions / FSM (medium).** Route every state write through
one locked function: flock (extend Claim's lock), re-read, check
from-status precondition, write. `mark-running: ready→running`,
`finish: {running,claimed,paused,waiting}→terminal`,
`Recover: {claimed,running}→ready` only for a dead non-zero PID or an aged
PID-less one. Kills the whole lost-update class, not just the four known
incidents. Touches every setter's call site — do it after A+B land.

**D. `jarvis-jobs doctor` (cheap detection layer).** Cross-checks:
state.json status vs the last terminal jobs.jsonl record (a `ready` job
whose log says `completed` is exactly the re-dispatch class); PID-less
running jobs with age; duplicate lifecycle pairs for one id. Feed anomalies
to the 08:00 digest or the watchdog so the next anomaly is caught by a
readout, not a re-run round.

**E. jobs.jsonl hygiene (low priority).** Add a per-round record id (the
round string) or monotonic seq so duplicates are detectable and the
dashboard lookup becomes a keyed last-wins.

## Recommendation

**A+B in one small PR** — together they fix all four observed incidents and
both are tiny; ship that first. **C** as the follow-up hardening (the real
structural fix, bigger diff). **D** as a cheap audit command so regressions
surface in the digest. E only if D finds real duplication in the wild.

The hardening rule in one sentence: **a round's explicit finish is
authoritative and terminal — a finish is never silently dropped, and the
only paths back to `ready` from a terminal state are an explicit
requeue/refresh.** That sentence kills the re-dispatch class: re-dispatch
requires both a dropped finish (B removes it) and a terminal state
re-entering the queue (C+D make that impossible/visible).

Scope note: deliberately distinct from notes/ideas/loop-reliability.md —
that one measures the loop's run/idle timeline; this one is the store's own
state consistency.
