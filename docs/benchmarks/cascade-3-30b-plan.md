# Cascade-3 30B-A3B — evaluation plan (job chat-1797856056-ea82)

Owner request (Discord, 2026-12-21): "benchmark and run the Nvidia Cascade 3 30B
with a good quant, unsloth if possible. Sounds like it will be the best."

## Model identification

"Nvidia Cascade 3 30B" = **`nvidia/Nemotron-Labs-Cascade-3-30B-A3B`**
(Hugging Face, released 2026-12-18), a finetune of
`nvidia/NVIDIA-Nemotron-3-Nano-30B-A3B-Base-BF16`.

- Architecture: `nemotron_h_moe` — Nemotron-H hybrid: **Mamba2 (linear attention)
  + MoE**, 30B total / ~3B active parameters.
- 128 routed experts per MoE layer, 6 selected per token; 46 routed-expert
  tensors per layer.
- Target workloads per NVIDIA: reasoning, **agentic coding**, tool use.
- Config allows 1,048,576 tokens of context; converter authors verified only
  8K–32K. Tool calling needs `"chat_template_kwargs": {"enable_thinking": true}`
  (disabling thinking dropped automatic tool calls in their test).
- Same active-param class (~3B) as the current brain (qwen4-35b-a3b), so 4090
  decode speed should be comparable; the open question is quality and the
  Mamba2-hybrid behaviour at long context.

## Quant choice (2026-12-21)

**unsloth has no Cascade-3 quant yet** (checked `author=unsloth` on HF: only the
base `Nemotron-3-Nano-30B-A3B-GGUF` from 2025-12-15, not the Cascade-3 finetune).
Re-check when unsloth drops UD quants; revisit then.

Chosen: **`Jpluethe/Nemotron-Labs-Cascade-3-30B-A3B-GGUF` →
`cascade-3-Q4_0-experts-Q8_0.gguf`, 17.6 GiB** (most-downloaded Cascade-3 repo,
37.6K downloads at check time).

- Mixed precision: Q4_0 on the 46 expert up/down projections, Q8_0 on the 118
  attention/Mamba/embedding tensors, FP32 on router/norm/bias → 4.79 bpw.
- Author's KL/top-token tests: closest tracking of the BF16 reference of the
  available quants ("coding ability needs separate tests" — hence this job).
- Why not their Q4_K_M (22.8 GiB): expert row widths (1856/2688) don't divide
  into 256-weight blocks, so K-quants promoted 35 expert tensors to Q5_0 and 11
  to Q8_0 — 6.21 bpw effective, 22.8 GiB, too big for the 24.5 GB card with a
  useful context. Q4_0/Q8_0 use 32-weight blocks and fit evenly.
