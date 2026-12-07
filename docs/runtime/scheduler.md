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
