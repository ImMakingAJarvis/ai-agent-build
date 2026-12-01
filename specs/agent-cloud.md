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
docs: [docs/agent-lanes.md, docs/agent-run.md]
depends_on:
  - to: jarvis-jobs
    why: "jarvis-jobs next -lane cloud / run -lane cloud -auto — the job store is its queue"
  - to: anthropic-api
    why: "sonnet and opus rounds"
  - to: redis
    why: "its own NoBrakes marker nobrakes:running:cloud; the fullauto and keepgoing flags"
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
agent-run takes the local lane and this loop takes sonnet/opus jobs, one
round at a time, in full auto only.

## Interfaces

- Picks with `jarvis-jobs next -lane cloud`, runs with
  `jarvis-jobs run <id> -lane cloud -auto` (exit 3 = lane marker held or
  the job needs the brain while a local round runs; it stays ready).
- Tag `needs-brain` on a cloud job: it takes `~/.local/state/jarvis/brain-hold`.
  While other brain work runs (agent-run local rounds, loopd jobs,
  task-runner cards), the marker is a reservation, refreshed every retry
  and valid for 2 min. The local lane and the task-runner's GPU queue start
  nothing new, and the job runs once the running work drains.
- Signal files: `~/.config/jarvis/lanes/cloud/{stop,restart,pause}-signal`.
  The dashboard Stop and `jarvis-jobs stop` find them from the job's
  `lane` state field.

## Configuration

- `EnvironmentFile: ~/.config/jarvis/agent.env`: `AGENT_LANES=split`
  turns it on (and switches agent-run to `-lane local`).
- `AGENT_CLOUD_CHECKOUT` (default `~/ai-agent-build-cloud`, a detached
  worktree of `AGENT_CLOUD_REPO`, default `~/ai-agent-build`),
  `AGENT_CLOUD_POLL` (default 30 s).
- Idles while `~/.config/jarvis/no-cloud` exists or full auto is off.

## Data

- Log: `~/.local/state/jarvis/agent-cloud.log`.
- Rounds' transcripts are in the job store, as for agent-run.

## Deploy

    scripts/install_agent_run.sh      # installs agent-cloud + unit, not enabled
    # then, to turn lanes on (docs/agent-lanes.md):
    echo AGENT_LANES=split >> ~/.config/jarvis/agent.env
    sudo systemctl enable --now agent-cloud && agent-run-restart

## Verify live

    systemctl is-active agent-cloud
    tail -n 20 ~/.local/state/jarvis/agent-cloud.log
    jarvis-jobs next -lane cloud

## Failure modes

- Credit balance too low: the loop touches `no-cloud`, re-queues the job
  and notifies once; before the lanes, every queued sonnet job failed in
  turn (118 instant failures, 2026-11-30).
- A failed cloud round runs `jarvis-jobs autopause` like agent-run, which
  turns full auto off for both lanes (unless keep-going is on).
