---
id: agent-cloud
name: Cloud lane (agent-cloud)
summary: Runs sonnet/opus jobs from the job store next to agent-run, in its own checkout, when lanes are split.
group: agent
kind: host-service
status: active
units: [agent-cloud.service]
binaries: [scripts/agent-cloud]
ports: ["— (no listener)"]
docs: [docs/agent-cloud.md, docs/agent-lanes.md, docs/agent-run.md]
depends_on:
  - to: jarvis-jobs
    why: "jarvis-jobs next -lane cloud / run -lane cloud -auto — the job store is its queue"
  - to: anthropic-api
    why: "sonnet and opus rounds"
  - to: redis
    why: "per-worker NoBrakes markers nobrakes:running:cloud:<n>; the fullauto and keepgoing flags"
  - to: github
    why: "fetches origin/main into its checkout; rounds push branches and open PRs"
  - to: discord
    why: "credit-balance and failure notices (jarvis-discord)"
---

## Purpose

The second dispatch lane. agent-run used to be the only consumer of the
job store and ran one round at a time on any driver, so a sonnet round
and a local round never overlapped (9.3 h of sonnet rounds in the week to
2026-11-30, the brain idle the whole time). With `AGENT_LANES=split`,
agent-run takes the local lane and this loop takes sonnet/opus jobs in
full auto only. The cloud lane runs up to `cloud_workers` parallel loops
(default 1, range 1..6; `jarvis-jobs workers [N]`), each with its own
worktree, NoBrakes marker and signal directory.

## Interfaces

- Picks with `jarvis-jobs next -wait -lane cloud` — doorbell dispatch
  (card agent-run-doorbells): the store is drained first, then the
  worker parks on the cloud lane's doorbells (`dispatch.cloud.any` and
  `dispatch.cloud.<node>`; the jobsd relay rings one when a cloud job
  becomes ready), so a wake no longer waits for the next poll. The 30 s
  fallback poll runs inside `next`; with the broker down it keeps
  polling. An installed binary that predates the flag (PR #680) exits 2
  on it; the `next_job` helper retries the plain drain, so dispatch
  degrades to polling instead of idling past a full queue. A wake with
  nothing left (another worker took it) falls
  through to the idle path. Resolves the driver with
  `jarvis-jobs driver <id>` (the same resolver agent-run uses,
  `internal/agentjob/driver.go`), runs with
  `jarvis-jobs run <id> -driver-spec <d> -driver-reason <r> -lane cloud -worker <n> -auto` (exit 3 = the
  worker's lane marker held or the job needs the brain while a local
  round runs; it stays ready). A job is excluded two ways: the claim is
  atomic under the store's per-job `lock`, and the round holds a durable
  flock on `<job>/round.lock` for its whole life (`agentjob.Store.ClaimHeld`).
  Two workers never run the same job — even if something puts a live job back
  to `ready`, the second claim is refused with "in flight in another round".
  The kernel drops the flock when the round's process dies, so a killed round
  needs no recovery sweep.
- `jarvis-jobs workers [N]` reads/sets the `cloud_workers` setting
  (default 1, range 1..6); agent-cloud's supervisor re-reads it every
  loop. Raising N starts new workers on the next tick; lowering N stops
  nothing immediately — a worker above the new N exits after its current
  round.
- Worker state in the job store: `lane=cloud`, `worker=<n>` (1-based).
  The dashboard Stop button finds the worker's signal directory from
  these fields.
- Tag `needs-brain` on a cloud job: it takes `~/.local/state/jarvis/brain-hold`.
  While other brain work runs (agent-run local rounds, loopd jobs,
  task-runner cards), the marker is a reservation, refreshed every retry
  and valid for 2 min. The local lane and the task-runner's GPU queue start
  nothing new, and the job runs once the running work drains.
- Signal files: `~/.config/jarvis/lanes/cloud-<n>/{stop,restart,pause}-signal`
  (one directory per worker). Credit-low is per lane, not per worker: the
  first worker that sees it touches the shared `~/.config/jarvis/no-cloud`,
  which parks all workers.

## Configuration

- `EnvironmentFile: ~/.config/jarvis/agent.env`: `AGENT_LANES=split`
  turns it on (and switches agent-run to `-lane local`).
- `cloud_workers` setting: `<store>/settings/cloud_workers` (default 1,
  1..6; set with `jarvis-jobs workers [N]`). One worker per index.
- `AGENT_CLOUD_CHECKOUT_BASE` (default `~/ai-agent-build-cloud`):
  worker <n> prepares its own detached worktree at `<base>-<n>` from
  `AGENT_CLOUD_REPO` (default `~/ai-agent-build`); leftovers are stashed,
  never deleted. `AGENT_CLOUD_POLL` (default 10 s).
- Idles while `~/.config/jarvis/no-cloud` exists or full auto is explicitly
  off; an unreadable full-auto flag is treated as on, as in agent-run.
- Enabled at boot (`systemctl enable agent-cloud`): with
  `AGENT_LANES=split` a disabled unit means the cloud lane never starts
  after a reboot and every paid job waits for agent-run. Checked live
  2026-12-14 (imp-20261214-adb1d2): it was disabled; it is enabled now.
- A job whose resolved driver is not `haiku|sonnet|opus|fable` is
  requeued and left alone — this lane never forces a driver. Before
  imp-20261214-adb1d2 it read the spec off `jarvis-jobs show` and forced
  anything unrecognised to `sonnet`, which is how 22 local-spec jobs ran
  on a paid model with no record.

## Data

- Log: `~/.local/state/jarvis/agent-cloud.log` — the runner's `==>` status
  lines and stderr only; the round's raw output stream is not tee'd there.
- Rounds' transcripts are in the job store, as for agent-run.
- Rounds' job notes (`job-notes.md`, or the capped result text when the
  round wrote none) are stored under the job the same way as agent-run
  (pgq-28; `internal/runner.SaveRoundNotes`).

