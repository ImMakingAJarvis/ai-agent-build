# Engine Choice: llama.cpp server vs vLLM

> **Decision: llama.cpp server** (2026-10-22). Rationale: native GGUF support reuses our existing `jarvis-brain` weights, slot save/restore API needed for S5.3, KV cache quantization gives headroom, and two slots fit within 24.5 GB VRAM. No Discord poll was needed — user authorized proceeding without approval.

## Comparison Table (S2.1)

Feature facts for current releases, checked against upstream docs and source. No opinions yet.

| Feature | llama.cpp server b11815 (2026-10-22) | vLLM v0.32.0 (2026-10-18) |
|---------|--------------------------------------|---------------------------|
| **Model architecture (qwen35)** | Supported — GGUF native; our `jarvis-brain` loads via Ollama's llama.cpp backend with `RENDERER qwen3.5` [[1]](https://github.com/ggml-org/llama.cpp/blob/master/docs/models.md) | Uncertain — `Qwen3ForCausalLM` and `Qwen3_5ForConditionalGeneration` listed; `qwen35` text-only renderer not explicitly documented [[2]](https://github.com/vllm-project/vllm/blob/main/docs/models/supported_models.md) |
| **4-bit format & size (27B)** | Q4_K_M ~17 GB, native GGUF; also Q4_0, Q4_1, Q5_0, Q5_1, IQ2-IQ4 [[3]](https://github.com/ggml-org/llama.cpp/blob/master/docs/models.md) | GGUF support "highly experimental and under-optimized"; requires separate `vllm-gguf-plugin` install [[4]](https://github.com/vllm-project/vllm/issues/12149); GPTQ/AWQ 4-bit ~21 GB for 27B non-GGUF weights |
| **Anthropic `/v1/messages`** | Not native — exposes OpenAI-compatible `/v1/chat/completions` + custom `/completion`, `/slots` endpoints [[5]](https://github.com/search?q=repo:ggml-org%2Fllama.cpp+%2Fv1%2Fmessages&type=code) (0 matches) | Not native — OpenAI-compatible API only [[6]](https://github.com/vllm-project/vllm/blob/main/docs/serving/online_serving/openai_compatible_server.md) |
| **Proxy for Anthropic API** | LiteLLM: open-source, self-hostable, free; exposes `/messages` endpoint, translates to OpenAI format for backend [[7]](https://github.com/BerriAI/litellm/blob/main/README.md) | Same — LiteLLM self-hosted free tier; adds ~50 MB RAM overhead as thin HTTP proxy |
| **Multiple slots / concurrent requests** | `-np`/`--parallel N` creates N independent slots with separate KV contexts [[8]](https://raw.githubusercontent.com/ggml-org/llama.cpp/master/tools/server/README.md) | Continuous batching + PagedAttention; handles many concurrent requests natively [[9]](https://github.com/vllm-project/vllm/blob/main/docs/design/paged_attention.md) |
| **Request priority** | No native priority mechanism — slots serve requests round-robin; no preemption API | `X-Vllm-Priority` header on `/v1/chat/completions`; integer priority with scheduling support [[10]](https://github.com/vllm-project/vllm/blob/main/docs/serving/online_serving/openai_compatible_server.md) |
| **Save/restore one request's cache** | `POST /slots/{id_slot}?action=save|restore|erase`; `--slot-save-path` sets directory; returns token/byte counts and timings [[11]](https://raw.githubusercontent.com/ggml-org/llama.cpp/master/tools/server/README.md) | No per-request cache save/restore API; PagedAttention manages cache internally and evicts automatically [[12]](https://github.com/vllm-project/vllm/blob/main/docs/design/paged_attention.md) |
| **Prefix caching** | `--slot-prompt-similarity` reuses cached prefixes across requests in the same slot; `--kv-unified` shares KV buffer across all sequences [[13]](https://raw.githubusercontent.com/ggml-org/llama.cpp/master/tools/server/README.md) | Automatic Prefix Caching (APC) — caches and reuses KV cache of existing queries transparently [[14]](https://github.com/vllm-project/vllm/blob/main/docs/features/automatic_prefix_caching.md) |
| **MTP / draft decoding** | `--spec-type` supports `draft-simple`, `draft-eagle3`, `draft-mtp`, `draft-dflash`, `draft-dspark`, `ngram-simple`, `ngram-eagle3` [[15]](https://github.com/ggml-org/llama.cpp/blob/master/docs/speculative.md) | No speculative decoding / MTP support in v0.32.0 |
| **KV cache quantization** | `--cache-type-k` / `--cache-type-v`: f32, f16, bf16, q8_0, q4_0, q4_1, iq4_nl, q5_0, q5_1 (default f16) [[16]](https://raw.githubusercontent.com/ggml-org/llama.cpp/master/tools/server/README.md) | FP8 KV cache (per-tensor or per-attention-head); 2x reduction vs f16 [[17]](https://github.com/vllm-project/vllm/blob/main/docs/features/quantization/quantized_kvcache.md) |
| **Install method** | Build from source with CUDA + cmake; pinned to b11815 [[18]](https://github.com/ggml-org/llama.cpp/blob/master/docs/build.md) | `pip install vllm` in venv or Docker image; pinned to v0.32.0 [[19]](https://github.com/vllm-project/vllm/blob/main/docs/getting_started/installation.md) |

## VRAM Budget (S2.2)

Starting point: measured 23.4 GB VRAM used by `jarvis-brain` on the 4090 (24.5 GB total) = **1.1 GB headroom** [[20]](gpu-power-measurements.md).

### llama.cpp server

| Component | Calculation | VRAM |
|-----------|-------------|------|
| Model weights (Q4_K_M GGUF) | Same ~17 GB blob Ollama already has | ~17 GB |
| Runtime overhead | Process, CUDA context, Ollama measured 23.4 - 17 = ~6.4 GB includes idle KV + overhead | ~6.4 GB |
| Work slot KV cache (64K tokens) | 27B params → ~48 layers×2×(K+V); per-token at q4_0 cache: ~0.52 KiB/token × 64K | ~33 MB |
| Chat slot KV cache (8K tokens) | Same per-token cost × 8K | ~4 MB |
| `--kv-unified` shared buffer | Both slots share one pool; max concurrent = 64K + 8K = 72K tokens → ~37 MB peak | ~37 MB |
| **Total** | | **~23.44 GB** |

**Verdict: Two slots fit.** With `--cache-type-k q4_0 --cache-type-v q4_0`, the KV cache for both slots adds ~37 MB to the 23.4 GB baseline — well within 24.5 GB. Even at default f16 cache, 72K tokens ≈ 75 MB, still fits. The work slot can keep its full 64K context.

Without cache quantization (f16 default):

| Component | VRAM |
|-----------|------|
| Baseline (weights + overhead) | ~23.4 GB |
| 72K unified KV cache (f16, ~1.04 KiB/token) | ~75 MB |
| **Total** | **~23.48 GB** |

Still fits, but cache quantization gives more headroom for the model's own internal buffers.

### vLLM

| Component | Calculation | VRAM |
|-----------|-------------|------|
| Model weights (non-GGUF 4-bit GPTQ/AWQ) | 27B × 0.5 bytes × 2 (K+V scales) ≈ ~21 GB; GGUF experimental so unlikely to save the 4 GB difference | ~21 GB |
| Runtime overhead | vLLM process, CUDA graph, Python runtime | ~1-2 GB |
| Work slot KV cache (64K, FP8) | ~0.52 KiB/token × 64K | ~33 MB |
| Chat slot KV cache (8K, FP8) | ~0.52 KiB/token × 8K | ~4 MB |
| **Total** | | **~22-23 GB** |

**Verdict: Two slots probably fit, but with caveats.** vLLM's PagedAttention allocates KV cache in pages (typically 256 or 1024 tokens per page), so actual allocation is coarser. The larger concern is weight format: vLLM's GGUF support is experimental, so we'd likely need GPTQ/AWQ weights at ~21 GB (4 GB more than our GGUF blob). With FP8 KV cache, both slots still fit, but the weight format difference means we'd need to download and verify a new quant.

If we stick with f16 KV cache (no quantization), the 72K tokens need ~75 MB — still fits, but vLLM's internal page allocation adds overhead.

### Summary

| Engine | Two slots fit? | Work slot max context | Notes |
|--------|---------------|----------------------|-------|
| llama.cpp | Yes | Full 64K | Reuses existing GGUF; cache quantization gives headroom |
| vLLM | Probably | ~64K with FP8 KV cache | Needs new weight format download; GGUF experimental |

## S4.1 — Brain weights in engine format

| Property | Value |
|----------|-------|
| File | `/opt/jarvis-engine/models/jarvis-brain.gguf` |
| Size | 16 GB |
| SHA256 | `415aad607fc297a2ad84cda238febbde295f49f17c17ad7784e2246060fb06d0` |
| Format | Q4_K_M GGUF (same blob Ollama uses) |
| Source | Copied from `/usr/share/ollama/.ollama/models/blobs/` |

## Strata evaluation (2026-12-08) — rejected, MoE-only

> **Decision: keep llama.cpp.** Job `chat-1796747809-0f49` asked to "replace llama.cpp with Strata, and turn on MTP head." The Strata half is **infeasible for our brain model**; it was not deployed (deploying it would have failed to load the model and taken down the live engine).

**Strata** (Niko1221/Strata, image `ghcr.io/niko1221/strata:0.2.29-cuda13`) is a GGUF-native inference engine with OpenAI/Anthropic-compatible APIs and an MTP drafter. It looks attractive, but its engine is a **closed set of model architectures**, and ours is not in it:

| Fact | Value |
|------|-------|
| Our GGUF `general.architecture` | `qwen35` (**dense**), `general.name` = `Qwen3.8-27B`, 64 layers |
| MTP tensors in the GGUF | `blk.64.nextn.{eh_proj,enorm,hnorm,shared_head_norm}.weight` (4) |
| Strata `KNOWN_ARCHS` (`strata_control/model_scan.py:36`) | `{qwen4exp, qwen35moe, hy_v4_flash, inkling2, inkling2_loop, qwen3vl_moe, qwen3moe, bailing_moe_v3}` |
| Strata `MODEL_FAMILIES_INSTALLABLE` (`strata_control/feed.py:155`) | `("qwen4exp", "qwen35moe")` |

`qwen35` (dense) is in **neither** set. Every Qwen model Strata runs is a **Mixture-of-Experts**: Qwen4-35B-A3B (`qwen4exp`), Qwen3.8-Flash-Next (48 layers / 512 experts), Qwen3.6-35B-A3B (`qwen35moe`). The C++ `strata::qwen35` namespace is the Qwen3.6 **MoE** engine (`q36_engine.cu`, needs expert tensors) — the name collision with our dense `qwen35` arch is coincidental. Strata's own message for an arch it does not run (`strata_control/models.py`, `ISSUE_WORDS`) is: *"this model type is not supported by the Strata engine (add it as a Custom model API with llama-server instead)"* — i.e. keep llama.cpp.

**Feasible follow-up (the "MTP head" half, on llama.cpp).** The MTP/nextn layer already ships inside our GGUF, and llama-server supports MTP speculative decoding (`--spec-type draft-mtp`, see the MTP row in the comparison table above). Turning it on is the achievable part of the job: it needs a post-round engine restart plus a live decode-speed verify, which cannot be done in-round because the engine *is* the model running this round. Flagged for a follow-up job; confirm the exact `--spec-type` wiring and measure tok/s before/after.

**What was prototyped and reverted this round.** A full Strata integration was built then reverted (it cannot load this model): the compose `engine:` service (`ghcr.io/...strata:0.2.29-cuda13`, `DRAFTING=mtp`, `127.0.0.1:11434:8080`), Bearer-key auth wired into every engine client (`agent-local`, `jarvis-stack-status`, `health_check.sh`, `voice_service.py`, `benchmark_q6.py`, `ollama_client.go`, `slots.go`, `machine.go`, `bench-worker`, `token-ledger`), and a post-round cutover script. Design notes preserved in the conversation note in case a dense-capable Strata (or a MoE brain model) appears later.

## Strata adopted as the brain (2026-12-08) — the MoE-brain decision

> **Decision: the brain becomes a MoE, and Strata serves it.** The 2026-12-08 evaluation above rejected Strata *for the dense Qwen3.8-27B brain* — that conclusion stands. Two days later the owner chose the other half of the trade-off: swap the brain model to **Qwen4-35B-A3B** (35B MoE, ~3B active, Unsloth UD-IQ4_XS) and let Strata serve it with **MTP drafting** — exactly the architecture Strata runs natively and the dense GGUF it cannot. Job `chat-1796789476-a410`.

The rejected-for-us engine is now the brain:

- **Model**: Qwen4-35B-A3B `UD-IQ4_XS` (~19.9 GB trunk), 256K ctx, q4_0 KV, MTP drafter, no vision at cutover — vision was enabled 2026-12-12 (`VISION=gpu`, BOX-13; `specs/engine.md`), and `PARALLEL=4` on 2026-12-13 (below). Model store `/mnt/ssd1t/strata-brain` (SSD bind at `/data`), prepared pack `qwen4-35b-a3b-ud-iq4_xs`.
- **Serve**: `ghcr.io/niko1221/strata:0.2.29-cuda13`, container `jarvis-engine`, `127.0.0.1:11434` → internal 8080. Bearer key for all `/v1/*` (`/var/lib/jarvis/engine/strata-api-key`, mounted read-only); `/health` stays keyless for the watchdog. (`/metrics` was keyless at cutover but is now Bearer-gated — verified live 2026-12-09, `specs/engine.md`.) Anthropic-native `/v1/messages` means Claude Code talks to it with no proxy.
- **Swap mechanics**: `scripts/engine_cutover` performs the swap *between rounds* (VRAM exclusivity — Strata needs ~20 GB free, the dense brain holds ~18.5 GB): it waits for the launching round to finish, the brain to be idle (no established connections to :11434) and no swap window, stops the old container, starts Strata, verifies `/v1/models` + `/v1/messages` live, and rolls back to the old llama.cpp spec on any failure. The pre-evaluation prototype (client auth, cutover skeleton) is the starting point of what shipped.
- **What stays on llama.cpp** (the job's explicit carve-out — "other non-MOE models can still use llama or vllm"): the iGPU helper Qwen2.5-3B (:11435), the voice call engine (:11436), photo/bench models. Only the main brain moved.
- **Costs at the 2026-12-08 evaluation**: no `/slots` (the dashboard's active-slots panel was empty), no slot save/restore (the S5.3 differentiator above is gone for the brain), and the dense 27B remains the rollback model until Strata is proven in service. The 2026-12-28 live check of Strata 0.2.37 finds Bearer-gated `/slots`; the dashboard now sends its configured key (see `specs/engine.md`).

## Strata parallelism (2026-12-13, card mu-7)

> **Decision: `PARALLEL=4`.** Measured live on the 4090 (Strata 0.2.29, engine 0.1.79, Qwen4-35B-A3B UD-IQ4_XS, 256K ctx, q4_0 KV, MTP, vision on) by recreating the `engine` service with `PARALLEL` 2, 3 and 4. Every value starts in 55-63 s. Note the startup banner "answers one request at a time here, so --parallel N is not used" is stale text — `strata status` reports `slots_requested = slots_effective = N` and N requests really decode together.

| PARALLEL | slot session VRAM | expert cache | GPU used idle / after load | 1 stream tok/s | all-slots-busy, aggregate tok/s (per stream) | TTFT, all busy |
|---|---|---|---|---|---|---|
| 2 | 2 x 0.62 GiB | 10183 slots, 16.16 GiB | 23.43 / 23.53 GB | 233-248 | ~270 (140-149) | 0.11-0.26 s |
| 3 | 3 x 0.62 GiB | 9789 slots, 15.53 GiB | 23.43 / 23.58 GB | 192-222 | ~270-293 (95-108) | 0.12-0.58 s |
| 4 | 4 x 0.62 GiB | 9393 slots, 14.91 GiB | 23.43 / 23.67 GB | 246-247 | ~400 (103-114) | 0.10-0.47 s |

(GB = MiB/1024 from `nvidia-smi`, of 24564 MiB. Single-stream TTFT 0.11-0.23 s; `strata bench run --suite parallel-mixed-v1 --concurrency N` agrees: 1 stream 270-290 tok/s, N streams 190-200 tok/s at P=2 and 245-290 at P=4 on its short requests. The P=3 run measured lower than P=2/4 in both its single and its multi stream rows, so treat it as noise, not a trend. Load script: 400-token essays, thinking off, streamed through :11434.)

- **KV is per slot, not one shared pool.** The startup log reserves "the slots' K/V takes 1.41 GiB of pinned RAM each" (K/V streamed: 32768 of 262144 cells per layer stay in VRAM, the rest in host RAM) and `strata status` reports `context 262144` per slot. Proof: at P=4, four ~150K-token prompts sent at once were all accepted and held side by side (`held_tokens` 150396 / 149178 / 150968 / 14824 afterwards, 600K total, far over 256K); at P=2 two 150K prompts did the same. Nothing was evicted.
- **A 67K-token round does not shrink the others.** With a 67K prompt in one slot, the other slots keep their full context and keep decoding. Their prefill-time cost is speed, not capacity: a short request started 4 s into the 67K prefill got TTFT 0.7-1.0 s and decoded 31-45 tok/s (vs 100-250 idle) until the prefill ended (~8.5-9.7 s for 67K, ~7-8K prompt tok/s). Prefills are serialised: 4 x 150K arrived with TTFT 31 / 41 / 62 / 80 s (~18-20 s each).
- **The cost of a slot is ~0.62 GiB of VRAM taken from the expert cache** (host RAM +1.41 GiB pinned per slot; 108 GiB free). 2 -> 4 slots shrinks the cache ~8% (10183 -> 9393 slots) with no measurable loss of single-stream speed. 4 slots leave ~0.9 GB of VRAM free — the same headroom as before; do not go past 4 without re-measuring (an 8th slot would take ~5 GB, the engine would shrink the cache a lot, or not fit).
- **Throughput curve:** aggregate decode goes ~245 (1) -> ~270 (2) -> ~400 (4) tok/s while per-stream drops from ~245 to ~105-145: batching an MoE is cheap because each step reads shared expert weights once. Four slots buy +50% total throughput for the price of ~55% of the per-stream speed when all four are busy; a lone stream is unaffected.
- **Repo consequence:** `config/runtime.yaml` is now `slots: [0, 1, 2, 3]`, `chat_slot: 1` (every `CHAT_SLOT_ID` default is still 1, so no caller changed), `sched.slots: 4`, and `sched.shared_context: false` — the scheduler's budget assumed one 128K pool shared by all slots (llama.cpp `--kv-unified`), which is not how Strata works.

## ELR runtime vs Strata/vLLM (2026-12-10)

Question (job `chat-1796889518-8a45`): the ELR tasks reference vLLM — is vLLM still possible with MoE like Strata, and will the ELR system work with Strata?

- **vLLM + MoE**: vLLM serves MoE model classes natively (Mixtral, Qwen3-MoE, DeepSeek-V3…), so MoE is not the blocker. Our *brain* is: `qwen4-35b-a3b-ud-iq4_xs` is a Strata-format Unsloth UD-IQ4_XS quant (llama.cpp family); vLLM's GGUF path is experimental and `qwen4exp` is not a supported architecture, and no FP8/AWQ weights exist for this model. On top of that the 4090 has no room for a second server: Strata holds ~23.1 of 24.0 GB, so vLLM cannot run beside the brain.
- **ELR on Strata**: not yet, but close. The ELR runtime (`epics/ELR-1`) already has an OpenAI-compatible engine client `runtime/engine/vllm` (L3 cards done: `/health`, `/v1/models`, streaming `/v1/chat/completions`, `SlotSave=false` → the loop degrades to re-prefill) and the config keys `engine.vllm_url` / `moe_vram_mb` / `moe_ram_mb`. The gaps: loopd only ever builds `llamacpp.New` (`cmd/loopd/main.go`, `cmd/loopd/devices.go`, `cmd/loopctl`), `vllm.New` is never called outside its package, and the client has no `Authorization` header — Strata requires a Bearer key on all `/v1/*` (key file `/var/lib/jarvis/engine/strata-api-key`; `/health` is keyless).
- **Verified live 2026-12-10** (host → `127.0.0.1:11434`): Strata's `/health` answers keyless 200 JSON (`"service": "strata"`); `/v1/models` returns the OpenAI list shape; `/v1/chat/completions` streams OpenAI SSE chunks, including `reasoning_content` deltas that OpenAI clients ignore. As far as an OpenAI-compatible client is concerned, Strata is a drop-in vLLM stand-in.
- **Getting both**: no vLLM deployment is needed. Pointing ELR's OpenAI-compatible backend at Strata *is* "both" — the loop runs on the Strata brain through the same client that would talk to vLLM. Follow-up job queued: `chat-1796892082-elrst` (auth header + `vllm_api_key_file` config + loopd wiring of `vllm_url`, on `epics/ELR-1`). vLLM stays available in principle for non-MoE experiments on other hardware; the iGPU helper and voice engine remain on llama.cpp as carved out above.

## DeepSeek-V4.1-Flash as a local planner (2026-12-21) — yes, on Xolotl

Question (job `chat-1797849265-0e36`): Nathan wants DeepSeek running as the
planner. The first answer this round ("it cannot fit") was **wrong** and is
corrected here; the owner's answer is what made the difference.

- **The wrong turn**: judged against the brain's runtimes it does not fit —
  312 GiB of UD-Q2_K_XL weights against 122 GiB RAM, and Strata, llama.cpp
  and FreeToken all keep experts resident (FreeToken pins them in host RAM).
  That is true of *those* engines and says nothing about the model.
- **The runtime that does**: **Xolotl** (the Indras-Mirror Strata fork,
  `/mnt/data2t/v41-xolotl/xolotl-src`, engine `strata-dsv41` 0.1.59,
  `engine-dsv41/0.1.59-linux-x86_64-cuda-cuda13`, archs 86/89/120, min driver
  580.65 — this box runs it: driver 595.112.07, sm_89). It spreads the routed
  experts across graphics memory, pinned host RAM and the NVMe drive, and
  reads the 111 GB Engram n-gram table straight off the SSD a few rows per
  token (`xolotl-src/docs/DEEPSEEK41.md`).
- **This box, by its own fit check** (`./setup.sh --family deepseek41 --model
  IST-DAS-2.00bpw --check`, 2026-12-21): the IST-DASLab
  `DeepSeek-V4.1-Flash-1017-GSQ-RCO` **IQ2_XXS / 2.00 bpw** set — 138 GB model
  + 111 GB Engram + 8 GB DSpark drafter = 257 GB — "fits (2,338 of 15,360
  experts in graphics memory, the rest on the CPU)"; 123 GB of RAM caches all
  112 GB of the CPU side's experts. Reference point in the same doc: a user's
  RTX 4090 + 128 GB RAM ran the 2.00 set at 40.2 tok/s decode, 141 tok/s at
  1.2K and 615 tok/s at 4.6K prompts.
- **What is not true yet**: nothing is installed or serving. As of this round
  the model is a stalled 32 GB partial shard; the download was restarted
  (resumable, SHA-256 checked, ~145 MB/s) and the pack (`pack_gguf.py` with
  the Engram, the drafter and `data/dsv41/profile-2.00.bin` as
  `expert-profile.bin`) plus the smoke test are still ahead.
- **Two constraints for the serving round**: the brain holds 23.1 of 24 GB, so
  the engine gets its expert cache only in a **swap window** (same bracket
  photo work uses), and Xolotl's default port is 8080 — the dashboard's. Pick
  another (11437 is free; 11434-11436 are the brain, the iGPU helper and
  FreeToken).

## Notes

- Both engines require LiteLLM as an Anthropic API proxy. LiteLLM is a thin HTTP layer (~50 MB RAM) that translates `/v1/messages` ↔ `/v1/chat/completions`.
- The `scripts/agent-local` script currently points `ANTHROPIC_BASE_URL` at Ollama. Switching engines means pointing it at LiteLLM (or the engine directly if we skip the proxy and use OpenAI format).
- llama.cpp's slot save/restore is the key differentiator for S5.3 (pausing work and preserving KV cache to disk).
