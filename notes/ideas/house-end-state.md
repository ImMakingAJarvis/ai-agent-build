# house-end-state — the house runs itself: HA is the deterministic substrate, the agent is witness and judge

2026-12-05, think job (think-house-end-state). The arc above the stage notes:
`jarvis-ha-mqtt-trace` (11-20, the sensor fix), `ha-automation-ideas` (11-20,
the five loops), `ha-appliance-scout` (11-26, what the SmartHQ tools can do),
`ha-mqtt-prep` (11-23, the safe MQTT half of kafka-mqtt),
`satellite-bringback-prep` (12-05, the dead speaker), and `voice-end-state`
(12-05, the interface side). State below re-verified live this round where
cheap: HA states + websocket, jarvis-ha logs, the working tree, the job store.

## What "the house runs itself" means

The house already runs itself for solar and plants: its 11 live HA automations
(verified this round) are inverter-mode-by-SOC, MPPT overvolt + charge-stall
alerts, plants-are-thirsty, picture-frame slideshow, sunrise timelapse,
high-RAM warning, doorbell. **None of them involve the agent.** The missing
arc is the agent's own loop: the box's state drives house behaviour, house
events reach the agent — and the routine loops run **deterministically in HA,
not through a model**. The model's job is to author and maintain the
automations and to judge the exceptions, not to execute the routine.

End-state properties:

1. **The house can see the agent.** The eleven `sensor.jarvis_*` are live in
   HA; box dies → entities unavailable via MQTT LWT within ~30 s → HA says so.
   (Today: they don't exist — 0 `sensor.jarvis_*`, 0 `mqtt.*` entities, live
   this round.)
2. **Routine loops have no LLM in them.** Laundry handoff, night arrival
   lights, the down-alarm: HA automations — deterministic, zero model cost,
   they keep working when the agent is dead.
3. **The agent is the only witness of itself.** The stack's own watchdog dies
   with the box; HA is the second always-on system in the house. The
   Jarvis-down alarm (idea 3) is the keystone.
4. **The box's energy is a house variable.** ~130 W idle is heat; GPU load is
   a climate input; per-job $ and kWh are visible (rate number still pending).
5. **Every failure is visible within ~10 minutes.** Box dead → HA alarm;
   satellite dead → the voice-side probe (voice-end-state M0); appliance
   stuck → SmartHQ alert sensors. Today the satellite has been dead 4 days
   and nothing noticed it.
