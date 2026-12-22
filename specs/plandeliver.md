---
id: plandeliver
name: Plan deliverer (plandeliver)
summary: CLI that runs the real planworker delivery (ingest one job per task + one task.submitted event per task) for a plan job whose worker run failed and was resumed into the agent lane.
group: plumbing
kind: cli
status: active
binaries: [cmd/plandeliver]
ports: ["— (CLI)"]
docs: [docs/plane-to-queue.md]
depends_on:
  - to: worker
    why: "plandeliver reuses planworker.Deliverer, the delivery step of the worker's plan pipeline"
  - to: rabbitmq
    why: "publishes the task.submitted loop events the board listener mirrors to Plane"
  - to: postgres
    why: "job store (dual/db mode)"
---

## Purpose

A `plan_epic` job is planned and delivered by jarvis-worker: Plan → Decompose
→ Review → Deliver. When the worker's run fails, the errq fix job resumes the
plan job into the agent lane, and the session that claims it would otherwise
have to rebuild the delivery by hand (`jarvis-jobs add` cannot set parent,
root, want-model, acceptance or capability, and publishes no events).
`plandeliver` fills that gap: given the plan job's stored record and a TaskList
JSON, it runs the **real** `planworker.Deliverer` against the live job store and
the live queue, so the tasks land exactly as the worker would have landed them.

It does not plan: the TaskList is input (the decompose step's output, or one
transcribed from an uploaded plan). Plan and Decompose are model work; this is
the mechanical last step.

## Interfaces

`plandeliver -job <job.json> -tasks <tasks.json> [-plan <PLAN.md>] [-registry <path>]`

- `-job`: the plan job's `job.json` from the store (`~/.local/share/jarvis/jobs/<id>/job.json`); its `instructions` field is the `planworker.Job` JSON.
- `-tasks`: a TaskList JSON (`{"epic": "...", "tasks": [...]}`) matching `prompts/task.schema.json`.
- `-plan`: optional PLAN.md, written to the store as `plan.md` for the plan job (what the worker stores after a successful run).
- `-registry`: model registry path, default `config/models.yaml`.

Exit 0 on delivery, 2 on usage error, 1 on any failure (schema, registry,
ingest, publish).

## Configuration

No env, no config file of its own. It reads `config/models.yaml` (registry —
every task's executor must be an enabled executor there or nothing is
delivered) and `prompts/task.schema.json` (task schema). It runs from a repo
checkout: both relative paths resolve against the working directory.

## Data

- Reads: the plan job record, the TaskList JSON, the registry, the schema.
- Writes, through `planworker.Deliverer`: one job per task into the agent job
  store (`<plan job id>-t<n>`, class build, source plan, parent/root = the
  epic record job, want-model = the policy-chosen executor, acceptance check,
  deps mapped to sibling job ids — unknown deps dropped and logged), and one
  `task.submitted` loop event per task on `loop.events` (payload: title, card
  HTML, parent job, epic). Optionally `plan.md` into the plan job's store dir.

## Deploy

No service, no install script: it is run by hand (or by an agent session) from
a checkout of main. `go build ./cmd/plandeliver` produces the binary; copy it
next to the other `jarvis-*` CLIs if it is to be run outside a checkout.

## Verify live

From a checkout, on a plan job that has a TaskList ready:

    go build ./cmd/plandeliver
    ./plandeliver -job ~/.local/share/jarvis/jobs/<plan-job-id>/job.json \
        -tasks /tmp/tasks.json -plan /tmp/PLAN.md
    jarvis-jobs list | grep -- "-t"   # the task jobs exist
    jarvis-mq depth plane.sync        # events queued for the board listener

Re-running is safe: task job ids are deterministic and the store ingests by
id, so a retry after a partial failure does not duplicate jobs.

## Failure modes

- **Task list invalid** (schema or `CheckDescriptions`): nothing is delivered —
  validation runs before the first ingest.
- **Executor not an enabled executor in the registry**: `Deliverer` refuses the
  whole plan before ingesting anything.
- **Queue down**: ingest succeeds, publishing fails mid-way; the tasks before
  the failure are left behind. Retry is safe (idempotent ids, and the board
  listener skips a job that already has an item).
- **Cross-plan dependencies** (a task blocked by another plan's task): the
  deliverer maps only sibling tasks; the unknown dep is dropped and logged, so
  the task is not blocked by it. The dep stays visible in the task's
  instructions text.
- **`-job` record without `store_id`**: falls back to the record's `id`.