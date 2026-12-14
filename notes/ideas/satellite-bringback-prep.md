# satellite-bringback-prep — the satellite is hung, not unplugged: power-cycle first, bring it back only after the Moshi decision

2026-12-05, think job. Every state below verified live this round (HA API,
HA websocket logbook, docker, git, job store).

## Current state (checked 12-05 ~17:30 UTC)

- `assist_satellite.…09897c` = **unavailable** since **12-01 05:53:08Z**
  (21:53 PST), `restored: true` — 4 days unchanged. All satellite entities
  (media_player, switch, led, event, update) unavailable too.
- `device_tracker.…09897c` = **not_home**, last changed **12-03 11:43:47Z**
  — the router stopped reporting the MAC (20:f8:3b:09:89:7c, OUI *Nabu
  Casa*) **~2 days after** the integration died.
- The `select.*` config is intact on the HA side (wake word "Hey Jarvis",
  assistant Jarvis) — config survives a power cycle and usually a
  re-pair, but verify after one.
- The satellite was alive on 11-30 (last `tts.piper` generation 11-30
  09:22 UTC).
- **HA recorder is disabled** (history + logbook return zero rows for the
  whole period) — there are no HA-side logs for the offline window. The
  diagnosis below is the state-timeline inference, and it is the best this
  box can do. (Enabling the recorder is a one-line HA config change if
  post-hoc forensics ever matter again.)

## Likely causes (ranked by the timeline)

1. **ESP32 firmware hang (leading).** Integration dead 12-01, but the
   device's MAC held its Wi-Fi association / ARP entry until 12-03
   11:43Z. A power loss on 12-01 would have dropped the MAC off the router
   within an hour (ARP aging + DHCP lease expiry). A hung device keeps its
   association alive until the router's reauth timeout — ~2 days fits.
   **A power cycle fixes a hang; no re-pair needed.**
2. **Failed firmware auto-update at 12-01 05:53Z.** Nabu Casa satellites
   self-update; a bad flash can hang boot while the Wi-Fi client keeps its
   lease. Indistinguishable from (1) from here (the update entity is
   unavailable; recorder off). Same fix: power cycle; factory reset if it
   is bricked.
3. **Wi-Fi change (SSID/password/2.4 GHz band) — unlikely.** The satellite
   is 2.4 GHz only; a change would flip the tracker at the change time,
   not 48 h later. Check the router's change history only if step 5 fails.
4. **Plain power loss (unplugged, adapter, surge at 21:53) — unlikely**
   for the same ARP-aging reason, but it is the first physical check anyway.

## Bring-back procedure (needs hands on the device; ~15 min)

1. Confirm still dead: `GET /api/states/assist_satellite.…09897c` →
   unavailable (30 s, read-only — do this first, the device may have come
   back overnight).
2. Look at the device: LED state, USB cable/port/adapter.
3. **Power cycle: unplug USB 10–15 s, replug.** LED blink = joining Wi-Fi,
   solid = connected. (Covers causes 1, 2, 4 in one move.)
4. Re-poll the entity after 2–5 min. Expect `idle` + tracker `home`.
5. Tracker `home` but entity still unavailable → local stack broken:
   factory reset (pairing button) + re-pair via the HA mobile app; then
   re-verify the `select.*` wake word / assistant values.
6. Not on Wi-Fi at all → router: 2.4 GHz SSID/password/band changes since
   12-01, client list for the MAC.
7. End-to-end check: "Hey Jarvis" + a test question; the transcript should
   hit the voice service (`POST /voice/json` in its logs) and Piper should
   answer on the satellite speaker. **Run the TTS-verify measurement step
   in the same session** — it is HA-API-only (below).
8. Once back: check the firmware `update` entity for a pending fix; if it
   hangs again within a week, factory reset and note it in
   voice-output-redundancy.md.

## How it pairs with the voice-verify-window ordering

The parked verify (`voice-tts-verify`, waiting, 12-09T18:00Z wake) splits
in two, and only half needs the satellite:

- **Measurement** (`tts_get_url` on `tts.piper` + ffprobe): HA-API only.
  It can run **now, satellite dead** — it answers whether the 11-30 Piper
  voice adjustment landed (the 11-30 09:22 generation was post-adjustment).
  Cheap, unblocks the "is the engine even right anymore" question the
  verify's own continuation flagged.
- **Live AC4** (broadcast + Nathan's ears): needs the satellite speaker.

Moshi switch state (verified): the default is now `moshi` — the live
working tree's compose/jarvis-swap (which the window controller runs)
defaults `VOICE_CALL_ENGINE=moshi`, and MoshiBridge (ELR-139/140) is
deployed on the voice service. ELR-141 (first live call + default
decision) is still blocked: `jarvis-moshi` is `Exited (1)` since 12-03 on
the torch-inductor "Failed to find C compiler" failure, and the 12-04
eager fix (`NO_TORCH_COMPILE=1`, f8da4da on `epics/ELR-1`) is in the live
working tree's compose but **not on origin/main**, and the exited
container's env predates it (no `NO_TORCH_COMPILE`). Next voice window:
`jarvis-swap out --voice` runs `docker compose up -d moshi` from the live
tree, which **recreates** the container with the fix — after the window,
verify the env actually changed, and if eager turns out too slow for
real-time, rebuild the image with `build-essential` instead.

Sequence that keeps the verify from being wasted:

1. **Now, nobody needed:** ship the satellite probe (still zero
   `assist_satellite` references in the voice service — redundancy note
   option 1, ships from *that* note, not this one) so "satellite back" is
   evidence; run the verify's measurement step.
2. **12-09, Nathan back, in this order:** (a) Moshi test call on the phone
   → record the ELR-141 decision (satellite irrelevant — Moshi audio rides
   `/voice/ws`, the satellite can't carry it); (b) satellite bring-back —
   the procedure above, 10–20 min of physical work; (c) **only if** the
   satellite is back *and* (Moshi is not the default, or the A/B is out of
   band) → broadcast + AC4. If Moshi is the default, the verify shrinks to
   "is the fallback speaker's tempo acceptable" — one listen, not a
   session.
3. **"Satellite back" must NOT auto-trigger the old AC4-first flow.** That
   is the waste scenario from voice-verify-window.md: certifying the tempo
   of a speaker the Moshi decision just demoted. Bring-back unblocks
   hardware; the Moshi decision decides whether the verify is worth ears.

## What this memo does not own

The dead-speaker *policy* — fallback chain, probe design, silent
starvation — is voice-output-redundancy.md; the probe ships from there.
This memo owns: the state snapshot, the cause ranking, the physical
procedure, and the ordering against the Moshi decision.

## Recommendation

Treat the satellite as **hung, not unplugged**: bring-back starts with a
power cycle, not a re-pair. It is a 15-minute physical task this machine
cannot do remotely — nothing in the satellite's HA footprint suggests a
controllable power source (no smart plug in its entity set), so the
trigger stays "Nathan is back" (12-09) plus the probe's notify if it
happens earlier. Sequence: probe + measurement step now → 12-09: Moshi
decision → bring-back → scoped verify.
