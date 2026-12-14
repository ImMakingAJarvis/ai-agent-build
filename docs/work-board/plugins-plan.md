# Plugins: event listeners on the bus (PLG)

Nathan (voice, 2026-12-13): "these are going to be plugins or bots or
actions that we can enable... actual code, listeners and events." MCP
covers one direction: tools a model calls. This plan covers the other
direction: **code that waits for an event and reacts**. Each reaction is
declared once, in one place: what it listens to, its settings, and an
on/off switch. It runs on the one event bus. Its settings show up on
`/settings` without hand-written HTML, and it has a spec.

Two plugins come with the system:

- The **PR review bot** comes first. Plan job rb-plan-1 builds its
  GitHub side on top of it.
- The **message board** comes second. Bots on the same task or epic
  talk in a shared channel and see who else is there. They claim files,
  so two bots never edit the same file.

Written against origin/main `d905535` (2026-12-13). Epic: **PLG-1**,
Plane project "Plugins and event listeners".

## The frame this fits

Jarvis is an operating system around the AI (Nathan, 2026-12-13). It
has one job queue and one scheduler. The scheduler hands out slots
(resourced leases) on any machine: the 4090 box, the iGPU, the M1 Max,
and more later. Plugins are the system's **reflexes**, not its workers:

- **A plugin holds no slot and runs no model.** When a reaction needs a
  model (a review, a fix, an answer), the plugin **enqueues a job** on
  the one queue (`agentjob.Store.Ingest`) or submits a capability
  (`cap.*`). The scheduler places that work in whatever slot fits, on
  whatever machine. A new machine adds slots and needs no plugin
  change.
- **A plugin's queue (`plugin.<id>`) carries events, never work.**
  Nothing runs a job from it.
- **No plugin has its own timer.** Periodic behaviour is a listener on
  `sched.<cadence>.tick`, which sched-tick already publishes.
- **No plugin gets a private broker, exchange or scheduler.** There is
  one exchange: `events`.

## What exists today (the facts this plan builds on)

**The bus.** `events` is a durable topic exchange on RabbitMQ
(`internal/queue/events.go`). These families are on it today:

| family | publisher | body |
|---|---|---|
| `job.<cap>.<started\|progress\|done\|failed>` | worker, task-runner, every cap worker | `queue.Event` |
| `window.*`, `lease.*`, `stream.*` | resourced | `queue.Event` |
| `worker.<id>.<heartbeat\|loaded\|unloaded>` | capworker SDK, resourced | `queue.Event` |
| `sched.<hourly\|daily\|weekly\|monthly>.tick` | sched-tick | `queue.Event` |
| `plane.<item>.<create\|schedule\|update\|cancel>` | plane-bridge, planworker | planetask JSON |
| `github.<X-GitHub-Event>` (two segments) | github-bridge (host, :8103) | raw GitHub JSON, **non-persistent**, no message id |
| `agent.<job>.<state>` | **nobody**: `queue.AgentEvent` has no callers | — |

Loop runtime events do not go to `events`. They go to the `tasks`
exchange as `loop.events.default`, with the event type in the body.

**Listeners today.** Each one hand-rolls its own queue, binding and
dead-lettering. There is no generic subscribe helper; the closest are
`Conn.EnsureSchedQueue` and `EnsurePlanetaskInboundQueue`.

| listener | trigger | reaction | runs as |
|---|---|---|---|
| loopd planein | `plane.inbound` ← `plane.#` | ingests plan/run jobs | loopd container |
| sched-audit | `sched.weekly` ← `sched.weekly.#` | Ingest `audit-weekly-<week>` | container `sched-audit` |
| review-sweep merge listener | `review-merge-github` ← `github.pull_request` | settles the review, wakes the author | inside review-sweep |
| repo-refresh-listener | `repo-refresh-github` ← `github.pull_request` | runs `jarvis-repo-refresh` on the host | host unit |
| plane-sync | `plane.sync` ← `loop.events.#` (tasks) | mirrors loop jobs to Plane | container (profile loop) |
| kshadow | `kq.mirror` ← `#` on `tasks` + `events` | mirrors to Kafka — an inert tap since 2026-12-12 (`specs/kshadow.md`) | container |
| errq | **in-process calls** from worker, task-runner, jarvis-jobs, plane-sync and deploy-apply; its sweep runs in the switchboard | creates a fix job, parks the source job | — |

The two GitHub listeners dead-letter to the default exchange with keys
(`dead.repo-refresh-github`, `dead.review-merge-github`) for queues that
do not exist. Their rejected messages are dropped.

**Settings.**
- `internal/settings` is one typed struct in `<dataDir>/settings.json`.
  Host and containers share `/home/agent/.local/share/jarvis` through a
  bind mount.
- `/settings` is hand-written HTML for each field
  (`internal/dashboard/templates/settings.html`).
- `PUT /api/settings` decodes the body **over `Default()`**, so any key
  the form does not send is reset to its default.
- Readers either re-read the file on every use (errq) or reload it when
  its mtime changes (resourced, `cmd/resourced/window.go:828`).
- Nothing publishes an event when settings change.
- The only per-feature switch is `error_queue_enabled`.

**Mid-round push.** `scripts/owner-message-hook.sh` already pushes text
into a running round:
- On PreToolUse it prints
  `{"hookSpecificOutput":{"hookEventName":"PreToolUse","additionalContext":…}}`.
- On Stop it exits 2 with the text on stderr, so the model gets one
  more turn.

Every Claude Code round has this hook, including local and igpu rounds
(`scripts/agent-local` execs `claude` against the engine). Three gaps:
- The superagent driver does not run Claude Code, so it has no hooks.
- loopd's own hook runner honours only a block, not `additionalContext`.
- The owner inbox is one flat directory. With parallel rounds, the first
  session to call a tool drains every message.

**Mailboxes.**
- `agent.<identity>.inbox` is one-to-one. The identities are brain,
  igpu-helper, sonnet and planner.
- A round reads its inbox at round start (the `MAILBOX` section,
  `internal/agentjob/run.go:443`), and the switchboard wakes a parked
  job when a reply lands.
- Two parallel sonnet jobs share one identity, so a mailbox cannot
  address just one of them.

**Redis** (`redis:7`, 256 MB, `noeviction`) holds job streams
`jarvis:job:<id>` and the NoBrakes flags. It has no presence, no claims
and no leases. The Go client is `go-redis/v9`; tests use `miniredis/v2`.

**"Plugin" already means something in loopd.** In
`docs/plugin-contract.md` a plugin is a separate process that talks to
loopd only through its HTTP API and SSE stream (example: the Discord
approver). That stays as it is: it describes an API a plugin may call.
This plan defines what a plugin **is**.

**Reviews.** Nothing triggers a review automatically today.
- Both `!review` and `jarvis-review request` go through
  `reviewrequest.RequestReview(ctx, pr, branch, reviewer, planeItem,
  head)`. That call writes the review record (`internal/reviewstate`,
  which holds `Head` and `Rounds`) and publishes to `review.<reviewer>`.
  It already does nothing when a review at the same head is in flight.
- review-worker posts its review on the Plane item, not on GitHub.
- The `internal/reviewauto` guardrails have no callers.

## Design

### What is a plugin, and what is not

Three kinds of code touch the bus. Only one of them is a plugin.

- **Adapters** turn the outside world into events: plane-bridge (Plane
  webhooks), github-bridge, jarvis-chat (Discord), voice. They hold
  ports, HMAC secrets and the catch-up logic. They stay services.
- **Core** owns the one queue and the slots:
  - loopd (planein, claims)
  - the switchboard (wakes)
  - resourced (leases and windows)
  - sched-tick (the clock)
  - task-runner (runs cards in slots)

  Switching any of these off breaks the system, so they get no switch.
  task-runner is not a listener to migrate: it consumes work
  (`jobs.gpu|cpu|igpu`), not events.
- **Plugins** are optional reactions: "when X happens, do Y". Nathan can
  switch one off and the system still works. Examples: review
  automation, the weekly audit, the error queue, the message board.

### The declaration

A plugin is a Go package under `internal/plugins/<name>/` that
implements one interface. Its manifest is the single declaration that
everything else reads:
- the host binds the plugin's queue from `Listens`;
- the dashboard renders its switch and its `Settings`;
- the spec test checks that it has a spec.

