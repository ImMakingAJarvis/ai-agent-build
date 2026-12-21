# Benchmark: VibeThinker-3B on the iGPU and the CPU

**Date:** 2026-12-21, 03:39–04:20 UTC
**Job:** chat-1797852985-3747 — "benchmark VibeThinker 3B on the iGPU and/or cpu"
**Machine:** Ryzen 7 7800X3D (8c/16t, RDNA2 iGPU "RAPHAEL_MENDOCINO"), 128 GB RAM, RTX 4090
**Engine:** `/opt/jarvis-igpu/bin/llama-bench` + `llama-server`, llama.cpp **1.1.1-dev (build 1, commit 8c0ed85)** — the helper build
**Conditions:** host load 3.6–19 during the run (the brain was serving a round, 46 containers up). The 4090 held the brain (414 MiB free of 24564), so **there are no 4090 rows** — see "What the script had to change".

## Model

| | |
|---|---|
| weights | `WeiboAI/VibeThinker-3B` (base `Qwen/Qwen2.5-Coder-3B`, MIT) |
| GGUF | `prithivMLmods/VibeThinker-3B-GGUF`, `VibeThinker-3B.Q4_K_M.gguf` |
| size | 1 929 902 784 bytes (1.79 GiB), 3.09 B params, arch `qwen2` |
| sha256 | `9782b918cc220fb81d59e21be3e45c3ae027e5d86fb56ce7c6d537a347c80d79` |
| kept at | `/var/lib/jarvis/bench/models/vibethinker-3b/` (not in any service's mount) |

What it is, per the card: a **verifiable-reasoning** specialist (maths, coding contests, STEM) post-trained with SFT + MGPO RL; 76.4 on IMO-AnswerBench, 123/128 first-attempt passes on unseen 2026 LeetCode contests. The card recommends `temperature=1.0, top_p=0.95`, says hard maths wants **60K–100K max tokens**, and warns explicitly that it was **not trained on tool-calling or agent-based programming data** and should not be used for function calling or autonomous coding agents.

huggingface.co is reachable from this box again (the 2026-11-10 note in `llm-small-model-benchmark.md` that it is IP-blocked no longer holds); the download was a plain `curl -L`.

## Method

`scripts/igpu-bench.sh` (llama-bench pp512/tg512, 3 repeats) with `DEVS="Vulkan1 none"` — the iGPU and the CPU, no 4090. Two models ran alongside VibeThinker as controls: the **ex-helper** `qwen2.5-3b.gguf` (the model behind the 2026-10 numbers, so the table is comparable across two months) and the **current helper** `qwen3.5-4b.gguf`. CPU rows use the build's default 8 threads — see "16 threads is poison" below. Raw logs: `/var/lib/jarvis/bench/vibethinker-llama-bench-2026-12-21.log`, `vibethinker-cpu-t8-2026-12-21.log`, `vibethinker-quality-2026-12-21.log`.

Decode was cross-checked against a throwaway `llama-server` (ports 11545/11546, stopped after; the helper's server on 11435 was never touched).

## Results — tok/s

| model | iGPU (Vulkan1) pp512 / tg512 | CPU (8 threads) pp512 / tg512 |
|---|---|---|
| **VibeThinker-3B** Q4_K_M, 3.09 B | **114.59 ± 0.76 / 12.63 ± 0.09** | 196.71 ± 38.25 / **22.20 ± 0.11** |
| Qwen2.5-3B Q4_K_M, 3.40 B (ex-helper) | 116.05 ± 0.26 / 13.04 ± 0.04 | 250.27 ± 10.50 / 22.16 ± 0.09 |
| Qwen3.5-4B Q4_K_M, 4.21 B (helper today) | 73.39 ± 0.09 / **7.92 ± 0.01** | 205.28 ± 12.11 / 12.56 ± 1.56 |

Live `llama-server`, same models/build:

| device | decode | prefill |
|---|---|---|
| iGPU (`-dev Vulkan1 -ngl 99 --parallel 1`) | **12.64 / 12.68 tok/s** (200- and 120-token completions) | — (tiny prompts; llama-bench's 114.59 is the number to use) |
| CPU (`-ngl 0`, Vulkan hidden, `n_threads = 8`) | **22.10–22.30 tok/s** | **212.28 tok/s** on a 423-token prompt |

The live numbers land on the llama-bench ones (12.64 vs 12.63; 22.2 vs 22.2), so both tools agree on this build.

Effective bandwidth, decode (weights per token × tok/s): VibeThinker on the iGPU 12.63 × 1.79 GB ≈ **23 GB/s**, on the CPU 22.20 × 1.79 ≈ **40 GB/s** — the same iGPU-vs-DRAM gap measured on the 3B in October (26 vs 45 GB/s), and the same **~1.76× CPU win at decode** (October: 1.69×).

## What this says about adopting it

**No — not as the helper, and not on this device.** Three independent reasons:

1. **It buys reasoning, not speed.** On the iGPU it is the ex-helper's speed to within noise (12.63 vs 13.04 tg, 114.6 vs 116.1 pp) — same 3B class, same bandwidth ceiling. There is no free performance to be had.
2. **Its output shape is wrong for the helper's job.** The helper answers "how do I restart the voice service?" in a sentence, from a setup brief. Asked that here, VibeThinker emitted a `<think>` block wondering whether Nathan meant Windows, Android or macOS, and was truncated at 300 tokens still going. Its embedded persona is a competitive-programming coach that insists on `\boxed{}` answers — fine for a contest, wrong for a status question.
3. **The workloads it is good at do not fit this device.** The card wants 60K–100K output tokens for hard maths. At 12.63 tok/s that is **1.3–2.2 hours on the iGPU** (45–80 min on the CPU), against a 64K-context helper container. Verifiable-reasoning batch work belongs on the brain (4090, 256K ctx) in its swap window, not on the iGPU — and the card's own warning rules it out for agentic/tool use anyway.

The helper stays where it is. Two things this round *did* turn up about the helper are worth acting on separately:

- **The 2026-12-16 swap to Qwen3.5-4B cost ~1.6× of iGPU decode** (7.92 vs 13.04 tok/s) and ~1.6× of prefill (73.4 vs 116.1). The "~13 tok/s decode" still printed by the round brief and `docs/igpu-model-handler.md` describes the model that was replaced. The control row rules out contention as the explanation: Qwen2.5-3B reproduces its October figure (13.04 vs 13.55) in the same session.
- If 8 tok/s is too slow for setup questions, the choices are the old 3B (13 tok/s), the 4B on the CPU (12.6 tok/s, but it then costs CPU cores), or accepting it. That is the owner's call, not a benchmark result.

## Corrections to `docs/igpu-model-handler.md`

Three statements in the 2026-10-29/11-09 write-up do not hold on this build:

1. **"llama-bench's CPU pp512 is wrong in this build" (caveat ¹) is obsolete.** It reported 3674–3858 tok/s on build 0.7.0-dev; on 1.1.1-dev it reports 197–250 tok/s and the live server independently measured 212 tok/s on the same model — two tools, one answer. The old "45–49 tok/s, trust llama-server" figure was a build-0.7.0 artifact (and, probably, the thread setting below).
2. **The table's "CPU (16 threads)" label is the wrong setting, not just a label.** Measured on VibeThinker, same box, minutes apart: `-t 8` → tg 22.97, pp128 243.63; `-t 12` → 22.78 / 249.41; `-t 16` → **9.05 ± 11.87** / 28.57, and one full `-t 16` run collapsed to **2.09 tok/s**. Whatever the mechanism (SMT plus the brain's host threads), 16 threads is 2.5–3× slower at decode here. Use the build default.
3. **`-ngl 0` is no longer a CPU-only run.** The Vulkan backend reserves compute buffers on *every* visible device, so with the brain holding the 4090 the run died before reaching the CPU: `ggml_vulkan: Device memory allocation of size 583198720 failed → ErrorOutOfDeviceMemory`. Hiding the devices works (`GGML_VK_VISIBLE_DEVICES=`); `-dev CPU` is rejected by this build. Related trap: `GGML_VK_VISIBLE_DEVICES=Vulkan1` does **not** select the iGPU — it leaves the backend with no devices and the run silently falls back to the CPU (the server logs `no usable GPU found`; my first "iGPU" quality server was really a CPU one until that warning caught it). Select with `-dev Vulkan1`.

## What the script had to change

`scripts/igpu-bench.sh` (same PR):

- `DEVS` replaces the hardcoded `iGPU / CPU / 4090` triple — an empty entry is skipped, so `DEVS="Vulkan1 none"` runs the two devices that are actually available while the brain holds the 4090.
- CPU rows run with `GGML_VK_VISIBLE_DEVICES=` so they are CPU-only (correction 3 above); without it the script silently produced **no rows at all** for `none` on a brain-loaded box — the first attempt at this benchmark returned three empty sections and exit 0.
- `REPS`, `PP`, `TG`, `THREADS` are env-tunable; each run prints the load average beside it, because on a box that is never idle a number without its load is not a number.
- A local GGUF path is hardlinked into the work dir instead of copied (`/tmp` is tmpfs here, so the old `cp` put a multi-GB model in RAM).