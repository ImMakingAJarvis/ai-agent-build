---
id: jarvis-watchdog
name: Watchdog
summary: Host failsafe — restarts a dead brain, iGPU, broker, worker or chat bot, watches agent.log for round deaths, escalates to Discord. Covers 5 containers + agent-run; the other ~37 containers rely on Docker restart policies only (see Coverage).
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
  - to: chat
    why: "watches the chat bot container"
  - to: agent-run
    why: "watches the unit state and tails agent.log"
  - to: discord
    why: "escalations"
---

## Purpose

Shipped 2026-11-05 after the brain was dark for 5 hours. Every 60 s:
probe the brain, iGPU helper, engine/rabbitmq/worker/chat containers and the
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
| iGPU helper | HTTP `:11435/health` + container `jarvis-engine-igpu` + container-log device-lost scan | `docker restart` when down; **escalate** (no restart) when `/health` is 200 but the log shows `DeviceLostError`/"context is lost" in the last `$WD_IGPU_LOG_WINDOW` (default 10m) — the wedge is invisible to an HTTP probe |
| engine container | `jarvis-engine` state + docker-network attachment | compose start; zombie (up, no network) escalates only |
| rabbitmq | container `jarvis-rabbitmq` | `docker start` + verify; dets-corruption pointer on repeat |
| worker | container `jarvis-worker` | `docker start`, only after the broker is back |
| chat bot | container `jarvis-chat` | `docker start` when stopped (no broker dependency); a failed start or the hourly cap escalates with the `docker logs jarvis-chat` pointer. A **running-but-hung bot is NOT detected** — only the stopped state is. |
| agent-run | unit state — **only** `failed` | reset-failed + start; intentional stops left alone |
| agent.log | ECONNREFUSED / api_error round deaths | probes brain, restarts if down, notifies. **Dormant since the runner stopped tee'ing the round stream to stdout** (2026-12-15, plan-jobs-db-plan-part2-t14): agent.log now carries only the runner's `==>` status lines, so the signature never matches. The other watchdog checks are unaffected. Repointing logwatch at the per-job `transcript.txt` is a separate job. |

**Not covered**: every other compose container (~37 of 42 running as of
2026-12-14: dashboard, voice, switchboard, memory, plane-sync, sched-tick/
audit, review workers, token-ledger, livekit, redis, the
capability workers, grafana, prometheus, exporters, jellyfin, …) and the
other systemd units (plane-bridge, task-runner). What notices a silent
death there today:

- Docker's own restart policy — every running container is
  `always`/`unless-stopped`, so an exited container is restarted, but a
  crash loop is silent (backoff, no notify) and a running-but-hung
  service is invisible: only `jarvis-engine` and `jarvis-sim-racetrack`
  carry a HEALTHCHECK. The chat check sees only a **stopped**
  `jarvis-chat`; a running-but-hung bot (container up, Discord gateway
  dead) is not detected.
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
- Env overrides (see the script header): `WD_STATE`, `WD_LOG`, `WD_AGENT_LOG`,
  `WD_BRAIN_URL`, `WD_IGPU_URL`, `WD_*_UNIT`, `WD_*_CT`, `WD_REPO`,
  `WD_INTERVAL`, `WD_MAX_RESTARTS`, `WD_NOTIFY_CMD`, `WD_*_START/RESTART`
  commands, and `WD_IGPU_LOG_WINDOW` (how far back `docker logs` is read for
  the iGPU device-lost signature; default `10m`).

## Data

- `~/.local/state/jarvis/watchdog/` state + `watchdog.log`.

## Deploy

    scripts/install_watchdog.sh

