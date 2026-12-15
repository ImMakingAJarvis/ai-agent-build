# house-safety-gap — the house hears its own alarms but detects nothing: no smoke, no water, no open doors

2026-12-07 (local 12-06), think job. Live pulls from HA 2026.10 (REST /api/states,
/api/history, MCP read-only). The safety slice of the house-end-state arc: what
protects the house today, what actually fires, what the SmartHQ fleet can do in an
incident, and the gaps toward "the house protects itself". Distinct from
ha-automation-ideas (five convenience loops) and house-end-state (the whole arc —
this note is its M2 "self-protection" slice, plus hardware gaps the arc never named).

## What actually exists (verified live)

- **Smoke/CO: zero real sensors.** The only "detection" is 7 acoustic listeners
  (binary_sensor.*_smoke_alarm_detected / *_co_alarm_detected) on the UniFi Protect
  cameras/doorbells — 5 live (front door, back door, G4 instant/Living Room,
  Sunrise, Mom's Doorbell), 2 offline. They *hear* an alarm's sound; they do not
  measure smoke or CO. 7 days of history: zero firings.
- **Water: zero sensors.** The only water entity in the whole house is the washer's
  "Water Supply Issue Detected" alert switch. No leak/freeze sensors under sinks,
  laundry, or water heater.
- **Doors/windows: zero house contact sensors.** Front door = smart deadbolt
  (lock.foyer_front_door_deadbolt: 166 state transitions in 7d — unlocked 00:43Z
  tonight, re-locked 00:45Z, battery 24% on 4 AAs, auto-relock off) + camera motion.
  Back door = camera motion only (fires daily). Windows: nothing. The Tesla camper
  has 13 door/window/lock sensors; the house has none.
- **Motion: dense and live.** Front Door (425 state changes/7d), Back Door,
  G3/G4 Instant, G4 Pro, Doorbell Lite, Sunrise (Upper Deck), Art Room camera,
  Mom's Doorbell person/vehicle/animal detection. Living Room MotionAware is
  `unknown`/dormant.
- **Presence: alive but coarse.** 5 persons (Nathan home, Lydia home, home_iphone
  home, homeai home, Liina not_home), 88 device trackers (phones + cameras mixed),
  zone.home = 4; trackers updated 00:24Z. Usable for "anyone home" logic.
- **Alarm panel: `alarm_control_panel.kakariko_village_alarm_manager`**
  (UniFi Protect), disarmed, ARM_HOME only, **no visible sensor wiring** — uninvestigated.
- **Cameras: 6 of 8 recording.** G4 Doorbell Pro + G5 Bullet offline since
  2026-11-30 — 7 days, nothing noticed (end-state property 5: "every failure
  visible within ~10 minutes" is not met).
- **Room temps via 8 plant probes** (ESP32 "Sensy One" — local sensors already work
  in this house). Art Room is the coldest at 13.3 °C. Matter Server integration is
  present (update.matter_server_update) — a possible path for new safety sensors.
- **Action surface:** 47 Hue lights (visual alarm); 6 camera/doorbell speakers +
  Sonos groups (audio alarm — untested); 7 notify services (Nathan's iPhone and
  Lydia's iPhone are the live ones — the inverter/MPPT automations already push to
  phones, so the human-in-the-loop channel exists today); deadbolt lock; alarm arm.
  **assist_satellite (the voice path) has been down since 12-01.**

## What GE/SmartHQ can do in a safety event

- **Dryer: Stop button** (pressable) + Ventblocked alert + "Unattended Clothes"
  notify — the one real fire-risk mitigation in the fleet (forgotten laundry).
- **Washer: Stop/Start** (state-dependent), remote cycle select, Water Supply
  Issue alert — the only water-related action available.
- **Six mini-splits: now real `climate.*` entities** (on/off + setpoint + mode —
  NEW since ha-appliance-scout on 11-26, which found setpoint unreachable).
  That unlocks freeze protection (hold above freezing when empty, cold nights)
  and cool-down. No water shutoff, no exhaust fans, no locks, no sirens in the fleet.

## Gap list toward "the house protects itself"

1. **No smoke/CO sensing** — acoustic-only; a dead alarm or muted mic = blind.
2. **No water/leak/freeze sensing** — frozen-pipe risk is unmonitored (Art Room
   already 13.3 °C; no forecast cross-check).
3. **No door/window contacts** — cannot distinguish "door open" from "door locked",
   or "window open on a freezing night" from anything else.
4. **Alarm manager uninvestigated** — the keystone for arming logic exists but is
   disarmed with no visible wiring; nobody knows what it would actually fire on.
5. **2 of 8 cameras dark 7 days, unnoticed** — coverage hole + failure-visibility gap.
6. **No house→agent path** (house-end-state M4): no webhook to the box; the
   jarvis-ha sensor path is broken in three layers; the agent never sees a safety
   event — only humans get notify.* pushes.
7. **Voice alarm path down** (satellite since 12-01); camera-speaker/Sonos path untested.
8. Minor: deadbolt battery 24% with 166 ops/week (real battery-life item);
   Living Room MotionAware dormant; both vacuums unavailable.

## Options / next steps

- **A. First safety automation, no hardware (one HA round).** Investigate what the
  UniFi alarm manager arms, then wire: any acoustic smoke/CO listener → notify all
  (phones) + camera-speaker alarm + deadbolt unlock if anyone home. The first
  loop that makes the house *do* something about fire, and a live test of the
  audio alarm path (gap 7) at the same time.
- **B. Freeze watch, agent policy, no build.** weather.forecast_home + Art Room /
  Upstairs plant-probe temps → forecast < 0 °C and zone.home empty → turn the
  splits on (climate entities now exist). Closes gap 2's worst case with nothing new.
- **C. Hardware: radio + real sensors (~$100–200).** Confirm the Matter bridge's
  devices, or add a Zigbee/Z-Wave dongle (the Sensy One ESP32s prove local sensors
  fit): 1–2 smoke/CO detectors, 2–3 leak sensors (laundry, sinks, water heater),
  2–4 door/window contacts. Closes gaps 1–3 for good. Nathan's buy.
- **D. Camera-health watchdog (small job).** Any camera unavailable > 30 min →
  notify. Closes gap 5; would have caught the 7-day outage on day one.
- **E. House→agent webhook for safety events (the M4 slice).** HA → box webhook
  waking the agent on smoke/CO acoustic, night deadbolt-unlock, washer water
  alert; the agent judges and escalates, never executes. Needs the M0 sensor-path
  vehicle first (same mosquitto/HA work, shares the round).

## Recommendation

**A + D now** (deterministic, no hardware, immediate protection and visibility),
**B in parallel** as a pure agent policy. **C is Nathan's hardware decision** —
it is the only option that actually closes gaps 1–3, and the Matter/Zigbee
question should be answered before the purchase. **E after M0**, riding the same
sensor-path fix. The single most protective line is A: today the house's entire
fire response is "five cameras hear the alarm, and that's it."
