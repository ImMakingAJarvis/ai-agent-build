# brain-vision-gap — load the brain's own mmproj (it's already on disk) instead of rebuilding anything

Think job, 2026-11-23. The brain engine (llama.cpp :11434) serves
Qwen3.8-27B with no vision projector, so any round that Reads an image
gets `500 image input is not supported` from the server, the round dies,
and the job auto-pauses. Recurring: ~5+ jobs have hit it (diagnosis job
chat-1795295969-b9e4; interim rule is "no images on brain rounds").

## What I found (facts, checked live this round)

1. **The 500 is a one-flag gate in the brain's own binary.**
   `strings /opt/jarvis-engine/bin/llama-server` contains
   `"image input is not supported - hint: if this is unexpected, you may
   need to provide the mmproj"`. No rebuild is needed — the pinned build
   (b11815) already supports `--mmproj`; it just isn't passed in the
   compose `command:` (docker-compose.yml, `engine` service).
2. **A matching projector for the brain's exact model already exists on
   this box:** `/opt/jarvis-vlm/models/mmproj-Qwen3.8-27B-F16.gguf`
   (0.93 GB, unsloth). The brain's model dir `/opt/jarvis-engine/models/`
   is ro-mounted into the container, so "install" = copy file + compose
   flag. No image rebuild.
3. **EVB-21 already smoke-tested exactly this** (docs/benchmarks/
   image-describe-vlm-benchmark.md, "First check"): brain GGUF + this
   projector loaded and **OCR'd the pangram test card perfectly**
   (CPU run, 216.6 s/image; on the 4090 the vision-encoder + prefill cost
   is seconds, the 4090 prefills ~20–180K tok/s). It was left as a
   follow-up because touching the engine's startup was out of scope.
4. **VRAM math fits, with one squeeze.** Brain ≈ 20.4 GB at 128K
   (docs/benchmarks/qwen38-27b…); 4090 24.0 GB → ~3.6–4.4 GB free at
   idle (snapshot today: 19.6/24.0). Projector adds ~1.0–1.2 GB →
   ~2.5–3.4 GB free. Photo work (needs brain out) and the iGPU helper
   are unaffected. The one casualty: the `image.describe` GPU worker's
   lease (`IDESC_MIN_FREE_MB=4096`, 2B peak measured 3244 MiB) sits on
   the borderline after the projector lands → it will fall back to the
   CPU 8B (~60 s–4 min/image) a bit more often. Tunable by lowering the
   lease to ~3300.
5. **Deploy mechanics are sound if timed right.** Every re-arm path
   (`docker start jarvis-engine` in internal/engine/enginemgr.go,
   `docker compose start engine` in the watchdog) preserves an existing
   container's command — so a one-time `docker compose up -d engine`
   (recreate with `--mmproj`) is sticky: window-controller and watchdog
   re-arms keep the new flag. The hazard is only *when*: recreating
   mid-round kills the round serving (the 2026-11-04 incident class).
   Do it inside a swap/maintenance window while the brain is stopped —
   the window controller's `docker start` then brings back the new
   engine.
6. **The untested part:** the Claude Code path is the **Anthropic-style**
   `/v1/messages` endpoint; the EVB-21 smoke test used a throwaway
   server (OpenAI-style). The binary's hint string is endpoint-agnostic,
   but a live Anthropic-format request with an image block must be the
   first verification step of any implementation job. If that endpoint
   rejects images even with mmproj, option A is dead and only B+C remain.

## Options

| | cost | latency per image | quality | fixes the 500? |
|---|---|---|---|---|
| **A. `--mmproj` on the brain** | +1 GB VRAM; one recreate in a window; no per-use cost | seconds (4090 prefill), in-round, no park/wake | best local (27B + own projector) | **yes, at the root** |
| **B. PreToolUse guard + routing rule** | tiny hook (like context-guard); zero VRAM | — (prevents the 500, doesn't provide vision) | — | yes, by intercepting |
| **C. `image.describe` capability (status quo)** | exists; GPU 2B ~0.3–1 s / CPU 8B ~60 s–4 min + a yield/wake round-trip each use | minutes wall-clock (park + wake) | good (exact OCR on test set) | no — jobs must be *written* to route around it |
| **D. VLM on the iGPU helper** | new model on a 27 GB/s bandwidth-bound iGPU; competes with the helper | ~30–60 s (est. from 2B-class iGPU decode) | same 2B ceiling as C | **no** — the brain still can't Read images |
| **E. Cloud VLM (opt-in)** | $/image, data leaves the box | ~5–15 s + round-trip | best overall | no, unless routed |

D is a non-starter for this problem: it doesn't touch the failure mode
(the brain still 500s on Read) and only duplicates C with worse
bandwidth. E stays an opt-in escalation per the standing rule
(local is the default driver).

## Recommended routing policy

1. **One-off glance, single image, brain round → `Read` it directly**
   (works once A ships; seconds of prefill, brain-level quality).
2. **Batches (≥2 images, folders, artifact verification) →
   `image.describe` fan-out + yield** — purpose-built, parallel, and
   keeps image tokens out of the brain's 128K/64K context, which
   Claude Code re-sends every turn.
3. **Guard (B) enforces the policy mechanically:** a PreToolUse hook
   blocks image Reads on brain rounds unless the engine is known to
   carry the mmproj (marker file written by the deploy script), and the
   block message says "submit image.describe, corr id, yield". This
   makes the class of failure impossible even if a later model swap
   drops the projector.
4. **Hard cases (dense UI screenshots) → opt-in cloud driver**, only
   when the job spec or Nathan names it.

## Recommendation

**Ship A (mmproj on the brain) with B (guard) as the same or follow-up
PR; keep C as the batch path.** A is the only option that fixes the
recurring 500 at the root, its feasibility is already proven on this
box (facts 1–3), and its only cost is ~1 GB of VRAM that current
workloads can absorb. Implementation job outline:

- Gate 1 (before touching the live engine): stand up a **disposable**
  llama-server (throwaway container, `--n-gpu-layers 0`) with
  jarvis-brain.gguf + the mmproj, and verify an **Anthropic-format**
  `/v1/messages` request with a base64 image block returns 200 + sane
  OCR (test set `test/image-describe/`). If it fails, stop — A is dead.
- Copy mmproj to `/opt/jarvis-engine/models/`, add the flag to the
  compose `command:`, `docker compose config -q`, PR.
- Deploy inside a swap/maintenance window (never mid-round): recreate
  with `up -d engine`, `curl 127.0.0.1:11434/health`, then a real
  follow-up round Reads a test card and reports the OCR.
- Verify the watchdog/window `docker start` re-arms keep the flag
  (they preserve the container's command — confirm once live).
- Check slot save/restore (`/var/lib/jarvis/slots`) still works with
  the projector loaded.
- Tune `IDESC_MIN_FREE_MB` (4096 → ~3300) if the GPU 2B lease starts
  refusing while the brain is idle.
- Update `specs/engine.md` (flag, VRAM figures, failure-mode line) in
  the same PR; note file stays out of the PR.
