---
id: jarvis-watchdog
name: Watchdog
summary: Host failsafe — restarts a dead brain, iGPU, broker or worker, watches agent.log for round deaths, escalates to Discord. Covers 4 containers + agent-run; the other ~38 containers rely on Docker restart policies only (see Coverage).
group: agent
kind: host-service
status: active
units: [jarvis-watchdog.service]
binaries: [scripts/jarvis-watchdog, scripts/install_watchdog.sh]
ports: ["— (no listener)"]
docs: [docs/worker-moe-incident-2026-11-04.md]
depends_on:
  - to: engine
    why: "probes :11434 and restarts the container"
  - to: engine-igpu
    why: "probes :11435 and restarts the container"
  - to: rabbitmq
    why: "watches the broker container"
  - to: worker
    why: "watches the worker container"
  - to: agent-run
    why: "watches the unit state and tails agent.log"
  - to: discord
    why: "escalations"
---

## Purpose

Shipped 2026-11-05 after the brain was dark for 5 hours. Every 60 s:
probe the brain, iGPU helper, engine/rabbitmq/worker containers and the
agent-run unit; restart what is dead, at most 3 restarts per component per
hour, then escalate to Discord and cool down. Tails agent.log for round
deaths carrying the ECONNREFUSED signature. Escalates deployment
conflicts instead of auto-healing them.

## Interfaces

- `jarvis-watchdog --once | status | maintain <dur> | maintain off`
- Maintenance window: a TTL during which brain restarts are skipped; it
  re-arms the brain when it expires.

## Coverage

What the watchdog protects (checked every pass, auto-healed under the
hourly restart cap, then escalated):

| Target | Probe | Action |
|---|---|---|
| brain | HTTP `:11434/health` + container `jarvis-engine` | start/restart (10 min grace when running-but-not-serving) |
| iGPU helper | HTTP `:11435/health` + container `jarvis-engine-igpu` | `docker restart` |
| engine container | `jarvis-engine` state + docker-network attachment | compose start; zombie (up, no network) escalates only |
| rabbitmq | container `jarvis-rabbitmq` | `docker start` + verify; dets-corruption pointer on repeat |
| worker | container `jarvis-worker` | `docker start`, only after the broker is back |
| agent-run | unit state — **only** `failed` | reset-failed + start; intentional stops left alone |
| agent.log | ECONNREFUSED / api_error round deaths | probes brain, restarts if down, notifies. **Dormant since the runner stopped tee'ing the round stream to stdout** (2026-12-15, plan-jobs-db-plan-part2-t14): agent.log now carries only the runner's `==>` status lines, so the signature never matches. The other watchdog checks are unaffected. Repointing logwatch at the per-job `transcript.txt` is a separate job. |

**Not covered**: every other compose container (~38 of 42 running as of
2026-12-14: dashboard, voice, switchboard, memory, plane-sync, sched-tick/
audit, review workers, chat, token-ledger, livekit, redis, kafka, the
capability workers, grafana, prometheus, exporters, jellyfin, …) and the
other systemd units (plane-bridge, task-runner). What notices a silent
death there today:

- Docker's own restart policy — every running container is
  `always`/`unless-stopped`, so an exited container is restarted, but a
  crash loop is silent (backoff, no notify) and a running-but-hung
  service is invisible: only `jarvis-engine` and `jarvis-sim-racetrack`
  carry a HEALTHCHECK.
- Prometheus scrapes node/GPU/broker/engine metrics but has **no rule
  files and no alerting** (and no cadvisor), so container state never
  becomes an alert.
- `jarvis-stack-status` and the dashboard `/map` are human-read
  information, not alarms — nothing pages on them.

A bounded extension (generic container sweep + Discord escalation) is
proposed in the improve backlog (`watchdog-container-coverage`); until
then this table is the coverage boundary.

## Configuration

- Unit `systemd/jarvis-watchdog.service`, runs as `agent`.

## Data

- `~/.local/state/jarvis/watchdog/` state + `watchdog.log`.

## Deploy

    scripts/install_watchdog.sh && sudo systemctl restart jarvis-watchdog

## Verify live

    jarvis-watchdog status
    tail -n 20 ~/.local/state/jarvis/watchdog.log

## Failure modes

- A swap window is a legitimate brain-down — the window opens a
  maintenance window first; without it the watchdog fights the window.
- Before the docker-only change the watchdog resurrected a disabled host
  unit during a cutover (2026-11-08).
