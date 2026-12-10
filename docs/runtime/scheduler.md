# The runtime scheduler (ELR-1, M5)

How loopd picks which ready jobs get its slots. Each milestone's rules are
written down here as they land; the sections below describe `runtime/sched`
as a pure package — M5.5 is the card that wires it into the loop.

## Priority and aging (M5.1)

Every ready task carries a class, and the class's base priority comes from
the config's priority map. The defaults (card M5.1a, `runtime/config`):

| Class | Base |
|---|---|
| voice | 100 |
| chat | 90 |
| fix | 70 |
| build | 50 |
| background | 20 |

A task whose class is not in the map counts as `background` (and a map
without a `background` entry scores it 0).

Waiting work climbs: a task's effective priority at time `now` is

    effective = base + aging_per_minute x minutes waited

with the default `aging_per_minute = 0.5` (half a point per minute) and
`minutes waited` the whole or fractional minutes since the task last became
ready (`sched.Effective`; `now` before the ready time counts as zero
minutes). Aging never lowers a priority, and it never climbs past the cap:

    cap = reservation_floor - 1 = 89

With the default `reservation_floor = 90` the cap is 89, so the classes
below it — background (base 20) and build (base 50) — can at best age up
to 89 and can never outrank chat (90) or voice (100) by waiting: the band
at and above the reservation floor stays closed to aged work. A class
whose base is already at or above the cap keeps its base unchanged (aging
adds nothing on top, and never subtracts).

`sched.Decide` picks the tasks to start, best first, for as many free
slots as are offered: sorted by effective priority descending; a tie goes
to the task that has waited longer (the earlier ready time), then to the
lexicographically smaller task id. It returns the ids to start and never
modifies the ready list; zero or fewer free slots returns nothing.

The three config keys under `sched:` in `loopd.yaml` (card M5.1a):

- `sched.priorities` — the base priority per class (the default map above).
- `sched.aging_per_minute` — the priority points added per minute waited
  (default 0.5).
- `sched.reservation_floor` — the lowest reservation threshold; the aging
  cap is one below it (default 90, so the cap is 89).

`loopctl sched show` prints the resulting map from the config: one line
per class, `class <name> base=<n>`, base priority descending, and a final
`cap=<n> aging_per_minute=<x>` line.

**M5.1 is not wired into loopd yet.** `runtime/sched` is pure — no I/O, no
clock reads, no goroutines; time is always passed in as `now` — and
nothing in the loop calls it: `sched.Decide` gets its first caller when
M5.5 lands, at which point the runtime owns every slot. M5.2 (below)
superseded the note that reservations would replace `reservation_floor`:
the cap now comes from the reservations list, and
`sched.reservation_floor` is only the fallback when that list is empty.

## Reserved capacity and lending (M5.2)

Two more keys under `sched:` in `loopd.yaml` (card M5.2a):

- `sched.slots` — the engine's slot count (default 2: slot 0 the work
  slot, slot 1 the reserved chat slot, as in
  docs/runtime/engine-callers.md).
- `sched.reservations` — the list of reserved slot blocks, each a
  `slots:` count and a `min_priority:` threshold. The default is one
  slot at `min_priority: 90`. A file that sets `reservations:`
  replaces the whole list (a list is not merged), and
  `reservations: []` means no reservations.

The reserved slots are the highest slot IDs: `sched.ReservedSlots`
pairs each reservation's threshold onto the slots with the highest IDs,
highest threshold first, so with the defaults slot 1 — the chat slot —
is reserved for work at priority 90 and up, and slot 0 is unreserved
(more reserved slots than `sched.slots` are ignored).

The aging cap from M5.1 is now the smallest `min_priority` in the list
minus one (`sched.Floor` - 1); `sched.reservation_floor` is only the
fallback when the list is empty, so configs written before M5.2a keep
their cap.

