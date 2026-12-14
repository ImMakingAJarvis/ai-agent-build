# disk-budget — 646G used of 915G; ~350G of it is staged model weights, ~85G is safe to prune now

Think job `think-disk-budget`, 2026-11-25. Measured with du/docker, not
estimated. Root fs is at 75%; the pressure is all model weights and
rebuildable images, not data. Plane and HA live on other boxes
(111.1.2.222 / 111.1.2.200) — they are not on this disk.

## What is eating it (measured)

| Class | Path | Size | What it is |
|---|---|---|---|
| Staged MoE candidates | `/home/agent/models/qwen3.8-flash-next` | 88G | Qwen3.8-Flash-Next UD-IQ4_XS (3 shards) — benched (moe-scout: 47–52 tok/s but ctx capped ~3–4.5K), not loaded |
| Staged MoE candidates | `/home/agent/models/glm5.3-flash` | 95G | GLM-5.3-Flash UD-IQ2_XXS (4 shards, Nov 10), not loaded |
| Ollama graveyard | `/usr/share/ollama/.ollama` | 58G | Old brain gens (jarvis-brain-qwen36/qwen38), qwen3:30b-a3b bench, llama3.2, qwen2.5 — service **disabled** |
| Docker (containerd store) | `/var/lib/containerd` | 63G | 68 images, 66.7G; **53.1G reclaimable** (dangling ~2.2G×15 = old worker rebuilds) + 35.4G build cache (only 3.7G unused) |
| Art pipeline weights | `/var/lib/jarvis/art` (model+models) | 54G | DiT weights for photo windows; generated output is only 55M |
| Bench weights | `/var/lib/jarvis/bench/models` | 46G | Weights for the bench suite; results/history are small |
| Brain + rollback copies | `/opt/jarvis-engine/models` | 52G | Live `jarvis-brain.gguf` 16G + `.bak.q4` 16G + `.bak.q6` 21G (Oct 23) |
| VLM quants | `/opt/jarvis-vlm/models` | 18G | Qwen3-VL / Qwen2.5-VL + mmprojs (image.describe path) |
| Caches | `/home/agent/.cache` | 21G | uv 14G, go-build 3.9G, huggingface 2.1G, playwright 0.7G — all regenerate |
| **Agent log** | `~/.local/state/jarvis/agent.log` | **8.7G** | One un-rotated file, still growing; nothing else in that dir |
| iGPU helper | `/opt/jarvis-igpu` | 7.1G | Live helper + model; models dir 5.4G |
| Android/Cursor dev | `~/Android` + `~/.android` + `/usr/share/cursor` | 7.4G | SDKs, re-downloadable |
| Other /opt | artgen 4.1G, llm-small 4.4G, freetoken-venv 5.5G | 14G | More weights + a venv |
| journald | `/var/log/journal` | 2.5G | Vacuum-able |
| Agent state (unique) | `~/.local/share/jarvis` | 8.5G | Job transcripts, kanban, memory.db, photos — single copy |

## Prune policy per class

**Safe now (no owner decision, ~85G):** `docker image prune` (dangling only —
every `jarvis/*:local` is rebuildable from this repo's Dockerfiles, so dangling
old builds are pure waste, ~25G visible); `docker builder prune` (unused build
cache, ~3.7G; `-a` would take 35G but forces full rebuilds); `uv cache clean`
(~14G) and `go clean` / go-build cache (~4G); `journalctl --vacuum-size=200M`
(2.3G); **rotate `agent.log`** (copytruncate via logrotate, keep newest ~100M —
frees ~8.5G and stops an unbounded grower).

**Owner decision (the real budget, ~283G):** the 188G flash candidates and the
58G Ollama store are the same story — staged bench models that are not loaded.
Qwen3.8-Flash-Next already benched with a ctx verdict; if the brain stays
Qwen3.8-27B both go (188G). Ollama is disabled and the bench suite runs through
the bench worker on llama.cpp — `ollama rm` everything (58G) or keep one small
model. The 37G of brain `.bak` copies: keep `.bak.q4` (matches the running
model, the rollback path) and drop `.bak.q6` (21G) unless a Q6 rollback is
still wanted — both are re-quants of the same base, so even the q4 bak is
re-downloadable.

**Never touch:** live `jarvis-brain.gguf` (the running brain) and live
`jarvis-igpu.gguf`; `~/.local/share/jarvis` (single copy of all job history,
kanban, memory.db, secrets, photos); bench *results* and art *output* (small,
but unique/curated); in-use docker volumes (4.4G).

## Options

1. **Do the safe sweep now** (~85G → disk ~72%): prune + cache clean + journal
   vacuum + agent.log rotation, all reversible/re-downloadable.
2. **Ask Nathan about the flash candidates** (188G): delete both, keep GLM for
   a bench round, or move to cold storage. One question, biggest single win.
3. **Decommission Ollama** (58G): service is disabled; remove store.
4. **Trim brain baks** (21G): drop `.bak.q6`, keep `.bak.q4` until the model
   swap decision settles.
5. **Add a guardrail**: a monthly `du` readout in the stack status or 08:00
   digest (top-10 dirs) so the 8.7G-one-file problem and model staging get
   caught early instead of at 90%.

## Recommendation

Do option 1 without asking (everything in it regenerates), then put options
2–4 to Nathan as one bundled question — the note's 08:00 digest is the channel.
That sequence takes the box from 646G (75%) to roughly 300–400G (33–44%)
depending on the flash-model call, and leaves the never-touch list untouched.
The structural fix is option 5: disk growth here is model staging, so a
standing readout beats a one-time sweep.
