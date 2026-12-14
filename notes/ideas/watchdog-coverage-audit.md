# watchdog-coverage-audit — 6 targets watched, 30 containers and every host resource unwatched

## What the watchdog actually does (scripts/jarvis-watchdog, 60 s pass)

| target | probe | auto-fix |
|---|---|---|
| brain | `GET 127.0.0.1:11434/health` | docker start/restart; 10 min grace while container running-not-serving; 503 (loading) tolerated |
| iGPU helper | `GET 127.0.0.1:11435/health` | docker restart |
| engine container | `docker inspect` state | missing→`compose start`; exited→`compose start` (escalates if *another* process holds 11434); running-with-no-network zombie→escalate only |
| rabbitmq container | state | docker start, wait ≤60 s, re-check |
| worker container | state | docker start (broker first) |
| agent-run unit | `systemctl is-active` | reset-failed+start **only** on `failed`; intentional stops left alone |
| agent.log tail | grep for ECONNREFUSED / "Connection refused" / `terminal_reason: api_error` in result lines | brain probe + restart |

All auto-fixes are rate-limited (3 restarts/component/hour) then escalate to Discord, deduped 1 h per key. Maintenance windows (TTL file) correctly suppress brain restarts and self-expire — that backstop works.

## What the spec "health probes" actually are

23 of 56 specs name a `health:` target. The **only** consumer is the dashboard map: `/api/map/health` probes them in parallel (2 s timeout) — but **pull-only**: it runs when someone opens the map (10 s result TTL). Nobody probes in the background, and nothing alerts. Prometheus scrapes node-exporter (disk, RAM) + nvidia-exporter + most services, but has **zero alert rules** and no Alertmanager. So the entire 23-probe surface is "visible if a human is looking", and disk/VRAM/RAM are "visible in Grafana if a human is looking". The only automated alert channel in the whole stack is `jarvis-discord notify` from the watchdog (and from jobs themselves).

## Failure classes undetected for an hour+

1. **Death or crash-loop of any of the other ~30 containers.** The watchdog only inspects engine/rabbitmq/worker state; for everything else `docker_state` is never consulted. A crash-loop is worse than a stop: with `restart: unless-stopped` the container is `Running=true` most of the time, so even a state check would mostly see "running". Concrete stalls: **switchboard** down → parked jobs are never woken (the timeout logic lives in switchboard itself; waits sit forever, not until deadline); **resourced** (systemd, the EVB-27 window controller) down → photo windows never open, `photo`-tagged jobs sit in ready with the round politely telling Nathan the controller will "open it on its next tick" — it never will; sched-tick/token-ledger/memory/chat down → silent degradation. Today: visible only in the next round's snapshot or on an open map tab.
2. **A hung agent-run round.** No round-level deadline exists; a round wedged on a tool call or API hang stays `running` indefinitely, queue stalled, brain context held. Only a human `!restart` cuts it. The snapshot's `running 1` is never acted on.
3. **A wedged brain.** The probe is `/health`, which llama.cpp serves while slots are stuck, a generation hangs, or the context is exhausted. Round deaths then carry timeout-style results, which do **not** match the log-watcher's ECONNREFUSED/api_error grep — so both probes miss it. (The 2026-11-04 incident was the *refused* variant; the *hung* variant is still open.)
4. **Disk full** (host `/`, docker image/volume growth, journal, photos, memory.db). Probed nowhere. It would surface as restart-loops burning the 3/hour cap, and the escalations name the victim component, not the cause. Prometheus has the metrics; no rules turn them into an alert.
5. **The watchdog itself.** Nothing checks `jarvis-watchdog` — no meta-watchdog, no spec health target for it. Two silent death modes: (a) repeated script exit → systemd start-limit → unit `failed`, stays failed (exactly the state the watchdog auto-heals for agent-run, for everyone else); (b) the loop has **no timeouts on docker/systemctl calls** (curl is `-m 8`; `docker inspect` is not) — a wedged docker daemon parks the loop forever with the process still "active". Also, the escalation channel is Discord-only; a failed `jarvis-discord notify` is logged to a file nobody tails.

Not gaps: maintenance-window expiry (TTL backstop works); kafka/kshadow (migration is plan/shadow, nothing live depends on it yet — revisit at cutover); engine-voice (ephemeral, started per window — correct to skip).

## Options / next steps

1. **Watch resourced + switchboard in the watchdog** (each ~15 lines, same pattern as `check_agent_run`/`check_worker`): resourced = `systemctl is-active` + probe `172.17.0.1:9104/healthz`, auto-heal `failed` only; switchboard = `docker_state` + `docker start`. These two are the only unwatched components that can silently stall the *job pipeline* (windows, wakes).
2. **Stuck-round probe**: if the job store shows a `running` job older than ~2 h (or transcript not growing), escalate; the fix path already exists — write `~/.config/jarvis/restart-signal` (the same file games and `!restart` use) to cut the round and re-queue.
3. **Disk probe**: `df` on `/` and the docker/photos volumes (+ state-dir writable); escalate below ~10 % free. Escalate-only — never auto-fix.
4. **Meta-watchdog**: a 5-minute systemd timer that checks `systemctl is-active jarvis-watchdog` **and** the age of a heartbeat line the script logs every 15 passes (a mere is-active check misses the hung-loop mode), escalating via `jarvis-discord notify`. Requires adding the heartbeat line.
5. **Larger, optional**: make the dashboard's map probes background (goroutine, 30–60 s) and alert on up→down transitions — that would buy all 23 spec probes plus the unprobed 33 specs' worth of visibility with one alert path, instead of growing the bash list. Defer until the bash list proves too short.

## Recommendation

Do 1–4 in one PR to `scripts/jarvis-watchdog`: they fit the script's existing shape (one check function + one escalate key each), keep the single Discord alert path, and close the four stalls that matter — photo windows, parked-job wakes, hung rounds, disk full — plus the watchdog's own blind spot via the timer. Defer 5. Add a `health:` target to `specs/jarvis-watchdog.md` (the timer is what it would point at) in the same PR.
