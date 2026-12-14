# engine-slot-usage — the second slot is real but nearly free: unified KV makes the pool `n_ctx` total, so slots=2 costs ~0 idle VRAM and single-slot would free almost nothing

Think job, 2026-11-26. Sources: live `llamacpp:*` metrics (:11434/metrics),
Prometheus 30-day history, `/var/lib/jarvis/slots/`, the pinned llama.cpp
**b11815** source (shallow clone read-only), and the measured VRAM floor from
`notes/ideas/vram-headroom-readout.md` (2026-11-23).

## What the second slot actually serves

- **Chat/voice (jarvis-chat) — the main one.** The brain is the **primary**
  LLM for Discord chat and voice; the iGPU helper is the *fallback*, used only
  while a job is `running` in the job store (5 s cache TTL) and the iGPU is up
  (`cmd/jarvis-chat/fallback.go`). So all chat turns run on the brain when the
  machine is idle, and leak onto it during rounds for (a) the first ≤5 s after a
  round starts and (b) any time the iGPU engine is down. (The task brief's
  "helper fallback" runs the other way: chat→helper, never helper→brain.)
- **jarvis-ha does not use slots** — it only polls `/api/tags` to publish the
  loaded-model sensor. Health probes (`/health`, `/metrics`, `/api/tags`:
  resourced window controller, jarvis-jobs driverUp, token-ledger, Prometheus)
  create no slots; only chat/generate/completions do.
- **Dev one-offs:** today 09:06 a `/tmp/loopctl` binary (ELR worktree) ran a
  slot-persistence test that left 1.9 GB of stale slot saves in
  `/var/lib/jarvis/slots/` (`loopctl-1795712793-{1,2}.bin`).
- **Measured concurrency:** `max_over_time(llamacpp:requests_processing[30d]) = 2`
  — 73 scrape samples at 2 requests in ~10 windows (longest: 11-23 18:10–20:45
  PST, ~2.5 h; 11-24 02:20–04:05 PST, ~100 min, overlapping the MoE engine work).
  `n_busy_slots_per_decode = 1`, `requests_deferred = 0`. So: it is used, a few
  hours a week, and nothing has ever been deferred.

## Cost of the second slot (b11815 semantics, read from source)

`llama-context.cpp`: with `--kv-unified`, `n_ctx_seq = n_ctx` — **one shared
KV pool sized by `--ctx-size` (128K tokens), not per slot.** Idle slots are
purged back into the pool (`server-context.cpp: try_clear_idle_slots`).
Cross-checked empirically: the q4_0 per-token KV for this hybrid model
(qwen35: 16 full-attention layers of 256×256 K/V × 4 kv-heads ≈ 9.8 KB/token)
× 131072 ≈ **1.28 GB** — exactly the size of today's full-context slot-save
file (1.279 GB). The measured idle floor 20.09 GB = 15.3 GiB weights + ~1.3 GB
shared KV pool + per-slot SSM/recurrent state (allocated for n_seq_max=2,
~0.1–0.5 GB for both) + CUDA/cuBLAS/graph overhead.

Consequences:

- **Idle VRAM cost of slot 2 ≈ its SSM state (~0.1–0.5 GB) + one blocked
  thread (~0 CPU).** No second 128K KV reservation exists in this build.
- **CPU cost:** idle ≈ 0; when both slots decode they share the same thread
  pool — minor, decode is GPU-bound at 40 t/s.
- **The real cost is pool contention, not VRAM:** a chat that leaks onto the
  brain during a round borrows from the same 128K-token pool the round is
  using (my current round sits at 117K/128K — a concurrent conversation gets
  the ~11K remainder).

## Would a single-slot brain free real headroom?

**No, not meaningfully.** `--parallel 1` would drop ~0.1–0.5 GB of SSM state
and one thread; the ~1.3 GB KV pool and all other overhead stay. That does not
change either coexistence problem:

- **Games:** they never coexist with a running brain anyway — 20 GB held + any
  real game > 24.5 GB, so the yield policy (brain stops) is the mechanism that
  works (measured: 13.7–24.4 min yields, game gets 1.5–3.4 GB; pre-fix games
  got 0 → black stream). 0.3 GB more free space doesn't fit a game.
- **Photo window:** the brain stops entirely; slot count is irrelevant.

This refines the prior readout's option list: its "cut overhead (single slot,
smaller ctx reservation)" lever is **half wrong** — single slot does not
shrink the reservation in b11815. The working levers for idle headroom are
`--ctx-size` (128K→96K ≈ −0.3 GB pool) or KV quant (already at q4_0 floor for
quality) — i.e. the upgrade-gate question, not a slots question.

## Options / next steps

1. **Keep `--parallel 2` (recommendation).** It is nearly free at idle and
   covers the real concurrency: idle chat/voice, the round-start 5 s edge,
   iGPU-down leak, dev tools, benches. Nothing has ever deferred.
2. **Delete the stale `loopctl-*` slot saves** (1.9 GB dev-test garbage in
   `/var/lib/jarvis/slots/`) — also stops a dead slot id from being
   restored/loaded later.
3. **Watch it, don't change it:** add a Prometheus alert on
   `llamacpp:requests_processing > 1` (sustained) so real concurrency spikes
   are noticed; the floor already moved 5× in 27 days unnoticed.
4. If chat latency during rounds ever matters: tighten the 5 s busy-TTL or
   make the iGPU helper the *primary* for chat (quality trade — 3B vs 27B).
5. If idle headroom ever really matters (upgrade gate), budget on
   `--ctx-size` / model choice — cite this note so "single slot" isn't
   re-proposed as the fix.

## Recommendation

Leave the engine as-is (`--parallel 2 --kv-unified --ctx-size 131072`).
Do #2 (delete the stale saves) and #3 (alert) when convenient; they are the
only things here that change a measurable number.
