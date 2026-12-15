# plugin-contract-adoption — the contract is sound, its reference implementation isn't one, and it has drifted

Read `docs/plugin-contract.md` (289 lines) against the code that implements it
(`runtime/api/`, `runtime/plugin/`, `internal/approver/`, `cmd/loopd/`). Three
findings, in the order they matter.

## 1. The worked example is not a plugin — it is a goroutine inside the daemon

The contract's headline claim (line 9): *"A plugin is a separate process on the
box… loopd does not load plugin code, and a plugin cannot register a callback
inside the daemon."*

Its worked example breaks that claim. `internal/approver.Approver` is started
**inside** `cmd/loopd` — `cmd/loopd/main.go:1055-1073` builds an
`approver.Approver` and runs `go a.Run(ctx)` in the daemon's own process,
gated on `discord.approver`. It talks to loopd over HTTP (so it honours the
wire), but it is not a separate process, cannot be restarted independently, and
shares the daemon's config, credentials and lifecycle.

It is also **switched off**: `discord.approver` is absent from
`config/runtime.yaml`, and the default is false (`runtime/config/config.go:159-166`,
"Default false: approvals stay on the API until the owner opts in"). So the one
example the contract points at has never run on this box.

`docs/agent-loop.md:256-262` repeats both claims ("A plugin is a separate
process… The Discord approver is the reference implementation"), and
`specs/loopd.md:126-128` points at the doc. All three inherit the inconsistency.

## 2. The route reference has drifted — it says "every route" and covers 13 of 30

`docs/plugin-contract.md:52` claims *"Every route the daemon serves, in the
order the plugin uses them."* `runtime/api/server.go:159-188` registers **30**
`mux.HandleFunc` routes. The doc gives 11 `###` sections plus `/v1/events` and
`/v1/waiting` — 13 covered.

- **13 routes appear nowhere in the doc**: `POST /v1/tasks/{id}/hold`,
  `/release`, `/priority`; `GET /v1/history`; `GET /v1/connections`;
  `GET`+`POST /v1/config`; `GET`+`POST /v1/secrets`;
  `DELETE /v1/secrets/{name}`; `POST /v1/chat`; `POST /v1/models/{id}/resume`;
  `GET /v1/models/{id}/state`.
- **4 more are named only in the event catalog's "fires" column**, with no API
  section: `GET /v1/queue`, `POST`/`DELETE /v1/queue/order`,
  `POST /v1/models/{id}/suspend`. The doc cites routes it never describes —
  an internal contradiction a plugin author hits immediately.

The cause is ordinary drift: the doc last moved 2026-12-08 18:14 (M9.1d);
`runtime/api/server.go` last moved 2026-12-09 18:28 (secrets API, card m9-6l).
One day, three cards. The pin does not catch it — `runtime/plugin/plugin_test.go`
pins five behaviours (token guard, SSE wire format, redaction, approval round
trip, slow-subscriber drop) and **never walks the route table**, so adding a
route breaks no test and updates no doc.

## 3. Who would actually implement it — the real consumers are elsewhere

There are three genuine out-of-process clients on this box, and the contract
describes none of them:

| consumer | what it calls | in the doc? |
| --- | --- | --- |
| `internal/taskrunner/loopd_harness.go` (task-runner container) | `POST /v1/tasks`, polls `GET /v1/tasks/{id}` | yes, but never named as a client |
| `scripts/jarvis-swap` (bash, host) | `POST /v1/models/<id>/suspend`, `/resume`, `GET /v1/models/<id>/state` | **no** |
| `internal/models/slot.go` (chat/voice via `RuntimeURL`) | `POST /v1/chat` | **no** |

`runtime/web/client.go` is a full typed client of the whole API, but only
`cmd/loopd` imports it — it serves loopd's own `/ui/` pages, so it is not a
plugin SDK. `cmd/loopctl` is a CLI.

So the contract documents one consumer that is not a separate process and is
disabled, while the three that are separate processes are undocumented. That is
the adoption gap: nothing is wrong with the contract's *mechanics* (token,
redaction, at-most-once SSE are all real and tested) — what is wrong is that it
describes a world with one plugin that does not exist.

**Gaps a real second implementer would hit**, worth recording:

- **No stream resume.** `Last-Event-ID` appears nowhere in `sse.go` or
  `broker.go`. The doc correctly says a dropped subscriber must reconcile via
  the GET endpoints, but the only approvals GET is per-job
  (`/v1/tasks/{id}/approvals`) — so a plugin that missed an event must
  enumerate jobs first. The actual reconciliation path is the `approval` group
  of `GET /v1/waiting`, which the doc never says.
- **One token, no scopes.** Every consumer holds the same bearer token, and it
  is the owner identity: it can decide approvals, delete secrets and rewrite
  the config. There is no per-plugin identity or scope, even though
  `GET /v1/connections` has a `plugin` node type and `/ui/plugins` reports
  subscribers.
- **No version negotiation or schema.** No `openapi.yaml` for loopd (the only
  one in the repo is `reel/openapi.yaml`), no capability discovery. A plugin
  cannot ask what the daemon supports; it reads prose.

## Live note: loopd is not running

`jarvis-loopd` exited 0 at 08:58 today and is absent from the round's
33-container snapshot; `/healthz` answers nothing. Its last log lines are six
repeats of `step: instructions: docs/agent-loop.md: lstat docs: no such file
or directory` — the read-only rootfs (ELR-105) has no `docs/`, so the
instruction file cannot be lstat'd. Whether that is the cause or a symptom I
did not establish; flagging it because any "verify live" for plugin work has
no target until loopd is back up.

## Options

**A. Make the pin enforce the doc** (~40 lines of test, recommended first).
Add a test in `runtime/plugin` that reflects over the server's route table and
asserts every registered route has a section in `docs/plugin-contract.md`.
Turns doc drift into a build failure — the same pattern `go test ./specs/`
already uses for service specs. Cheap, durable, and it produces the exact list
of what to write.

**B. Doc-truth pass** (follows mechanically from A's failure list). Drop the
"every route" claim or finish it; add the 13 missing routes and the 4
catalog-only ones; state plainly that the approver runs in-process and is off
by default; document `GET /v1/waiting` as the reconciliation path after a
dropped stream; name the three real consumers. One PR, docs only.

**C. Extract the approver into `cmd/approver`** — a real separate process, so
the contract's headline claim becomes true and the approver can be restarted
without loopd. Only worth doing when a second plugin is actually wanted;
today it would be an SDK-less refactor of disabled code.

**D. Do nothing until loopd is back and a second consumer exists.** Defensible:
the mechanics are tested and correct, and the drift is cosmetic. The cost is
that the next plugin author reads a doc that contradicts itself and a route
table 13 routes short.

## Recommendation

**A then B, in one PR.** A is small and makes the doc self-enforcing forever;
B is the list A prints. Skip C until someone wants a second plugin — building
a plugin SDK for one disabled, in-process example is speculative work.

Separately and sooner: **loopd is down and its last logs show a repeating
`docs/` lstat error.** That is a live-service problem, not a docs problem, and
it blocks verifying any of the above.