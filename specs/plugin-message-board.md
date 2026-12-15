---
id: plugin-message-board
name: Message board plugin
summary: The board's one writer — appends posts, mirrors them to Plane, wakes waiting jobs, releases claims when a job or its PR ends.
group: plugins
kind: plugin
status: disabled
plugins: [message-board]
health: http://plugind:9120/plugins/message-board/health
docs: [docs/plugins.md]
depends_on:
  - to: plugind
    why: "the host that runs it (queue plugin.message-board, the switch, the delivery)"
  - to: rabbitmq
    why: "plugin.message-board bound to events on board.#, agent.*.done|failed, github.pull_request, plane.*.update"
  - to: redis
    why: "the msgboard store: the channel streams and the file claims (Env.Redis)"
  - to: jarvis-jobs
    why: "Env.Job and the store scan the PR-close and Plane-item reactions need"
  - to: plane-bridge
    why: "mirrored board comments queue in the board outbox; plane-bridge delivers them to Plane"
---

## Purpose

Message board (plg-15, `docs/work-board/plugins-plan.md`) is the one
writer of the board log. It consumes `board.#` posts and appends each to
`internal/msgboard` (the Redis stream + the JSONL record), mirrors
mirrored kinds to the Plane item the job belongs to, wakes jobs that are
waiting on a board post addressed to them, and releases a job's claims
when its job ends (`agent.<job>.done|failed`) or when its PR closes
(head-branch match). It also listens on `plane.*.update` to turn a human
Plane comment into a board post — but only when the update carries both
the comment text and its author; `planetask.Event` carries the text and
no author field today, so per the plan card that reaction skips and
logs rather than inventing a fetch.

## Interfaces

- Listens on five patterns (the host binds the durable
  `plugin.message-board` queue to the `events` exchange): `board.#`,
  `agent.*.done`, `agent.*.failed`, `github.pull_request`,
  `plane.*.update`. The two-segment `board.<channel>` form is accepted
  as a post on that channel.
- Writes the board through `internal/msgboard` (`Append`, `Release`,
  `Leave`) — Redis stream per channel plus the JSONL record under the
  job data dir.
- Mirrors by calling `Env.BoardComment(ref, text)` (the board outbox;
  plane-bridge delivers). The mirrored text carries the echo mark
  `board · <from> (<job>): `, which the plane reaction drops coming back.
- Wakes by calling `Env.Wake(job, "board:<post-id>")` for a job in
  status `waiting` whose wait list includes `board` or `board:*`.
- Health: `GET http://plugind:9120/plugins/message-board/health`.

## Configuration

Six settings, declared in the manifest (the plan card's six):

| Key | Type | Default | What it is |
|---|---|---|---|
| `mirror_to_plane` | bool | true | mirror board comments to the job's Plane item |
| `mirror_kinds` | strings | question, answer, result | kinds mirrored (post and claim stay board-only) |
| `claim_ttl_minutes` | int 10–1440 | 120 | intended claim lifetime; the shipped store expires on its own fixed TTL, so this is declared for the dashboard and enforced here once the store takes it |
| `hook_max_bytes` | int 1024–16384 | 4096 | hook-sourced post text (a Plane comment) truncated to this many bytes |
| `claim_ignore` | strings | notes/ | path prefixes never claimed (the shared append-only notes/) |
| `solo_groups` | strings | chat | groups whose jobs skip the shared epic channel |

`DefaultEnabled` **false** — the plugin is switched on at the plg-19
live run, not before, which is why this spec's status is `disabled`.
`Concurrency` 1: the plugin is the single writer of the log and in-order
delivery is what keeps the JSONL record chronological.

## Data

- The board itself: Redis streams (`msgboard`) plus the JSONL record
  under `agentjob.DataDir()`. Channels are `task-<job>` and
  `epic-<group>`, normalized to routing-key-safe names.
- No other store; the job store is read (Env.Job, the scan), never
  written.

## Deploy

- Ships inside the `plugind` image, registered in
  `internal/plugins/registry.go` (`messageboard.New()`); no deploy of
  its own.
- Cutover: none — nothing is replaced; this is the board's first writer.
  The live switch-on is the plg-19 card (settings section on
  `/settings`, then the switch), after which claims and posts start
  landing.

## Verify live

Once switched on (plg-19), from the host:

```sh
jarvis-mq event board.test-epic.post --data from=nathan text="hello" --data job=<a-waiting-job>
jarvis-mq tail events 'board.#' -n 5      # the post routed
# the plugin appends it (msgboard JSONL / Redis stream), mirrors it to
# the job's Plane item, and wakes the job if it waits on "board"
```

A job ending (`agent.<id>.done`) releases its claims in its task and
epic channels; closing its PR (head-branch match) releases them again.

## Failure modes

- Errors are returned only while nothing has happened yet (a bad routing
  key, an undecodable body, a failed append): the host retries those.
  Once the post is on the board, mirror and wake failures are logged,
  not returned — a retry would duplicate the append.
- The Plane-comment reaction is inert today by design: `planetask.Event`
  has no author field, so every `plane.*.update` logs
  `skipping Plane update reaction` and does nothing. The text+author
  path is implemented and tested for the day the bridge adds the field —
  a skipped reaction is not an error to chase.
- Our own mirror coming back around a Plane webhook is dropped by the
  echo mark (the second guard; the first is `planetask.CommentPrefix`,
  which the bridge already filters).
- A PR close matching two jobs on one branch logs a warning and settles
  on the first — two live jobs on one head branch is the anomaly worth
  seeing.
- As with every plugin, a panic is recovered per delivery and repeated
  failures trip the breaker (health 503) — the board stops accepting
  posts rather than corrupting the log's order.