6. **The interface is voice, but it lands last.** Voice T1 house control
   (voice-end-state M2 — "today's voice has zero house tools; the biggest
   value gap") is the front door to the loop, and it only makes sense once
   the loop is real.

## Where today stands (verified 12-05)

- **The sensor path is broken in three layers, none fixed yet.** (1) HA has
  no MQTT integration — the one-time setup in ha/README.md was never done
  (live this round, as in the 11-20 trace). (2) The RabbitMQ MQTT plugin
  never redelivers retained discovery configs to wildcard subscribers, so
  adding the integration alone will not make entities appear — the trace's
  restart-ordering trick or the mosquitto swap is required. (3) The
  power/cost swap is still in `cmd/jarvis-ha/main.go:97` (working tree, this
  round). **New finding, this round:** `jarvis-ha` logs
  `no loaded model at http://engine:11434` on every tick —
  `docker-compose.yml:657` sets `HA_ENGINE_URL: http://engine:11434`, but the
  engine service publishes `127.0.0.1:11434` only (host loopback), so the
  compose-network address is unreachable: `sensor.jarvis_loaded_model` is
  structurally dead even after the MQTT fix. Neither stage note caught it.
  Plus: cost is structurally 0 until `JARVIS_POWER_RATE` is set (needs
  Nathan's number).
- **The satellite is still down.** `assist_satellite` unavailable since
  12-01 05:53Z, `restored: true` (verified this round). Bring-back is a
  15-minute power cycle, gated on Nathan (~12-09) per
  satellite-bringback-prep. It is a voice-side output device, but it is part
  of the house's action surface: the dead-speaker policy and probe live in
  the voice notes, this note only counts it.
- **Zero of the five automation ideas are built.** All 11 HA automations are
  pre-existing house ones; none from the 11-20 list.
- **SmartHQ: one of the five closes end-to-end.** Washer→dryer handoff is
  the only idea with a real appliance action (completion-automation tool +
  Start button), gated on two live validations during one real cycle
  (ha-appliance-scout). The mini-splits give ambient temp + toggle where the
  switch entity exists; **setpoint and mode are raw-service-only** — no
  `climate.*` entity — so "set it to 72 °F" is unreachable today.
- **The ready queue already holds the vehicle.** The `kafka-mqtt` job
  (ready, verified in the job store this round) is written as
  "mosquitto + retire rabbitmq" — the unsafe whole, per ha-mqtt-prep: the
  retirement half needs kafka phase 3, but the MQTT half is independent and
  is simultaneously the sensor fix.

## Milestone order to "the house runs itself"

Principles: the sensor path is the prerequisite (3 of 5 ideas + the box
alarm need it); loops that don't need it ship in parallel (they are the
value, the sensors are the enabler); self-protection before comfort; LLM
only where determinism can't reach; the interface last.

- **M0 — make the sensor path real (foundation, one round + one HA step).**
  Split `kafka-mqtt` per ha-mqtt-prep option A: the safe MQTT half now =
  swap-fix PR (`main.go:97`) + `mosquitto` compose service (same creds,
  retained volume) + repoint `ha` + add the MQTT integration in HA —
  mosquitto *does* redeliver retained to wildcards, so the trace's
  restart-ordering trick disappears. In the same PR, fix `HA_ENGINE_URL`
  (expose the engine port on the compose network, or point at
  111.1.2.27:11434). Accept: eleven entities live under *Jarvis Agent*;
  `docker stop ha` → all unavailable (LWT); `docker start ha` → back.
  The rabbitmq-retirement half re-queues behind phase 3. Then: Nathan's rate
  number → `JARVIS_POWER_RATE`, so the cost sensor means something.
- **M1 — first loops that run themselves (no prerequisite, parallel to M0).**
  Idea 2 night-arrival lights (pure HA; both motion sensors live today) and
  idea 1 washer→dryer handoff (two live validations on one real cycle, then
  two persistent automations + a notify leg). After M1 the house
  self-operates two routines that matter, with zero agent involvement — the
  proof that the substrate is the right one.
- **M2 — the box protects itself (needs M0).** Idea 3 Jarvis-down alarm:
  `sensor.jarvis_current_job` unavailable ≥ 2 min → Discord notify + light
  cue. The keystone automation: the only one that protects the stack
  itself, and the cheapest.
- **M3 — energy-aware house (two independent tracks).** (a) Agent policy,
  no build: read the box-room split's ambient via MCP and run idea 4's
  heat-season variant — keep the split off while think jobs run warm, let
  the idle heat earn its keep. (b) Unblock setpoint control HA-side
  (SmartHQ climate entities, or a small custom component exposing raw
  `thermostat.v1`) so the loop can set temperatures, not just toggle.
  First confirm which split is actually in the box's room (the names are
  positional: Upper/Lower Front/Back/Middle).
- **M4 — the agent joins the loop (interface + reverse flow).** Voice T1:
  HA house-control tools in the voice service (voice-end-state M2) —
  "turn off the kitchen light" lands on the substrate M0–M3 built. Reverse
  flow: the house events the agent cares about (house empty → GPU/priority
  decisions; appliance stuck → a judgment, not just a notify) arrive at the
  box via HA webhook. The satellite comes back or is demoted per the voice
  notes — the Moshi decision gates whether its path matters at all.
- **M5 — stretch: self-maintaining.** The agent authors its own automations
  (`smarthq_create_completion_automation` already exists as a tool);
  seasonal policy variants of idea 4; anomaly correlation (the agent's own
  load ↔ the inverter/plant alerts the house already raises); and idea 5,
  the "Jarvis is working" light — last, because it is a toy (though a cheap
  canary that the sensor path survives).

M0 and M1 are independent and parallel. M2 needs M0. M3(a) needs neither.
M4 needs M0–M3 to be worth talking to.

## Recommendation

The arc is **sensors → routines → self-protection → energy → interface**,
and the single unblocking move is **M0**: the sensor path has been "one HA
step away" since 11-20 and it is still the thing three of the five ideas
wait on. The ready-queued `kafka-mqtt` job is the right vehicle — it just
needs the ha-mqtt-prep split (safe MQTT half now; retirement half after
phase 3) plus the `HA_ENGINE_URL` fix this note found. Run **M1 in
parallel** for the value that doesn't depend on it: by the time the sensors
are live, the house is already doing laundry and lighting itself. The house
already runs itself for the solar; M0–M2 make the agent's half of the house
real, and M4 is what "the house runs itself" actually sounds like.
