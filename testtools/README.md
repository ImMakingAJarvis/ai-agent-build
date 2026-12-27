# testtools — verification and test utilities (not services)

Everything here is a small CLI used to **verify or test** a live system by
hand. Nothing in this directory is a service, is packaged into a container
image, or is auto-deployed by `jarvis-deploy-apply` (that tool only builds
packages under `cmd/`). Run them from a checkout with:

    go run ./testtools/<name> [flags]

## Contents

- **`enqueue/`** — publishes one test job to the RabbitMQ raw task queues
  (`voice`/`fix`/`image`/`coding`/`background`, consumed by the
  `jarvis-worker` container). It is the manual publisher used by the
  "Verify live" step in `specs/worker.md`. It moved here from `cmd/` on
  2026-12-22: it is a test tool, not a shipped command, and sitting under
  `cmd/` made the deploy planner treat it as a host binary.

## Retired from this directory

- **`jarvis-migrate`** (was `cmd/jarvis-migrate`, wrapper
  `scripts/migrate_tasks_to_queue`) — the one-time TASKS.md → job-store
  migration. The migration completed (ledger
  `~/.local/share/jarvis/migrated.txt`, 31 ids) and TASKS.md is now history
  that rounds must not read, so the tool had no remaining input. Deleted
  2026-12-22; recover from git history if ever needed. New work enters the
  system through `jarvis-jobs add`, Discord `!build`/`!fix`, voice,
  Plane or sched-tick — never by re-reading TASKS.md.