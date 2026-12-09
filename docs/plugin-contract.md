# Plugin contract

The contract between the loopd daemon and its plugins. Everything loopd
offers a plugin is on its loopback HTTP listener: the REST API and the
event stream.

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
