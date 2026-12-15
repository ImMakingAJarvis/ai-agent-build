# ha-appliance-scout — what the SmartHQ MCP tools actually expose, and which of the five automations can close

2026-11-26, think job (ha-appliance-scout). Live pulls via the HA MCP
server (2026.10 at 111.1.2.200/api/mcp, wired 2026-10-27, PR #73) —
`smarthq_list_appliances`, `smarthq_get_appliance_status` for Washer,
Dryer and two ACs, plus a REST scan of HA's full state. Read-only; no
appliance was touched.

## What the four tools expose

1. **list_appliances** — 8 appliances, all online: Washer (GFW850SPN5RS),
   Dryer (GFD85ESPN1RS), and 6 mini-splits (Upper Front Room, Lower Back
   Room, Lower Middle Room, Upper Middle Room, Main Bedroom, Living
   Room). Four are AW07/AW09TC2HDA1; two (Living Room, Main Bedroom)
   report model `UNKNOWNMODEL14` — model resolution failed for them.
2. **get_appliance_status** — per appliance: the HA entities (id, domain,
   current state, select options, controllable flag) AND the raw SmartHQ
   device services (thermostat.v1, cycletimer, remotecycleselection,
   firmware, leaksensor pairing...).
3. **control_appliance** — sets ONE HA entity: a select option, an
   on/off switch, a number; `button` entities are pressed (value
   ignored). Safety-sensitive appliances need a two-step confirm token.
   **It reaches entities only — raw services are not callable through
   it.**
4. **create_completion_automation** — creates a PERSISTENT HA automation
   that fires when the appliance's run-status sensor "returns to OFF",
   running any list of HA action steps (service calls, repeat/delay blink
   patterns).

**There is no schedule tool.** No recurring schedules at all; the only
time-deferral is a one-shot delay-start select (hours/minutes) on washer
and dryer. SmartHQ cloud schedules are not surfaced in HA/MCP.

## What each appliance actually gives today

- **Washer** — run status (IDLE), time remaining, cycle/sub-cycle,
  spin/soil/temperature, smart-dispense level (LOW, 8 cycles left),
  RSSI; Start/Stop buttons (**currently `unavailable`** — availability
  is state-dependent); remote cycle select (12 cycles); delay start;
  per-cycle alert sensors (Endofcycle, 5/10/15/30-min-out, selfclean).
  Quirk: duplicate entity sets (`time_remaining` vs `time_remaining_2`,
  `run_status` vs `_2`) — one set is usually unavailable; wire to the
  live one. It showed 01:01:49 remaining while run status said IDLE
  (delay-start or stale state — states here are not always self-consistent).
- **Dryer** — run status (ACTIVE, BULKYITEMS/DRYING, dryness DRY),
  extended-tumble, **WasherLink switch (`unavailable`)**, vent-blocked
  switch, Start button (`unavailable`), Stop button (pressable now),
  delay start, sheet counters, per-cycle alerts. **No cycle select
  entity** (cycle lives only in the raw `laundry.toggle.v2` service,
  `mixed`).
- **Mini-splits** — ambient temperature sensor (live: 21.1 °C Living
  Room, 25.6 °C Upper Front), RSSI, temp-units select. Controllable
  surface is thin and mixed: Upper Front has an **on/off switch** (off);
  Living Room (UNKNOWNMODEL14, currently heating at 72 °F) has **no
  switch entity at all**. Both expose the full `thermostat.v1` raw
  service (mode cool/heat/fanonly/dry, setpoint, fan speed, swing,
  on/off) — but with no `climate.*` entity in HA (the only climate
  entity is the camper's `climate.silver_monkey_hvac_climate_system`),
  **setpoint and mode are unreachable through the MCP**.

## Which of the five ideas closes end-to-end with real appliance actions

1. **Washer → dryer handoff — YES, the only fully appliance-action
   idea, with two live validations before wiring.**
   Trigger: `create_completion_automation` (built for exactly this) or an
   HA automation on the Endofcycle alert. Action: `control_appliance`
   on `button.dryer_dryer_start`.
   - *Validate A:* the dryer's Start button is `unavailable` right now;
     confirm it becomes pressable when the dryer is idle (one real
     cycle, or a quick "rinse & hold" by Nathan).
   - *Validate B:* run-status sensors hold **string** values
     (IDLE/ACTIVE), but the completion tool fires on "returns to OFF".
     Read the created automation's trigger in HA and check its `to:`
     value on a real cycle — if it is hardcoded OFF, it will never fire
     on this washer.
   - Bonus: Ventblocked → notify is trivial once the sensor goes live.
2. **Night arrival lights** — no appliance actions at all (motion +
   Hue); closes via plain HA light tooling. Unaffected by this gap.
3. **Jarvis-down alarm** — blocker is `jarvis-ha` (down since
   2026-10-27), not appliances. No appliance actions.
4. **GPU heat ↔ room AC — PARTIALLY closes today.** What works:
   ambient temp read (the split *is* the room temp sensor — no new
   probe) and on/off toggle where the switch entity exists. What is
   missing: setpoint + mode control (raw service only). So
   "turn the split off/on" automations work now; "set it to 72 °F"
   does not. Also: the AC names are positional (Upper/Lower Front/
   Back/Middle) and no longer map to the old note's room names —
   which one is in the box's room needs re-confirming.
5. **"Jarvis is working" light** — `jarvis-ha` blocker; lights only.

## What is missing (the gaps)

1. **No schedule capability** — one-shot delay only.
2. **No climate/setpoint entities for the mini-splits** — the biggest
   functional gap; likely an HA SmartHQ-integration capability (or
   version) issue, compounded by the two UNKNOWNMODEL14 units.
3. **Run-status string values vs "returns to OFF"** trigger semantics —
   needs one real cycle to confirm.
4. **State-dependent button availability** — automations that press
   Start must check availability first.
5. **Duplicate entity sets** — wire to the live one, not the `_2`
   twin (or vice versa).
6. **Dryer has no cycle select** — the handoff starts the dryer but
   cannot pick its cycle.

## Options / next steps

- **A. Wire idea 1 as a real job** (smallest path to the first
  end-to-end appliance action): do Validate A + B on one real laundry
  cycle, then create the washer completion automation (press dryer
  Start) and the dryer completion automation (the notify leg needs a
  channel — an HA webhook into the box's Discord bridge is new wiring;
  alternative: a periodic box job polls the dryer run status via MCP
  and notifies).
- **B. Start idea 4's heat-season variant with what exists** — an agent
  policy, not an HA build: read the box-room split's ambient temp via
  MCP, keep it off while think jobs run warm, toggle off if left on.
  Grows once setpoint control is unblocked.
- **C. Unblock setpoint control HA-side** — check the SmartHQ
  integration version and whether a climate platform exists for
  AW\*TC2HDA1; if not, a small custom component exposing the raw
  `thermostat.v1` service as entities would close the gap. HA-side
  work, not this repo.
- **D. Restart `jarvis-ha`** — still the unblocker for ideas 3 and 5
  (previous note's recommendation, unchanged; no appliance involvement).

## Recommendation

Idea 1 is the answer to "which closes end-to-end with real appliance
actions": it is the only one, and the tooling was built for it — the
completion-automation tool's own description reads like a laundry
handoff. Cost to close: one real cycle for the two validations, then
two persistent automations. Idea 4 can start immediately in its
toggle-plus-ambient-read form and grow with option C. Ideas 2, 3, 5
stay on the lights/jarvis-ha path and do not depend on any appliance
capability at all.
