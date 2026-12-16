# Plugin contract

The contract between the loopd daemon and its plugins. Everything loopd
offers a plugin is on its loopback HTTP listener: the REST API and the
event stream.

> This is **loopd's** plugin contract — a separate process talking to the
> loop daemon over HTTP. It is not the bus plugins described in
> [docs/plugins.md](plugins.md) and running inside **plugind**; the two
> kinds of plugin are unrelated apart from the name.

## What a plugin is

A plugin is a separate process on the box. Its only interface to loopd is
the HTTP API and the event stream — there are no in-process hooks (loopd
does not load plugin code, and a plugin cannot register a callback inside
the daemon), no direct access to the loop's store (jobs, states,
snapshots), and no access to the work queues. A plugin sees loopd's state
only through the GET endpoints and acts on it only through the API.

A plugin authenticates with the daemon's bearer token (see
[Authentication](#authentication)).

## Connecting

The base URL is `http://127.0.0.1:9110` — the listen address loopd serves
on, from its config (`loopd.listen`, `:9110` by default). The `LOOPD_ADDR`
environment variable overrides the configured address: a daemon started
with `LOOPD_ADDR` set listens there instead, so point the plugin at that
address.

`GET /healthz` is unauthenticated and answers `200` while the daemon is
up. Probe it before connecting — it is the cheap check that loopd is
there before the first authenticated call.

## Authentication

Every request carries the daemon's bearer token:

```
Authorization: Bearer <token>
```

The token is the content of the 0600 file the daemon reads at startup
(`loopd.token_file`, `/run/loopd/token` by default). `api.LoadToken`
refuses a file whose mode has any group or other bit set
(`mode&0o077 != 0`): a group- or world-readable token file is a leak, so
the daemon will not start with one.

Only `/healthz` and `/metrics` pass without a token — the liveness probe
and Prometheus scraping must work unauthenticated. Every other path and
method, GET included, answers `401 {"error":"unauthorized"}` with a
missing or wrong token. The comparison is constant-time.

## HTTP API

Every route the daemon serves, in the order the plugin uses them. Each
behaviour below is what the code does (the route table in
`runtime/api/server.go`; the request bodies in `runtime/api/write.go`
and `runtime/api/approvals.go`).

### `GET /healthz`

200 and the text `ok` while the daemon is up. No auth — the liveness
probe.

### `POST /v1/tasks`

The body is a `TaskRequest`: `title`, `instructions`, `branch`,
`workspace`, `acceptance` (a list) and `depends_on` (a list). When the
request names no branch the daemon generates `loop/<new id>` — the id it
is about to create — and cuts the task's worktree from the repo's HEAD;
the worktree's path is recorded as the task's `workspace`. 409 when the
branch is already used by a live job — a job that is not done, failed,
skipped or parked — or checked out in a worktree the store does not
know. 400 on a bad body or empty `instructions`. Success answers 201
with the new task id: `{"id": ...}`.

### `GET /v1/tasks/{id}`

One job's spec, state and ops as JSON: `{"job": ..., "ops": [...]}` —
the Job carries the spec and the state together, and a job without ops
answers an empty `ops` list. An unknown id is 404
`{"error":"not found"}`.

### `GET /v1/tasks/{id}/messages` and `POST /v1/tasks/{id}/messages`

The job's conversation log. GET answers the log as a JSON array — an
empty array for a job with no log yet; an unknown job is 404. POST takes
`{"text": ...}` and appends it to the log as a user message — the same
shape the instructions were recorded with; it answers 200 with the
message's `seq`. 400 on a bad body or empty `text`; 404 for an unknown
job.

### `POST /v1/tasks/{id}/cancel`

Stop the job: it cancels the job's running ops and lands it in its
then-state. The optional body is `{"then": "stop" | "pause" |
"restart"}`; an empty body is a plain stop. stop parks the job, pause
leaves it paused, restart re-queues it ready — and the same cancel
cascades to every descendant in the task tree. A job that is already
stopped or finished is a 200 no-op. The answer is `{"id": ..., "status":
...}`. An unknown id is 404; an unknown `then` is 400.

### `POST /v1/tasks/{id}/approvals`

The decision on a parked approval. The body is an `approvalRequest`:
`approval_id`, `hash` (the approval's stored hash — the exact call it
covers), `decision` (`approve` or `deny`), `note` and `decided_by`. 200
`{"changed": true}` on a new decision — the loop acts on it and the
event stream gets an `approval.decided`; 200 `{"changed": false}` when
the approval already carried a decision. 400 on a bad body, a missing
`approval_id`, a wrong decision or a hash mismatch; 403 when
`decided_by` is of the form `discord:<id>` and the id is not the
configured owner — the bearer token is the owner identity, and it cannot
speak as someone else; 404 for an unknown job or approval; 409 after the
task lapsed (the job ended).

### `GET /v1/tasks/{id}/approvals`

The job's approvals as a JSON array — an empty array for a job with none
yet; an unknown job is 404.

### `GET /v1/state`

The daemon's runtime state: `{"draining": ..., "running_ops": [...],
"jobs": {...}}` — the draining flag, the ops running now (one
`{"job": ..., "op": ...}` each, sorted by job then op), and the job
counts by status.

### `GET /v1/overview` and `GET /v1/waiting`

The data behind the UI pages. `/v1/overview` answers one object: the
warm slots (`{"slot": ..., "job": ...}`, sorted by slot id), the
waiting counts per reason (`operation`, `approval`, `model`, `child`,
`user`), the next ready loop jobs (at most five: `id`, `title`,
`priority`), the models the engine serves (`name`, `slot`), and the
current alerts (`level`, `text`, `since`). `/v1/waiting` answers the
waiting page: one group per wait reason in that same fixed order — empty
groups included — each with its tasks (`id`, `title`,
`waiting_since`, the whole seconds waited, and the saved context
`snapshot`, or null).

### `POST /v1/drain`

Begin a clean shutdown: the daemon stops accepting new work and lets
the running work finish. It answers at once — it does not wait for the
running ops — with `{"draining": true, "running_ops": [...]}`. A daemon
without a drainer wired answers 503.

### `GET /metrics`

The loop's Prometheus metrics, no auth.

Every string in every response — every JSON field, including the ones
inside raw request text the daemon echoes back, such as an approval's
request — is redacted by the same `runtime/redact` Redactor the event
stream runs its data through, so a plugin never sees a raw secret.

## Event stream

The daemon's event stream is `GET /v1/events`: the broker's events
(`runtime/api/broker.go`) served as server-sent events
(`runtime/api/sse.go`). The broker assigns each event the next id and
fans it out to its subscribers; the handler writes each event to the
client as it arrives and flushes after every one.

### Wire format

`GET /v1/events` answers `Content-Type: text/event-stream` and
`Cache-Control: no-cache`. Each event is exactly
`id: <ID>\nevent: <Type>\ndata: <json>\n\n` — the broker's id, the
event's type, and its Data as JSON — and the handler flushes after
every event, so events reach the client one at a time. An event
without a payload writes `data: null`.

### Ids

One global counter lives in the Broker, shared by every event type:
ids start at 1 and increase by one per published event, strictly
increasing across all types. A gap in the ids you received means this
subscriber dropped an event — its buffer was full — not that the
daemon skipped one: the id is assigned when the event is published,
before the fan-out, and is never reused or renumbered.

### Delivery

Delivery is at-most-once per subscriber. The publisher never blocks: a
subscriber whose buffer (64 events) is full drops the event, and the
loop does not stop for a slow client. There is no replay, no
backfill and no catch-up — a fresh subscription sees only events from
the moment it connects, and an event dropped for one subscriber is
gone for that subscriber. A plugin that may miss events must
reconcile through the GET endpoints (`/v1/state`, `/v1/tasks`, the
approvals routes) or be correct about the events it skips.

### Redaction

Every event's Data is re-marshalled through the Redactor — the same
`runtime/redact` Redactor the API responses pass through — before it
is written, so the stream never carries raw secrets. Data that is not
valid JSON is a publisher bug; the handler ends the stream rather
than write it.

### Lifecycle and reconnection

The stream ends when the client goes away or the daemon shuts down.
A robust plugin reopens the stream and reconciles its state through
the GET endpoints — nothing is replayed for the time it was
disconnected. The Discord approver (`internal/approver`) is the
worked example: when its stream drops (the daemon restarted), it
waits 2 seconds and re-follows.

### Event catalog

One line per event type the current code publishes, derived from the
`Broker.Publish` call sites in `cmd/loopd/main.go`, `runtime/loop/`
and `runtime/api/`. The data shown is the event's Data payload, as
written in the `data` line; the set grows with later milestones.

| type | fires | example data |
| --- | --- | --- |
| `op.progress` | the runner reports progress on a job's op | `null` |
| `op.done` | a job's op finished | `{"status":"ok"}` |
| `tick` | a scheduler tick finished after doing work | `null` |
| `queue` | a queue write changed the ready order (`POST /v1/queue/order`, `DELETE /v1/queue/order`) or one job's place (a task hold, release or priority write) | `null` |
| `model` | a model was suspended through the API (`POST /v1/models/{id}/suspend`) | `"qwen3.8-27b"` (the model id) |
| `model.suspended` | the loop suspended its model for a swap window | `{"model":"qwen3.8-27b"}` |
| `model.resumed` | the loop resumed its model | `{"model":"qwen3.8-27b"}` |
| `chat.preempt` | a chat job preempted a running job | `{"job":"...","slot":"1","class":"..."}` |
| `approval.requested` | the loop parked a job on the owner's approval | `{"job":"...","approval_id":"...","hash":"...","summary":"shell: curl ..."}` |
| `approval.reminder` | a parked approval's reminder deadline came due | as `approval.requested` |
| `approval.decided` | an approval was decided through `POST /v1/tasks/{id}/approvals` | `{"status":"approved"}` (or `"denied"`) |

### Forward compatibility

A plugin MUST ignore event types it does not understand: the stream
carries whatever the daemon publishes, and publishing a new type must
not break old plugins. Treat the catalog above as the current set,
not a closed one.

## Worked example: the Discord approver

The Discord approver (`internal/approver/approver.go`) is the
contract's worked example: it talks to loopd through nothing but the
HTTP API — one subscription to `GET /v1/events` and one kind of
write, `POST /v1/tasks/{job}/approvals`. A numbered walkthrough of
the file, one step per number; each step names the contract rule it
exercises.

1. **Identity.** The `Approver` holds `LoopdURL`, `Token`, `OwnerID`,
   a `Sender` and `LinkBase`; the token is the plugin's identity
   ([Authentication](#authentication)). It goes on every request the
   approver makes — the stream subscription and the decision POST —
   and it is the owner's identity: the daemon will not accept a
   decision spoken for anyone but its bearer.
2. **Follow.** `follow` opens `GET /v1/events` with the bearer token
   and reads the frames per the [wire format](#wire-format): each
   event arrives as `id`, `event` and `data` lines closed by an empty
   line, flushed to the client one at a time. The scanner tracks the
   frame's `event:` and `data:` lines; the `id:` line is not consumed
   — the approver checks no gaps, because it acts on exactly two
   types and a missed frame only means the owner is not prompted.
3. **Filter.** A frame acts only when its type is
   `approval.requested` or `approval.reminder`; every other type is
   ignored — [forward
   compatibility](#forward-compatibility) in practice. The data line
   is the same gate: data that is not JSON, or whose `job` field is
   empty, is treated as an event of another kind and skipped, so a
   new event type with a new payload shape cannot break the approver.
4. **Ask.** `Send.Ask` posts the frame's `summary` — the stream's
   data, already passed through the daemon's
   [redactor](#redaction) — with the two buttons `Approve` and
   `Deny` to the owner (when `LinkBase` is set, a link to the task's
   page is appended). `Ask` answers with the pressed choice and the
   Discord id of who pressed it, and a press by anyone but `OwnerID`
   is ignored: only the owner's answer counts — the plugin-side half
   of the daemon's own `decided_by` rule.
5. **Decide.** On the owner's press, `decide` POSTs
   `/v1/tasks/{job}/approvals` with the event's `approval_id` and
   `hash`, `decision` `approve` or `deny`, and `decided_by`
   `discord:<OwnerID>` ([POST /v1/tasks/{id}/approvals](#post-v1tasksidapprovals)).
   The hash binds the decision to the exact call the approval covers
   — a mismatch is 400 —, a `decided_by` id that is not the owner is
   403, and a second decision on the same approval is idempotent:
   `{"changed": false}`.
6. **Reconnect.** `Run` loops: when the stream ends in error it waits
   2 s and follows again; a clean end — the stream closed without
   error, the broker closed — stops the run ([Lifecycle and
   reconnection](#lifecycle-and-reconnection)). Nothing is replayed
   for the disconnected time ([Delivery](#delivery)); the approver
   tolerates the gap because a missed `approval.requested` only means
   the owner is not prompted — the approval stays parked and can
   still be decided through the API.