```go
package plugin // internal/plugin

type Manifest struct {
    ID             string        // [a-z0-9-]; queue plugin.<id>, settings key, specs/plugin-<id>.md
    Name           string        // shown on /settings
    Summary        string        // one line
    Listens        []string      // routing-key patterns on the events exchange (* and #)
    Settings       []Field       // the plugin's own settings; the switch is not one of them
    DefaultEnabled bool          // the switch's value until Nathan sets it
    Concurrency    int           // deliveries in flight; 0 → 1 (in order)
    Timeout        time.Duration // per delivery; 0 → 30s; at most 5m
}

type Field struct {
    Key     string   // [a-z0-9_]
    Label   string
    Help    string
    Type    string   // bool | int | string | strings | enum | model
    Default any
    Min     int      // int only
    Max     int      // int only
    Options []string // enum only
    Role    string   // model only: the registry role the id must carry
}

type Plugin interface {
    Manifest() Manifest
    Handle(ctx context.Context, d Delivery, env Env) error
}

type Delivery struct {
    RoutingKey string
    Body       []byte // in its family's format: queue.Event, raw GitHub JSON, planetask JSON
    MessageID  string
    Attempt    int    // 1 on the first delivery
}

// Env is everything a plugin may do. Nothing here runs a model.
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

**Bodies keep their family's format.** The SDK gives typed decoders
(`queue.DecodeEvent`, `githubevent.Parse`, the planetask decoder)
instead of forcing everything into `queue.Event`. The two families this
plan adds do use `queue.Event`: `plugin.<id>.<state>` and
`board.<channel>.<kind>`.

**Registration is one explicit list.** `internal/plugins/registry.go`
has `func All() []plugin.Plugin`. There is no `init()` magic, so `grep`
finds every plugin.

### The bus: one exchange, one queue per plugin

- **Queue and bindings.** Each plugin gets a durable queue
  `plugin.<id>` with the standard dead-letter arguments (`jarvis.dlx` →
  `dead`, which the dashboard's Dead Letters section shows). The queue
  is bound to `events` once for each `Listens` pattern.
  On start, the host reconciles the bindings: it binds new patterns and
  unbinds patterns that have left the manifest. It remembers the old
  patterns in `<dataDir>/plugins/<id>.bindings.json`, because AMQP
  cannot list bindings.
- **At least once.**
  - The host acks after `Handle` returns nil.
  - An error retries with the existing attempt counter (`x-attempts`,
    `MaxAttempts` 3, as `Conn.retryOrDeadLetter` in
    `internal/queue/loopevents.go`), then the message is dead-lettered.
  - Handlers must be idempotent: key every effect on something stable
    (a PR head SHA, a job id, a `Store.Ingest` id).
- **Events can be lost.** The bus is not the source of truth;
  `events.go` says so, and github events are non-persistent today. A
  plugin that must not miss work also listens to a `sched.*.tick` and
  reconciles from the source of truth (the job store, GitHub, Plane).
- **Disabled means consumed and dropped.** While the switch is off, the
  host acks every delivery and counts it as skipped. Turning a plugin
  on never replays a backlog, so it will not review 50 old PRs at once.
  The plugin's tick reconcile picks up whatever still matters.
- **Timeout.** Each delivery gets the manifest's timeout. When it runs
  out, the context is cancelled and the delivery counts as a failure.
- **Panic.** A panic is recovered and counts as a failure.
- **Breaker.** 5 failures within 10 minutes trips the plugin. A tripped
  plugin behaves as disabled; the host publishes `plugin.<id>.tripped`
  and sends one Discord DM. Toggling the switch, or a host restart,
  resets it.

### Settings and the switch: `/settings`, from the declaration

- **Storage.** Plugin settings go in the existing `settings.json` under
  one new key:
  ```json
  "plugins": { "review-bot": { "enabled": true, "values": { "reviewer": "sonnet" } } }
  ```
  When `enabled` is absent, `DefaultEnabled` applies. When a value is
  absent, the field's `Default` applies. The document grows without a
  migration, as `settings.Load` already promises.
- **The page.** The dashboard's `/settings` gets a **Plugins** section
  generated from the manifests, with one card per plugin. A card shows:
  - name and summary;
  - the switch;
  - state (running / disabled / tripped), counts and the last error;
  - a link to the plugin's spec on `/map`;
  - one input per field: a checkbox (bool), a number with min/max
    (int), text (string), a tag list (strings), a select (enum), or a
    registry dropdown (model).

  There is no per-plugin HTML.
- **Where the page gets manifests.** The dashboard reads manifests and
  status from the host: `GET http://plugind:9120/plugins`. If the host
  is down, the section says so and shows no switches, because nothing
  is running to switch.
- **Saving.** `PUT /api/settings/plugins/{id}` takes
  `{"enabled":…, "values":{…}}`. The dashboard validates it with
  `plugin.ValidateValues` against the manifest, writes the file
  atomically, then publishes `plugin.<id>.configured`. The event is for
  the record; the host does not need it.
- **How the host sees changes.** On every delivery the host checks
  `settings.json`'s mtime and size and reloads it when they changed (the
  resourced pattern). A switch flips within one event, with no restart.
- **A fix that comes with it.** The whole-form `PUT /api/settings` keeps
  the stored `plugins` key. Today it would reset it.
- **Kill switch.** The env var `PLUGIND_DISABLE=id,id` forces those
  plugins off whatever the setting says. It is for a host that
  crash-loops on one plugin.

### Where plugins run: one shared host, `plugind`

| | one service per plugin | shared host `plugind` |
|---|---|---|
| Isolation | a crash or leak hits one plugin | panics, hangs and error storms stay inside one plugin (recover, timeout, breaker); a memory leak or CPU spin hits all of them |
| Boilerplate | a compose service, Dockerfile, AMQP setup, DLX, settings reader and spec for every plugin; two of today's hand-rolled listeners got the DLX wrong | written once; a plugin is a package plus a spec |
| Settings and UI | every service reads settings and must report status somewhere | one reader and one `/plugins` endpoint for the dashboard to render |
| Deploy | rebuild one image | any plugin change rebuilds plugind and restarts every plugin; the durable `plugin.<id>` queues hold events through the few seconds of restart |
| Cost on the box | one more container per plugin (42 run today) | one more container in total |
| Other languages or machines | natural | not in-process |

**The pick: the shared host.** Plugins are reflexes. They run for
milliseconds and hand anything heavy to the one queue. Separate
processes would buy isolation from leaks and independent deploys, and
for this kind of code that is worth less than it costs. Per-plugin
recover, timeout and breaker cover the failures listeners have actually
had.

**The cost we accept:** one plugin's leak can restart the host. The
metrics (`jarvis_plugin_deliveries_total{plugin,result}`) show which
plugin it was.

**The escape hatch** is designed now and built only when a plugin needs
it. The host runtime (`internal/plugin/host`) works with one plugin as
well as with many. So a plugin that must run elsewhere can run that same
runtime standalone, with the same manifest, queue name and settings key.
That covers three cases:
- a plugin that must run on the host box (as repo-refresh must, because
  it moves the host's deploy tree);
- a plugin in another language;
- a plugin on another machine.

No card builds it.

`plugind` is a compose container on the 4090 box. It uses CPU only and
holds no lease.

### A spec for every plugin

- **The host** gets `specs/plugind.md` (kind `container`).
- **Each plugin** gets `specs/plugin-<id>.md`:
  - kind `plugin` (new);
  - group `plugins` (a new map lane);
  - a new front-matter key, `plugins: [<id>]`;
  - `depends_on` always includes `plugind`, plus whatever the plugin
    talks to;
  - `health: http://plugind:9120/plugins/<id>/health`, which answers
    200 when running or disabled and 503 when tripped.
- **Enforcement.** `go test ./specs/` fails when a registered plugin has
  no spec, or when a spec names a plugin that is not registered. This is
  the same two-way rule that compose services and `cmd/` packages
  already follow.

### How this relates to MCP, loopd's plugin contract and Kafka

- **MCP** is tools a model calls (pull). **Plugins** are code the bus
  calls (push). A plugin can also give models a CLI or an MCP tool (the
  message board does: `jarvis-mq board`), but its core is a listener.
- **loopd's `docs/plugin-contract.md`** stays as the HTTP API a plugin
  may call into loopd: create a task, post a message to a loop task,
  decide an approval. `docs/plugins.md` (written in plg-5) links both
  documents.
- **Kafka.** kshadow is bound `"#"` on the `events` exchange, so plugin
  events and board posts would reach Kafka with no plugin change. The
  tap is **inert since 2026-12-12** (Nathan's decision,
  `specs/kshadow.md`): it stays up and records watermarks but writes
  nothing. Nothing in this plan re-enables it; a plugin that wants Kafka
  would say so in its own spec.

## Plugin 1: the PR review bot

**This plugin is the trigger.** rb-plan-1, which has its own plan and
epic, builds the GitHub side on top of it:
- the second GitHub App and Nathan's checklist for it;
- the reviewer posting its review on GitHub;
- the loop: changes requested → wake the author → review again.

That plan extends `internal/plugins/reviewbot`. It does not add a second
trigger or a queue of its own.

- **Listens:** `github.pull_request`, `github.pull_request_review`,
  `sched.hourly.tick`.
- **Settings:**
  - `reviewer`: enum `sonnet|opus|local`, default `sonnet`.
  - `require_label`: string; default empty, meaning no label is needed.
  - `authors`: strings, default
    `["Nathan219", "thisappismakingajarvis[bot]"]` (the two PR authors
    on the repo today).
  - `max_rounds`: int 1–5, default 3.
  - `repo`: string, default `ImMakingAJarvis/ai-agent-build`.
- **DefaultEnabled: false.**
- **When it reacts.** It acts on a `pull_request` event with action
  `opened`, `ready_for_review`, `reopened` or `synchronize`, and only
  when every check passes:
  - the PR is not a draft;
  - the base repo is `repo`;
  - the head repo is not a fork;
  - the author is in `authors`;
  - the PR has `require_label`, when that is set.
- **Dedupe** is per head SHA. `RequestReview` already does nothing when a
  review at the same head is in flight.
- **Round cap.** Once the review record's `Rounds` reaches `max_rounds`,
  the bot stops requesting reviews and DMs Nathan once: "PR #n: 3 review
  rounds, over to you".
- **Action:** `reviewrequest.RequestReview`, the existing path (a review
  record plus a message on `review.<reviewer>`). No new queue.
- **The hourly reconcile** is a no-op with a log line in this plan.
  Listing open PRs needs GitHub credentials, and rb-plan-1 brings those
  with the review App.

## Existing listeners: what moves, and when

| listener | move? | when | why |
|---|---|---|---|
| sched-audit (container) | → plugin `weekly-audit` | **now** (plg-10) | the smallest real reaction there is: a tick becomes one idempotent Ingest. It proves "event → job on the one queue" and retires a container |
| review-sweep's merge listener | → plugin `review-settle` | **now** (plg-11) | the review lifecycle belongs next to the review bot; it is 95+159 lines; moving it fixes its dead-letter gap. Default **on**, because this behaviour runs today |
| errq | → plugin `error-queue` | **later** (plg-20) | not a listener today: in-process calls in five producers. It sits on every job's failure path, so moving it makes failures travel as events, and a lost event would silently stop the error queue. First, `agent.*` events must exist (plg-8), be published with confirm, and run for a week |
| plane-bridge fit-check comments and label sync | → plugin `plane-labels` | later (plg-22) | optional reactions living inside an adapter; the bridge's webhook intake stays |
| repo-refresh-listener | stays a host service | — | it runs a host script on the host's deploy tree, which a container cannot do. Its dead-letter gap gets a later card (plg-23) |
| loopd planein, switchboard, task-runner | stay core | — | they own the queue, the wakes and the slots |

## Plugin 2: the message board

Bots working on the same task or epic post to a shared channel that the
others read and answer. They see who else is there and claim files, so
two bots never edit the same file. It is built on what exists:

- RabbitMQ carries the channel (the `events` exchange).
- Redis holds presence, claims and read cursors.
- The owner-message hook pattern gives mid-round delivery.
- The board outbox gives the Plane mirror.

### Channels and posts

- **Channels.** There are two kinds:
  - `task-<job-id>`: every job is in its own.
  - `epic-<group>`: `<group>` is `Spec.Group()`, which is the `Epic`
    field when set, otherwise the id prefix (`plg-3` → `plg`). A job is
    in its epic channel only when `Epic` is set or the group differs
    from the job id, and not when the group is listed in the
    `solo_groups` setting (default `chat`, so ad-hoc chat jobs are not
    lumped together).

  `jarvis-mq board join <channel>` adds a job to other channels. Names
  are normalized to `[a-z0-9-]`, because a channel name is a
  routing-key segment.
- **A post** is a `queue.Event` on `events` with routing key
  `board.<channel>.<kind>`.
  - kind is one of `post`, `question`, `answer`, `result`, `claim`,
    `release`.
  - Data holds:
    - `id`: unique;
    - `from`: an identity (`brain`, `sonnet`, … or `nathan`);
    - `job`, `model`, `text`;
    - `to`: optional; a job id, an identity or `all`;
    - `reply_to`: a post id;
    - `paths`: for claims;
    - `refs`: a PR or a commit.
  - Posts are published with publisher confirms, unlike the
    fire-and-forget lifecycle events, so a `post` fails loudly when the
    broker is down.
- **Addressing is by job id, not by identity.** Two parallel sonnet jobs
  are two separate members, which mailboxes cannot express.
- **One writer.** The `message-board` plugin is the only writer of the
  log. It consumes `board.#` and writes each post to two places:
  - the Redis stream `jarvis:board:<channel>` (`MAXLEN ~ 1000`, expiring
    14 days after the last post);
  - `<dataDir>/board/<channel>.jsonl`, the full history.

  Readers read Redis; the dashboard falls back to the JSONL for older
  history. In short: RabbitMQ is the channel, Redis is the read model,
  and the file is the record.

### Presence

- `jarvis:board:presence:<job>` is a hash: identity, model, driver,
  host, slot, branch, worktree, channels, doing, since. Its TTL is
  120 s, and the round's hook refreshes it at most every 30 s.
- `jarvis:board:members:<channel>` is a sorted set of job → last seen.
- "Who is here" means members seen in the last 120 s.

Presence records the host and slot, so the board shows where each bot
runs (4090 slot 0, cloud lane 2, the M1, …).

### File claims: two bots never edit the same file

- **Store.** The hash `jarvis:board:claims:<repo>` maps a repo-relative
  path to a claim. A directory path ends in `/`. The value is JSON:
  `{job, identity, channel, reason, since, expires}`.
- **Conflict rule.** A requested path conflicts with a live claim held
  by **another job** when either path is a prefix of the other, so
  `cmd/worker/` covers `cmd/worker/main.go`. Expired claims are free.
  One Lua script does the check and the set atomically.
- **Claims are synchronous**, because the claimer needs the answer now.
  The CLI writes Redis directly, then publishes `board.<channel>.claim`
  for the log.
- **Two ways to claim:**
  - Explicit: `jarvis-mq claim add cmd/worker/ --reason "refactor the
    worker"`. This is Nathan's "editing cmd/worker, stay off".
  - Implicit: every Edit, Write, MultiEdit or NotebookEdit in a round
    claims the file it edits (through the hook below).
- **Enforced in two places:**
  1. The PreToolUse hook blocks an Edit, Write, MultiEdit or
     NotebookEdit on a path another live job has claimed. It exits 2
     and names the holder, its reason and how to ask it. Nearly every
     edit goes through this path.
  2. A git `pre-commit` hook in job worktrees refuses to commit a staged
     path that another live job has claimed. This catches edits made
     through Bash (`sed -i`, heredocs).
- **Lifetime.** A claim lasts 120 minutes and is extended while its
  holder's presence is alive. It is released by any of:
  - `jarvis-mq claim release`;
  - the plugin, when the holder's job ends (`agent.<job>.done|failed`,
    from plg-8);
  - the plugin, when the holder's PR closes (`github.pull_request`
    closed, matched by head branch);
  - expiry;
  - Nathan, from `/channels`.