`sched.Assign` gives the idle slots to the ready tasks in Decide order:
a task that qualifies for an idle reserved slot (its effective priority
at or above the slot's threshold) takes the highest-threshold one it
qualifies for; a task that qualifies for none uses the lowest-ID idle
unreserved slot. An idle reserved slot is lent to a waiting task only
while no task in the ready list qualifies for that slot's threshold, and
a lent assignment is marked preemptible (`Assignment.Preemptible`,
`Slot.Preemptible`).

`sched.Reclaim` names the lent slots to take back: a running,
preemptible reserved slot is reclaimed when a ready task qualifies for
its threshold and no other slot is idle.

**Reclaim only names the slots.** Cancelling the lent task's stream and
discarding its partial reply is card M5.3 (preemption), and nothing in
loopd calls `sched.Assign` yet: `runtime/sched` stays pure until M5.5
wires it into the loop, like `sched.Decide`.

## Preemption and anti-thrash (M5.3)

Four more keys under `sched:` in `loopd.yaml` (card M5.3a):

- `sched.priority_gap` — how far above a running task's base priority a
  candidate's effective priority must be before it may take the task's
  slot (default 20, at least 1).
- `sched.min_run_ms` — the minimum time a task must have been running
  before it is preemptible (default 30000; 0 preempts immediately).
- `sched.swap_budget` — the number of non-reserved preemptions allowed
  per slot in any swap window (default 3; 0 allows none).
- `sched.swap_window_ms` — the length of that window (default 600000).

`sched.Preempt` takes the ready candidates that Assign did not place and
names the slots to take back. A candidate may take a running task's slot
when its effective priority is at least the victim's base plus
`sched.priority_gap`, and the victim has been running for
`sched.min_run_ms`; a running task's priority is its base — running
tasks do not age. Among the eligible victims, the one taken is the
lowest base; a tie goes to the most recently started (the least work to
throw away), then to the lowest slot. A victim is chosen at most once,
and a candidate with no eligible victim is skipped.

The candidates are walked in `sched.Order` order: effective priority
descending, then warm KV cache before cold, resuming work before new
work, the longer wait (the earlier ready time), then the smaller task
id.

The swap budget is per slot and counts non-reserved preemptions only:
a slot may spend no more than `sched.swap_budget` of them in any
`sched.swap_window_ms` window, counting the preemptions already named
earlier in the same call. A reserved slot taking back a task lent to it
(M5.2b) ignores the budget and the gap — and the minimum run: a
candidate that qualifies for the slot's threshold reclaims it whenever
it is ready.

Taking the slot back is not the same as cancelling the work. When
loopd preempts a job (card M5.3e), `Loop.Preempt` cancels the running
tick's model round with cause `ErrPreempted`: the stream is cut and the
partial reply is discarded — no message, no op, no token count is
recorded. The tick's outcome is `preempted`, the slot goes back to the
pool with the tokens the job had before the tick (its KV cache stays
warm), and the job goes back to ready with its pre-tick state, so the
next tick resumes from the last checkpoint.

**None of this is wired yet.** Nothing in loopd calls `sched.Preempt`,
`sched.Assign` or `sched.Reclaim`: `runtime/sched` stays pure until M5.5
wires it into the loop, like `sched.Decide`. The only preemption path
that exists in the runtime today is `Loop.Preempt` itself (M5.3e),
which cancels a tick by job id.

## Context budget (M5.4)

Why: the brain runs `--kv-unified`, so every slot draws from one pool of
`sched.context_tokens` (default 131072) tokens — there is no per-slot
split. When the slots together exceed the pool, the engine still serves
the newer request but silently drops the other slot's cache: no error,
just lost reuse (measured behaviour (a), docs/runtime/measurements.md).
The budget makes that eviction a scheduling decision — the loop names the
slots to free instead of finding out later that a warm cache vanished.

Four more keys under `sched:` in `loopd.yaml` (card M5.4a):

- `sched.shared_context` — whether the slots share the pool and the
  budget is on (default true). `shared_context: false` turns the budget
  off: `Capacity` reports no limit and every admission is OK.
- `sched.context_tokens` — the pool size in tokens (default 131072, at
  least 1).
- `sched.context_headroom` — the margin of tokens never handed out
  (default 4096, non-negative and below `sched.context_tokens`).
- `sched.reply_reserve` — the room a tick may add on top of its prompt
  (the model's reply and the tool results that follow); default 8192,
  non-negative and at most `sched.context_tokens -
  sched.context_headroom`.

`sched.Capacity` is the pool's usable size: `sched.context_tokens` minus
`sched.context_headroom`, or -1 (no limit) when `sched.shared_context`
is false. `sched.Need` is the context a tick consumes: the prompt's token
count plus `sched.reply_reserve` (a negative prompt counts as 0).

`sched.Admit` decides whether an assignment may start in its slot given
what the slots hold. The target slot's own cache is not counted against
the room. If the assignment's Need is greater than Capacity it is
refused — it can never fit, do not retry. Otherwise it may start, and the
room is made by erasing slots: the least recently used idle slot goes
first, and only as many are named as are needed. A running slot is never
erased; if the room is still short and no idle slot is left, running
tasks hold the room and the admission waits (the partial erasure list is
discarded).

`sched.Budget` admits a batch of assignments in order against a working
copy of the slots: every admission accounts for the slots the earlier
assignments took and the slots they erased, so each one sees the earlier
ones. It returns what runs (with the slots to erase, in order), what
waits for room, and what is refused, and never modifies its inputs.

Two slot calls do the work (card M5.4f): `slot.Resident` reports what
each slot's KV cache holds (job, tokens, running, last used), and
`slot.EraseWarm` drops the KV cache of an idle warm slot — an erased warm
job that holds at least `snapshot_min_tokens` is first saved to a
snapshot (named `<jobID>.bin`, recorded in the jobs store), so it resumes
by restore instead of re-prefilling.

**Nothing in loopd calls `sched.Budget`, `slot.Resident` or
`slot.EraseWarm` until M5.5.** `runtime/sched` stays pure until M5.5
wires it into the loop, like `sched.Decide`. When it lands, the loop must
pass each job's real prompt token count (the `prompt` map), not an
estimate.

## The queue explains itself (M5.6)

M5.6 makes the ready order visible and owner-editable: the loop's ready
list is served with a reason per task, the owner can pin, hold, re-class
and drag the rows, and the loop runs the order the page shows. The cards
are m5-6a through m5-6o; the live gate is card m5-6q (specs/loopd.md,
Verify live).

### The Pin rule

`Task.Pin` (card m5-6a) is the owner's manual place in the ready queue:
`Pin > 0` names a position, `0` is unpinned. `Decide` and `Explain`
honour it (card m5-6b): the pinned tasks come first, `Pin` ascending, a
tie by the smaller id — then the unpinned tasks in the order above
(effective priority descending, the longer wait, the smaller id). Pin
never changes a task's effective priority — `Effective` ignores it — it
only changes the order.

The store side (card m5-6c): `Store.SetPins(ids)` records the owner's
hand-made order — `ids[0]` is pinned at position 1, `ids[1]` at 2, and
so on — and clears the Pin of every job that carried one and is not in
`ids`; an empty `ids` clears every pin. It validates before writing
anything — each id must be a valid job id, exist, be ready, and appear
at most once — and the first bad id is an error naming it, nothing
written. The store's `List` (and so `NextLoop`) sorts ready pinned jobs
first, `Pin` ascending, before the band/priority walk; Pin is ignored
for any job that is not ready, so a parked or finished job that keeps a
stale Pin keeps its old place.

### The Reason format

`sched.Explain` (card m5-6b) reports, for each ready task, where it
stands in the order and why: one `sched.Entry` per task, in the order
`Decide` would start them, carrying `position` (from 1), `class`,
`base`, `effective`, `pin`, `starts` (the position is within the free
slots) and the `reason` text. The reason has three parts (card m5-6a):

1. the pin or priority — `pinned at position <Pin>` for a pinned task,
   else `<class> priority <base>`, with `+ <x.x> aging (<n> min
   waiting)` when the task has aged and ` (aging capped at <cap>)`
   when the cap binds (an unknown class prints as given, plus
   ` (unknown class, counts as background)`);
2. the place — `first in line` at position 1, else
   `behind <previous id>: <cause>` — the cause being `pinned ahead`
   (the previous task is pinned, this one is not), `pinned earlier`
   (both pinned), `higher priority`, `waiting longer` (an exact
   effective tie, the earlier ready time), or `tie broken by id`;
3. the start — `starts now` when the position is within the free
   slots, else `waits for a free slot`.

Two worked examples (the card m5-6a tests):

    build priority 50 + 7.5 aging (7 min waiting); behind f1: higher priority; waits for a free slot
    pinned at position 2; first in line; starts now

The first: an unpinned build task (base 50) that has waited seven
minutes (0.5 a minute, +7.5) stands second, behind a higher-priority
task `f1`, and with no free slot it waits. The second: a task the owner
pinned at position 2 — before every unpinned task, whatever their
priorities — and a slot is free for it.

### The API (loopd, behind the bearer guard)

`GET /v1/queue` (cards m5-6g, m5-6h) answers the ready order and the
backlog in one object: `queue` in `Entry` order — the loop's
`Queue(freeSlots)` over its own `Sched` and clock, so the view the
owner reads is the same decision the loop works by — with the job's
`title` joined from the store (empty when the job is gone), and
`backlog`, every parked loop job and why it is not in the order. Both
lists are `[]`, never null; every string passes the Redactor (the
keys come out alphabetical on the wire); a Queue error is 500
`{"error":"queue: <msg>"}`:

    {"backlog":[{"class":"build","id":"t-9","kind":"held",
                 "reason":"held by you: after the review",
                 "since":"","title":"tune the swap window"}],
     "queue":[{"base":70,"class":"fix","effective":74,
               "id":"t-7","pin":0,"position":1,
               "reason":"fix priority 70 + 4.0 aging (8 min waiting); first in line; starts now",
               "starts":true,"title":"fix the flaky bench"}]}

The backlog kinds, first match wins (only parked jobs whose spec driver
is `loop` are in it): `held` — `Held` is set, reason `held by you`
plus `: <HeldReason>` when the owner left a reason; `blocked` —
`DepBlock` is set, reason `waiting on <dep-id>: <why>` (the sweep's
`<dep-id>:<why>`, split at the first `:`); `nightly` — the `nightly`
tag, reason `waits for the nightly gate`; otherwise `parked`, reason
`parked`. `since` is always empty — the store's state has no parked-at
time. Order: held, blocked, nightly, parked; inside a kind by created
time, then id. A ready job never appears in the backlog.

`POST /v1/queue/order` (card m5-6i) — the write behind the drag: the
body `{"ids":["c","a","b"]}` is the full top-to-bottom order of the
ready tasks, top first; it pins the order through `Store.SetPins`,
answers 204, and publishes a `queue` event on the broker so every other
open page re-reads. 400 a bad body or an empty `ids` (use DELETE to
clear); 409 the store's message when an id is rejected (not ready,
unknown, duplicate); 413 a body over 64 KiB.

`DELETE /v1/queue/order` (card m5-6i) — clears every pin
(`SetPins(nil)`), answers 204 and publishes the same `queue` event;
409 only on a store fault.

`POST /v1/tasks/{id}/hold` (card m5-6j) — takes the job out of the
queue: the store parks it with `Held` set and the owner's reason
(optional body `{"reason":"..."}`, trimmed), and clears the job's Pin.
Only a ready job can be held — parked, in flight or finished jobs are
out of the queue in their own way. 204 and a `queue` event naming the
job; 404 an unknown id; 409 not ready; 400 a body that is not JSON.

`POST /v1/tasks/{id}/release` (card m5-6j) — puts a held job back to
ready; it undoes the hold and nothing else (a held job with an unmet
dependency comes back ready and the sweep parks it again, as for any
ready job). 204 and the event; 404 an unknown id; 409 not held.

`POST /v1/tasks/{id}/priority` (card m5-6j) — reclasses the job
through `Store.SetOrder`, keeping its within-class `Priority`; the body
is `{"class":"fix"|"build"|"background"}` — voice and chat are not
store classes, so any other class is 400. Only a ready or parked job
may change — a running, claimed or finished job's place is decided by
its state, not the owner's drag (409). 204 and the event; 404 an
unknown id.

### The Queue page (/ui/queue)

The web shell serves the Queue page at `GET /ui/queue` (card m5-6m)
from `GET /v1/queue`: each ready row shows its position, id and title,
class, effective priority to one decimal, a pinned tag (Pin > 0), a
starts-now tag and the Reason text; the backlog is a separate list with
kind, reason and since (a `<time datetime>` the page's script renders
in the viewer's local timezone with moment — no raw UTC). A read
failure renders a banner in the page, not a 500; `?fragment=1`
executes only the content block, which the page's script swaps in after
every `queue` event on `/ui/events` — every queue write above
publishes one, so an owner's edit shows on every open page without a
refresh.

The page's controls are plain HTML forms (they work with the scripts
off, card m5-6n). Each is a `POST /ui/queue/<action>` form that calls
the API through the shell's Client; a failed write lands back on the
page as a `?error=` banner, and the forms check their Origin (a present
`Origin` header must name the page's own host — 403 otherwise; curl
sends none and is allowed):

| control | form | the API call behind it |
|---|---|---|
| a row's Hold (with a reason) | `POST /ui/queue/hold` | `POST /v1/tasks/{id}/hold` |
| a held row's Release | `POST /ui/queue/release` | `POST /v1/tasks/{id}/release` |
| a row's class select + Set | `POST /ui/queue/class` | `POST /v1/tasks/{id}/priority` |
| a row's up/down | `POST /ui/queue/move` | swaps the id with its neighbour (a no-op at the ends) and pins the new full list via `POST /v1/queue/order` |
| drag a row to a new place (card m5-6o) | `POST /ui/queue/order` | `POST /v1/queue/order` with the full dragged order |
| Unpin all (card m5-6o) | `POST /ui/queue/unpin` | `DELETE /v1/queue/order` |

### The loop runs the order

`Loop.Step` (card m5-6f) takes the next job in the scheduler's order,
not the FIFO head: it runs `sched.Decide` over its ready list for one
slot and ticks the first named job — the same order the Queue page
shows: a pinned job before an unpinned one, a fix before a build, an
aged job overtaking a fresh one of its class up to the cap. Only when
Decide names nothing does the FIFO head run, as before.
