# Stand-in finish race: mark-running creates a state Recover reaps

Found 2026-11-29 (ELR-134 / elr-m4-9e-memory-search-tool re-dispatch).

`jarvis-jobs mark-running <id>` (documented "for a fresh stand-in round")
sets status=Running **without a PID**. `Store.Recover()`
(internal/agentjob/store.go:467) reaps every Claimed/Running job whose PID
is not alive — no exemption — and Recover runs on:

- the agent-run loop's `Next` poll (~30 s ticks, via NextExcluding:617),
- `PhotoReady` (store.go:658),
- any `jarvis-jobs list` (cmd/jarvis-jobs/main.go:995).

So between `mark-running` and `finish`, any one of those flips the job back
to `ready`; `Runner.Finish` then sees Ready → keeps it Ready → the loop
re-dispatches the same job again. The dependency *sweep* already exempts
PID-less running jobs deliberately (store.go:547-548 comment) — Recover
needs the same exemption (e.g. skip jobs with an empty/zero PID, or have
mark-running record the stand-in's PID).

Workaround until fixed: write `status: done` directly into
`~/.local/share/jarvis/jobs/<id>/state.json`, verify with
`jarvis-jobs show <id>` + `jarvis-jobs list ready` (absent). A later
`jarvis-jobs finish <id> 0` is then idempotent.
