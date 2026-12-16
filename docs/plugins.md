# Plugins

Plugins are the stack's optional reactions: "when X happens, do Y".
Every plugin runs inside **plugind** (`specs/plugind.md`, compose service
`plugind`, container `jarvis-plugind`) — one shared host process, one
durable queue per plugin, one on/off switch and one settings block per
plugin on the dashboard. The design lives in
[docs/work-board/plugins-plan.md](work-board/plugins-plan.md); this page
is the overview and the how-to-add-one.

## What a plugin is — and what is not

Three kinds of code touch the event bus. Only one of them is a plugin:

- **Adapters** turn the outside world into events: plane-bridge (Plane
  webhooks), github-bridge, jarvis-chat (Discord), voice. They hold
  ports, HMAC secrets and catch-up logic. They stay services.
- **Core** owns the one queue and the slots: loopd, the switchboard,
  resourced, sched-tick, task-runner. Switching any of these off breaks
  the system, so they get no switch.
- **Plugins** are optional reactions: the weekly audit, the review
  settle, the message board, the echo probe. Nathan can switch one off
  and the system still works.

A plugin is a Go package under `internal/plugins/<name>/` that
implements `plugin.Plugin` (`internal/plugin/plugin.go`). Its
`Manifest` is the single declaration everything else reads: the host
binds the plugin's queue from `Listens`, the dashboard renders the
switch and the `Settings` fields, and the spec test checks that
`specs/plugin-<id>.md` exists.

Registered plugins today (`internal/plugins/registry.go` — one explicit
list, no `init()` magic):

| Plugin | Spec | Listens | Default |
|---|---|---|---|
| `echo` | [specs/plugin-echo.md](../specs/plugin-echo.md) | `plugin.echo.ping` | on |
| `weekly-audit` | [specs/plugin-weekly-audit.md](../specs/plugin-weekly-audit.md) | `sched.weekly.tick` | on |
| `review-settle` | [specs/plugin-review-settle.md](../specs/plugin-review-settle.md) | `github.pull_request` | on |
| `message-board` | [specs/plugin-message-board.md](../specs/plugin-message-board.md) | `board.#`, `agent.*.done\|failed`, `github.pull_request`, `plane.*.update` | off |

## The `plugin.Env` contract

`Handle` gets everything a plugin may do through `plugin.Env` — nothing
here runs a model:

```go
type Env interface {
    Values() Values                                   // settings, defaults merged
    Publish(ctx context.Context, e queue.Event) error // onto events
    Enqueue(sp agentjob.Spec) (added bool, err error) // the one queue (Store.Ingest)
    Job(id string) (agentjob.Job, error)
    Wake(id, ref string) error                        // the way the switchboard wakes
    BoardComment(ref, text string) error              // Plane, through the board outbox
    Notify(ctx context.Context, text string) error    // Discord DM to the owner
    Redis() *redis.Client
    Log() *slog.Logger
}
```

Rules that come with it:

- **Idempotency is on you.** Delivery is at-least-once (below): key every
  effect on something stable — a job id (`Enqueue` reports `added`), a PR
  number, a post id.
- **Return an error only while nothing has happened.** The host retries
  errors; once your effect landed, a failure belongs in `env.Log()`, not
  in the return — a retry would duplicate it.
- **The bus is not the source of truth.** Events can be lost (github
  events are non-persistent today). A plugin that must not miss work
  also reconciles from the source of truth on a `sched.*.tick`.

(loopd's HTTP plugin API is a different contract — see
[docs/plugin-contract.md](plugin-contract.md).)

## Delivery rules (the host side)

- **Queue.** Each plugin gets a durable `plugin.<id>` queue with the
  standard dead-letter arguments (`jarvis.dlx` → `dead`, shown on the
  dashboard's Dead Letters section), bound to `events` once per
  `Listens` pattern. Bindings are reconciled at start from
  `<dataDir>/plugins/<id>.bindings.json`.
- **At least once.** The host acks after `Handle` returns nil. An error
  retries via the `x-attempts` counter (`queue.MaxAttempts`, 3), then
  dead-letters.
- **Disabled means consumed and dropped.** While the switch is off the
  host acks every delivery and counts it skipped; turning a plugin on
  never replays a backlog.
- **Timeout.** Each delivery gets the manifest's `Timeout` (default 30 s,
  cap 5 m); when it runs out the context is cancelled and the delivery
  counts as a failure.
- **Panic** is recovered per delivery and counts as a failure.
- **Breaker.** 5 failures within 10 minutes trips the plugin: it behaves
  as disabled, the host publishes `plugin.<id>.tripped`, sends one
  Discord DM, and `/plugins/<id>/health` answers 503. Toggling the
  switch or restarting the host resets it.
- **Metrics.** `jarvis_plugin_deliveries_total{plugin,result}`
  (ok | failed | skipped) and `jarvis_plugin_tripped{plugin}` on
  plugind's `/metrics` — not published to the LAN.

## How to add a plugin

One PR, five things (the plan's plg cards do exactly this):

1. **The package.** `internal/plugins/<name>/<name>.go` implementing
   `plugin.Plugin`: a `Manifest` (kebab-case `ID` matching the package,
   `Name`, `Summary`, at least one `Listens` routing-key pattern using
   `*`/`#`, `Settings` fields of the six types — bool, int, string,
   strings, enum, model — `DefaultEnabled`, `Concurrency` ≤ 8,
   `Timeout` ≤ 5 m) and a `Handle`. `plugin.ValidateManifest` checks the
   declaration; run it in the test.
2. **The registry line.** One entry in `internal/plugins/registry.go`
   (`All()`), import included. No `init()` anywhere.
3. **The spec.** `specs/plugin-<id>.md`, `kind: plugin`,
   `group: plugins`, `plugins: [<id>]`, `depends_on` including `plugind`
   plus whatever the plugin talks to,
   `health: http://plugind:9120/plugins/<id>/health`. `go test ./specs/`
   cross-checks both directions: every registered plugin has exactly one
   spec, and every `plugins:` entry is registered.
4. **The test.** A fake `Env` (the plugin tests inject fakes for `Store`
   and `ScanJobs` too) covering: the manifest validates, the happy path,
   the idempotent duplicate, and the error paths that must be returned
   vs logged. Plugins must never import the specs package (the spec test
   parses that rule).
5. **The switch and settings** come for free from the manifest — the
   dashboard renders them under `/settings`; nothing to wire.

Then deploy the host: `docker compose build plugind && docker compose up
-d plugind` (`specs/plugind.md` has the live checks — the port is
compose-network only, so probe from a container on `ai-agent-build_default`).

## Operations

```sh
# what the host runs, and each plugin's live state
sudo docker run --rm --network ai-agent-build_default curlimages/curl:latest \
    -s http://plugind:9120/plugins | python3 -m json.tool
# one plugin's health (200 running/disabled, 503 tripped)
sudo docker run --rm --network ai-agent-build_default curlimages/curl:latest \
    -s -o /dev/null -w '%{http_code}\n' http://plugind:9120/plugins/echo/health
# a plugin's deliveries that exhausted the attempt budget
# (dashboard → Dead Letters, or):
sudo docker exec jarvis-rabbitmq rabbitmqctl list_queues name messages | grep -E 'dead|plugin\.'
```

Switches and settings live on the dashboard's `/settings`
(Plugins section) — `PUT /api/settings/plugins/<id>`; the host reloads
settings between deliveries, so a change needs no restart.