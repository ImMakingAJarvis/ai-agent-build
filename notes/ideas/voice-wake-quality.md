# voice-wake-quality — the trigger is unmeasured at every layer, and the wake device is offline

2026-12-05, think job. Sources: `docker logs jarvis-voice`, HA API at
111.1.2.200 (`/api/states`, `/api/history`), `scripts/voice_service.py`,
`docs/voice-call.md`, `docs/openwakeword-vpe-confirmation.md`,
`docs/phase4-voice-ha-log-capture.md`,
`docs/wakeword-pulse-then-stop-diagnosis.md`, sibling notes
`voice-in-production.md` (11-23) and `voice-latency-map.md` (11-20),
Discord logs. Scope is the **wake stage only** — distinct from
voice-in-production (call-level stats/latency).

## What I found

1. **The wake word does not currently exist on this machine.** The VPE
   satellite (`home_assistant_voice_09897c`) has been offline since
   **12-01 05:53 UTC** (~4.5 days: `assist_satellite` unavailable/restored,
   device_tracker `not_home`, every entity `unavailable`). The only live
   voice entry today is the browser/PWA trigger phrase on the raw-audio
   path: one call in the current container (Dec 3 21:24, STT "Okay, talk
   to me", 327 s quiet → ended; plus a 21:44 "resourced unreachable —
   degrading" window request).
2. **No layer records the trigger.** The VPE is opaque (ESPHome, no SSH
   from here; openWakeWord scores never leave the device). HA logs no
   wake events and no utterances (the dead-`stt.speech_to_phrase` episode,
   ~Oct 23–24, proved that "wake fired but nothing transcribed" is
   invisible — the pipeline just stalls `listening` 7–20 s and times out).
   The voice service logs only downstream results, and its logs are
   json-file, wiped on every container recreation (current log covers Dec
   3 → now only). Consequence: **false-trigger rate, missed-wake count,
   and ambient conditions are all unknown — not just small-sample,
   unmeasured.**
3. **The historical record is manual and small:** 2026-10-26 controlled
   rounds = 1/3 full pipeline, 1 device-only reaction (VPE→HA handoff
   drop), 1 no reaction (owner: "it spins and eventually stops"); 2026-10-26
   ambient = Sonos music playing through the test window; 2026-10-27 root
   cause of the spins = dead STT (recovered by 11-24, when the last HA
   conversation ran: `stt.speech_to_phrase` active 21:19 UTC =
   `conversation.jarvis_voice` last state); 11-18…23 satellite **online but
   zero `/voice/json` for 4+ days** (unused, not broken) plus one 12-minute
   browser test burst (9 POSTs).
4. **Two different "wakes" are conflated.** (a) The VPE's openWakeWord
   ("Hey Jarvis") — the only stage that can false-trigger on ambient
   speech (TV, music, other people). (b) The server-side trigger-phrase
   regex on the audio path ("talk to me", "let's talk", …) — a TV line
   containing one of those phrases opens a 60-min GPU window; by design
   the −40 dBFS addressed gate does *not* gate the trigger (a quiet
   "talk to me" still starts a call, `voice_service.py:1080-1085`).
5. **Knobs exist but are untunable without data:** OWW sensitivity
   (Slightly/Moderately/Very) and model (Hey Jarvis / Hey Mycroft /
   Okay Nabu) selects in HA, `VOICE_LEVEL_MIN_DB` (−40), the trigger
   regex, the satellite's 120 s turn timeout.

## Options / next steps

1. **Persistent structured voice event log (JSONL on a host-mounted
   volume):** every wake-adjacent arrival, STT text, dBFS,
   trigger/goodbye match, call start/end, window state. Survives container
   recreation; turns "the rate" from speculation into arithmetic. No
   behaviour change, small PR.
2. **Wake-event capture at the HA boundary:** the `jarvis_voice`
   integration sees every satellite turn — log/POST timestamp + text +
   latency per turn. Separates "satellite sent nothing" (OWW miss or
   device stuck state) from "sent an empty transcript" (STT/handoff drop) —
   the two distinct October failures.
3. **Ambient snapshot at each trigger:** on call start the service queries
   HA (token exists) for active media players +
   `sensor.nathan_s_iphone_awake` and stores it with the event. This is
   the Oct 26 manual capture, automated — false triggers finally get their
   ambient condition attached.
4. **Confirmation gate (the only false-trigger mitigation deployable
   today, no device access):** require the first utterance after a
   satellite wake to contain the address word or a trigger phrase;
   otherwise silently drop + log. Same guard on the audio path before a
   trigger phrase may open the window.
5. **Power the VPE back on, then tune with data:** run 1–3 for ~2 weeks,
   then set OWW sensitivity/threshold from recorded false triggers instead
   of guessing. Fallback entry in the meantime: browser button / Discord
   `!call` — deterministic, and everything downstream of the wake stage
   (call state machine, swap window, engine-voice, soon Moshi) already
   exists.

## Recommendation

Don't tune a threshold the device can't reach yet and nobody has measured:
ship **1 + 3** (server-side only, one small PR), then power the VPE and
collect two weeks before touching OWW sensitivity. Land **4** as the
immediate false-trigger guard — it is the only one of these that changes
trigger behaviour today, and it is logged-and-reversible. Note for the ELR
Moshi work: Moshi replaces the per-turn engine, not the wake stage — this
problem survives the Moshi merge, and the `/voice/ws` entry keeps the
trigger phrase as the call opener.
