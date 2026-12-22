# Agent jobs: the queue as the source of build work

- A job is a RabbitMQ message with `kind: "agent"`, `title`, `instructions`, `branch`, `depends_on`, `driver` (`local` default, or `sonnet` / `opus` / `superagent`; `igpu` runs the iGPU helper), and optional `reasoning_effort` (`off`, `low`, `medium`, `high`/`xhigh`/`max`). Coding defaults to medium; voice defaults to off. They go on the `background` queue. `sonnet` and `opus` run the paid `claude` API pinned to their model; `opus` is the deeper-reasoning option for the rounds the local model can't close.
- Jobs carry a **class**: `fix` (urgent repairs), `build` (planned work) or `background` (TASKS.md backlog). The queue order is class first — **fix jobs always run before build jobs, which always run before background jobs** — then numeric priority (higher first), then oldest, within the class. `!fix` on Discord enqueues a fix job, `!build` and SCHEDULE blocks a build job, the migration script background jobs, and the `class` field of `job_add` (or `jarvis-jobs add -class …`) sets any of the three (default `build`). Jobs from before the class field fall back by source: `migrate` → background, everything else → build.
- The worker only **ingests** them: writes `~/.local/share/jarvis/jobs/<id>/job.json` + `state.json` (`ready`) and acks at once. Redelivery is harmless (ingest is idempotent).
- `agent-run` asks `jarvis-jobs next` (highest-priority ready job of the top class, then oldest, all `depends_on` done), names the job at the Discord checkpoint, and runs it with `jarvis-jobs run <id> -driver local|igpu|sonnet|opus|superagent`. States: ready, claimed, running, done, failed (or skipped).
- A dep that is `failed`, `skipped`, or missing never unblocks its dependents, and leaving them `ready` is invisible — the queue looks full of work while the loop idles on nothing. The **dependency sweep** (runs on every `next` poll and every status change, to a fixpoint) parks such a job with the blocker named — `dep_block: <dep>:<reason>` in state.json (reason: `failed` / `skipped` / `missing` / `dep-blocked` for a dep that is itself dep-parked) — and `jarvis-jobs list` shows it as `parked [dep-blocked: <dep>:<reason>]`. A whole chain behind a failed head parks at every link; re-queueing the head returns the chain to `ready` automatically. Jobs parked for another reason (nightly, manual stop) are untouched — their dependents just wait for them like any unmet dep.
- Results (status, duration, model, PR URL, summary) go to the job's `state.json` and `jobs.jsonl`; the full output is `transcript.txt` in the job dir. The dashboard lists them under "Agent Jobs".
- The agent runs with `--output-format stream-json --verbose --include-partial-messages`, so `transcript.txt` is the agent's thought/tool/result events as JSON lines (token deltas included). The runner also XADDs each line to the job's Redis stream (`jarvis:job:<id>` on the compose `redis` service, `$JARVIS_REDIS` to override, `off` to disable) so the dashboard can show the worker's thoughts live (see `docs/dashboard.md`, Live view). Redis is never required: unreachable means the stream is skipped and the job runs normally.
- A claimed/running job whose owner process is gone (crash, reboot) is ready again on the next `jarvis-jobs next`. A live owner is never preempted.
- Text jobs (`voice`, chat, benchmarks) keep the fast path; their output is stored as `output.txt`. API-routed jobs are recorded `failed` ("API dispatch not implemented") until that exists.

## Putting work on the queue: the jobs MCP, not files

**Nathan's rule (2026-12-17): nobody schedules a job by putting something in
a folder.** Everything that adds, changes or removes work goes through the
**jobs MCP** — the dashboard's `POST /mcp`, `docs/jobs-mcp.md`. One Claude
session (or any MCP client) with a bearer token gets the queue as tools:

| | Tools |
| --- | --- |
| read | `queue`, `job_show`, `job_log`, `jobs_recent` |
| write | `job_add`, `job_requeue`, `job_skip`, `job_hold`, `job_release`, `job_stop`, `job_message`, `plan_upload`, `board_comment` |

```
job_add  {id, title, instructions, driver?, class?, priority?, depends_on?, acceptance?}
job_requeue {id, driver?, class?, priority?}      # back to ready
```

Two rules the server enforces and the docs must not paper over: only an
`owner` may put a job on a paid driver (`sonnet`, `opus`, `haiku`), and an
`agent` token may **change only the jobs it created**. A job with no recorded
`CreatedBy` belongs to nobody an agent may change — which is one more reason
not to schedule by hand (below). Every attempted operation, refused ones
included, lands in `<dataDir>/jobops-audit.jsonl` (Settings → Job changes).

