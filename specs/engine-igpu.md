---
id: engine-igpu
name: iGPU helper engine (jarvis-igpu)
summary: Always-on small model (Qwen3.5-4B) on the Ryzen iGPU — chat/voice fallback, igpu rounds, jarvis-helper.
group: brain
kind: container
status: active
compose: [engine-igpu]
units: [jarvis-engine-igpu.service]
binaries: [scripts/install_igpu_engine.sh, scripts/install_helper.sh, scripts/jarvis-helper]
ports: ["11435 (127.0.0.1; containers use jarvis-engine-igpu:11435)"]
health: http://jarvis-engine-igpu:11435/health
docs: [docs/igpu-model-handler.md, docs/local-brain.md]
depends_on: []
---

## Purpose

Vulkan llama.cpp on the 7800X3D iGPU serving Qwen3.5-4B (Unsloth UD-Q4_K_XL, thinking off) with a
64K context. Compose names the model file
(`models/qwen3.5-4b.gguf`); Qwen2.5-3B stays beside it as
`models/qwen2.5-3b.gguf` (switch back by changing `-m`, the chat template
and the context together). Benchmark 2026-12-16 (llama.cpp 8c0ed85): 7.4 tok/s replies,
5/5 tool calls; Qwen2.5-3B 12.6 tok/s, 5/5. It never touches the 4090, so it stays up through swap
windows. Uses: chat and voice fallback while a job is running, the `igpu`
round driver (jobs that need the 4090 free), and the `jarvis-helper` CLI
(setup questions from `scripts/jarvis-helper-context.md`).

## Interfaces

- OpenAI-style API + `GET /health` + `GET /metrics` on :11435.
- `jarvis-helper "question"` (host CLI, `-s` session, `--raw`, `--status`).

## Configuration

- Compose `command:` (`-dev Vulkan0 -ngl 99 --ctx-size 65536 --metrics`).
- Chat template: `models/qwen3.5-chat-template.jinja`, mounted read-only.
  It differs from the GGUF's own only in accepting system messages
  mid-conversation (Claude Code sends them). Drop it, or replace it, when
  switching the model back.
- `/dev/dri` passed through; numeric GIDs (44/990) because the daemon
  cannot resolve group names.
- The `igpu` driver's context (`IGPU_CONTEXT_TOKENS`) must match `--ctx-size`.

## Data

- Binary + model: `/opt/jarvis-igpu` (read-only); the model file is
  `/opt/jarvis-igpu/models/qwen3.5-4b.gguf`.
- Helper brief: `/opt/jarvis-helper/context.md` (installed from the repo).

## Deploy

    docker compose build engine-igpu && docker compose up -d engine-igpu
    scripts/install_helper.sh          # helper CLI + brief

The host unit `jarvis-engine-igpu.service` is **disabled legacy**
(rollback only) — enabling it while the container runs collides on 11435.

## Verify live

    curl -s 127.0.0.1:11435/health
    docker exec jarvis-dashboard wget -qO- http://jarvis-engine-igpu:11435/health
    jarvis-helper --status
    # /health is 200 even while the device is wedged — check the crash count:
    jarvis-watchdog status | grep igpu        # "(device-lost crashes in 10m: N)"

## Failure modes

- Every Claude Code round failed with "System message must be at the
  beginning" on Qwen3.5's stock template (2026-12-16 trial).
- Containers pointing at `host.docker.internal:11435` cannot reach it (the
  host port binds 127.0.0.1) — fixed by recreating them with the compose
  URLs (2026-11-10, PR #224).
- The old watchdog resurrected the disabled unit and stole the port during
  cutover (2026-11-08).
- `-driver igpu` rounds silently ran on the brain because the runner
  dropped the driver env (2026-11-07, PR #191).
- **Vulkan device loss under a long round (2026-12-21).** The kernel wedged
  the iGPU's compute ring (`amdgpu … ring comp_1.x.0 timeout` → `radv: the CS
  has been cancelled because the context is lost`), llama-server aborted with
  `vk::Queue::submit: ErrorDeviceLost`, and the round died on an HTTP 500.
  `/health` answered 200 throughout — before, during and after the wedge — so
  an HTTP probe cannot see it. `jarvis-watchdog` now scans the container log
  for the `DeviceLostError` / "context is lost" signature and escalates
  (job `fix-bench-nano-igpu-window-1`). The wedge itself is a driver/hardware
  event (the amdgpu ring timeout fires on a long prefill); the repo-level fix
  is detection, not prevention.
- Small-model (4B) prose is weak; it is fine for tool use and mechanical steps only.
