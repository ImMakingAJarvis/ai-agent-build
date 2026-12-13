# Error queue: failures go to a fixer, the failed job waits

Nathan (2026-12-12), after HERMES-1's plan job died on a 401: errors like
this, or any others, go into an **error queue**. A worker (a default set
on the settings page; **Opus** for now) looks at each one and tries to
fix it. The job that hit the error **waits** for the fix, with a timeout
(default **2 hours**, also a setting), then resumes or fails for real.

Written against origin/main (2026-12-12). Builds on the plan-flow
settings store (pf-1) and the job store's existing `waiting` state
(`WaitReason`, `WaitingSince`; the switchboard timeout pass wakes stalled
waiting jobs — `internal/agentjob/waiting.go`, `Store.StalledWaiting`).

## Flow

```
job fails ──▶ transient? (401/5xx/conn refused/engine restarting)
               ├─ yes: wait for engine /health, retry once ──▶ ok → continue
               └─ no / retry failed
                    ▼
            error report (fingerprint, job, error, log tail, owner)
                    ▼
     same fingerprint already open? ── yes → attach, wait on that fix
                    │ no
                    ▼
     fix job  fix-<source>-<n>  (class fix, driver = settings.ErrorFixer,
              tag error-fix, instructions = report + "find the root cause;
              fix code by PR, or config/state directly; report what you did")
                    ▼
     source job → waiting (WaitReason "error-fix:<fix id>",
                           deadline = now + settings.ErrorWaitMinutes)
                    ▼
     fix done → source job ready again (retried)   fix failed / deadline →
                                                   source job failed, with
                                                   the fixer's note; Discord
```

Loop guards: a job tagged `error-fix` never produces a report; at most
one fix attempt per source job and fingerprint; a fingerprint seen again
within 1 h attaches to the open fix instead of making a new one.

## Settings (on the pf-1 store)

- `error_fixer` — registry id or driver, default `claude-opus-5-5`
  (driver `opus`).
- `error_wait_minutes` — default 120, range 5–1440.
- `error_queue_enabled` — default true.

## Jobs

Drivers (Nathan, 2026-12-12): every card runs on the local model
unless it benchmarks, restarts or swaps out the brain; those stay on
Sonnet, with the reason in the card heading.

| id | driver | depends | what |
|---|---|---|---|
| eq-1 | sonnet | pf-1 | `internal/errq`: report, fix job, wait/resume/timeout, loop guards |
| eq-2 | local | pf-2,eq-1 | settings fields + page section |
| eq-3 | sonnet | eq-1 | wire the producers + transient retry |
| eq-4 | sonnet | eq-1 | dashboard "Errors" page + Discord notices |
| eq-5 | sonnet | eq-2,eq-3,eq-4 | end-to-end check |

Every card: read the spec of each service you touch first (`specs/`),
update specs in the same PR, `go test ./...` passes, one PR per card.
Never put secrets or tokens into a report, a fix job, a note or a PR —
redact `Authorization`, keys and `.env` values from log tails.

---

### eq-1 — the error queue core (driver: sonnet — queued before the local-first rule, already run)

Files: new `internal/errq/errq.go`, `errq_test.go`, `internal/agentjob`
(only what is needed: a `TagErrorFix` constant, a way to put a job into
`waiting` with a reason and deadline and to wake it), new
`specs/errq.md` if it becomes a service (else document in
`specs/worker.md` / `specs/jarvis-jobs.md`).

```go
package errq

type Report struct {
    SourceJob string    // job id that failed
    Source    string    // "agent-round" | "worker" | "task-runner" | "deploy-apply" | "plane-sync" | ...
    Error     string    // the error text (redacted)
    LogTail   string    // last ~4 KB of output (redacted)
    Owner     string    // "nathan" until multi-user
    At        time.Time
}

func Fingerprint(r Report) string // source + error with ids/numbers/timestamps stripped, sha1
func Submit(store *agentjob.Store, set settings.Settings, r Report) (fixID string, attached bool, err error)
func Resolve(store *agentjob.Store, fixID string) error // called when a fix job ends: wakes or fails its waiters
func Sweep(store *agentjob.Store, now time.Time) error // fails waiters past their deadline
```