The installer ends with `systemctl restart jarvis-watchdog`, so a re-run
after a code update applies the new script immediately — `start` behind an
"already running" guard was a no-op that left the old watchdog serving
(the #821 class of bug, fixed for github-bridge in PR #876). Restarting
mid-flight is safe: all watchdog state lives in files under
`~/.local/state/jarvis/watchdog/`. The manual `&& sudo systemctl restart`
this line used to carry was a workaround for the guard.

## Verify live

    jarvis-watchdog status        # the igpu line carries "(device-lost crashes in ${WD_IGPU_LOG_WINDOW}: N)"
    tail -n 20 ~/.local/state/jarvis/watchdog.log
    bash scripts/jarvis-watchdog-igpu_test.sh   # device-lost decision logic: stub /health + fake docker, 6 cases

The device-lost scan can be proven against the live helper without touching
the service: one isolated pass of the installed binary with a throwaway
`WD_STATE`/`WD_LOG`, `WD_NOTIFY_CMD=/bin/true`, and a `docker` on `PATH` that
forwards everything to the real daemon except `logs`, which prints the
2026-12-21 crash signature. The real iGPU `/health` answers 200 throughout —
the exact condition that hid the wedge — so the pass must log "iGPU helper
serving but N Vulkan device-lost crash(es)" and raise `ESCALATION [igpu]`.
Verified this way 2026-12-22 (installed binary, default 10m window).

A healthy stack is silent: `check_igpu` logs only when it sees a crash, so an
empty `watchdog.log` is not evidence the scan is not running. The service's
start is logged ("watchdog starting (interval 60s, ...)") and the scan runs
unconditionally from `run_checks` every pass.

## Failure modes

- The queue check (`check_queue_flow`) covers what no health probe sees: all
  services up, nothing moving. Limits: jobs ready with no round running
  `WD_QUEUE_STALL_S` (600), a needed swap that never opens `WD_SWAP_PENDING_S`
  (600), a swap that never finishes `WD_SWAP_BUSY_S` (1200, above the brain's
  900 s load limit). Past a limit it runs `jarvis-jobs fixnow`, once per cause
  per hour; at twice the limit with no round running it restarts agent-run
  (hourly cap). Off while full auto is off or agent-run is stopped.
- A swap window is a legitimate brain-down — the window opens a
  maintenance window first; without it the watchdog fights the window.
- The maintain deadline is an absolute failsafe: if it expires while a
  swap-window marker is still open (a manual `--maintain` shorter than
  the work, or `jarvis-swap in` failing past the deadline), the watchdog
  starts the brain on top of the still-loaded photo/call services — VRAM
  contention, those jobs likely fail; it self-heals at the next window
  close (`in` unloads them, then starts the brain). The automatic path
  cannot reach this: resourced closes windows at MAX_WINDOW (2h), before
  the default maintain (4h) expires. Audit trail: `grep maintenance
  ~/.local/state/jarvis/watchdog.log`.
- Maintain history is in the file log, not the journal: the unit has
  `StandardOutput=journal` but `log()` only appends to
  `~/.local/state/jarvis/watchdog.log`, so `journalctl -u
  jarvis-watchdog` never shows a maintenance line — zero journal hits is
  not zero usage. Expiry is also Discord-notified; the "expired" state
  in `maintain status` exists <60s (the next pass clears the file), so
  the stack snapshot and the dashboard can never show it.
- Who arms maintain: only `jarvis-swap` (`out` arms it — capability /
  photo default 4h, voice the call duration + 30m via resourced's
  `--maintain`, game 4h re-armed by the resourced stream keepalive; `in`
  clears it), the benchmark scripts, and nothing else. Workers and the
  window controller do not call `maintain` directly for photo windows.
- Before the docker-only change the watchdog resurrected a disabled host
  unit during a cutover (2026-11-08).
- An iGPU **wedge** is not a down: `/health` stays 200 while the Vulkan
  device is lost, so the HTTP probe sees nothing. The device-lost log scan
  (added 2026-12-21, job `fix-bench-nano-igpu-window-1`) is the only signal;
  it escalates rather than restarting, because the engine usually recovers on
  its own (docker's restart policy) and the wedge is a driver/hardware event
  the watchdog cannot clear.
- The wedge escalation and the "iGPU still down after $MAX_RESTARTS attempts"
  escalation share one dedupe key (`igpu`, one notify per hour), so a crash
  escalated earlier in the hour silences a later genuine down-escalation.
  Proposal `imp-20261222-f1311f` splits the keys; until then, check
  `~/.local/state/jarvis/watchdog/esc/igpu` when the helper is down and the
  log shows only `escalate(igpu) suppressed`.
