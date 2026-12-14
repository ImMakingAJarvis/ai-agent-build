# bench-coverage-gap — what we bench, and the four recurring questions we don't measure

## What exists

**On-demand capability** — `bench.run` (cmd/bench-worker): `llama-bench` mode
(in-container, iGPU/CPU only — the 4090 is not visible to the worker) and `live`
mode (scripts/benchmark_q6.py against a serving engine: prompt tok/s, gen tok/s,
TTFT, optional long-context fill). `live` against the brain is disruptive while it
serves — the documented cheap target is the iGPU helper.

**One-off selection harnesses** (docs are the record):
- `scripts/igpu-bench.sh` — pt/tg tok/s of a GGUF on iGPU / CPU / 4090-Vulkan.
  The Dory loops (PR #217, draft-PR build at /opt/jarvis-igpu/build-dory) ran
  through this: iGPU tg512 3.56 t/s ≈ 97% of the bandwidth ceiling for its fixed
  4-loop design → helper stays Qwen2.5-3B.
- docs/benchmarks/llm-small-model-benchmark.md — VRAM footprint + model choice for
  the 7B `llm.small` coprocess (2026-11-10).
- VRAM sweeps (qwen38/glm53 `-vram-sweep-*.md`) — speed vs free-VRAM ladder at
  default ctx.
- MoE 128K ladder (moe-128k-suite-plan.md, moe-128k-point.sh, dashboard section in
  internal/dashboard/moebench.go) — speed vs expert-cache at fixed 128K ctx, needle
  prefill, coding-battery pass rates → the good-coder decision.
- Photo/T2I bench — compose service `bench` :8121, /opt/jarvis-bench:
  models.yaml × prompts.yaml, blind voting, per-image time/it/s/VRAM/power,
  bench.db. Not currently running (not in today's container list).
- scripts/benchmark_swap.sh — model cold-load / swap / warm-gen latencies → CSV
  (the old ad-hoc path).

**Always-on accounting** (partial answers, not benches):
- token-ledger — per-engine cumulative prompt/generated/cached tokens (resets
  folded); never per-round.
- internal/power — per-job GPU kWh + $ (JARVIS_POWER_RATE) on local jobs.
- context-guard hook — appends prompt size per tool call to
  ~/.local/state/jarvis/context-window.log (2,500+ lines: job, model, tok, pct).
  A real per-round context time series, just never aggregated.

## The recurring questions with no measurement

1. **End-to-end voice latency.** The stage numbers in
   docs/wake-latency-measurements.md (STT 0.087 / LLM 0.113 / TTS 0.006 = 0.206 s)
   are synthetic and predate the call-engine design (engine-voice :11436,
   swap-window takeover). The live check, voice-call-e2e-1, is PASS/FAIL only
   (voice_session_test.py). scripts/voice_service.py tracks session/idle monotonic
   time but no per-utterance latency. We cannot answer "how long until I hear an
   answer, on the real service" today.
2. **Round cost.** Local rounds carry Duration + Kwh + PowerCost (store.go) but no
   token count; the ledger is all-time only. Cloud rounds (sonnet/opus/planner
   drivers) carry no $ at all — API usage is already in the session transcript
   (the context-guard hook parses those usage lines) and is never persisted.
3. **Search quality.** think-memory-graph-check ran 10 ad-hoc questions
   (58 ms/search at 101k chunks) — no golden set, no hit@k/MRR, no regression
   signal. The 15-minute reindex means quality drift would be invisible.
4. **Swap-window cost.** "The bracket costs ~2 min" (CLAUDE.md) is anecdote. The
   raw data exists: swap.log timestamps every open/close step, and
   cmd/resourced/window.go already exposes open/close counters by trigger/class
   plus a current-age gauge — but no per-window duration is recorded anywhere.
5. (Minor) **Brain regression over time.** tok/s/TTFT is re-measured only when a
   model change is being considered; nothing catches slow drift (engine updates,
   thermal, quant).

## Cheapest bench per gap

1. **Voice**: add per-utterance stage timestamps in scripts/voice_service.py
   (utterance → STT done → first token → first audio byte → playback start) and
   append one CSV row per utterance; p50/p95 on the dashboard. CPU-only, no GPU.
2. **Round cost**: at round end, the runner already has job boundaries — diff the
   engine's /metrics counters (prompt/predicted/cached) per round and append to
   jobs.jsonl next to Kwh/PowerCost; for cloud rounds, persist the transcript's
   usage/cost at round end (the hook already reads it). Small diff, no new infra.
3. **Search**: ~30 golden (query, expected doc) pairs + a 50-line script scoring
   hit@k/MRR against POST /search, scheduled weekly by sched-tick (runs alongside,
   no GPU); results to CSV + one dashboard line.
4. **Swap**: in the controller's close path compute opened_at→close and add a
   duration histogram (the metrics scaffolding is already there) + one window.csv
   line. ~1 h; turns "~2 min" into a measured, graphable number and exposes
   queue-wait-while-closed for free.
5. **Brain regression**: nightly `bench.run live` gated on the broker confirming
   the brain is idle (the lease exists for exactly this). Optional; only pays off
   after engine/model changes.

## Recommendation

Do **4 and 2 first** — both aggregate data already being logged, ~1–2 h each, no
GPU, no disruption, and they make two load-bearing CLAUDE.md numbers (window
bracket, round economics) measured facts. Then **1** (voice is Nathan's primary
UX surface and its only numbers are stale by a redesign) and **3** (cheap, and it
protects the retrieval every round relies on). **5** stays optional. Each is a
small standalone PR; none need the 4090.
