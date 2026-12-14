# dory-helper-readout — the 3B helper stays; the doc's ceiling math needs a fix

Think job (2026-11-24): re-read the Dory 1.0 4B bench numbers, document the
"helper stays Qwen2.5-3B" decision with its evidence, name revisit conditions.

## The numbers, read back

Dory 1.0 4B (NVIDIA, Q5_K_M, file 3,673,288,864 B = 3.41 GiB, 256K ctx) is a
*looped* normalized GPT: 72 blocks (16 input + 40 recurrent + 16 output),
`dory.num_loops` = 4 fixed in the file, per-loop KV caches. It only runs on the
llama.cpp draft-PR build (`/opt/jarvis-igpu/build-dory`, PR ggml-org/llama.cpp#30306).

Bench 2026-11-09 (llama-bench pp512/tg512, job chat-1794262130-71d7; the 4090
brain ran concurrently the whole time):

| model | device | pp512 | tg512 |
|---|---|---|---|
| Dory 1.0 4B Q5_K_M | iGPU (Vulkan1) | 23.31 | **3.56** |
| Dory 1.0 4B Q5_K_M | CPU (16t) | 61.83 | **1.16** |
| qwen2.5 3B Q4_K_M | iGPU | 116.7 | **13.55** |
| qwen2.5 3B Q4_K_M | CPU | 45–49 (live-server) | 22.94 |

Live-server iGPU decode measured 3.44–3.45 t/s, matching the bench. Decode is
weight-bandwidth-bound on this box: measured iGPU effective bandwidth
≈ 26–27 GB/s (derived from the 7B and 3B rows: 5.87 × 4.68 GB, 13.55 × 1.95 GB),
CPU ≈ 45–49 GB/s (same RAM, wider Infinity Fabric link).

**Decision (pre-declared gates: tg ≳ 4 t/s, pp512 ≳ 25, sane quality):** Dory
misses both gates on the iGPU (3.56 / 23.3) and is 3.8× slower than the 3B on
decode — the hard constraint is the voice-pipeline LLM step that routes to the
iGPU for responsiveness. The CPU gate closes the same way (1.16 vs 22.9), and
the draft PR's F32 mul_mat on the CPU path caps the CPU side at ~4.5 t/s even
if fully optimized. Output quality was fine (thinking model; spot checks
coherent). **Helper stays Qwen2.5-3B on both lanes; no swap made.**

## Where the decision actually lives (not only in private memory)

- `docs/igpu-model-handler.md` §"Dory 1.0 4B" — committed on main
  (commit `6bc1f91`, "docs: Dory 1.0 4B iGPU/CPU bench + reproducible
  PR-branch build"): full repro, bench table, gate, decision, rollback note.
- Job output `~/.local/share/jarvis/jobs/chat-1794262130-71d7/output.txt`
  (searchable in the vector graph).
- Plane project DRY: DRY-2/3/4 Done with results, DRY-5/8 Done with the
  no-switch decisions, DRY-6/7/9 (cpu/igpu lane infra) in Backlog.
- `notes/agent/done.md` + `asked.md` lines (2026-11-10).

So the durable record exists; this readout adds a re-derivation, not a
rescue. Current state verified this round: the iGPU still serves
`jarvis-igpu.gguf` (3B Q4_K_M), healthy; PR #30306 is still open, unmerged,
no longer a draft, and actively reviewed (last comment 2026-11-23).

## What the re-read found (new)

1. **The "97% of the hardware ceiling" claim does not follow from the doc's
   own numbers.** The doc says per-token traffic ≈ 3.41 GB × 208/72 ≈ 9.9 GB
   and bandwidth ≈ 27 GB/s, then a ceiling of ~3.7 t/s. But 27 ÷ 9.9 ≈ 2.7 t/s.
   (208 is also an arithmetic slip: 16 + 40×4 + 16 = **192** passes.) At 192
   passes the naive ceiling is ~2.6–3.0 t/s, so the measured 3.56 sits at
   *or above* the naive model — plausibly because the file×passes/72 model
   assumes uniform per-block bytes, which the block layout does not. The
   *conclusion* (iGPU path is bandwidth-efficient; the 4-loop re-reads are
   what it costs) survives; the "3.7 / 97%" figure should not be repeated.
   `notes/agent/done.md` line 163 inherited the 97% phrasing.
2. **The doc's loop-1 estimate (~13 t/s class) is optimistic.** At loop 1,
   per-token traffic ≈ the whole file (72 passes ≈ 3.41 GiB), so
   27 GB/s ÷ 3.67 GB ≈ **7–8 t/s**, not 13. A low-loop Dory would pass the
   old tg ≳ 4 gate but still lose ~2× to the 3B's 13.55 on decode — so if a
   low-loop GGUF ever appears, the deciding question is *quality* (SWE-bench
   Verified 50.3 / 59.5 / 61.8 at 1/2/4 loops) vs the 3B's usefulness, not speed.
3. The decision is pure bandwidth arithmetic: Dory-4-loop on this iGPU cannot
   win at ~27 GB/s, whatever the model's quality.

## Conditions that would make it worth revisiting

1. **A Dory GGUF with `num_loops` < 4 (or a runtime loop override lands in the
   llama.cpp support).** Re-bench with `scripts/igpu-bench.sh` on the iGPU
   lane (~10 min, parallel with the brain) and spot-check loop-1/2 Dory on the
   helper's actual tasks (setup Q&A, voice-pipeline step). Speed alone no
   longer sells it — quality has to.
2. **PR #30306 merges upstream** (or a successor does). All current numbers
   are implementation-dependent (draft build, F32 CPU path). A merged
   implementation deserves a ~10-minute re-bench to keep the record honest,
   even though the CPU lane still can't win (~4.5 t/s ceiling vs 22.9).
3. **The iGPU's effective bandwidth rises.** A platform where the iGPU has
   fast memory of its own (e.g. a 256 GB/s-class APU instead of this
   7800X3D's ~27 GB/s link) would put 4-loop Dory at ~25–30 t/s — ~10×.
   That is a next-machine decision, not a before-one.
4. **The helper's role shifts to latency-insensitive batch reasoning.** If a
   nightly batch workload wants strong reasoning without the 13 t/s
   responsiveness constraint, Dory-on-iGPU is viable as a *second* iGPU slot
   or time-sliced model — not a 3B replacement.

## Options / next steps

- **A. Keep Qwen2.5-3B (recommended).** Cost of doing nothing is zero: the 3B
  is the running model; Dory's 3.4 GiB file + PR-branch build sit idle on disk.
- **B. Small docs-fix PR** to `docs/igpu-model-handler.md`: 208 → 192 passes;
  replace "3.7 t/s / 97% of ceiling" with the defensible range ("measured 3.56
  is at or above the naive weight-traffic ceiling of ~2.6–3.0 t/s — the iGPU
  path is bandwidth-efficient and the loop re-reads are the cost"); correct the
  loop-1 estimate to ~7–8 t/s. Docs-only, ten minutes.
- **C. Cheap tripwire:** check PR #30306 `merged_at` and the HF repo for a new
  Dory GGUF (loop count < 4) — a line each in a periodic readout or at the next
  model-swap discussion. If either fires → the 10-minute re-bench (option 1
  above), not a full re-evaluation.
- **D. If a low-loop Dory appears, test quality before speed:** the swap gate
  becomes "loop-N Dory on the helper's real tasks vs the 3B", because decode
  speed at 1–2 loops (~7–13 t/s) only ties or loses to 13.55.

## Recommendation

**Keep Qwen2.5-3B as the helper.** The re-read confirms the 2026-11-09 decision
on both lanes against its own pre-declared gates, and the two arithmetic
corrections make the case *stronger*, not weaker: the iGPU implementation is
efficient, the loop design is what it costs, and even the optimistic low-loop
scenario only ties the 3B on speed while costing SWE-bench quality. Worth
follow-up only if Nathan wants: B (the doc fix) and C (the tripwire) as small
queued work. Nothing here justifies a swap today.
