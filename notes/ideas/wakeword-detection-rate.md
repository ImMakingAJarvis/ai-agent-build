# wakeword-detection-rate — one reconciled number: ~2/3 detection when the device is healthy, false positives per day = unmeasured (not zero)

2026-12-12, think job. Task: reconcile the `docs/openwakeword-*` results into
one number — detection rate vs false positives per day — and say what Nathan's
ears would change. Sources: `docs/openwakeword-test-results.md` (10-22),
`docs/openwakeword-vpe-confirmation.md` (10-26),
`docs/wakeword-pulse-then-stop-diagnosis.md` (10-27), the prior think note
`notes/ideas/voice-wake-quality.md` (12-05), live HA at 111.1.2.200 today,
`docker logs jarvis-voice` (7 d). Builds on, does not repeat, the 12-05 note.

## The reconciliation

The three docs measure three different things and are routinely quoted as one.
Laid side by side:

| Date | Test | What it measures | Number |
|---|---|---|---|
| 10-22 | Build machine, espeak synthetic audio | Model loads & scores (functional, not a rate) | n/a — "ALL TESTS PASSED" |
| 10-26 | 3 controlled rounds, owner says "okay jarvis, the sky is blue" at the VPE | Device reaction / end-to-end pipeline | **2/3 device reaction, 1/3 end-to-end** (round 1: no device reaction but full pipeline ran — attribution argues the wake did fire, so device-level is 2–3/3) |
| 10-27 | 11 h HA history capture, 10-26→10-27 | Wake bursts observed in the wild | **7/7 wake bursts detected** (16:30, 17:35, 17:56, 20:35, 23:45, 23:46, 10-27 13:03) — every one stalled at `listening` because HA's STT was dead, but every one *fired* |

**The one number:** when the VPE is in a healthy state, openWakeWord detection
is effectively **~100% (7/7 observed bursts, plus round 1's attributed fire)**;
the controlled-test miss (round 3, zero reaction) correlates with the
pulse-then-stop stuck state — the device that had just "pulsed until it
stopped" — not with ambient conditions. So: **detection ≈ healthy-state
reliable; the historical 1/3–2/3 figures are a device-state artifact, not a
detector-sensitivity artifact.** End-to-end success in the same window was
1/3, and that gap was entirely HA's dead STT (fixed by 11-24, when the last
real HA conversation ran).

**False positives per day: unmeasured — the honest value is "unknown", not 0.**
No layer records them: the VPE is opaque (OWW scores never leave the device),
HA logs no wake events, and the voice service log (json-file, wiped on container
recreation) shows **0 wake/trigger/`/voice/json` events in the last 7 days**.
The one ambient-condition capture ever made (Sonos music playing during the
10-26 window) produced no recorded false trigger, and Nathan has never reported
a phantom wake — weak, anecdotal evidence FPs are rare, but it is not a rate.

## Current state (checked live today, 12-12)

- The VPE satellite is **back online** (`assist_satellite...idle`, entities
  updated 2026-12-12 08:59 UTC) — it had been offline since 12-01 per the
  12-05 note. Wake-word select reads "Hey Jarvis", sensitivity
  "Moderately sensitive" (both changed at the same 08:59 timestamp — someone
  or something reconfigured the device today; worth confirming with Nathan
  whether that was him).
- Zero wake events have reached the voice service since it came back — no
  misses to count, no false triggers to count. HA's history for the satellite
  is empty (short retention), so even the online window has no durable record.
- None of the 12-05 recommendations (JSONL voice event log, ambient snapshot,
  confirmation gate) has shipped — the instrumentation gap is unchanged.

## What Nathan's ears would change

His two standing reports reframe the whole problem:

1. *"It activates, but it just spins and eventually stops."* — His ears have
   never disputed **detection**; he hears the beep and the light every time it
   works. What his ears report broken is the **post-wake leg** (the silence
   after the beep). The reconciled data agrees: detection was never the weak
   link; STT/handoff/playback were. Any "improve wake detection" work would be
   tuning a stage his own experience says is fine.
2. *"I think I heard something talk the first time?"* (round 1) — His ears
   cannot distinguish a real reply from pipeline noise; that is a TTS/playback
   reliability complaint, again downstream of the wake.
3. What his ears would **add** that no log has: he has never mentioned a false
   wake (TV, music, conversation triggering Jarvis unprompted). If FPs were
   common he would have noticed — the device beeping at the dinner table is
   unforgettable. That is the strongest available evidence FP/day is low, and
   it argues **against** spending effort on sensitivity reduction.

## Options

1. **Accept the reconciliation and stop tuning detection.** The number is
   "detection works when the device is healthy; FPs unmeasured but anecdote
   says rare." Spend nothing on OWW sensitivity; the knobs stay where they are
   (Hey Jarvis / Moderately).
2. **Ship the 12-05 instrumentation anyway (JSONL event log + ambient
   snapshot), now that the satellite is online.** Two weeks of data would turn
   "unmeasured" into a real FP/day and miss/day number. Small PR, server-side
   only, no behaviour change.
3. **Ask Nathan about today's 08:59 reconfiguration** (sensitivity set to
   Moderately, satellite back from a 11-day outage) — if he changed it on
   purpose, the device state question is answered; if not, something else
   touched it and that is a defect worth a job.
4. **Confirmation gate as the FP guard** (12-05 option 4) — still the only
   deployable false-trigger mitigation, but with Nathan's ears saying FPs are
   rare, this drops from "recommended" to "cheap insurance".

## Recommendation

Adopt the reconciled number — **detection ~100% in healthy state (7/7 + 1
attributed), end-to-end was 1/3 only because of the now-fixed dead STT,
FP/day unknown with anecdotal evidence it is low** — and do **not** tune wake
sensitivity. The one action worth taking is option 3 (a one-line Discord ask
about today's reconfiguration), with option 2 as the follow-up Nathan may want
now that the device is finally back online: the measurement window is open,
and unlike October it will be measuring a device that is actually powered.