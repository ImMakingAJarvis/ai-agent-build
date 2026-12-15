# voice-end-state — voice is the house's ambient interface: conversation, action, awareness — and no single device owns it

2026-12-05, think job. Synthesizes the four stage-level voice notes
(`voice-latency-map` 11-20, `voice-in-production` 11-23,
`voice-output-redundancy` 12-02, `voice-wake-quality` +
`voice-verify-window` 12-05), `docs/moshi-voice-plan.md` (ELR-1),
`docs/voice-channel-design.md` (T1–T12), and `scripts/voice_service.py`
+ `scripts/voice_prompts/jarvis.txt`. This note is the "what is this for"
the stage notes don't give.

## What this is for

Voice is the ambient interface to the agent: you don't walk to a screen to
talk to the house, you talk to the room. Three jobs, in value order:

1. **Awareness / presence** — ambient Q&A: "what are you doing?" (job
   store), "what did we do about X?" (vector graph), "what's queued?"
   Voice is the only interface usable without touching a device, so it
   must carry the readouts.
2. **Action** — the house reacts (lights, climate, media, locks) and the
   agent reacts (queue a job, flip a mode flag). This is the difference
   between a voice demo and an interface you rely on.
3. **Conversation** — full-duplex, natural, persona. The *feel*; and the
   part the other two can't fake — a turn-based STT→LLM→TTS pipeline with
   5–12 s turns (measured) does not feel like conversation, no matter how
   much we cut.

The end state is not "a faster wake→engine→Piper pipeline." The pipeline
**splits**: conversation becomes full-duplex (Moshi), action becomes
short deterministic turns. Both keep one persona and one memory.

## What it should feel like (end-state properties)

- **Alive in under a second.** In a call, Moshi's model latency is ~160
  ms; the budget is wake + endpointing. SLO: P95 wake → first word < 2 s
  (today: ~8–12 s perceived on the satellite; service-side p50 5.2 s,
  max 12 s — voice-latency-map).
- **Interruptible, no "ready?" prompts.** Barge-in mid-utterance; a
  natural pause is not a turn end. Moshi gives this for free; the LLM
  path stays turn-based and is fine for one-shot actions.
- **In the room you're in.** The reply comes from the nearest speaker
  (room-routed), not from one satellite. Any mic or speaker dies and
  voice keeps working — and the stack notices within ~10 minutes
  (today: the satellite has been dead 4+ days and nothing noticed).
- **Every failure visible.** Every wake, transcript, route and stage-ms
  logged persistently (survives container recreation). Tool failures are
  spoken honestly; never a hallucinated "queued it."
- **Local, cheap, never fights a game.** No cloud TTS on the satellite
  path (today every satellite turn pays for an edge-tts WAV that HA
  throws away); the voice window is a resourced 4090 lease and a game
  start ends the call gracefully.
- **Same persona on every surface** — one prompt, one memory, Jarvis.

## Which capabilities are reachable by voice

Tiers, end-state order:

- **T0 Conversation + awareness (in-call, brain-free):** chat, job
  status, queue, "what did we do about X." Key constraint: **during a
  Moshi call the brain is out** (swap window), so everything reachable
  in-call must run without the 27B — file reads, CLI calls, HA API. The
  iGPU 3B is free for classification if ever needed.
- **T1 House control (deterministic actions):** HA remains the source of
  truth and the MCP tools already exist on this box (lights, climate,
  covers, locks, media, appliances, vacuum, todo). "Turn off the kitchen
  light" is a function call with arguments — no LLM required. Today's
  voice has **zero** house tools; this is the biggest value gap.
- **T2 Agent actions:** `schedule_job` (broken in production — the
  `jarvis-jobs` binary was never baked into the voice image),
  `search_jobs`, and the mode-flag flips (the prompt currently tells
  Nathan to "type it on Discord"; the flags are files — voice can flip
  them with the same semantics as `!automode`).
- **T3 Escalation:** anything beyond T0–T2 → "I'll queue that for the
  worker" (T2), or the per-turn LLM path with a spoken "one second"
  (iGPU fallback ~8 s — acceptable for a rare turn).