## Deploy

    scripts/install_agent_run.sh      # installs agent-cloud + unit, not enabled
    # then, to turn lanes on (docs/agent-lanes.md):
    echo AGENT_LANES=split >> ~/.config/jarvis/agent.env
    sudo systemctl enable --now agent-cloud && agent-run-restart

The installer copies the script atomically: temp file in `/usr/local/bin`,
chmod 755, then rename (card agent-run-doorbells) — the final name never
exists with the wrong mode. A running agent-cloud keeps the old script
until it restarts.

**Restart discipline.** Restart agent-cloud only when no cloud-lane job
is running: check `jarvis-jobs list running` for a `lane=cloud` round
first. Restarting mid-round orphans the worker's `claude` child and the
new worker can re-claim the same job (pq-5 live check, problem 3).

## Verify live

    systemctl is-active agent-cloud
    tail -n 20 ~/.local/state/jarvis/agent-cloud.log
    jarvis-jobs next -lane cloud
    jarvis-jobs workers            # prints the current N

## Failure modes

- Credit balance too low, or the owner's monthly spend cap reached ("You
  have reached your specified API usage limits"): the worker that sees it touches `no-cloud`
  (lane-wide, not per worker), re-queues the job and notifies once;
  before the lanes, every queued sonnet job failed in turn (118 instant
  failures, 2026-11-30).
- A failed cloud round leaves full auto on for both lanes: keep-going uses
  `jarvis-jobs failnote` without flag writes; otherwise `jarvis-jobs
  autopause` pauses only `auto_mode` and leaves `full_auto` unchanged. The
  worker continues with the next ready job and never asks a Discord question.
- Lowering `cloud_workers` below a running worker: nothing is killed —
  the worker notices at its next loop top and exits after its round.
- **Same job run by several workers (2026-12-13).** With `cloud_workers=3`,
  `fix-deploy-74643f6-4711440-1` was picked four times and four opus rounds
  ran it; three overlapped for ~16 minutes, sharing one per-job worktree, one
  `state.json` and one transcript, so the first two rounds' outcomes were
  clobbered (~50 min of opus billed on one job). Cause: the only exclusion was
  the job's status field, and something returned the job to `ready` while its
  round was live; `Store.Claim` then saw `ready` and handed it to another
  worker. The NoBrakes marker never helped — it is per worker
  (`nobrakes:running:cloud:<n>`) by design. Fixed by the durable round lock
  above (`internal/agentjob/roundlock.go`, taken in `Runner.Run`). The
  fourth round (worker 1 again at 16:17) was the finish reading the reset
  `ready` as a `!restart` and leaving the job queued; the finish now
  settles an unexplained mid-round reset instead. `cloud_workers` now
  defaults (and falls back on an unreadable setting) to 1 — more paid
  workers is an explicit owner choice.