- **Scope.** Claims are repo-wide, not per channel, so a bot on another
  epic is blocked too. `notes/` is never claimed (the shared
  append-only notes); the ignore list is a setting.

### Reaching a bot mid-round

The mechanism already exists. Claude Code's PreToolUse hook can add text
to the model's context before its next tool call (`additionalContext`).
A Stop hook can give the model one more turn (`exit 2`).
`scripts/owner-message-hook.sh` does exactly this for owner messages
today, in every round driver that runs Claude Code: local, igpu, sonnet
and opus.

- **The hook.** New `scripts/board-hook.sh` calls `jarvis-mq board hook`
  (Go, unit-tested). It is wired on PreToolUse (all tools) and on Stop.
  On each call it:
  1. refreshes presence;
  2. reads the unread posts in the job's channels since its cursor
     (`jarvis:board:cursor:<job>:<channel>`), leaving out its own posts;
  3. prints them as `additionalContext` (oldest first, capped at 4 KB)
     and advances the cursor;
  4. for edit tools, also runs the claim check.
- **Latency.** The bot sees a post **before its next tool call**, which
  is seconds in a working round. A long stretch of pure generation with
  no tool call waits until the next one, because that is the only
  injection point the harness has.
- **Stop.** If a `question` addressed to this job (or to `all`) is
  unanswered, the stop is blocked once with the question, so the bot
  answers before it ends.
- **Round start.** A `BOARD` section goes into the round prompt next to
  `MAILBOX`. It lists the channels, the last posts, who is here and the
  live claims by other jobs, plus four lines on how to post, claim and
  answer.
- **A parked bot** (status `waiting`). A post addressed to it wakes it
  **only** if it yielded with `--wait-on board`. The plugin then records
  the result and wakes it the way the switchboard does. Otherwise the
  post waits for the `BOARD` section of the bot's next round.
- **Fail open.** On any error, a missing Redis, or with the plugin
  switched off, the hook prints nothing and exits 0. A broken board
  never breaks a round.
- **What hooks do not cover:**
  - The superagent driver has no Claude Code. It gets the `BOARD`
    section at round start and can call the CLI.
  - loopd `driver=loop` tasks: a later card has the plugin post into the
    task's conversation through loopd's `POST /v1/tasks/{id}/messages`,
    which the next tick reads.
- **Bots on other machines.** The CLI needs Redis and AMQP, and Redis
  listens on 127.0.0.1 only today. A round on another box can join the
  board once a remote round runner exists; that is not planned here.
  Capability workers on the M1 do not need the board.

### Dashboard and Plane

- **`/channels` on the dashboard.** Channels with recent activity come
  first. For each channel the page shows:
  - who is here (identity, model, job, host/slot, doing);
  - live claims, with a release button for Nathan;
  - the log, with times in moment in the viewer's time zone;
  - a post box. Nathan posts as `nathan`, through the bus like everyone
    else, so a bot mid-round gets his post before its next tool call.
- **Plane mirror.**
  - Each `question`, `answer` and `result` post becomes a comment on the
    channel's Plane item. The kinds are a setting.
  - The item is the epic's item for an `epic-*` channel, and the job's
    board item for a `task-*` channel. No item means no mirror.
  - Comments go through the board outbox. Each one starts with
    `planetask.CommentPrefix` (`plane-sync: `), so plane-bridge's
    existing echo guard never turns it back into an event, followed by
    `board · <from> (<job>): <text>`.
- **Nathan's own comment on that Plane item comes back.** plane-bridge
  already publishes `plane.<item>.update` for a human comment. The
  plugin reposts it to the channel as `nathan`.

### Compared with DeepSeek's super agent

DeepSeek's prototype is described in `docs/deepseek-superagent-eval.md`,
and plan job dsh-plan-1 is trying it out. In it:
- a **Router** takes messages from Sources (GitHub, a Feishu group chat)
  and opens a work item;
- it hands the item to parallel **Worker** sessions, each in its own
  directory;
- workers answer with a PR;
- a web panel shows what needs a person.

Their reported win is parallel workers: p95 went from 29.5 to 15.7
minutes (anecdotal).

**Borrow:**
1. **The channel as shared context.** A worker that joins late reads the
   thread first. For us, that is the `BOARD` section and the cursor.
2. **Structured report-back.** Their workers report to the router. Ours
   post a `result` (status, PR, summary) to the epic channel, where the
   epic's planner and Nathan read it in one place.
3. **A router as a plugin, not a boss** (plg-21, later). It listens to
   `board.*.post` from `nathan` with no addressee. It either turns the
   request into a job on the one queue (with `Epic` set, so the worker
   lands in the channel) or answers it. It applies deterministic rules
   first and uses `llm.small` only for free text.
4. **"Acts only when asked or when a written rule allows."** Each plugin
   is a written rule with a switch.
5. **The human panel.** For us, that is `/channels` plus the Plane
   mirror.

**Do not borrow:**
- **A router that owns and schedules its own worker pool.** Our workers
  are jobs on the one queue, in resourced slots, on any machine.
- **A model call in the path of every message.** Routing is code; the
  brain's VRAM goes to work.
