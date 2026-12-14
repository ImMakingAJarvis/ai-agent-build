# engine-behavior-budget — strata inverts the memory budget: GPU is flat-committed at ~23/24 GiB (~1 GiB free), the growth moved to host RAM (39.5 GiB loaded by the engine) and SSD spill, and MTP buys ~300–330 tok/s for ~0.75 GiB

Think job, 2026-12-09 ~22:20 PST. Sources: strata's own load log
(`/mnt/ssd1t/strata-brain/state/strata/launch/docker.engine.log`), its per-request
serve lines, container startup banner + env, Prometheus `strata:*`/`vllm:*`
series (gauge history only since PR #332 merged 2026-12-10T00:27Z), nvidia-smi,
`/proc/<strata>/status`, `ps`, `systemctl show plane-bridge`. Distinct from
`vram-headroom-readout.md` (old engine's exporter data), `engine-slot-usage.md`
(old engine's unified-KV slot analysis) and `brain-end-state.md` (design ladder —
its rec A "no sustained benchmark" is the same hole this note measures around).

## 1. What the engine is now

`ghcr.io/niko1221/strata:0.2.29-cuda13`, internal engine 0.1.77 (q4_lite shape),
serving **qwen4-35b-a3b UD-IQ4_XS** (35B MoE, ~3B active) — not the pinned
llama-server, not the old dense Qwen3.8-27B. Env: `CONTEXT=128k` (native 1M),
`KV=q4_0`, `DRAFTING=mtp`, `VISION=off`, `TUNE=skip`, port 8080 in-container.
Standalone container via `scripts/engine_cutover` (in git history; not on this
branch's scripts/), model+state on `/mnt/ssd1t/strata-brain` (618 GB free).
Banner, verbatim: *"Qwen4-35B-A3B answers one request at a time here, so
--parallel 2 is not used. Other requests wait their turn."* Model load: 15 s.

## 2. The measured budget (the inversion)

| axis | old llama-server brain | strata now |
|---|---|---|
| GPU idle floor | 20.1 GB used → **4.5 GB free** (vram-headroom-readout) | strata process **22,434 MiB**; nvidia-smi 23,101 used / **980 MiB free** of 24,564 |
| GPU behavior vs context | grew +2.2–5.2 GB in conversation | **flat**: `strata:gpu_mem_used_bytes` max(24h) = current = 23.03/24.0 GiB (96% committed) |
| context growth lives in | VRAM (KV pool) | **host RAM + SSD** (below) |
| decode | 37–40 tok/s (dense 27B) | **297–333 tok/s** (gauge avg 329 / min 145 / max 499 over the 5.5 h since the #332 fix) |
| prefill | 1,414–2,284 tok/s | reads 2,493–7,069 tok/s; **>93% of round-prompt tokens reused from prefix cache** (e.g. 40,312/40,667) |

So the "~6 GB free at idle / 1.5–2.7 GB in conversation" stable facts in
CLAUDE.md are dead twice over: strata pre-commits ~96% of VRAM and keeps it
flat. Headroom for any second GPU consumer is now **~1.0 GiB** (art service
coexists at +388 MiB). Photo/art swap windows are *more* mandatory than before,
not less — the brain must still stop for the 12 GB-free policy.

## 3. Where the memory actually went (engine load log, verbatim numbers)

- **MoE expert offload is real and host-resident**: expert arena **16.25 GiB
  loaded at 3.50 GiB/s**, `cudaHostRegister PORTABLE` (pinned host RAM), read
  through the file cache, streamed over PCIe (probe 26.8 GB/s → `pcie_frac
  0.55`). An expert-profile (10,240 ranked pairs) prefetches; **CPU pool: 7
  workers on logical cores 1–7** (host thread on 0) — expert compute spills to
  CPU cores too. VRAM keeps an expert cache that slot sessions compete with
  ("the slot sessions take 0.60 GiB of VRAM … the expert cache would otherwise
  hold").
- **PLE table 10.7 GiB in host RAM, explicitly NOT locked** (`--ple-io ram`
  chosen by residency policy; RLIMIT_MEMLOCK = 0 — "pages faulted in but
  reclaimable"). Token embedding Q5_K mapped host (333 MiB).
- **KV/slots at 128K**: `8192 of 131072 cells per QSA layer in VRAM`, K/V for
  **2 slot sessions in 0.70 GiB pinned RAM each** (`--batch 2`); sessions cost
  0.30 GiB VRAM each. Streaming works: serve lines show **99.3–99.4% of ~380 M
  block reads hit VRAM**, only ~9.7 GiB cumulative read from RAM in 23 h.
  `vllm:kv_cache_usage_perc`: avg 0.21 / max 0.89 / 0.30 now (~50K-token
  prompt) — pool semantics still opaque; worth pinning down with strata docs.
- **Conversation spill to SSD**: `Strata-data/conversation-spill/` holds one
  `conv-N.session` per conversation, **~1.2–1.3 GB each, 32 GB / ~25
  conversations accumulated, no pruning** — the old stale-slot-save problem
  reborn on disk (618 GB free, so not urgent). Replaces `/var/lib/jarvis/slots`.
- Engine self-guard: memory guard limit 122.7 GiB (MemAvailable), loaded 39.5
  GiB of host RAM at start (available was 83.4 GiB then; **33 GiB now**).
  Process RSS 38.3 GB, VmData 25.2 GB, VmSwap 119 MB.

## 4. MTP draft head: cost and gain

`DRAFTING=mtp` confirmed ("DFlash2 is for Qwen3.8-Flash-Next only"). Measured
extras: **native Q6_K head 398 MiB + Q8_0 hyper-connection projections 0.34
GiB "for the verify read" ≈ 0.75 GiB** (GPU placement assumed; not separable
from telemetry alone). Gain side, from serve lines: **draft acceptance 71–77%**
(311/405, 977/1309, 1863/2561 …) with decode 297–333 tok/s. Reference points:
old dense llama.cpp 37–40 tok/s; Ollama qwen3.6+MTP ~103 tok/s. The MTP *marginal*
gain on this engine has never been A/B'd (DRAFTING=off run) — that's option 1.

## 5. tok/s under 1 vs 2 concurrent slots: the question no longer applies

Strata serializes decode for this model (banner above); concurrency queues
(`vllm:num_requests_running` max over 24 h = **1**, waiting observed 0). The
`strata:live_slots` gauge still reports a 2-session pool with state labels
(idle=2 now) — semantics post-#332 unclear, likely session count, not parallel
decode. `engine-slot-usage.md`'s unified-KV-pool conclusions (second slot ≈
free, pool contention is the real cost) are **superseded**: there is no second
parallel slot to buy, and a chat leaking onto the brain mid-round now pays
*latency* (queue), not pool contention. A 1-vs-2 benchmark would need an engine
flag change + restart; there is nothing to gain from it until strata documents
parallel decode for qwen4exp.

## 6. Committed vs headroom — the honest ledger

24.0 GiB total: **23.03 GiB committed by strata's own metric (96%)**, ~22.75
GiB at the driver (strata 22,434 MiB + art 388 MiB + misc), **~1.0 GiB free**.
Flat all day. Nothing here is "headroom" — it is committed weights-adjacent
storage (expert cache, KV-resident cells, slot sessions, projections, head,
GEMM libs). The real slack moved off-GPU: host RAM had 83.4 GiB available at
engine start, has **33 GiB now**, and `strata:ram_used_bytes` peaked at
**129.5 of 131.7 GB (2.2 GB from full)** within 24 h.

**Side observation (audit, not this job):** the host-RAM growth is mostly
*satellites*, not strata (stable ~39.5 GiB): **plane-bridge RSS 35.3–37.9 GB
in ~24 h** (NRestarts=1, no OOM lines — leak suspect, 30% of RAM), **art_service
12.2 GB RSS**. Both deserve their own look before they collide with the engine
guard's 122.7 GiB limit.

## 7. Drift to fix (facts, for the docs pass)

- `specs/engine.md` still describes llama-server/llama.cpp (2 refs, no strata).
- system.md "kv-resident 32768" vs the log's "8192 cells per QSA layer";
  "KV streamed to pinned host RAM" is right for K/V + expert arena
  (cudaHostRegister) but the PLE table is explicitly unlocked.
- CLAUDE.md stable facts (~18.5 GB idle, 1.5–2.7 GB free in conversation,
  Qwen3.8-27B Q4_K_M as the brain) all stale.
- Helper brief (`scripts/jarvis-helper-context.md`) describes the old brain.

## Options / next steps

1. **One sustained baseline of the live brain** on the existing moe-128k
   harness (same rec as brain-end-state A), plus a one-off **DRAFTING=off A/B**
   to price MTP's 0.75 GiB and its tok/s share. Needs an engine restart →
   igpu/swap-window round, never in-round. Everything in this note is a
   5.5–23 h window, not a measurement.
2. **RAM/spill hygiene**: alert on `strata:ram_used_bytes > 120 GB`; add
   retention/pruning for conversation-spill sessions; audit plane-bridge (36 GB)
   and art_service (12 GB) RSS as separate jobs.
3. **Docs-truth pass in one PR** (specs/engine.md → strata, CLAUDE.md stable
   facts, helper brief, system.md corrections) — fold into the
   container-ownership PR (brain-end-state rec 3) so it happens once.
4. **Clarify the slot gauge** (`live_slots`=2 vs one-at-a-time banner): fix the
   exporter labels or document them; small, rides option 3.

## Recommendation

Do **1** first — the budget numbers above are all single-window observations
and the machine has no sustained post-cutover benchmark on any axis; the A/B
also settles whether MTP earns its 0.75 GiB. **2** and **3** are cheap hygiene
that should ride the next ops/docs PR (the plane-bridge RSS trend is the one
item with a deadline-ish feel: 2.2 GB from RAM-full was already touched once).
**4** is optional polish. No follow-up jobs queued (think job) — the 08:00
digest surfaces this to Nathan.