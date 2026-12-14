# voice-output-redundancy — one satellite, one SPOF: the call silently starves, and nothing in the stack noticed

2026-12-02, think job. Live state checked 2026-12-02:
`assist_satellite.home_assistant_voice_09897c_assist_satellite = unavailable`
since **2026-12-01 05:53 UTC**, with `attributes.restored: true` — HA has
restored the entity from config, i.e. the *device* is gone (power?), not a
transient blip. It is the house's only satellite (mic **and** speaker). No
code in the stack polls it (grep: zero references); nothing noticed.

## What a call does when the speaker is dead (today)

- The satellite path is input *and* output in one device: wake word runs on
  the satellite's ESP32, the transcript rides HA Assist → `jarvis_voice`
  integration → `POST /voice/json`, and the reply is spoken by **HA's own
  Piper add-on** (`tts.piper`, tuned by PR #244) on the satellite's media
  player — the edge-tts WAV the voice service returns is thrown away
  (`conversation.py:86` does `async_set_speech(reply_text)`).
- Satellite dead ⇒ **zero input, zero output** on that path. A call on that
  path simply stops receiving turns; the 5-min idle timer (`voice-call.md`)
  ends the session, the window is released. **Silent starvation — no error,
  no log, no alert anywhere.**
- A call started from the phone (PWA `/app` or `/voice/chat`, WS
  `/voice/ws`) is **completely unaffected**: mic in, edge-tts out over the
  socket, HA not involved. This path is proven live: the Nov 18 session had
  7 × `POST /voice` from Nathan's phone (111.1.2.216).
- So today's de-facto state: **the phone is the only voice speaker**, and
  there is no hands-free input in the house at all.

## Fallbacks, ranked

1. **The phone (PWA / `/voice` page, :8443)** — full two-way call,
   already works, the only fallback that preserves conversation. Cost:
   someone opens the page; no wake word.
2. **Local Piper on a room speaker (one-way)** — `tts.speak` (engine
   `tts.piper`, offline on HA, already tuned) targeting a healthy
   `media_player` (Kitchen Nest, Sonos zone, HomePod — all `idle/off` and
   available today). Keeps replies *audible in the house* when the
   satellite is down; no round trip. Requires a target-speaker config and
   a small change (integration or HA automation); today nothing does it.
3. **The voice-channel epic (the permanent fix)** — approved design
   (`docs/voice-channel-design.md`, kanban T1–T12): UniFi camera mics in,
   Sonos RCP `announce` / Cast / UniFi talk out, HA out of the audio path
   entirely. That is what "speaker redundancy" actually becomes: N
   room speakers, health-checked, room-routed.

## The minimum probe

The observed failure mode is "device offline", and HA reports it exactly:
`state == "unavailable"` (+ `restored: true` = fully gone, vs. a momentary
blip). One `GET /api/states/assist_satellite.<id>` per 5 min is the whole
probe. Where it lives: **the voice service** (owns the voice domain, already
a container with a background-task pattern), token via env (the HA token
already exists on this box; env file, never committed).

- **Edge-triggered, not level:** Discord-notify on the *transition*
  available→unavailable (after 2 consecutive polls, ~10 min, to skip
  re-pair blips) and on unavailable→available. Level-triggered = one
  message every 5 min.
- Expose `satellite: up|down(since …)` on `GET /voice/session` — the
  dashboard and, later, Moshi's bridge read the same endpoint.
- **"Satellite back" is the unpark trigger**: the parked TTS verify
  (`voice-tts-verify`, deferred to ~12-09) should run off that notify, not
  a calendar date — the satellite may be back Friday or not back at all.
- Honest limit: an entity-state probe cannot catch "satellite online,
  speaker physically dead/muted" (state would be `idle`). Acoustic
  verification needs a mic in the loop — that arrives with the
  voice-channel epic, not before.

Cheaper alternative: an HA automation on the state change →
`notify.mobile_app_nathan_s_iphone` (service exists, verified 2026-12-02).
Zero repo changes — but only Nathan's phone learns; the stack itself
(voice service, dashboard, Moshi) still can't. The voice-service probe is
the one worth doing; the automation can coexist for free.

## Why this matters *before* ELR-141 (Moshi)

- ELR-141's live verification will necessarily run **on the phone** — the
  satellite can't carry a Moshi call (Moshi audio only flows over
  `/voice/ws` to a client; the satellite is a text-path device today).
  Record that framing on the item: the measured baseline and the Moshi
  A/B are phone-speaker measurements; the satellite path is untestable.
- After ELR-140/141, "the speaker" becomes **the WS client**: dead
  satellite = one fewer client, the call keeps working on the phone, and
  "is the speaker alive" is already session state (client connected) —
  no HA polling needed for the audio path. The HA-side probe then only
  guards the *text* path and the hands-free input.
- Ordering consequence: the satellite probe is useful either way, but
  option 2 (HA announce fallback) is throwaway if Moshi lands soon —
  hold it until the ELR-141 decision is recorded.

## Options / next steps

1. **Voice-service satellite probe** — ~40 lines: 5-min poll, 2-strike
   edge triggers, Discord notify both directions, `/voice/session` field.
   No window, no new port. (Do first.)
2. **Doc the fallback chain** — "Speaker down" section in
   `docs/voice-call.md`: phone = full fallback; `tts.speak` on a room
   speaker = one-way fallback; satellite path = neither. (Do with 1.)
3. **One-way HA announce fallback** (Piper → Nest/Sonos) — hold until
   post-ELR-141; likely obsolete if Moshi becomes the default.
4. **Voice-channel epic T1–T12** — the strategic answer to "one
   satellite is the speaker"; already on the kanban. Moshi first
   (planned), channel epic as the redundancy build-out behind it.
5. **TTS verify re-trigger** — wire the parked `voice-tts-verify` to the
   probe's "satellite back" notify instead of the 12-09 date.

## Recommendation

Ship 1 + 2 (probe + doc, one small PR, no VRAM window): the stack finally
*notices* a dead speaker, and the TTS verify unparks on evidence instead of
a date. Hold 3 until ELR-141 records its decision; treat 4 as the real fix
and 5 as a one-line wiring on top of 1. Until then, tell the house the
truth: **while the satellite is dead, the phone is the only speaker —
and nothing about that was visible to the system until this note.**