- **Feishu as a Source.** Discord and Plane are ours.
- **The dsh runtime itself.** dsh-plan-1 decides that. If its trial runs
  dsh as a job driver, a dsh session is a board member like any other,
  through the CLI. It has no Claude Code hooks, so it reads the board at
  round start or when it calls `jarvis-mq board unread`.

## Jobs

**Every card:**
- Read the spec of every service you touch (`specs/`) and update it in
  the same PR.
- `go build ./... && go vet ./... && go test ./...` passes.
- One PR per card.
- The PR body has an `## Impact checked` section
  (`jarvis-impact --base origin/main`).
- A card that deploys runs the deploy command its spec names, then
  confirms the running thing is the new one.

**Drivers:**
- Every card runs on the local model. No card benchmarks, restarts or
  swaps the brain.
- plg-8 and plg-17 restart agent-run with `agent-run-restart`, which
  waits for the running round.
- plg-12 and plg-19 run Sonnet jobs as their live check. This plan names
  them, which is the cloud opt-in.

**Never** put a token, a key or a `.env` value into a post, a claim
reason, a setting value or a log line.

| id | driver | depends | title |
|---|---|---|---|
| plg-1 | local | – | `internal/plugin`: the declaration (Manifest, Field, Values) and its validation |
| plg-2 | local | – | `internal/queue`: plugin queues on `events`, the plugin/board/github kinds, `jarvis-mq event` for them |
| plg-3 | local | plg-1 | settings: the `plugins` key; the whole-form PUT keeps it |
| plg-4 | local | plg-1,plg-2,plg-3 | `internal/plugin/host`: the runtime (switch, retry, breaker, timeout, status) |
| plg-5 | local | plg-4 | `plugind`: the host service, compose, `specs/plugind.md`, `docs/plugins.md` |
| plg-6 | local | plg-5 | plugin specs in the spec test, the map lane, the `echo` plugin |
| plg-7 | local | plg-6 | `/settings`: the Plugins section, generated from the declarations |
| plg-8 | local | plg-2 | `agent.<job>.<started\|yielded\|done\|failed>` events from the round runner |
| plg-9 | local | plg-2 | github-bridge: persistent events with an id; `internal/githubevent` |
| plg-10 | local | plg-6 | migrate sched-audit → plugin `weekly-audit` (now) |
| plg-11 | local | plg-6,plg-9 | migrate review-sweep's merge listener → plugin `review-settle` (now) |
| plg-12 | local | plg-7,plg-9 | plugin `review-bot`: the trigger (first new plugin; rb-plan-1 extends it) |
| plg-13 | local | – | `internal/msgboard`: channels, posts, cursors, presence, claims |
| plg-14 | local | plg-2,plg-13 | `jarvis-mq board …` and `jarvis-mq claim …` |
| plg-15 | local | plg-6,plg-8,plg-13 | plugin `message-board`: log, Plane mirror, wakes, claim release |
| plg-16 | local | plg-14,plg-15 | mid-round delivery: `jarvis-mq board hook` and `scripts/board-hook.sh` |
| plg-17 | local | plg-14 | the BOARD section in the round prompt; the pre-commit claim check |
| plg-18 | local | plg-13,plg-15 | dashboard `/channels` |
| plg-19 | local | plg-12,plg-16,plg-17,plg-18 | live end to end: two bots, one epic |
| plg-20 | local | plg-8 + a week | later: errq → plugin `error-queue` |
| plg-21 | local | plg-19 | later: plugin `router` (the DeepSeek borrow) |
| plg-22 | local | plg-6 | later: plane-bridge fit-check and label sync → plugin `plane-labels` |
| plg-23 | local | plg-15 | later: leftovers (repo-refresh DLX, loop-driver delivery, per-job owner inbox) |

---

### plg-1 — `internal/plugin`: the declaration and its validation (driver: local)

**Files:** new `internal/plugin/plugin.go`, `values.go`, `plugin_test.go`.

**Types.** Exactly as in "The declaration" above: `Manifest`, `Field`,
`Plugin`, `Delivery`, `Env`, `Values`. `Env` is an interface only; its
implementation comes in plg-4.

**`func ValidateManifest(m Manifest) error`** checks:
- `ID` matches `^[a-z0-9]+(-[a-z0-9]+)*$`;
- `Name` and `Summary` are non-empty;
- there is at least one `Listens` pattern; each is non-empty, made of
  `[a-z0-9_*#-]+` segments separated by `.`;
- field keys match `^[a-z0-9_]+$` and are unique;
- `Type` is one of the six;
- `Default` matches `Type`:
  - bool;
  - int (accept a Go int, or a float64 with no fraction);
  - string;
  - `[]string`;
  - enum (a string in `Options`);
  - model (a string);
- for int, `Min ≤ Max`;
- for enum, `Options` is non-empty;
- for model, `Role` is non-empty;
- `Concurrency` is 0–8;
- `Timeout` is 0–5 m.

**`func ValidateValues(fields []Field, values map[string]any, reg *registry.File) error`**
checks:
- every key is a declared field; an unknown key is an error;
- every value has its field's type. JSON decoding gives float64 for
  numbers and `[]any` for lists; accept those.
- ints are within `Min`/`Max`;
- enums are in `Options`;
- models pass the same check as `settings.CheckRole` (exported from
  `settings.checkRole` in plg-3; the registry and role come in as
  arguments, matching its signature).

**`func Resolve(m Manifest, stored map[string]any) Values`** overlays the
stored values on the defaults. The `Values` getters (`Bool`, `Int`,
`String`, `Strings`) return the zero value for an unknown key.

**`func Enabled(m Manifest, stored *bool) bool`** returns the stored
value when set, otherwise `DefaultEnabled`.

**Check:** `go test ./internal/plugin/`. Write table tests for each rule
above, plus a JSON round trip: `{"max_rounds": 3}` decoded with
`encoding/json` must validate as an int.

### plg-2 — `internal/queue`: plugin queues on `events`, new kinds, `jarvis-mq event` (driver: local)

**Files:**
- new `internal/queue/pluginq.go`, `pluginq_test.go`;
- new `pluginq_live_test.go`, with the same skip-without-broker guard as
  the other `_live_test.go` files;
- `internal/queue/events.go`;
- `cmd/jarvis-mq/main.go`;
- `specs/jarvis-mq.md`, `specs/rabbitmq.md` (the queue list);
- `docs/event-driven.md` (the Queues table).

**New functions:**
- **`func PluginQueueName(id string) string`** returns `"plugin." + id`.
- **`func (c *Conn) EnsurePluginQueue(id string, patterns, previous []string) error`**
  1. `declareWithDLX(PluginQueueName(id))`;
  2. `QueueBind` each pattern to `EventsExchange`;
  3. `QueueUnbind` each pattern in `previous` that is not in `patterns`.

  It is idempotent.
- **`func (c *Conn) ConsumePlugin(ctx context.Context, id string, prefetch int) (<-chan amqp.Delivery, *amqp.Channel, error)`**
  sets `Qos(prefetch)` and consumes with manual ack.
- **`func (c *Conn) RetryOrDeadLetterPlugin(ch *amqp.Channel, d amqp.Delivery, id string) error`**
  uses the same logic as `retryOrDeadLetter` (`loopevents.go:294`):
  - below `MaxAttempts`: republish the body to the plugin queue (default
    exchange, routing key = queue name) with `BumpAttempt` headers, then
    ack the original;
  - at `MaxAttempts`: `Nack(false, false)`, which sends it to
    `jarvis.dlx`.

  If the shared part reads well as one helper, move it into one.
- **`func (c *Conn) PublishEventConfirmed(ctx context.Context, e Event) error`**
  works like `EventPublisher.Publish`, but in confirm mode: persistent,
  and it waits up to 10 s for the ack. Board posts and agent events use
  it.

**`events.go` changes:**
- add the kinds `PluginKind = "plugin"`, `BoardKind = "board"`,
  `GitHubKind = "github"`;
- add the builders `PluginEvent(id, state string, data map[string]any)`
  and `BoardEvent(channel, kind string, data map[string]any)`;
- `ParseEventRoutingKey` accepts the two-segment `github.<event>` (empty
  subject, state = the event name);
- update the header comment's list of families, and drop its claim that
  the dashboard, Grafana and Discord subscribe; they do not.

**`jarvis-mq event` changes:**
- accept the kinds `plugin`, `board` and `sched` too;
- add a flag `--body-file F` that publishes F's bytes as-is to the
  routing key: any key, no `queue.Event` wrapping. It is for replaying a
  recorded GitHub payload.

**Docs.** Add to the event-driven.md Queues table:
- `plugin.<id>`: bound to `events` per manifest, DLX `jarvis.dlx`,
  consumer plugind;
- the `github.*`, `plugin.*` and `board.*` families on `events`.

**Check:**
1. `go test ./internal/queue/ -run 'Plugin|ParseEvent'`.
2. Live, with the broker up: `go test ./internal/queue/ -run PluginLive`.
   The test declares `plugin.test-live`, binds `plugin.test-live.*`,
   publishes `plugin.test-live.ping`, receives it, retries it three times
   until it goes dead, then deletes the queue.
3. `jarvis-mq event plugin.x.ping --data a=1` exits 0.

### plg-3 — settings: the `plugins` key, and the whole-form PUT keeps it (driver: local)

**Files:**
- `internal/settings/settings.go`, `settings_test.go`;
- `internal/dashboard/dashboard.go` (`handleSettingsPut`);
- `specs/dashboard.md`: the new key under Data and Interfaces.

**Changes:**
- Add the type:
  ```go
  type PluginConfig struct {
      Enabled *bool          `json:"enabled,omitempty"`
      Values  map[string]any `json:"values,omitempty"`
  }
  ```
  and the field `Settings.Plugins map[string]PluginConfig`
  (`json:"plugins,omitempty"`). `Default()` leaves it nil. `Validate`
  does not look at it, because the manifests are not in this package.
- Add `func (s *Settings) SetPlugin(id string, c PluginConfig)`, which
  allocates the map when needed.
