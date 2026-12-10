# Suspending and resuming the model (ELR-1, M6.2)

What happens when the model the loop drives has to go away — the brain
swap window (docs/brain-swap.md) — and what happens when it comes
back. The contract: `Loop.Suspend` and `Loop.Resume` in
`runtime/loop/suspend.go`, the marker in
`internal/agentjob/modelsuspend.go`, the routes in
`runtime/api/models.go` (cards m6-2a through m6-2l). M6.3 calls this
from the swap bracket; the live gate script is card m6-2n.

## The marker

Whether a model is suspended is a fact on disk, not in memory: the
file `<store>/suspended-models/<model>` (next to the jobs; written
atomically, temp file plus rename; the content is the RFC3339 UTC time
it was set). A loopd restart in the middle of a swap does not forget
the suspension — the marker survives, and the loop comes back already
gated. Only `Suspend` and `Resume` write it; the loop and the API
read it.

A model id is valid when it is non-empty and every character is an
ASCII letter, digit, `.`, `-`, `_` or `:` — path traversal (`/`,
`..`, whitespace) is rejected, so a bad id can never escape the
`suspended-models` directory.

## Suspend — in order

`Loop.Suspend(ctx, grace)` is the whole suspend, one call:

1. **Marker.** `Store.SetModelSuspended(model, true)` — the marker is
   set before anything else. Idempotent: a second `Suspend` just
   continues.
2. **Grace.** A tick that is running now gets up to `grace` to finish
   on its own (`WaitTickEnd`, polling every 20 ms).
3. **Preempt.** A tick still running at the grace deadline is
   preempted: the partial reply is discarded, the job goes back to
   ready. Then a 5 s post-preemption wait; if the tick is still not
   ended, `Suspend` returns `ErrSuspendBusy` (the API's 504) with what
   it did so far — the marker stays set, the next `Step` parks
   everything ready, and a retry of `Suspend` continues where this one
   left off.
4. **Park.** Every job in the ready list goes to `waiting` with
   `WaitReason model` (lifecycle rule 3, event `model.suspended`):
   `waiting_since` is stamped as on the other wait paths, and the id
   is dropped from the ready list. The preempted job — back on ready —
   is caught by this park as well.
5. **Snapshot and erase every warm slot.** The engine is about to die,
   so every resident warm slot (in slot order, for the jobs that are
   not running) goes through `EraseWarm`: a KV cache of at least
   `snapshot_min_tokens` (default 900) is saved to `<job>.bin` and
   recorded as the job's snapshot first, then the slot is erased; a
   smaller cache is erased without saving (not worth a re-prefill). A
   slot that is still running a tick is left warm and `Suspend` ends
   with `ErrSuspendBusy` — its snapshots and events are already done,
   the retry continues.
6. **Events.** One `model.suspended` event per parked job (data
   `{"model": <id>}`), through the loop's `Publish` — the broker, then
   `GET /v1/events`.

The result is `SuspendResult{Parked, Preempted, Snapshots, Erased}`;
the API serves the first three (`SuspendOut`).

## Resume

`Loop.Resume(ctx)` undoes `Suspend`:

1. **Marker off first** — `Store.SetModelSuspended(model, false)`. A
   crash after the clear leaves the jobs waiting on the model without
   a marker; the next `Resume` releases them (below).
2. **Settle the waiting jobs.** Every job in `waiting` whose
   `WaitReason` is `model` runs lifecycle rule 4 (event
   `model.resumed`): one with operations that have not finished stays
   waiting, now on the operation; one without goes ready and is
   submitted to the loop. (Open children: none until M8.) One
   `model.resumed` event per job, as the suspend side did its
   `model.suspended`.
3. The result is `ResumeResult{Released, StillWaiting}` — the API
   serves it as `{"released":[...],"still_waiting":[...]}`.

Resuming a model that is not suspended is not an error: 200 with
empty lists. That is also how an orphaned wait is released — a job
left waiting on the model while the marker is off is swept by the
next `Resume`, whose sweep runs with or without the marker.

**The restore is lazy.** `Resume` touches no slot. When the job's
next tick takes a slot (`slot.Acquire`), the job's recorded snapshot
is restored from the engine when its fingerprint still matches the
engine's current model (`Lease.Restored`); a snapshot whose
fingerprint no longer matches — the engine came back with a different
model file or build — is dropped from the store and the job re-reads
its prompt from scratch: the tick still runs, it is a re-prefill.

## What the loop does while suspended

- **Step starts no tick.** While `Suspended()` — the loop drives a
  named model and that model carries its marker — `Step` parks every
  ready job on the model before anything else and returns without
  claiming: `ClaimNext` is not reached, so no new job is claimed
  either, and the ready-jobs gauge reads 0.
- **Operations keep running.** A suspend does not cancel the ops
  already running — the gate does not touch them. An op that finishes
  while the model is suspended records its result as usual, but its
  wake does not make the job ready: a suspended model outranks the
  settle (card m6-2h), so the job parks on the model (lifecycle rule
  3) instead, and `Resume` releases it.

## Per-model scope (M6.5 devices)

With devices registered (docs/runtime/agent-loop.md), a suspension is
per model (card m6-5c): while a model's marker is set, the loop's
park gate parks only the ready jobs whose own model is suspended —
each job's model is `Spec.WantModel` when set, else the loop's own
model — and the settle of a finished op checks the job's own model the
same way. Tasks on the other models, and therefore on the other
devices, keep ticking through the window. Without devices the
single-model gate holds (above): while the loop's model is suspended,
Step parks every ready job and starts no tick. The Suspend/Resume
mechanism itself — marker, grace, preemption, snapshots, lazy restore —
is unchanged from M6.2.

## The endpoints

All three routes are behind the bearer-token guard (specs/loopd.md,
"Interfaces"); the API is loopback-only, published on 127.0.0.1:9110.
`{id}` must be the model the loop drives (`engine.model`, default
`brain`) — anything else is 404. The api package calls the loop
through the `api.Suspender` interface it owns (`runtime/api/models.go`),
so it never imports `runtime/loop`: `cmd/loopd` adapts the loop to it
(card m6-2k).

### POST /v1/models/{id}/suspend

The body is optional: `{"grace_ms": n}` — how long a running tick may
finish before it is preempted. Absent body or absent `grace_ms` uses
the configured `suspend_grace_ms`.

    curl -s -X POST \
         -H "Authorization: Bearer $(cat /run/loopd/token)" \
         -H 'Content-Type: application/json' \
         -d '{"grace_ms": 1000}' \
         http://127.0.0.1:9110/v1/models/brain/suspend
    # → 200
    #   {"parked":["task-1796663184-bd57d522"],
    #    "preempted":"","snapshots":["task-1796663184-bd57d522"]}

`parked` — the ready jobs moved to `waiting/model`; `preempted` — the
job whose running tick was cut ("" when no tick was cut);
`snapshots` — the jobs whose warm cache was saved to a snapshot file.

| Response | When |
|---|---|
| 200 | the model is suspended (an already-suspended model: the retry continues) |
| 400 | bad JSON, or `grace_ms` negative |
| 404 | `{id}` is not the model the loop drives |
| 503 | the server has no Suspender wired |
| 504 | `loop: tick did not stop` — the tick did not end in the grace plus the 5 s post-preemption wait; the marker stays set and a retry continues |
| 500 | any other error |

A successful suspend also publishes a `model` event (data: the model
id) on the broker, so the open pages re-read.

### POST /v1/models/{id}/resume

No body.

    curl -s -X POST \
         -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/models/brain/resume
    # → 200
    #   {"released":["task-1796663184-bd57d522"],"still_waiting":[]}

`released` — the jobs that were waiting on the model and are now
ready and submitted; `still_waiting` — the jobs that stay waiting on
their operations. A model that is not suspended answers 200 with
empty lists (idempotent). 404 an unknown `{id}`, 503 no Suspender,
500 a Resume error.

### GET /v1/models/{id}/state

The read the swap bracket polls:

    curl -s -H "Authorization: Bearer $(cat /run/loopd/token)" \
         http://127.0.0.1:9110/v1/models/brain/state
    # → 200 {"id":"brain","suspended":true}

404 an unknown `{id}`, 503 no Suspender.

## Configuration

Two keys in the runtime config file (`$LOOPD_CONFIG`, default
`~/.config/jarvis/loopd.yaml`):

- `suspend_grace_ms` (card M6.2a) — how long a running tick may
  finish before a suspend preempts it. Default 30000. 0 is legal
  (preempt at once); negative is rejected by `Validate`. The
  request's `grace_ms` overrides it per call.
- `engine.model` (card m6-2k) — the registry id (M6.1,
  `config/models.yaml`) of the model this runtime drives. Default
  `brain`. Its suspend marker gates the loop's ticks, and it is the
  `{id}` the `/v1/models` routes accept. An empty model means the
  loop is never suspended, whatever markers the store holds.

## Metrics

In the loop's registry (served on `GET /metrics`, like the rest, card
m6-2l):

