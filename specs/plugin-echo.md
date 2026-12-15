---
id: plugin-echo
name: Echo plugin
summary: The probe plugin — a ping comes back as a pong, proving the host binds, delivers, resolves settings and publishes.
group: plugins
kind: plugin
status: optional
plugins: [echo]
health: http://plugind:9120/plugins/echo/health
docs: [docs/plugins.md]
depends_on:
  - to: plugind
    why: "the host that runs it (queue plugin.echo, the switch, the delivery)"
  - to: rabbitmq
    why: "plugin.echo bound to events on plugin.echo.ping; the pong publishes onto events"
---

## Purpose

Echo (plg-6, `docs/work-board/plugins-plan.md`) is the probe plugin of
the plugin system, the way `cap-echo` probes the capability workers: a
ping that comes back as a pong proves the whole host path — the queue
binding, the on/off switch, the settings resolution and the confirmed
publisher — works end to end, with no state and nothing to break. It is
the reference implementation every later plugin is written against.

## Interfaces

- Listens on `plugin.echo.ping` (host binds the durable `plugin.echo`
  queue to the `events` exchange on that pattern).
- Publishes `plugin.echo.pong` onto `events`: a `queue.Event` whose
  `Data` carries `ping_id` (the ping's `id` field) and `prefix` (the
  resolved setting). Fire-and-forget — a failed publish is logged, not
  returned.
- Health: `GET http://plugind:9120/plugins/echo/health` — 200 running
  or disabled, 503 while its breaker is open.

## Configuration

- One setting, declared in the manifest: `prefix` (string, default
  `pong`) — the value echoed back in the pong's `prefix` field. The
  dashboard renders it under the Plugins section of `/settings`
  (`PUT /api/settings/plugins/echo`); the host reloads settings between
  deliveries, so a change needs no restart.
- The on/off switch is not a setting field: `DefaultEnabled` true, so
  echo runs as soon as plugind is up, until Nathan switches it off
  (`PLUGIND_DISABLE` also forces it off).

## Data

- None. The plugin holds no state and writes nothing; the pong is the
  whole effect.

## Deploy

- No deploy of its own: echo ships inside the `plugind` image, registered
  in `internal/plugins/registry.go` (`echo.New()`), and starts with the
  host — `docker compose build plugind && docker compose up -d plugind`.
  Cutover: none — nothing is replaced; this is the first plugin.

## Verify live

```sh
(timeout 15 jarvis-mq tail events 'plugin.echo.pong' -n 1 &) ; sleep 1
jarvis-mq event plugin.echo.ping --data id=probe
# the tail prints one plugin.echo.pong with ping_id=probe, prefix=pong
```

Then the switch and the setting: set `prefix` on `/settings`, ping again,
and the pong carries the new prefix; switch echo off and no pong arrives
within 10 s (`/plugins` shows the plugin disabled).

## Failure modes

- A ping body that is not a `queue.Event` is returned as an error: the
  host retries it within the attempt budget (`queue.MaxAttempts`, 3) and
  dead-letters it — a malformed probe is worth seeing, not swallowing.
- A publish failure is logged, not returned (the pong is the whole
  effect, and events are fire-and-forget); a pong that never arrives is
  looked for in the plugind log, not the dead queue.
- As with every plugin, a panic in Handle is recovered per delivery by
  the host; an echo that keeps failing trips its breaker and its health
  route answers 503.