In Moshi mode the reach mechanism is the **whisper supervisor the plan
already keeps** (trigger/goodbye/gating): extend it with a deterministic
intent layer over the transcript (fixed T1/T2 action set: templates + HA
entity names), execute server-side, Moshi speaks the result. No second
LLM in the call path — that is what keeps the 160 ms budget.

## Gap list vs today's wake→engine→Piper

| stage | today (measured) | end state |
|---|---|---|
| wake | unmeasured at every layer (OWW opaque on the ESP32); one device, dead since 12-01; no persistent log | server-side wake loop (channel epic T3) — scores logged; multi-mic; confirmation gate until measured |
| input | satellite on-device STT; phone audio; nothing else | camera mics (T2), satellite optional; per-room pre-roll + VAD |
| engine | turn-based 27B: warm TTFT 0.3 s / cold ~3 s, **non-streaming** (waits for the whole reply), no barge-in; iGPU fallback 8 s | Moshi full-duplex ~160 ms (decision pending, ELR-141); LLM path demoted to actions, streaming |
| tts | double TTS on the satellite path (edge-tts WAV discarded, HA Piper speaks); cloud TTS; whole-reply wait | one TTS per turn, local, sentence-streamed; in a call: no TTS stage at all |
| output | one satellite SPOF; nothing polls it; calls starve silently on the 5-min idle timer; the phone is the de-facto only speaker | room-routed sinks (Sonos/Nest/UniFi), health-checked; satellite probe with Discord notify |
| capability | 2 tools (`schedule_job` broken, `search_jobs`); zero house control; mode switches = "type it on Discord" | T0–T3 above |
| truth | no per-turn stage stamps; logs wiped on recreation; the deployed service has lagged main (268 commits behind as of 11-23) | persistent JSONL event log; deploy = main; every turn stamped with route + ms |

## Milestone order

Principles: evidence before tuning (instrumentation gates every "is it
fast enough" question); decisions before the investments that depend on
them; redundancy is what turns a demo into an interface you rely on; do
not over-invest in the HA satellite path (it is a device, not a
platform).

- **M0 — truth & repair (now, no window, no ears).** Pin the voice
  deploy to main; bake the `jarvis-jobs` CLI (fix `schedule_job`);
  per-turn stage stamps + persistent JSONL event log; the satellite
  probe (5-min poll, edge-triggered Discord notify both ways,
  `satellite: up|down(since)` on `/voice/session`) — it also re-triggers
  the parked TTS verify on evidence instead of the 12-09 date. This is
  `voice-in-production` #2+#3 plus `voice-output-redundancy` #1+#2 in
  one small PR.
- **M1 — decide the feel (Nathan's ears, ~12-09).** ELR-141: one real
  Moshi call from the phone → record the `VOICE_CALL_ENGINE` default.
  Per `voice-verify-window`: Moshi decision first, the satellite
  question second, the satellite TTS verify only if the satellite path
  is still primary.
- **M2 — capability surface (after M1, no window).** Voice tools v2:
  mode-flag flips, job-status/memory readouts (file-based, brain-free),
  HA house control; in Moshi mode via the bridge intent layer. Gated on
  M1 because the intent layer's shape depends on the Moshi decision.
- **M3 — channel epic T1–T7 (the redundancy build).** Camera mics +
  Sonos/Nest sinks + room router + the server-side wake loop — wake
  becomes *measurable for the first time* because the loop runs in our
  code, scores and all; HA leaves the audio path; T11 harness + latency
  benchmark lands when T7 does (that is where the SLOs above get
  verified, not estimated).
- **M4 — stretch.** Multi-room polish (T12); satellite re-paired as an
  optional esp32 MicSource or accepted dead; the TTS verify only if it
  still matters.

M0 is now; M1 is attention-gated, not calendar-gated; **M2 and M3 are
independent of each other and can run in parallel** — M3 is the
strategic bet that makes "one dead satellite" a non-issue.

## Recommendation

The four notes are each right about a stage; the missing decision is the
shape: **split the pipeline.** Ship M0 now — it is cheap and it is the
only thing that makes the rest verifiable. Hold M1 for the first free
window of Nathan's ears: that one decision demotes or promotes a whole
set of follow-ons (the satellite TTS verify, the latency map's cuts, M2's
shape). Then M2 ∥ M3. Until M3, the honest story for the house: the
phone is the speaker, the satellite is dead, and the stack now knows
both facts.
