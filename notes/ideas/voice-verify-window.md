# voice-verify-window — the verify is downstream: Moshi decision first, satellite-back as the gate

2026-12-05, think job. All states below checked live this round (HA API, job
store, queue, container, code grep).

## What each thread actually is

**A — voice-tts-verify** (queue: `waiting`, timeout-wake 2026-12-09T18:00Z,
sentinel `nathan-tts-ears`). Not what the title suggests: PR #244 (the persona
fix) **merged 11-13** and is deployed. What remains is verifying the
*satellite's* TTS tempo after Nathan adjusted Piper voices on 11-30. Its own
continuation already knows the original "Piper 3.5–4.2 s" PASS criterion is
void — on wake it must *re-identify the engine* (controlled broadcast, watch
which `tts.*` moves) and measure the natural band ~3.5–4.5 s. Live fact from
today: the last TTS generations before the satellite died were `tts.piper`
11-30 09:22 UTC and `tts.google_translate_en_com` 11-21 — so Piper is the
probable live engine, unproven.

**B — the satellite** (entity `assist_satellite.…09897c`): `unavailable`,
`restored: true`, unchanged since **12-01 05:53 UTC** — the device is gone
(power/re-pair), not blipped. It is mic **and** speaker in one: dead satellite
= no hands-free input, no satellite output, and a satellite-path call silently
starves on the 5-min idle timer (nothing polls it — `voice_service.py` has
zero `assist_satellite` references; the 12-02 probe recommendation was never
shipped).

**C — Moshi ELR-138..141** (branch `epics/ELR-1`, board states per 12-04 —
Plane is 429-storming today): 138 Done (12-03: image, 15 GB prefetch, lease,
spec), 139/140 In Progress (MoshiBridge committed 0cf6e98 and **deployed** to
the live voice service per the 12-05 drift note), 141 **Blocked** on: a real
call from Nathan inside a voice window (brain out — only the window controller
opens it, never a brain round) plus first live verification of the
`NO_TORCH_COMPILE` eager fix (container `Exited (1)` since 12-03's
`torch._inductor` failure; the 12-04 fix has never run).

## What each gates (the dependency graph)

- **B gates A** — every live step of the verify (broadcast, engine
  re-identification, AC4) needs the satellite's speaker. The *measurement*
  step (tts_get_url + ffprobe) does not — it is a plain HA API call.
- **C gates A's value, not its runnability** — 141's recorded decision sets
  what "the speaker" is. If Moshi becomes the `VOICE_CALL_ENGINE` default,
  the satellite path (text in, TTS out) is a *secondary* speaker; AC4-verifying
  its naturalness is nice-to-have, not the voice decision.
- **C does NOT gate on B** — a Moshi call runs on the phone over `/voice/ws`;
  the satellite is a text-path device and cannot carry Moshi audio (12-02
  note). So the phone is the speaker for the thing that matters most.
- **A gates nothing** — worst case it stays parked; nothing downstream waits
  on its AC4.

So: **A is downstream of both B and C. B and C are mutually independent.**
Nothing in any thread needs the 4090 outside C's own controller-scheduled
window; the only shared scarce resource is Nathan's attention after 12-09.

## The waste scenario

The 12-09 wake is a *calendar* trigger (his return), evidence-agnostic. If the
satellite is back and A runs first — broadcast, AC4, "does it sound natural?"
— it certifies the tempo of the secondary speaker and spends Nathan's ears on
the path C is about to demote. Worse, that is the same attention the 141 call
(which defines the future speaker) needed. Running A first and C second means
the recorded decision lands with a stale mental model: "the satellite voice is
verified" hanging over a decision that just made it moot.

## Sequence that keeps the verify from being wasted

1. **Now, parallel, no window, no Nathan:** ship the satellite probe (12-02
   note option 1 — ~40 lines in the voice service: 5-min poll, 2-strike edge
   triggers, Discord notify both directions, `satellite: up|down(since)` on
   `/voice/session`). It makes "satellite back" a stack-visible *evidence*
   signal and becomes A's real re-trigger. Also: ELR-139/140 tails (stack-status
   line, `engine=brain` dry-run, voice-call.md "Moshi mode" section,
   `voice_session_test.py` moshi branch) — plain code, no window.
2. **12-09+, Nathan's attention, in this order:**
   a. **Moshi test call first** (phone; controller opens the window; first
      window pays the warmup — expect eager mode to hold, else `build-essential`
      rebuild and rebook). Record the 141 default decision.
   b. **Satellite question** — one line: power it / re-pair, or accept it dead
      until the voice-channel epic (T1–T12) makes "one satellite" a non-issue?
   c. **Only if the satellite is back:** broadcast → engine re-identification
      → objective A/B (natural band ~3.5–4.5 s). **AC4 only if** (a) decided
      *against* Moshi-default (satellite path stays primary) **or** the A/B is
      out of band (then chase the engine config — his UI or the still-unanswered
      11-12 SSH offer).
3. **Keep the 12-09 date wake as a cheap no-op check**: satellite still down
   → re-park, zero cost. The real triggers are "satellite back" (probe notify)
   + "141 decision recorded" — both evidence, not dates.

## Options / next steps

1. Satellite probe in the voice service (do first — it is the missing sensor
   in this whole diagram; spec it in the same PR per the specs rule).
2. ELR-139/140 code tails on `epics/ELR-1` (no window, no satellite).
3. Rewrite A's continuation at 12-09 to the order above (Moshi call → satellite
   question → A/B → conditional AC4); do NOT let the calendar wake execute the
   old AC4-first flow.
4. Ask the satellite question (b) *bundled* with the 12-09 attention session —
   not before, he deferred it once and it needs a decision, not a nudge.
5. **Hold** the one-way HA announce fallback (Piper → Nest/Sonos) until after
   the 141 decision — throwaway if Moshi becomes the default (12-02 note).

## Recommendation

Run the threads in dependency order, not arrival order: **C's decision before
A's verify; B's hardware as the gate, not the 12-09 date, as A's trigger.**
Concretely: probe + Moshi code tails now; at 12-09 do the Moshi call and
record the default, then ask about the satellite, then run the verify as the
scoped-down "is the fallback speaker's tempo acceptable" check — with AC4 only
when the satellite path still matters. That is the only order in which the
verify's effort and Nathan's ears are never spent certifying a speaker that
has already been demoted.
