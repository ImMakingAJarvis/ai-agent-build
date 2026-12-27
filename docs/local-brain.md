# Local brain (stage 2)

> Since 2026-12-22 the brain is Mistral 5 Nano (Compact) on Strata 0.2.37, one
> request at a time, pictures off. Current facts: `specs/engine.md`. The Qwen4
> details below describe the rollback.

## What was installed
- **Ollama 0.40.7** via `scripts/install_ollama.sh` — **disabled** (superseded by the engine container — Strata since 2026-12-08; both want `localhost:11434`; kept as a host rollback option, docs/services.md). Its systemd drop-in `/etc/systemd/system/ollama.service.d/jarvis.conf` (`OLLAMA_KEEP_ALIVE=-1`, `OLLAMA_FLASH_ATTENTION=1`) is inert while Ollama is off.
- **Strata server** (docker compose service `engine`, container `jarvis-engine`) runs the brain since the 2026-12-08 cutover (`scripts/engine_cutover`): image `ghcr.io/niko1221/strata:0.2.29-cuda13`, model `qwen4-35b-a3b-ud-iq4_xs` from the on-disk store `/mnt/ssd1t/strata-brain`, published on `127.0.0.1:11434` (container port 8080), 256K context, q4_0 KV cache, MTP drafting, vision on (GPU; the brain reads images — `specs/engine.md`). `/v1/*` and `/metrics` require `Authorization: Bearer $(cat /var/lib/jarvis/engine/strata-api-key)`; `/health` is keyless. The previous llama.cpp server (GGUF at `/opt/jarvis-engine/models/jarvis-brain.gguf`) is the rollback path — that GGUF stays in place. This is the **only brain deployment** — the old host `jarvis-engine` systemd unit was removed 2026-11-06 (PR #184). Canonical facts: `docs/engine-choice.md` and `specs/engine.md`; live state: `jarvis-stack-status`.
- *(Historical)* the old llama.cpp/Ollama brain ran `jarvis-brain` (`FROM qwen3.8:27b` dense 27B, Q4_K_M) from a GGUF. Strata cannot run it — its architecture set is closed (dense qwen3.8-27B GGUF is out; PR #330).
- `~/.config/jarvis/local.env`: `scripts/engine_cutover` rewrites `LOCAL_MODEL` there to the Strata model name (`qwen4-35b-a3b-ud-iq4_xs`); `LOCAL_CODER_MODEL=` stays empty.
- `scripts/agent-local` now sets `CLAUDE_CODE_MAX_CONTEXT_TOKENS=262144` (override with `LOCAL_CONTEXT_TOKENS` in local.env). Without it Claude Code assumes a 200k window for the unknown model name and would not compact before overflowing. It also resolves its own path for `check`. The copy in `/usr/local/bin` was refreshed from the repo.

## Models and why
- **Brain: qwen4-35b-a3b-ud-iq4_xs** (MoE, ~35B total / A3B active, IQ4_XS). Loaded at ~23.1 GB of the 4090's 24.0 GB (2026-12-21, with vision on), 256K context, q4_0 KV cache, MTP drafting, vision on (GPU; the brain reads images — `specs/engine.md`). Chosen in the 2026-12-08 Strata cutover (`docs/engine-choice.md`); the previous dense qwen3.8:27b Q4_K_M brain (~16.5 GB, see docs/benchmarks/qwen38-27b-q4-128k-256k.md) is the rollback via the GGUF above.
- **Coder recommendation: no separate coding model for now.** The brain model is the agentic coder and is already loaded, and a second model would need a 24 GB GPU swap (or a CPU-offloaded 80B-class model, `qwen3-coder-next`, which is much slower and is 8 months old). Start with the brain doing the coding (`LOCAL_CODER_MODEL=` empty). Revisit `qwen3-coder-next` only if the brain's code quality or speed proves insufficient in stage 3; then pull it after you agree.

## Context and VRAM
- Chat-template handling moved into the Strata engine (no `--chat-template-file`, no jinja file; engine config is env-driven — compose service `engine`: FAMILY, MODEL, CONTEXT, KV, DRAFTING, VISION, TUNE, PORT, API_KEY_FILE). Per-job effort is `off|low|medium|high` (`jarvis-jobs add|run -effort`, `enqueue --effort`). Coding defaults to medium; voice/chat send `chat_template_kwargs.enable_thinking=false`. `agent-local` maps that onto Claude Code `--effort` (never `--reasoning-effort`, which Claude 2.1 rejects) and `CLAUDE_CODE_EFFORT_LEVEL`; `off` sets `CLAUDE_CODE_DISABLE_THINKING=1`. `high`/`max` become jinja `xhigh`.
- Context 262144 tokens (256K), set by the `CONTEXT` env on the compose `engine` service. The context-guard hook measures the real prompt size before every tool call in a round and trims/blocks at 65/75/85% — `docs/context-window.md`.
- `nvidia-smi`: ~23.1 GB of the 4090's 24.0 GB used by the loaded brain (~0.9 GB headroom, 2026-12-21 with `VISION=gpu`; the text-only brain was ~22.6 GB / ~1.4 GB) — which is why photo work still needs the swap window (`docs/brain-swap.md`). Nothing else big should use the GPU while the brain is loaded. Live numbers: `jarvis-stack-status`.
- Thinking is on by default for this model; that can be slow but helps decisions.

## Running it yourself
```
agent-local check              # proves tool use; exit 0 = ok
agent-local -p "your prompt"   # Claude Code on the local model
agent-local                    # interactive
```

## The igpu driver (rounds on the small iGPU model)

`agent-run` can run a stage-3 round on the 4B helper on the Ryzen iGPU
(container `jarvis-engine-igpu`, port 11435, see docs/igpu-model-handler.md)
instead of the Strata brain or the API. Pick **"IGPU model"** in the round
checkpoint, or run a job directly:

```
jarvis-jobs run <job-id> -driver igpu
```

It is the right choice for rounds that must keep the 4090 free (e.g. the
MoE VRAM sweeps: the round runs on the iGPU while the sweep owns the
card) or that should not cost API. The brain may be stopped while an
igpu round runs — that is expected.

Mechanics: the driver runs the same `agent-local` path as the local
driver, with `ENGINE_URL` pointed at `http://localhost:11435`,
`LOCAL_MODEL=jarvis-igpu`, `LOCAL_CONTEXT_TOKENS=65536` (the engine's
`--ctx-size`) and `CLAUDE_CODE_MAX_OUTPUT_TOKENS=8192` (a single
response must never crowd the 64K window). `agent-local` honours
pre-set values over `~/.config/jarvis/local.env`. Overrides:
`IGPU_MODEL` (model name), `IGPU_URL` (engine URL — e.g. to point at a
bigger deep-helper engine later), `IGPU_CONTEXT_TOKENS` (keep in sync
with the container's `--ctx-size`, docker-compose.yml service
`engine-igpu`).

Expectations for the small model: mechanical jobs work well
(`jarvis-helper --status` for its health); deep design work should
hand off to the local model or Sonnet. The iGPU has only 512 MB of
VRAM — weights and KV cache live in shared system RAM, so context size
costs RAM, not VRAM.

## Undo
```
sudo systemctl disable --now ollama
sudo rm -rf /etc/systemd/system/ollama.service.d
ollama rm jarvis-brain qwen3.6:27b     # before disabling, or delete /usr/share/ollama/.ollama/models
rm ~/.config/jarvis/local.env
sudo rm /usr/local/bin/ollama /etc/systemd/system/ollama.service   # full uninstall
```