- In `handleSettingsPut`: after decoding and before `Save`, load the
  stored file and copy its `Plugins` into the new document. The main
  form never edits plugins; without this, saving the main form wipes
  every plugin switch.

**Check:** `go test ./internal/settings/ ./internal/dashboard/`, with
two new tests:
- loading a file that has `plugins` round-trips;
- a PUT body without `plugins` keeps the stored ones (httptest against
  the handler, with a temp data dir).

### plg-4 — `internal/plugin/host`: the runtime (driver: local)

**Files:** new `internal/plugin/host/host.go`, `env.go`, `breaker.go`,
`host_test.go`.

```go
type Source interface { // the broker side; faked in tests
    Ensure(id string, patterns, previous []string) error
    Consume(ctx context.Context, id string, prefetch int) (<-chan Msg, error)
}
type Msg struct {
    D     plugin.Delivery
    Ack   func() error
    Retry func() error // RetryOrDeadLetterPlugin
}
type Config struct {
    Plugins      []plugin.Plugin
    Source       Source
    SettingsPath string
    DataDir      string   // bindings files: <DataDir>/plugins/<id>.bindings.json
    Disabled     []string // PLUGIND_DISABLE
    EnvFor       func(id string, values func() plugin.Values) plugin.Env
    Publish      func(ctx context.Context, e queue.Event) error
    Notify       func(ctx context.Context, text string) error
    Now          func() time.Time
}
func New(cfg Config) (*Host, error) // ValidateManifest on every plugin; a duplicate id is an error
func (h *Host) Run(ctx context.Context) error
func (h *Host) Status() []Status
```

**Run.** For each plugin:
1. Read the previous patterns from the bindings file, call `Ensure`,
   then rewrite the file.
2. Start one goroutine that consumes with prefetch = `Concurrency`
   (default 1) and keeps up to `Concurrency` handlers in flight.

**Per delivery:**
1. If `settings.json`'s mtime or size changed, reload it
   (`settings.Load`).
2. If the plugin is disabled (switch off, listed in `Disabled`, or
   tripped): `Ack`, skipped++, done.
3. Otherwise call `Handle` inside `recover`, with a context that times
   out after `Timeout` (default 30 s).
   - nil → `Ack`, handled++.
   - error, panic or timeout → `Retry`, failed++, keep the last error
     (first 300 characters) and record it in the breaker.

**Breaker:**
- 5 failures within 10 min → tripped. Then, once each:
  `Publish(plugin.<id>.tripped)` and
  `Notify("plugin <id> tripped: <last error>")`.
- It resets when the plugin's stored config changes (any byte of its
  `plugins.<id>` entry) or when the host restarts.

**Status** is `{ID, Name, Summary, Listens, Settings []plugin.Field,
Enabled bool, Values map[string]any, State string, Handled, Failed,
Skipped int64, LastEventAt time.Time, LastError string}`. `State` is
`running`, `disabled` or `tripped`.

**`env.go`** is the production `Env`:

| method | implementation |
|---|---|
| `Values` | from the current settings |
| `Publish` | a `queue.EventPublisher` with source `plugin:<id>` |
| `Enqueue` | `agentjob.Store.Ingest` |
| `Job` | `Store.Get` |
| `Wake` | record-then-wake, as the switchboard's `doWake` does (`internal/switchboard/switchboard.go:289-345`) |
| `BoardComment` | `boardnote.Post` (the outbox), model prefix `plugin:<id>` |
| `Notify` | the Discord DM path review-sweep uses (`internal/chat`) |
| `Redis` | a client from `JARVIS_REDIS` |
| `Log` | slog with `plugin=<id>` |

**Check:** `go test ./internal/plugin/host/`, with a fake `Source` and a
temp settings file. Cover:
- disabled → acked and skipped, and `Handle` is not called;
- flip the file → handled;
- error → `Retry` is called;
- a panic is recovered;
- a timeout cancels the context;
- 5 failures → tripped, with one `Publish` and one `Notify`;
- a config change resets the breaker;
- bindings file: a removed pattern is passed as `previous`.

### plg-5 — `plugind`: the host service (driver: local)

**Files:**
- new `cmd/plugind/main.go`;
- new `docker/plugind/Dockerfile`, following the Go build stage in
  `docker/review/Dockerfile`;
- new `internal/plugins/registry.go`, with
  `func All() []plugin.Plugin { return nil }` for now;
- `docker-compose.yml`: a new service `plugind`;
- new `specs/plugind.md`;
- new `docs/plugins.md`.

**`main`:**
- Reads env:
  - `RABBITMQ_URL`, as the other containers do;
  - `JARVIS_REDIS`, `JARVIS_DATA_DIR`;
  - `JARVIS_SETTINGS_FILE`, default `<data>/settings.json`;
  - `PLUGIND_ADDR`, default `:9120`;
  - `PLUGIND_DISABLE`.
- Connects to the broker with retry (copy `connectWithRetry` from
  `cmd/sched-audit/main.go:51`).
- Builds the host from `plugins.All()`.
- Serves HTTP:
  - `GET /healthz` → 200 `ok` once the broker connection is up.
  - `GET /plugins` → a JSON array of `Status`. It holds no secrets, and
    the port is not published to the LAN.
  - `GET /plugins/{id}/health` → 200 when running or disabled, 503 when
    tripped, 404 when unknown.
  - `GET /metrics` → `jarvis_plugin_deliveries_total{plugin,result}`
    (ok, failed, skipped, dead) and `jarvis_plugin_tripped{plugin}`.

**Compose service:**
- `container_name: jarvis-plugind`, `restart: unless-stopped`;
- the env files and the `/home/agent/.local/share/jarvis` bind mount, as
  the review-sweep service has them;
- config from the **deploy tree**,
  `/home/agent/deploy/ai-agent-build/config:/config:ro`, not from the
  working checkout;
- `JARVIS_REDIS=redis://redis:6379`;
- `depends_on: [rabbitmq, redis]`;
- port 9120 is **not** published. The dashboard reaches it as
  `plugind:9120`.

**`specs/plugind.md`:**
- kind `container`, group `plumbing`;
- compose `[plugind]`, binaries `[cmd/plugind]`;
- ports `9120 (compose network)`;
- health `http://plugind:9120/healthz`;
- `restart_on: [config/models.yaml]`, because model-typed settings
  validate against it;
- `depends_on` rabbitmq and redis, each with a reason;
- all seven sections. Verify live is as below. Failure modes starts with
  "one plugin's leak restarts every plugin (shared host, by design)".

**`docs/plugins.md`** covers:
- what a plugin is (adapter / core / plugin);
- how to write one: the package, the manifest, the registry line, the
  spec, and a test with a fake `Env`;
- the delivery rules;
- links to this plan and to `docs/plugin-contract.md`.

**Deploy:** `docker compose build plugind && docker compose up -d plugind`.

**Verify live:**
- `docker exec jarvis-plugind wget -qO- localhost:9120/healthz` → `ok`.
- `docker exec jarvis-dashboard wget -qO- http://plugind:9120/plugins`
  → `[]`.

If the image has no wget, run the probe from the dashboard container,
which is the path the map's health probe uses.

### plg-6 — plugin specs in the spec test, the map lane, the `echo` plugin (driver: local)

**Files:**
- `specs/specs.go`, `specs/specs_test.go`, `specs/README.md`;
- `specs/_template.md`: a comment on `plugins:`;
- `internal/dashboard/systemmap.go` / `map.html`, only if the lanes are
  not drawn from `specs.Groups`;
- new `internal/plugins/echo/echo.go`, `echo_test.go`;
- `internal/plugins/registry.go`;
- new `specs/plugin-echo.md`.

**Spec test changes:**
- Add the field `Spec.Plugins []string` (`yaml:"plugins"`).
- Add `plugin` to `Kinds` and `plugins` to `Groups` (after `board`).
- Rules for kind `plugin`:
  - exactly one entry in `plugins`;
  - the file name is `plugin-<that id>.md`;
  - `depends_on` includes `plugind`.
- The test checks that every `plugins.All()` id is claimed by exactly
  one spec, and that every `plugins:` entry is a registered id.
- The specs test may import `internal/plugins`. Check for an import
  cycle; there should be none.

**The `echo` plugin** is the live probe of the host, as `cap-echo` is
for capabilities:
- ID `echo`;
- Listens `plugin.echo.ping`;
- DefaultEnabled true;
- one field, `prefix` (string, default `pong`);
- Handle: decode the `queue.Event`, then publish `plugin.echo.pong` with
  Data `{"ping_id": <data.id>, "prefix": <prefix>}`.

**Check:** `go test ./specs/ ./internal/plugins/...`. A test that
removes the echo spec from a temp copy must fail.

**Deploy:** `docker compose build plugind dashboard && docker compose up -d plugind dashboard`.

**Verify live:**
```
(timeout 15 jarvis-mq tail events 'plugin.echo.pong' -n 1 &) ; sleep 1
jarvis-mq event plugin.echo.ping --data id=plg6
# the tail prints one plugin.echo.pong with ping_id=plg6, prefix=pong
```
Also check that `/map` at `http://111.1.2.27:8080/map` shows the plugins
lane with `plugin-echo` → `plugind`.

### plg-7 — `/settings`: the Plugins section, generated (driver: local)

**Files:**
- `internal/dashboard/pages.go` (the settings page data);
- `internal/dashboard/dashboard.go` (routes);
- new `internal/dashboard/plugins.go`, with tests;
- `internal/dashboard/templates/settings.html`;
- `specs/dashboard.md`;
- the dashboard's compose env: `PLUGIND_URL`, default
  `http://plugind:9120`.

**`GET /api/plugins`** (owner) fetches `PLUGIND_URL/plugins` with a 2 s
timeout and returns it. On failure it returns 502
`{"error":"plugin host down"}`.