| Series | Kind | Meaning |
|---|---|---|
| `loopd_model_suspended` | gauge | 1 while the marker is set (set when `Suspend` sets it, 0 when `Resume` clears it), 0 otherwise |
| `loopd_suspend_seconds` | histogram | wall time a `Suspend` call took: marker, grace and preemption, park, snapshots — buckets 0.1, 0.5, 1, 5, 10, 30, 60, 120 |
| `loopd_suspend_preemptions_total` | counter | running ticks a `Suspend` call cut short |
| `loopd_suspend_snapshots_total` | counter | KV caches a `Suspend` call saved to a snapshot file |

The overview page reports the state too: while the model is
suspended, `GET /v1/overview`'s `alerts` carry the warning
`model <id> is suspended` (card m6-2l).

## Restart behaviour

The marker is on disk in the store (above), so a loopd restart in the
middle of a brain swap does not forget the suspension: at startup,
when the loop's model already carries the marker, the daemon logs
`model <id> is suspended; ticks are held` and stays gated — no tick
starts, everything ready parks on the model — and nothing is
resumed by the daemon. The resume comes from the swap bracket
(below), not from loopd. A restart with no marker changes nothing.

## How M6.3 uses it (the swap bracket)

Capability work that needs the 4090's VRAM free runs in the brain's
swap window (docs/brain-swap.md): the window controller (resourced)
opens and closes the window through `jarvis-swap`. M6.3 (cards
m6-3c through m6-3e) adds the loop's half of the bracket to
`jarvis-swap`:

1. `jarvis-swap out` calls `POST /v1/models/brain/suspend` **before**
   `docker stop jarvis-engine` — the ticks are parked, the warm slots
   snapshotted and erased, while the engine is still alive; then the
   container stops.
2. `jarvis-swap in` starts the engine, waits for `/health` to answer
   200 (and passes the API check), and only then
   `POST /v1/models/brain/resume` — the parked jobs go back ready and
   their first tick restores their snapshots against a live engine
   (dropping a stale one, above).

The suspend is the last step before the engine dies, the resume the
first step after it is back. Every step is idempotent, which is what
makes the bracket safe to retry: a `Suspend` on an already-suspended
model continues, a `Resume` on one that is not suspended is a no-op
200 — a failed suspend aborts the window before anything stops, and
a failed resume leaves the window open for the next close to retry.
