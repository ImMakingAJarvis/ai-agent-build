# moshi-voice-readout — drafted-but-disagreed: the window's two sides don't match yet

Status as of 2026-12-02 (think job; nothing below is acted on).

## What exists

- Plan: `docs/moshi-voice-plan.md` (PR #306, merged). Board: ELR-138..141 all in
  **Backlog** (checked via raw API 2026-12-02).
- Drafted in the working tree from the 11-29 investigation round:
  `docker/moshi/Dockerfile` (cu124 torch pin correct), the `moshi` compose
  service (:8124, profile `voice`), `jarvis-swap` engine-selection edits
  (bash -n clean; `wait_http` correctly counts only 2xx/3xx, so the pre-load
  404 trap is handled; MOSHI_LOAD_WAIT_S=1200), and the `VOICE_CALL_ENGINE`
  config block in `scripts/voice_service.py`.
- Resourced already has the voice-window machinery from the voice-call era
  (`OpenVoice`/`AcquireForVoice`, `for:["voice"]`, cmd/resourced/window.go) —
  ELR-139's window side is mostly there; its remaining work is the readiness
  details, the stack-status line, and the `engine=brain` regression dry-run.

## What does not exist

1. **`jarvis/moshi:local` is gone** — the 11-29 background build did not
   survive (`docker images` empty). The first `docker compose --profile voice
   up -d moshi` would **build the image inside a call window**: a multi-GB
   cu124 torch download + 15 GB HF weights + load + warmup against the 1200 s
   budget. ELR-138's build-and-prefetch is the gate, and "prefetch outside a
   window" must mean **host-side** HF download into `/opt/jarvis-moshi/hf` +
   image build (CPU work): the container cannot run beside the brain (19.6 GB
   held now + 16-18 GB Moshi > 24.5 GB).
2. **MoshiBridge does not exist.** `VOICE_CALL_ENGINE` is defined at
   `scripts/voice_service.py:152` (default `moshi`) and **never read again** —
   the voice service still always calls `VOICE_ENGINE_URL` = engine-voice:11436.
   No "Moshi mode" in docs/voice-call.md, no `specs/moshi.md`, and the voice
   image lacks `sphn` (only soundfile/numpy — the bridge needs opus framing).
3. **Consequence — the live default is a misconfiguration.** `VOICE_CALL_ENGINE`
   is not set in `~/.config/jarvis/local.env`, so `jarvis-swap out --voice`
   defaults to `moshi` (line 100) while the voice service ignores the flag.
   A trigger phrase today would: open the window, build/start the Moshi
   container, wait up to 20 min, and every LLM turn would hit the never-started
   engine-voice:11436. One-line interim fix until ELR-140 ships: set
   `VOICE_CALL_ENGINE=brain` in local.env (both sides back on engine-voice).

## What ELR-141's default decision must be compared against

The only measured numbers in the repo are `docs/wake-latency-measurements.md`
(2026-10-21): 0.206 s "pipeline" — but that is **first-token/first-byte for an
8-token reply on the Ollama+espeak-ng stack**, not a full turn on the current
path. The current WS path (voice_service.py:1740-1800) is: whisper CPU →
`ask_brain` **full** 27B generation → edge-tts with **"Collect all audio
first, then convert"** (line ~1789) → resample → stream. Realistic full turn
(utterance-end → first audio) is multi-second with no barge-in — the plan's
"seconds per turn", not 0.2 s. So ELR-141 should first **measure the current
path** (voice-container log timestamps: STT text → "speaking" status, 5-10
turns, P50) so the decision is measured-vs-measured. And it is not
"Moshi strictly better": the current `ask_brain` path has tools
(schedule_job/search_jobs); Moshi is audio-only — "queue a job" by voice still
needs the whisper-supervisor text path. The decision is conversation
latency/barge-in vs voice-side tool use, with the `VOICE_CALL_ENGINE` switch
as the mechanism.

## Options / next steps

1. **ELR-138 first, image + host-side weight prefetch + `specs/moshi.md` +
   lease.** No window needed; unblocks everything.
2. **Set `VOICE_CALL_ENGINE=brain` in local.env now** (config, not code) so
   the window's two sides agree until the bridge lands.
3. **ELR-140 (MoshiBridge) before flipping any default**: sphn into the voice
   image, the bridge class, ≤1 `/api/chat` at a time (server lock), mid-call
   degradation, `voice_session_test.py` moshi branch. Log inner monologue
   **per utterance, not per frame** (12.5 fps ≈ 750 lines/min would drown the
   log) — the `\x02` tokens are also a free transcript for satellite logging.
4. **ELR-139 tail**: readiness/tick details + stack-status line + the
   `engine=brain` regression dry-run (cheap once 138's image exists).
5. **ELR-141**: real call, latency/echo/barge-in, game preemption, then the
   recorded default decision — framed as above (baseline measured first).

## Recommendation

The plan is sound and the scaffolding is 70 % there; the order and the
interim flag are the gaps. Do ELR-138 (image + prefetch, no window cost), set
`VOICE_CALL_ENGINE=brain` in local.env as the stopgap, build the bridge
(ELR-140), then the 141 call decides the default on measured numbers.
