# Service specs

One file per service, component or external system the box depends on:
`specs/<id>.md`. The spec is the contract a round reads **before** it
changes a service and updates **in the same PR** when it changes one.

Why this exists: most repeat fixes in the 2026-10-26 → 11-19 record were a
round not knowing what a service talks to, where it runs, or how to deploy
and check it — fixed on the host for code that runs in a container, merged
and never deployed, verified by a unit test and not on the running system.
The spec is where that knowledge lives, one place per service.

The dashboard's **System map** (`/map` on :8080, linked from the queue
site) is drawn from these files: every spec is a node, every `depends_on`
entry an edge. The files are embedded in the binary, so the map matches
the commit that was deployed.

## The rules

1. **Every compose service, every `systemd/*.service|*.timer` unit,
   every `cmd/<name>` package and every registered plugin is claimed by
   exactly one spec.** A spec that names something which no longer
   exists is an error too. `go test ./specs/` enforces both directions
   (for plugins, against the registry in `internal/plugins`) — so does
   `go test ./...`.
2. **New service → new spec in the same PR.** Copy `_template.md`.
3. **Changed service → updated spec in the same PR** when the change
   touches anything the spec states: ports, env vars, dependencies, data
   paths, how to deploy, how to verify, a new failure mode you hit.
4. **Read the spec before you touch the service.** It names the deploy
   command and the live check; use them.
5. **Facts only.** If you do not know something, leave it out — do not
   guess. A wrong spec is worse than a short one.
6. **No secrets.** Name env files and variables; never values.

## Front matter (machine-readable)

```yaml
---
id: dashboard                 # = file name; lowercase, digits, dashes
name: Dashboard (queue site)  # display name
summary: one line — what it is for (shown on the map)
group: face                   # map lane, see below
kind: container               # container | host-service | timer | cli | plugin | external
status: active                # active | optional | disabled | external
compose: [dashboard]          # compose services this spec covers
units: [jarvis-dashboard.service]   # systemd/ unit files it covers
binaries: [cmd/dashboard]     # cmd/<pkg> packages, or script paths
plugins: [echo]               # only for kind plugin: the one registered
                              # plugin id (internal/plugins) this spec
                              # describes — see "The plugin kind" below
ports: ["8080 (LAN)"]         # free text, one per port
health: http://dashboard:8080/   # probed FROM the dashboard container;
                              # http:// (2xx/3xx = up) or tcp://host:port;
                              # leave it out when there is no probe
docs: [docs/dashboard.md]     # repo-relative, must exist
restart_on: [config/x.yaml]   # optional: extra paths (file, dir/ or glob) whose
                              # change makes jarvis-deploy-apply restart it
deploy_on: [scripts/service.py] # optional: paths whose change runs the install
                              # script to refresh a pinned deploy point (no restart)
restart: manual               # optional: manual = a merge only posts a Discord
                              # note, never = silently skipped
assumes: [brain.model]        # optional: shared facts (keys of config/facts.yaml)
                              # this service repeats or relies on
depends_on:                   # what THIS service calls / reads / needs
  - to: redis
    why: "live job streams"
---
```

`restart_on`, `deploy_on` and `restart` are deploy hints for
`jarvis-deploy-apply` (BOX-16), which maps a merge to rebuilds and restarts
from `cmd/`, the Go import graph, the compose file and `systemd/`. Set
`restart_on` when the service reads files outside its own dirs (a config
file, a script, a data file mounted in) so a change to them restarts it.
Set `deploy_on` for a pinned deploy point: a matching change runs the
spec's `scripts/install_*.sh` to copy the new code, without restarting or
starting the service. `engine` and `engine-voice` are never auto-restarted
whatever the spec says.

`assumes` names the shared facts (`config/facts.yaml`, see
`specs/facts.md`) the service repeats or relies on — the brain model, slot
counts, planner and executor identities. Keys are fact names, never values;
`go test ./specs/` fails on a key facts.yaml does not define. The map draws
each fact as a node in its own lane with an edge from every spec that
assumes it; clicking a fact lists its value and those specs.

Write each `depends_on` entry in the block form above with `why` in
double quotes — a comma or colon inside an unquoted one-line
`{to: x, why: a, b}` breaks the YAML (the parser rejects unknown fields,
so the test catches it).

Groups (map lanes, left → right): `external`, `face`, `agent`, `board`,
`plugins`, `plumbing`, `resources`, `capability`, `brain`, `media`,
`house`, `memory`, `monitoring`.

`health` is written as the dashboard container sees the network: compose
service names (`http://memory:8101/health`), the iGPU by container name,
host services through `host.docker.internal`. **Never `localhost` or
`127.0.0.1`** — `/api/map/health` dials the target from inside the
dashboard container, so a loopback target probes the dashboard and
reports "connection refused" for a service that is perfectly up
(livekit-proxy, fixed 2026-12-22). `go test ./specs/` rejects it.

`status: optional` means "not running is normal": a compose profile or a
window service (moshi/voicechat/engine-voice behind the `voice` profile,
art and bench inside a photo swap window). The map keeps such a node's
dot neutral when its probe fails and does not count it in the red "down"
total; anything else that fails its probe is red. So when a service is
only up part of the time, the honest spec says `optional` and the Verify
section says when it runs.

## The plugin kind

A plugin is code that runs inside `plugind` (see `specs/plugind.md`) —
one package under `internal/plugins/<name>/` with a `Manifest`. Its spec
is `specs/plugin-<id>.md`, where `<id>` is the plugin's registered id:

- `kind: plugin`, `group: plugins`;
- `plugins: [<id>]` — exactly one entry, and it must be a registered id
  (`internal/plugins` registry). `go test ./specs/` cross-checks both
  directions: every registered plugin has a spec, and every `plugins:`
  entry is registered;
- `depends_on` always includes `plugind`, plus whatever the plugin talks
  to;
- `health: http://plugind:9120/plugins/<id>/health` — answers 200 when
  running or disabled, 503 when tripped.

Adding a plugin = a new package under `internal/plugins/`, its entry in
the registry, and `specs/plugin-<id>.md` — all in the same PR.

## Body (required sections, in this order, none empty)

- `## Purpose` — what it does and why it exists, in a few lines.
- `## Interfaces` — ports, HTTP endpoints, queues consumed/published,
  CLI commands, Discord commands. What other things call.
- `## Configuration` — env vars and files it reads (names, not values),
  and where they come from (compose, `agent.env`, unit file).
- `## Data` — what it stores and where; what is safe to delete.
- `## Deploy` — the exact commands that put a change live, and how to
  confirm the running thing is the new one.
- `## Verify live` — the exact checks that prove it works on the running
  system, run from where the code runs (inside the container for a
  container).
- `## Failure modes` — what has broken before and how it showed up, with
  dates or PR numbers when known.