- `Submit`: skip if `!set.ErrorQueueEnabled`, if the source job has tag
  `error-fix`, or if it already had a fix for this fingerprint. If an
  open fix job has the same fingerprint (created < 1 h ago), attach.
  Else ingest `fix-<source>-<n>`: class fix, driver from
  `set.ErrorFixer` (`claude-opus-5-5` → `opus`), tag `error-fix`, the
  instructions template above with the report pasted in. Put the source
  job into `waiting` (`WaitReason: "error-fix:<id>"`, deadline
  `now + ErrorWaitMinutes`). Record waiters in `<store>/errq/<fixID>.json`.
- `Resolve`: fix done → every waiter back to `ready`; fix failed/skipped
  → every waiter `failed` with summary "error fix <id> failed: <its
  summary>".
- `Sweep`: waiters past the deadline → `failed` ("error fix timed out
  after N min").
- Tests: new report makes a fix job and a waiting source; same
  fingerprint attaches; error-fix jobs never report; second failure of
  the same source+fingerprint does not loop; resolve done/failed; sweep
  past deadline; disabled → no-op; redaction of `Authorization: Bearer x`.
Check: `go test ./internal/errq/ ./internal/agentjob/ ./specs/`.

### eq-2 — settings (driver: local)

Files: `internal/settings` (+ test), `internal/dashboard/templates/settings.html`,
`specs/dashboard.md`.
Add `ErrorFixer string` (`json:"error_fixer"`, default
`claude-opus-5-5`), `ErrorWaitMinutes int` (default 120, validate 5..1440),
`ErrorQueueEnabled bool` (default true). Page: an "Errors" section with
a fixer dropdown (enabled models with role executor, plus the cloud
drivers), a minutes box and an on/off checkbox. Tests for defaults and
validation.
Check: `go test ./internal/settings/ ./internal/dashboard/`.

### eq-3 — producers + transient retry (driver: sonnet — queued before the local-first rule, already run)

Call `errq.Submit` where work fails today, then let the waiting state do
the rest:
- `jarvis-jobs` finish path for agent rounds (status failed) and
  agent-run's failure handling.
- `cmd/worker`: text jobs and plan jobs (the HERMES-1 case) — on
  failure, first apply the transient rule: if the error is a 401/403
  from a local engine, a 5xx, or a connection error, poll the engine's
  `/health` until 200 (max 5 min), then retry the call once; only a
  second failure reports.
- `task-runner`: a card moving to Blocked after its attempts.
- `jarvis-deploy-apply`: a failed deploy range.
- `plane-sync`: a write parked in dead letters.
Each producer passes a redacted log tail. Run `errq.Sweep` on the
switchboard's existing timeout pass, and `errq.Resolve` where a job
finishes (done/failed/skipped) when it carries tag `error-fix`.
Tests per producer with a fake store (report submitted once, transient
retry succeeds without a report).
Check: `go test ./...`.

### eq-4 — "Errors" page + notices (driver: sonnet — queued before the local-first rule, already run)

Dashboard `/errors`: open reports (fingerprint, source job, first seen,
count, fix job + status, waiters, deadline), and the last 50 resolved.
Link from the main nav. `jarvis-discord notify` on a new report ("error
in <job>: <first line> — Opus is on it (fix-…), <job> waits up to 2 h")
and on resolution (fixed → resumed / failed / timed out).
Check: `go test ./internal/dashboard/ ./specs/`.

### eq-5 — end-to-end (driver: sonnet — it restarts the engine during the test)

On the box: queue a throwaway job that fails on purpose (reads a file
that does not exist, tagged so it is easy to clean up). Confirm: a fix
job appears with the Opus driver, the source job is `waiting` with the
deadline, the page and Discord show it; the fix job creates the file
(or decides it can't), the source resumes and passes (or fails with the
note). Repeat with `error_wait_minutes: 5` and a fixer that can't fix →
the source fails at the deadline. Then the transient path: restart the
engine while a worker text job runs → one retry, no report. Clean up
the test jobs (`jarvis-jobs skip`). Record results in
`docs/error-queue.md`.
