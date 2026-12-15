# Error queue

Plan: `docs/work-board/error-queue-plan.md`. Code: `internal/errq`
(`Submit`/`Resolve`/`Sweep`, producers in `hook.go`), the job store's
`ParkWaiting`/`Unpark`, the switchboard timeout pass, the dashboard
`/errors` page, settings `error_fixer` / `error_wait_minutes` /
`error_queue_enabled`. Spec: `specs/jarvis-jobs.md`, `specs/switchboard.md`,
`specs/dashboard.md`.

## Results (card eq-5)

### Automated (in the PR)

`internal/errq/e2e_test.go` chains the real hook, store and settings (no
fakes) through the three scenarios below; `go test ./...` passes.

| Scenario | Checked | Result |
|---|---|---|
| Round fails → fix job (driver `opus`, tag `error-fix`), source `waiting` on `error-fix:<fix>` with a deadline | `TestE2EFixResumesSource` | pass |
| Fix done → source `ready`; it fails again → no second fix, source `failed` | same | pass |
| Fixer fails → next rung (local → haiku → sonnet → opus) with its notes; only the top rung's failure fails the source | `TestE2EFixerLadder` | pass |
| A paid rung refused for money stops the ladder | `TestE2EFixerLadderStopsOnBilling` | pass |
| `error_wait_minutes: 5`, fixer silent → source `failed` at the deadline ("error fix timed out after 5 min") | `TestE2EDeadlineFailsSource` | pass |
| Transient (5xx / refused / bare `EOF` / local 401) → wait for `/health`, retry once, no report | `TestRetryTransient*`, `TestIsTransient` | pass |
| Local engine waits 15 min (`TransientWaitMaxLocal`, a swap window), cloud 5 min | `TestTransientWaitBound` | pass |

### Live on the box: NOT RUN

NOT VERIFIED LIVE. When this card ran, eq-3 (producers) and eq-4 (the
`/errors` page, Discord notices) had been merged into the **eq-1 branch
after eq-1 itself merged** (PRs #410, #411 base `jarvis/eq-1`), so main —
and therefore every deployed binary and image — had none of them. This PR
carries them onto main's line (and removes a duplicate `firstLine` that
made `internal/errq` not compile). Deploying a binary built from an
unmerged branch is against the deploy rule, so the live run waits for the
merge and the deploy of `jarvis-jobs` (`agent-run-restart`), the
`switchboard` and `dashboard` images.

### Live runbook (run after the merge + deploy)

1. Queue a throwaway failing job:
   `jarvis-jobs add eq5-probe-1 -tags eq5-test -prompt "Read /tmp/eq5-missing.txt and print its first line. Do not create it."`
2. Expect: `fix-eq5-probe-1-1` (driver `opus`, tag `error-fix`); `eq5-probe-1`
   `waiting`, reason `error-fix:fix-eq5-probe-1-1`, deadline now+120 min;
   a row on `http://111.1.2.27:8080/errors`; a Discord notice.
3. The fix job creates the file or says it cannot. Expect the source
   `ready` → `done`, or `failed` with the fixer's note, and the resolved
   row + Discord notice.
4. Set `error_wait_minutes: 5` on `/settings`, queue a second probe, and
   make the fixer unable to fix (`error_fixer` to a driver that is down, or
   skip the fix job's pickup): the source fails at +5 min.
5. Transient: `docker restart jarvis-engine` while a worker text job
   (`jarvis-mq submit llm.small ...`) runs → one retry, no report on
   `/errors`.
6. Clean up: `jarvis-jobs skip` every `eq5-test` job and fix job; restore
   `error_wait_minutes` to 120.