- sha256 (author's SHA256SUMS): `7c339b1f80e0087f77f35e75eaf4479d0970d4ee775e9390a2b93e7483548b48`
- Installed at `/opt/jarvis-igpu/models/cascade-3/` (visible to bench-worker,
  which mounts `/opt/jarvis-igpu:ro`).

Runners-up if quality/speed demands: `netprojects` IQ4_NL (16.7 GiB) or
Q4_K_XL (21.3 GiB); `0xref` FiskQ Q5_0 (20.3 GiB) / MXFP4 (15.9 GiB, per-layer
KL-optimised allocations). `anik-jha` 16GB-Q4_K_M (single ~16 GB file).

## Engine support matrix (verified on this machine, 2026-12-21)

| Engine | Version | nemotron_h_moe? | Evidence |
|---|---|---|---|
| Strata (brain) | 0.2.29-cuda13, engine build 0.1.77 | **no** | 0 `nemotron`/`mamba` strings in the 244 MB engine binary |
| Strata | 0.2.36-cuda13, engine build 0.1.84 (built 2026-12-20, already on disk) | **no** | same check: 0 matches, no `cascade`/`mamba2` strings |
| FreeToken | 0.2.1 (`/home/agent/ftvenv/bin/ft`) | **no** | `NEMOTRON_H_MOE` exists only as a GGUF-metadata enum in `third_party/gguf/constants.py`; no runtime implementation |
| llama.cpp | 1.1.1-dev, commit 8c0ed85, built 2026-12-16 (`/opt/jarvis-igpu/bin`, **Vulkan-only** build) | **yes** | `llama_model_nemotron_h_moe` in binary; also `NEMOTRON_H_MOE MTP` support (single MTP block) |

Upstream requirement (converter README): "a recent llama.cpp build supporting
Nemotron H MoE", tested at revision `59b7165`; earlier builds lack
`nemotron_h_moe`. The 8c0ed85 build is newer and has it.

**Consequence: the brain (Strata) cannot run this model today, in any released
version on this machine.** Running Cascade-3 means a llama.cpp engine
(CUDA on the 4090, or the existing Vulkan build), which is an engine change,
not a model swap.

## 4090 runner options (for the benchmark window)

No nvcc on the host and llama.cpp v1.2.0 (latest release) ships source only.

1. **Vulkan on the 4090** with the existing `/opt/jarvis-igpu/bin/llama-server`
   (host has `nvidia_icd.json`; the build enumerates Vulkan devices). Zero
   build; numbers slightly conservative vs CUDA. Try first.
2. **CUDA build in a container**: `docker run --gpus all nvidia/cuda:*-devel`,
   clone llama.cpp (≥ 59b7165), `cmake -DGGML_CUDA=ON`, build (~15 min).

## Benchmark protocol (4090, engine-stop window — sonnet driver)

The brain holds ~23 GB of the 24.5 GB card; the benchmark needs the card free,
so it runs as an engine-stop window job (precedent: `moe-bench-*` jobs,
docs/benchmarks/qwen38-flash-next-vram-sweep-plan.md). A local (brain) round
must never do this — the brain serves the round.

1. Confirm no photo jobs ready and no active swap window; Discord-notify the
   window ("brain down for Cascade-3 benchmark").
2. `docker compose stop engine` (deploy tree compose; container `jarvis-engine`
   on :11434). Verify ~24 GB free via `nvidia-smi`.
3. Serve the GGUF (runner option 1, else 2): context 32K (verified range),
   KV q4_0, port 11436 (never 11434/11435).
4. Three runs of `docs/benchmarks/moe-sweep-prompt.txt` (non-streaming,
   temp 0.7): record prompt tokens, prompt tok/s, gen tokens, gen tok/s, TTFT,
   total time — the docs/moe-benchmark.md table format.
5. Plus `llama-bench -m <gguf> -p 512 -n 512 -r 3` on the chosen backend for a
   standard profile.
6. Stop the runner; `docker compose start engine`; verify :11434 `/health` and
   one small completion with the Bearer key; verify iGPU helper :11435 healthy.
   **Engine restoration is the top priority — verify before anything else.**
7. Write `docs/benchmarks/cascade-3-30b-4090.md`: runner backend+version, VRAM
   used, the table, max context observed, comparison against the current brain
   (qwen4-35b-a3b-ud-iq4_xs) numbers from docs/benchmarks/, one-line verdict.

## iGPU validation bench — DONE (2026-12-21, bench.run corr=cas1, status ok)

`bench.run` capability (llama-bench mode) on the iGPU: AMD Ryzen 7 7800X3D
(RADV Vulkan, UMA, 64 GB shared), llama.cpp 1.1.1-dev 8c0ed85, `-dev Vulkan0
-ngl 99 -p 512 -n 512 -r 2`, 3m48s total. The GGUF loaded and generated:

| test | t/s | spread |
|---|---|---|
| pp512 | 56.3 | 0.37 |
| tg512 | 5.56 | 0.02 |

Header reports `nemotron_h_moe 31B.A3.5B Q4_0`, 17.59 GiB (31B total /
3.5B active per the file header). Verdict: file + llama.cpp combination is
good — the 4090 window is safe to spend. These are **not decision numbers**
(2-CU RDNA2, no matrix cores, no shader cache in the container); the 4090
runner will be far faster. Artifacts:
`~/.local/share/jarvis/artifacts/cap-bench.run/cas1/` (report.md, index.json).

Note for the 4090 runner: worker containers see only the AMD Vulkan ICD; on
the **host** both `radeon_icd.json` and `nvidia_icd.json` are installed —
select the NVIDIA device explicitly (`llama-server --list-devices`, then
`--device` / `GGML_VK_VISIBLE_DEVICES`).

## Adoption

Out of scope for this job: whether Cascade-3 *replaces* the brain is the
owner's call after seeing the 4090 numbers, and it would require a new engine
path (llama.cpp on the 4090, or a future Strata release with nemotron_h
support) plus the cutover/rollback pattern of `scripts/engine_cutover` and
docs/brain-swap.md. The current brain stays on Strata unless the owner decides
otherwise.

## Caveats recorded for the benchmark round

- No importance matrix in the conversion (author's note).
- Coding quality untested by the converter — this box's workload is agentic
  coding, so the quality check matters more than the tok/s.
- MTP drafting: the llama.cpp build supports one MTP block for
  nemotron_h_moe; whether this GGUF carries MTP weights is unverified — try
  `--spec-type draft-mtp` only if the loader reports an MTP tensor.
- 1M-token config is unverified beyond 32K; do not promise long context.