**`PUT /api/settings/plugins/{id}`** (owner) takes
`{"enabled": bool, "values": {...}}`:
1. Get the manifest from `/plugins`; 404 if the id is not there.
2. Run `plugin.ValidateValues` with the registry.
3. `settings.Load` → `SetPlugin` → `Save`.
4. Publish `plugin.<id>.configured` with Data `{"enabled": …}` over the
   dashboard's broker connection. Log a failure; never fail the save
   because of it.
5. Return the stored config.

**The page.** A "Plugins" section goes under the existing ones, rendered
by JS from `/api/plugins` with one generic renderer:

| field type | input |
|---|---|
| bool | checkbox |
| int | number with min/max |
| string | text |
| strings | comma-separated text |
| enum | select |
| model | select of the enabled registry models that have `Role` (the page already has the registry options) |

Each card has:
- name and summary;
- the switch and a state badge;
- handled / failed / skipped counts;
- the last event (moment, in the viewer's time zone) and the last error;
- a link to `/map` for `plugin-<id>`;
- its own Save button.

If the host is down, the section is one banner line and no cards.

**Check:** `go test ./internal/dashboard/`, using httptest and a fake
plugind:
- a PUT with an unknown key → 400;
- a good PUT writes `plugins.echo` and leaves the rest of
  `settings.json` unchanged.

**Deploy:** `docker compose build dashboard && docker compose up -d dashboard`.

**Verify live:**
1. Fetch `http://111.1.2.27:8080/settings` with an owner session, the
   way `specs/dashboard.md` checks other owner pages. The page has the
   Plugins section.
2. Set the `echo` prefix to `plg7` with `PUT /api/settings/plugins/echo`.
   The plg-6 ping now gets a pong with `prefix=plg7`.
3. Switch echo off. No pong arrives within 10 s, and `/plugins` shows
   skipped 1.
4. Switch it back on and set the prefix back to `pong`.

### plg-8 — `agent.<job>.<state>` events from the round runner (driver: local)

**Files:**
- `internal/agentjob/run.go`, where `Runner` starts a round and calls
  `OnEnd`;
- `cmd/jarvis-jobs/main.go`: wire a publisher next to the errq `OnEnd`
  hook at `:879`;
- tests;
- `specs/jarvis-jobs.md`, `specs/agent-run.md`, `docs/event-driven.md`.

**Behaviour:**
- At round start, publish `agent.<job>.started`.
- At round end, publish `agent.<job>.<done|failed|yielded>`, taken from
  the job's status after the round (waiting → yielded).
- The subject is the job id with `.` replaced by `_`, because it is a
  routing-key segment. `JobID` and Data carry the real id, plus
  `driver`, `model`, `epic`, `branch` and `worktree`. Build it with
  `queue.AgentEvent`.
- Publish with `PublishEventConfirmed` (5 s). On any error, log one line
  and carry on: a round never fails because of an event.
- The broker URL comes from the round env (`RABBITMQ_URL`, the same one
  jarvis-jobs already uses). If it is unset, publish nothing and log one
  line.

**Check:** `go test ./internal/agentjob/ ./cmd/jarvis-jobs/`. A fake
publisher receives `started` then `done` for a fake round, `failed` for a
failing one, and `yielded` for a yield.

**Deploy:** the install command in `specs/jarvis-jobs.md` (Deploy), then
`agent-run-restart`. Confirm the new binary is running (its version or
build time).

**Verify live:** run `timeout 900 jarvis-mq tail events 'agent.#' -n 2`
while the next round runs. It shows `agent.<id>.started`, then
`agent.<id>.done`, `yielded` or `failed`.

### plg-9 — github-bridge: persistent events with an id; `internal/githubevent` (driver: local)

**Files:**
- `cmd/github-bridge/main.go`, with a test;
- new `internal/githubevent/githubevent.go`, `githubevent_test.go`;
- `testdata/*.json`: trimmed real payloads for PR opened,
  ready_for_review, synchronize, closed+merged, and a review submitted
  with changes_requested;
- `specs/github-bridge.md`.

**github-bridge** publishes with `DeliveryMode: Persistent` and sets
`MessageId` to the `X-GitHub-Delivery` header. The routing key and body
do not change, so review-sweep and repo-refresh keep working.

**`githubevent`:**
```go
type PR struct {
    Event, Action, Repo string // Repo = the base repo's full name
    Number              int
    Draft, Merged, Fork bool   // Fork = the head repo is not the base repo
    Author, HeadSHA, HeadRef, BaseRef string
    Labels              []string
    ReviewState, Reviewer string // pull_request_review only
}
func Parse(routingKey string, body []byte) (PR, error) // github.pull_request | github.pull_request_review; any other key → ErrNotPR
```

**Check:** `go test ./internal/githubevent/ ./cmd/github-bridge/`.

**Deploy:** `scripts/install_github_bridge.sh`, then
`sudo systemctl restart github-bridge`. Use whatever `specs/github-bridge.md`
names, if it differs.

**Verify live:** on the next PR event, `jarvis-mq tail events 'github.#'
-n 1` shows it. The management API (`/api/queues/%2F/<a test queue
bound to github.#>/get`) shows `delivery_mode: 2` and a `message_id`.

### plg-10 — migrate sched-audit → plugin `weekly-audit` (now) (driver: local)

**Files:**
- new `internal/plugins/weeklyaudit/weeklyaudit.go`, with a test. Move
  `auditJobSpec`, `auditInstructions` and `handleTick`, and their tests,
  out of `cmd/sched-audit`.
- the registry;
- new `specs/plugin-weekly-audit.md`;
- remove `cmd/sched-audit/`, the `sched-audit` compose service and
  `specs/sched-audit.md`;
- `specs/sched-tick.md` (its consumer list), `docs/scheduled-work.md`.

**The plugin:**
- ID `weekly-audit`, Listens `sched.weekly.tick`.
- DefaultEnabled **true**, because it runs today.
- One setting, `anchor`: an enum of weekday names, defaulting to the
  weekday `cmd/sched-audit` uses today.
- Handle builds the same Spec and calls `env.Enqueue`. The id
  `audit-weekly-<week>` is idempotent.

**The old `sched.weekly` queue** loses its only consumer:
1. Check what is in it with `jarvis-mq depth sched.weekly`.
2. Delete it live: `jarvis-mq delete sched.weekly`.
3. Remove it and its binding from `rabbitmq/definitions.json`. No broker
   restart is needed, because it is already gone live.

`sched.hourly` and `sched.daily` have no consumer either. List that in
the PR as a follow-up; do not change them here.

**Check:** `go test ./internal/plugins/... ./specs/`.

**Deploy:** `docker compose build plugind && docker compose up -d plugind && docker compose rm -sf sched-audit`.

**Verify live:**
1. `jarvis-mq event sched.weekly.tick`.
2. plugind logs either `weekly-audit: enqueued audit-weekly-<week>` or
   `… exists`. Both pass, because the id is idempotent.
3. `jarvis-jobs show audit-weekly-<week>` finds the job.
4. `/plugins` shows weekly-audit with handled ≥ 1.

### plg-11 — migrate review-sweep's merge listener → plugin `review-settle` (now) (driver: local)

**Files:**
- new `internal/plugins/reviewsettle/reviewsettle.go`, with a test;
- the registry;
- new `specs/plugin-review-settle.md`;
- `cmd/review-sweep/main.go`: stop starting the listener;
- delete `cmd/review-sweep/mergelistener.go`;
- `specs/review-queues.md`;
- plugind's compose service: the extra env and mounts the settler needs,
  as review-sweep has them (`JARVIS_REVIEW_CFG`, the config mount from
  the deploy tree).

**The plugin:**
- ID `review-settle`, Listens `github.pull_request`.
- DefaultEnabled **true**.
- Handle runs `githubevent.Parse` and skips the event unless it is
  closed and merged. Then it does exactly what `mergelistener.go` does
  today: `reviewmerge.ShouldSettle` → `Settler.Settle`.

**Cut over in this one PR and its deploy**, so the two listeners never
run at the same time. After the deploy, run
`jarvis-mq delete review-merge-github` to remove the old queue and its
broken dead-letter args.

**Check:** `go test ./internal/plugins/reviewsettle/ ./cmd/review-sweep/ ./specs/`,
using the plg-9 merged-PR fixture.

**Deploy:** `docker compose build plugind review-sweep && docker compose up -d plugind review-sweep`.

**Verify live:**
1. Replay the merged fixture for a PR that has no review record:
   `jarvis-mq event github.pull_request --body-file internal/githubevent/testdata/pr-merged.json`.
   plugind logs `review-settle: #<n> no review record, skip`.
2. On the next real merge of a reviewed PR, plugind logs a settle. Note
   that PR's number on the card's Plane item.

### plg-12 — plugin `review-bot`: the trigger (first new plugin) (driver: local)

**Files:**
- new `internal/plugins/reviewbot/reviewbot.go`, with a test;
- the registry;
- new `specs/plugin-review-bot.md`;
- `specs/review-queues.md`: a new producer of review requests.

**Behaviour.** The manifest is as in "Plugin 1" above.

For `github.pull_request`:
1. `githubevent.Parse`.
2. Apply the filters: action, draft, repo, fork, author, label.
3. Load the PR's record (`reviewstate.Load`). If `Rounds ≥ max_rounds`:
   DM Nathan once, then stop. Remember the DM in the marker file
   `<data>/plugins/review-bot/capped-<pr>`.
4. Call `reviewrequest.RequestReview(ctx, number, headRef, reviewer, "",
   headSHA)`, the same call `!review` makes
   (`cmd/jarvis-chat/review.go:112-136`). An empty job id back means
   "already in flight at this head"; log it as `dup`.

For `github.pull_request_review` and `sched.hourly.tick`: log and return
nil. rb-plan-1 fills these in.

Every skip logs one line with its reason (draft, fork, author, label,
dup, cap); the live check reads these lines. rb-plan-1's cards extend
this package and must not add a second trigger.

**Check:** `go test ./internal/plugins/reviewbot/`, with a fixture table
and a fake reviewrequest:

| case | expected |
|---|---|
| draft | skip |
| fork | skip |
| unknown author | skip |
| ready_for_review by Nathan219 | one RequestReview |
| `Rounds` = 3 | no request, one Notify; a second event sends no second Notify |

**Deploy:** rebuild plugind.

**Verify live.** This runs a Sonnet review, named here as the opt-in.
1. Switch review-bot on at `/settings` (reviewer sonnet).
2. Replay `ready_for_review` for this plan's own PR at its current head
   SHA: copy the fixture to a temp file, edit in the number and SHA, and
   publish it with `--body-file`.
3. plugind logs `review-bot: #<n> requested (sonnet)`. The review record
   shows it, and jarvis-review-sonnet picks it up.
4. Replay it again: plugind logs `dup`.
5. Switch the bot off again, unless Nathan has said to keep it on.

### plg-13 — `internal/msgboard`: channels, posts, presence, claims (driver: local)

**Files:** new `internal/msgboard/` with `channel.go`, `store.go`,
`claims.go`, `claims.lua` (embedded), and `msgboard_test.go` (miniredis,
which runs Lua).

**Channels:**
- `Normalize(s string) string`: `[a-z0-9-]`, dashes collapsed, at most
  60 characters.
- `EpicChannel(group string)` and `TaskChannel(jobID string)`.
- `ChannelsFor(sp agentjob.Spec, joined, soloGroups []string) []string`:
  the task channel, plus `epic-<Group()>` under the rule in "Channels and
  posts", plus the joined channels.

**Posts:**
```go
type Post struct {
    ID, Channel, Kind, From, Job, Model, Text, To, ReplyTo string
    Paths, Refs []string
    At          time.Time
}
```
with `PostFromEvent(queue.Event)` and `(Post) Event() queue.Event`.

**`Store`**, over `*redis.Client`:
- `Append(ctx, Post)`:
  - XADD `jarvis:board:<ch>` with MAXLEN ~1000, then EXPIRE 14 d;
  - ZADD `jarvis:board:channels` with the post time;
  - append to the JSONL under `<data>/board/`.
- `Since(ctx, ch, afterID string, n int) ([]Post, string)`.
- `Unread(ctx, job string, channels []string, maxBytes int) ([]Post, error)`:
  leaves out posts `From` the job itself.
- `Commit(ctx, job, ch, lastID)`: advances
  `jarvis:board:cursor:<job>:<ch>` (TTL 7 d).
- `Join`, `Leave`, `Joined(job)`: the set `jarvis:board:joined:<job>`.

**Presence:**
- `Touch(ctx, Presence)`: HSET, then EXPIRE 120 s, then ZADD into the
  members set of each channel. Skip the write when the last touch was
  under 30 s ago; keep the last-touch time in the hash and check it.
- `Present(ctx, ch) []Presence`.

**Claims:**
- `Claim(ctx, repo, job string, paths []string, reason, channel string, ttl time.Duration) ([]ClaimEntry, error)`
  runs the Lua script:
  1. read every field of `jarvis:board:claims:<repo>` and drop the
     expired ones;
  2. for each requested path, look for a live claim by another job where
     one path is a prefix of the other. A directory ends in `/`; a file
     path never does.
  3. If there is any conflict, return the conflicts and write nothing.
     Otherwise HSET every path with `expires = now + ttl`.
- `Release(ctx, repo, job string, paths []string)`: an empty `paths`
  releases all of the job's claims.
- `TouchClaims(ctx, repo, job, ttl)`.
- `List(ctx, repo) []ClaimEntry`.
- `Check(ctx, repo, job, path) (*ClaimEntry, error)`: returns the
  conflicting claim, or nil.

**Check:** `go test ./internal/msgboard/`. Cover:
- a prefix conflict in both directions;
- a job never conflicts with itself;
- expiry frees a path;
- claiming is all or nothing;
- unread leaves out the job's own posts and respects the cursor and the
  byte cap;
- the presence throttle;
- `ChannelsFor` with `chat-…` (no epic channel), with `plg-3`, and with
  an explicit `Epic`.

### plg-14 — `jarvis-mq board …` and `jarvis-mq claim …` (driver: local)

**Files:**
- `cmd/jarvis-mq/main.go` and a new `board.go`, with tests;
- `specs/jarvis-mq.md`;
- `docs/event-driven.md`: a new section, "Message board".

**Context for every command:**
- The job comes from `--job` or `$JARVIS_JOB_ID`.
- The identity comes from `MailboxIdentityFor(driver)`
  (`internal/agentjob/run.go:389`), or from `--from`.
- The repo slug and repo-relative path come from
  `git rev-parse --show-toplevel` in the cwd and from the worktree path
  `/var/lib/jarvis/trees/<slug>/<job>`. Fallback: the repo name from the
  remote.

**The switch.** Read `plugins.message-board.enabled` from
`settings.json`. If it is off, print `message board is off (dashboard
/settings)` and exit 0; the hook relies on this.

**Commands:**

| command | what it does |
|---|---|
| `board post [--channel C] [--kind post\|question\|answer\|result] [--to JOB\|identity\|all] [--reply-to ID] TEXT` | `PublishEventConfirmed(BoardEvent(...))`. The default channel is the job's epic channel, else its task channel. Prints the post id. |
| `board read [--channel C] [-n 20]` | |
| `board unread [--mark]` | |
| `board who [--channel C]` | |
| `board join C`, `board leave C` | |
| `board brief` | the round-prompt text, built in plg-17 |
| `board hook` | built in plg-16 |
| `claim add PATH... [--reason R] [--ttl 120m]` | `msgboard.Claim`. On conflicts: print each one (path, holder job, identity, reason, since) and exit 1. On success: publish `board.<epic channel>.claim`. |
| `claim release [PATH...]` | |
| `claim list [--all]` | |
| `claim check-staged` | runs `git diff --cached --name-only`; exits 1 on a path another live job has claimed |

**Check:**
- `go test ./cmd/jarvis-mq/` with miniredis and a fake publisher.
- Live, after plg-15: `jarvis-mq board post --channel test-plg14 "hello"`,
  then `jarvis-mq board read --channel test-plg14` shows it.

### plg-15 — plugin `message-board` (driver: local)

**Files:** new `internal/plugins/messageboard/messageboard.go`, with a
test; the registry; new `specs/plugin-message-board.md`.

**Manifest:**
- ID `message-board`.
- DefaultEnabled **false**; it is switched on after plg-19.
- Listens: `board.#`, `agent.*.done`, `agent.*.failed`,
  `github.pull_request`, `plane.*.update`.
- Settings:

  | key | type | default |
  |---|---|---|
  | `mirror_to_plane` | bool | true |
  | `mirror_kinds` | strings | `question,answer,result` |
  | `claim_ttl_minutes` | int 10–1440 | 120 |
  | `hook_max_bytes` | int 1024–16384 | 4096 |
  | `claim_ignore` | strings | `notes/` |
  | `solo_groups` | strings | `chat` |

**Reactions:**
- **`board.*.*`:**
  1. `msgboard.Append`.
  2. If the kind is mirrored, call `BoardComment(ref, planetask.CommentPrefix
     + "board · <from> (<job>): <text>")`. The ref is the epic's Plane
     ref (the job's `Epic`, when it is a Plane ref such as `PLG-1`) or
     the job's board item (the lookup boardnote uses for a job). No ref
     means no mirror.
  3. If `To` is a job in status `waiting` whose wait list includes
     `board`, call `env.Wake(job, "board:<post id>")`.
- **`agent.<job>.done|failed`:** `Release(repo, job, nil)` in every repo
  where that job holds claims, then leave its channels.
- **`github.pull_request` closed:** find the job whose `Branch` equals
  the head ref (scan the store; expect one match), then release its
  claims.
- **`plane.<item>.update`:** if a channel's Plane ref is that item,
  `Append` a post from `nathan` with the comment text. First read
  `internal/planetask` to see whether the update carries the comment
  text and author. If it does not, skip this reaction and say so in the
  PR. Also ignore any text that contains `board · `, a second guard
  against echo.

**Check:** `go test ./internal/plugins/messageboard/`, with a fake Env
and miniredis:
- a question → appended, and one BoardComment with the prefix;
- a plain `post` → no comment by default;
- a waiting addressee with a `board` wait → Wake;
- done → claims released;
- a Plane update → a post from nathan;
- a Plane update whose text contains `board · ` → ignored.

**Deploy:** rebuild plugind.

**Verify live:**
1. Switch the plugin on.
2. `jarvis-mq board post --channel test-plg15 "hi"`.
3. Within 2 s, `jarvis-mq board read --channel test-plg15` shows it.
4. Switch the plugin off again until plg-19.

### plg-16 — mid-round delivery: `jarvis-mq board hook` and `scripts/board-hook.sh` (driver: local)

**Files:**
- `cmd/jarvis-mq/board.go` (`hook`), with tests;
- new `scripts/board-hook.sh`;
- `.claude/settings.json`;
- `docs/event-driven.md`, `specs/jarvis-mq.md`.

**`scripts/board-hook.sh`**, in full:
```bash
#!/usr/bin/env bash
# board-hook.sh — message board: posts mid-round, presence, file claims (plan plg-16).
# Fails open: anything but a deliberate block (exit 2) lets the tool run.
[[ -n "${JARVIS_JOB_ID:-}" ]] || exit 0
command -v jarvis-mq >/dev/null || exit 0
timeout 3 jarvis-mq board hook
rc=$?
[[ $rc -eq 2 ]] && exit 2
exit 0
```

**`jarvis-mq board hook`** reads the hook JSON on stdin
(`hook_event_name`, `tool_name`, `tool_input`, `cwd`,
`stop_hook_active`). On any internal error it prints nothing and exits 0.

**PreToolUse, every tool:**
1. `Touch` presence (throttled) and `TouchClaims`.
2. `Unread`, capped at `hook_max_bytes`. If there is anything, print
   ```
   {"hookSpecificOutput":{"hookEventName":"PreToolUse","additionalContext":"Message board (<channel>): <from> (<job>) [<kind>, id <id>]: <text> … Reply: jarvis-mq board post --reply-to <id> \"...\""}}
   ```
   and `Commit` the cursor.

**PreToolUse, `Edit|Write|MultiEdit|NotebookEdit`:**
1. Take the path from `tool_input.file_path` (or `notebook_path`).
2. If it is not in a repo, or is under `claim_ignore`: allow.
3. Run `Check`. If another live job has claimed it, write this to stderr
   and exit 2:
   ```
   <path> is claimed by job <job> (<identity>, "<reason>", since <t>). Do not edit it. Ask: jarvis-mq board post --to <job> --kind question "..."
   ```
4. Otherwise `Claim` the file (ttl `claim_ttl_minutes`) and allow.

When an unread message and a block both apply, the block's stderr
includes the messages.

**Stop:** if there is an unanswered `question` to this job or to `all`
(no later post from this job with `reply_to` = its id), and
`stop_hook_active` is not set, write the questions to stderr and exit 2.

**`.claude/settings.json`:** add `bash scripts/board-hook.sh` as a
PreToolUse hook (no matcher) and as a Stop hook, after the owner-message
hook.

**Check:**
- `go test ./cmd/jarvis-mq/ -run Hook`: stdin fixtures for each branch,
  including "Redis down → exit 0, no output" and "plugin off → exit 0, no
  output".
- `bash -n scripts/board-hook.sh`.
- `echo '{}' | JARVIS_JOB_ID= bash scripts/board-hook.sh; echo $?` prints
  `0`.

The live check is in plg-19.

### plg-17 — the BOARD section in the round prompt; the pre-commit claim check (driver: local)

**Files:**
- `internal/agentjob/run.go`: next to the MAILBOX section (`:443-455`),
  with the same 15 s timeout pattern as `:408-425`; with a test;
- `cmd/jarvis-mq/board.go` (`brief`);
- new `scripts/git-hooks/pre-commit`;
- `runtime/worktreestore/worktreestore.go`;
- `specs/jarvis-jobs.md`, `specs/jarvis-worktree.md`.

**`jarvis-mq board brief --job <id>`.** It prints nothing when the
plugin is off. Otherwise it prints:
- the header `BOARD (message board: channels <list>)`;
- up to 10 of the latest posts, with unread ones marked; then it runs
  `Commit`;
- who is here;
- live claims by other jobs in this repo;
- these four lines:
  ```
  Post: jarvis-mq board post "..." (--kind question --to <job> to ask one bot)
  Claim before editing a shared area: jarvis-mq claim add <path>/ --reason "..."
  Edits to files another job claims are blocked; ask the holder on the board.
  Waiting for an answer: jarvis-jobs yield --wait-on board ... (a reply addressed to you wakes you)
  ```

**`Runner.Prompt`** inserts the brief after MAILBOX.

**`scripts/git-hooks/pre-commit`:**
```bash
#!/usr/bin/env bash
[[ -n "${JARVIS_JOB_ID:-}" ]] || exit 0
command -v jarvis-mq >/dev/null || exit 0
exec jarvis-mq claim check-staged
```

**Install the git hook through the bare mirror's config.**
`worktreestore` runs this once per create:
`git -C /var/lib/jarvis/repos/<slug> config core.hooksPath scripts/git-hooks`.
- It is idempotent.
- The relative path resolves inside each worktree.
- A branch that does not have the directory yet simply has no hook.
- First check `git config --get core.hooksPath` on the mirror. If it is
  already set to something else, stop and ask on the Plane item.

**Check:**
- `go test ./internal/agentjob/ ./cmd/jarvis-mq/ ./runtime/worktreestore/`;
- `bash -n scripts/git-hooks/pre-commit`.

**Deploy:** install jarvis-jobs, jarvis-mq (`scripts/install_mq.sh`) and
jarvis-worktree, using the install commands their specs name. Then run
`agent-run-restart`.

### plg-18 — dashboard `/channels` (driver: local)

**Files:**
- new `internal/dashboard/channels.go`, `templates/channels.html`, with
  tests;
- `dashboard.go`: the routes, and a nav link in the shell;
- `specs/dashboard.md`.

**Routes:**

| route | what it does |
|---|---|
| `GET /channels` | the page |
| `GET /api/channels` | channels by last post: name, last post time, members present, claim count |
| `GET /api/channels/{ch}?after=<id>` | posts after the id, present members, claims tied to this channel |
| `POST /api/channels/{ch}/posts` | owner only. Takes `{"text","to","kind"}` and sends it with `PublishEventConfirmed` as `from: nathan` |
| `DELETE /api/claims?repo=&path=` | owner only. `msgboard.Release` for the holder, then publishes `board.<ch>.release` with `by: nathan` |

**The page:**
- polls `?after=` every 3 s;
- shows times with moment, in the viewer's time zone;
- links job ids to the job page, and Plane refs to
  `http://111.1.2.222:8088/jarvis/browse/<ref>`;
- uses LAN links only;
- when the plugin is off, says so and shows the history read-only.

**Check:** `go test ./internal/dashboard/` (miniredis).

**Deploy:** rebuild the dashboard.

**Verify live:** `http://111.1.2.27:8080/api/channels` (owner session)
lists `test-plg15`, and the page renders it.

### plg-19 — live end to end: two bots, one epic (driver: local)

No new code, unless the check finds a bug. Fix a bug in this card's PR,
or in a fix card.

1. Switch `message-board` on at `/settings`.
2. Add two jobs in one epic with `jarvis-jobs add`. Use the flag or Spec
   field that sets `Epic`, for example `PLG-1`.
   - **Job A**, `driver sonnet`: "Claim `docs/plg19-scratch/`
     (`jarvis-mq claim add docs/plg19-scratch/ --reason plg-19`), write
     `docs/plg19-scratch/a.md`, keep working in small steps until the
     board brings you a question, answer it, then finish without a PR."
   - **Job B**, `driver local`: "Try to write
     `docs/plg19-scratch/b.md` (expect a block). Ask the holder on the
     board who owns it, wait for the answer with
     `jarvis-jobs yield --wait-on board`, then finish without a PR."

   Sonnet is named here as the cloud opt-in.
3. **It passes when all of these hold:**
   - B's transcript shows the Write blocked, naming A's claim.
   - A's transcript shows B's question arriving as injected context
     **during** its round, not at its start.
   - A's answer wakes B.
   - `/channels` shows both bots, the claim and the thread.
   - The PLG-1 item on Plane shows the mirrored question and answer.
   - After both jobs end, `jarvis-mq claim list` shows no claim by A
     (released by `agent.<A>.done`).
4. If everything passes, leave the switch on. Record the result on
   PLG-1 and in the PR.

### Later: listed, not scheduled

### plg-20 — errq → plugin `error-queue` (driver: local)

**Start only after** the plg-8 events have run for a week. Until then
the producers keep their in-process `Report` call.

1. errq's producers publish `job.<x>.failed` or `agent.<job>.failed`,
   with confirm and with the redacted report in Data.
2. A plugin, `error-queue`, listens to those and to `sched.hourly.tick`
   (which replaces the switchboard's sweep hook), and calls the existing
   `internal/errq` core.
3. The settings `error_queue_enabled`, `error_fixer` and
   `error_wait_minutes` move into the manifest: the switch, a `fixer`
   model field, and `wait_minutes` (int 5–1440). The stored values are
   copied once into `plugins.error-queue`, and the hand-written settings
   section is removed.
4. Add `specs/plugin-error-queue.md`, and update the specs of the five
   producers.

### plg-21 — plugin `router`: the DeepSeek borrow (driver: local)

- Listens to `board.*.post` where `from=nathan` and `to` is empty.
- **Rules first.** A message that starts with `do:` or `fix:` becomes an
  `Enqueue` of a job with the channel's epic and the text as its
  instructions. The router replies on the channel with the job id.
- **Anything else** goes to the `llm.small` capability, which classifies
  it as task, question or chat. For a question, the router answers from
  the channel log.
- It never creates more than `max_jobs_per_hour` jobs.
- Settings: DefaultEnabled false, `max_jobs_per_hour` 3, `driver` (enum,
  default local).

### plg-22 — plane-bridge fit-check and label sync → plugin `plane-labels` (driver: local)

First, a change to models.yaml has to become an event: `jarvis-deploy-apply`
publishes `config.models.changed` on merge. Then the label sync and the
fit-check comment logic move out of `internal/bridge`. The webhook
intake and the outbox syncer stay in plane-bridge.

### plg-23 — small leftovers (driver: local)

- **repo-refresh-listener:** redeclare `repo-refresh-github` with the
  standard DLX args, so its rejects reach `dead`. This needs a delete
  and a redeclare, because declaring with different args fails with
  PRECONDITION_FAILED.
- **Loop-driver delivery:** the message-board plugin posts addressed
  posts into a `driver=loop` task through loopd's
  `POST /v1/tasks/{id}/messages` (`docs/plugin-contract.md`).
- **Per-job owner inbox:** owner messages become board posts to the job.
  This fixes "the first parallel session drains every message".

## Decisions taken in this plan (say so if you disagree)

- **One shared host, `plugind`**, not one service per plugin.
- **A disabled plugin drops its events.** It does not queue them for
  later; a tick reconcile covers what matters.
- **Default switches.** The review bot and the message board start
  **off**. weekly-audit, review-settle and echo start **on**, because
  they replace or probe behaviour that runs today.
- **Claims block edits.** They are hard blocks, repo-wide, with `notes/`
  excluded.
- **errq moves later, not now.**
- **The board's channel is RabbitMQ** (`events`, `board.<channel>.<kind>`).
  Redis is the read model, cursors, presence and claims. One plugin
  writes the log.