**Do not write `~/.local/share/jarvis/jobs/<id>/job.json` or `state.json`.**
That directory is the store the worker ingests into and the runner reads from
(`job.json` = spec, `state.json` = status); it is not a scheduling interface.
A job dropped in by hand records no creator — so the role rules ("an agent
changes only the jobs it created") leave it unchangeable by every bot on the
box — leaves nothing in `jobops-audit.jsonl`, and skips the events, owner
lane and nightly gate the real ingress paths record. The same goes for
hand-editing a running job's `state.json` to unstick it: use `job_release`,
`job_requeue` or `jarvis-jobs wake`.

### What stays on the CLI, and why

`jarvis-jobs` is the **box-local CLI the runner itself uses**: `agent-run`
calls `next`, `run`, `finish`, `yield`, `wake`, `photo-ready`, and the
NoBrakes switches (`automode`, `fullauto`, `keepgoing`) are flags, not jobs.
It is also still the path for the fields `job_add` does not carry yet —
`-effort`, `-tags`, `-prompt` / `-followup` (photo jobs), `-kanban-task`,
`-owner`, `-source`, and rewriting a job's `instructions` after the fact.
So: photo jobs are queued by image-queue ingestion, or by hand with
`jarvis-jobs add -tags photo -prompt "…"` (docs/brain-swap.md). Filling those
gaps in `job_add` is the follow-up that would let the CLI retire to
runner-internal only.

The other ingress paths are the system's own, not a way for an agent to
schedule: Discord `!fix` / `!build` and SCHEDULE blocks, `sched-tick`, plan
delivery and the image queue all publish RabbitMQ messages the worker
ingests. (The one-off TASKS.md history migration ran through
`scripts/migrate_tasks_to_queue` / `cmd/jarvis-migrate`; both are retired —
deleted 2026-12-22, migration complete, TASKS.md is history.)

### Box-local reads and the runner's own commands

`jarvis-jobs list [status] | show <id> | skip <id> | requeue <id> | restart [--now]`. `restart` restarts the agent-run service via the agent-run-restart helper (deferred until the current round ends unless `--now`; starts the service when it is down) — see docs/agent-run.md. `list` takes an optional status (e.g. `jarvis-jobs list failed`) and ends with a `# N jobs: …` line giving per-status totals for the unfiltered set, so a `head`-truncated view still shows how much was cut off.

Set thinking depth when running a job, or on the ingress paths that still
carry it. `job_add` has no `effort` field, so a job queued through the MCP
runs at the runner's default for its kind (medium for a coding job, off for
voice/chat):

```
jarvis-jobs run J1 -driver local -effort high    # per-round, the usual way
jarvis-jobs add -id J1 -title "…" -effort medium # CLI only, for the fields above
enqueue --type=coding --effort=low --prompt="…"
enqueue --type=voice --effort=off --prompt="…"   # voice default is already off
```

## Image queue (photo generation)

The `image` queue sits between `fix` and `coding` in the worker's
priority order — **voice > fix > image > coding > background**
(job `chat-1793929405-6103`). Image jobs almost always take priority:
they wait only behind voice and fix.

Publish to it with any `image.*` routing key (e.g. `image.default`):

```
enqueue --type=image --id=img-1 --prompt="a red panda in snow"
```

The worker never runs image jobs as text jobs — it ingests every message
on the queue as an agent job for the photo pipeline (docs/art-model.md,
docs/brain-swap.md), so the generation runs as an agent round in the
brain-swap window. Messages missing fields get the photo defaults: the
prompt as title/instructions, class `fix`, priority `100` (unless the
message sets one), driver `igpu`, and the `photo` tag — the marker the
resourced window controller uses to open a brain-swap window for the
batch (docs/agent-run.md, "Photo window"). `kind: "agent"` image messages
keep their own fields, with the same defaults for anything left empty.

## Power cost (local jobs)

While a local agent job runs, `jarvis-jobs` samples GPU power draw
(`nvidia-smi power.draw`) every 10 s and integrates it into watt-hours
(`internal/power`). At the end of the round the total is converted to
kWh at the configured $/kWh rate and stored on the job (`kwh`,
`power_cost` in `state.json`) and in the `jobs.jsonl` history record.
Sampling is cumulative across attempts of the same job: the running
total persists in `power.json` in the job dir, and a round resumed
after a reboot picks it back up (at most one sampling interval is lost).

| Variable | Default | Meaning |
| --- | --- | --- |
| `JARVIS_POWER_RATE` | `0` | $/kWh; 0 tracks kWh at $0 |
| `JARVIS_POWER_SYSTEM_W` | `0` | flat non-GPU overhead in W (the machine has no system power sensor, so the total is GPU draw + this) |
| `JARVIS_POWER_SAMPLE_SECS` | `10` | sampling interval |
| `JARVIS_POWER_GPU_CMD` | `nvidia-smi` | override for tests |

Where the numbers show up: the Phase 6 dashboard (Cost Tracking cards
"Power Cost (local)" / "Energy (local)", a ⚡ cell per recent job, and a
Power column on the Agent Jobs table), the `jarvis-ha` sensors
`sensor.jarvis_power_cost_today` / `sensor.jarvis_energy_today`, and
the job log. Reference draw for this box: see
`docs/gpu-power-measurements.md` (idle ~58 W, loaded idle ~71 W,
generating ~412 W).
