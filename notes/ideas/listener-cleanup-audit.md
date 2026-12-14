# listener-cleanup-audit — listener files are never removed: only manual `jarvis-mq unlisten` deletes them

## What I found (2026-12-02)

**The store.** One JSON file per listener under `~/.local/share/jarvis/listeners/`
(same root as the agentjob store, atomic tmp+rename writes). The switchboard
re-reads it on every poll tick (250 ms) and peeks every distinct queue in it
(one channel + `Get` batch per queue per tick; a missing queue is a silent
404, a live queue gets its messages fetched and requeued each tick until the
owning round consumes them).

**Who creates** (three call sites, all in `cmd/jarvis-mq` — the switchboard
exposes `/metrics` only, no control HTTP, so the CLI writes the files directly):
- `jarvis-mq listen` (main.go:1273) — step 1 of the 4-command pattern; the
  parking round attaches a wake listener on `flow.$JOB`.
- `jarvis-mq ask` (main.go:582) and `jarvis-mq tell` (main.go:661) — attach
  automatically: a wake listener on the *sender's* mailbox inbox, corr-filtered,
  for the answer to come back.

**Who removes (exactly one path):** `jarvis-mq unlisten` → `detachListeners`
(main.go:1329). `switchboard.Store.Remove` (internal/switchboard/listener.go:136)
has **no production callers**. Nothing else deletes:
- `doWake` (switchboard.go:319) wakes the job and leaves the file;
- `checkTimeouts` (switchboard.go:438) fires the deadline wake and leaves it;
- the agentjob store never references the listener store — Finish/Stop/Skip/
  Recover don't touch it;
- `cmd/switchboard` has no startup or periodic sweep.

**Doc/code mismatch:** the package doc promises it — listener.go:19: "A
listener is created by `jarvis-mq listen` … and **removed when the job
finishes**". That removal was never implemented. Related:
`Continuation.ListenerIDs` (internal/agentjob/continuation.go:31) was designed
to track per-job listeners ("the switchboard fills ListenerIDs"), but nothing
ever populates it — the per-job handle that cleanup would need doesn't exist.

**Audit-time state: 3 files, all stale, all 18 days old** (event-driven-brain
plan, Nov 13–16):

| queue | job | evidence |
|---|---|---|
| `flow.plan-…-34` ×2 | plan-plan-event-driven-brain-1794016330-34 | job `done` 2026-11-14 (PR #253); queue no longer exists on the broker |
| `agent.brain.inbox`, corr `rev-254-771620` | plan-plan-event-driven-brain-1794016330-36 | job `done`; the reviewer's answer can never arrive |

Live cost: the two flow listeners cost a channel+404 per tick; the inbox
listener made the switchboard fetch-and-requeue **every** brain-inbox message
every 250 ms until a round consumed it. `ListenersActive` metric inflated the
whole time. **All three were removed this audit via `jarvis-mq unlisten`**
(set is now empty; none of the 4 currently-waiting jobs depended on them —
they are plain-yield parks woken by the deadline pass, PR #304).

**Sibling issue (not listener files):** durable-queue bloat on the broker —
63 empty `flow.evb32-listen-*` queues, ~20 `cap.test.echo.*`, ~18
`flow.hermes-test-*`. `DeleteFlow` exists (internal/queue/flow.go:197) but
only the manual `jarvis-mq delete` calls it. Cleaning the listener files
doesn't delete the queues, and vice versa.

## Options

1. **Brain discipline** — add "unlisten after resume" to the 4-command
   pattern in CLAUDE.md/docs. Cheap, but it relies on a local-model round
   remembering an extra step in a non-interactive run; the three stale files
   are evidence of exactly that failure. The right moment (after the resumed
   round has read its results, not before yield) is also easy to get wrong.
2. **Reaper pass in the switchboard (recommended).** A wake listener is only
   useful while its job is `waiting`. In the existing timeout tick (or a
   slower 60 s tick): for each wake listener, remove the file when
   `Jobs.Get` fails (job gone) or the job has been in a non-waiting state
   beyond a short grace (e.g. 10 min). Safety argument: re-parking always
   mints a *new* listener file (`listenerID` = queue+time+random; each park
   re-runs step 1), so a removed old file can never be the wake path of a new
   park; plain yields without a listener are woken by the deadline pass
   (PR #304), not by a listener; the grace kills the wake→re-park ordering
   race. Forward/notify listeners have no job to consult — give them an age
   cap (30 d) or leave them manual.
3. **Job-finish hook** — agentjob Finish/Stop/Skip removes that job's
   listener files. Narrower than 2 (misses "woken but round still running",
   jobs deleted from the store, mailbox listeners) and points the dependency
   the wrong way (the job store would need to know the listeners dir).
4. **Populate `ListenerIDs`** — have `listen`/the switchboard write ids into
   continuation.json so `jarvis-jobs finish` can delete them explicitly.
   Awkward as a lifecycle owner (at listen time the continuation doesn't
   exist yet — listen is step 1, yield step 3); keep it as observability at
   most.

## Recommendation

Option 2 + the forward/notify age cap: a wake-listener reaper in the
switchboard (job gone, or non-waiting past a 10-min grace), a 30-day age cap
for forward/notify, and fix the listener.go:19 doc line to state the rule
that actually ships. One line of listener count in `jarvis-stack-status`
would make future staleness visible at a glance. A separate small job: sweep
the empty `evb32-listen-*` / `cap.test.echo.*` / `hermes-test-*` queues off
the broker (management API or a `jarvis-mq delete` batch).
