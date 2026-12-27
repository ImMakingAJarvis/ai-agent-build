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

- Compose `command:` (`-dev Vulkan0 -ngl 99 -ub 128 --ctx-size 65536
  --metrics`). `-ub 128` is not a tuning nicety: llama.cpp's default 512
  puts more than the amdgpu compute ring's 10 s timeout of GPU work into a
  single Vulkan submission once the context is deep, which wedges the ring
  and kills the process (see Failure modes). Do not raise it back.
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
- Helper brief: `/opt/jarvis-helper/context.md` (installed from
  `scripts/jarvis-helper-context.md`; re-read on every question, so
  redeploying needs no restart). `jarvis-helper --status` compares it
  against the repo copy and flags drift.

## Deploy

    docker compose build engine-igpu && docker compose up -d engine-igpu
    scripts/install_helper.sh          # helper CLI + brief

The host unit `jarvis-engine-igpu.service` is **disabled legacy**
(rollback only) — enabling it while the container runs collides on 11435.

## Verify live

    curl -s 127.0.0.1:11435/health
    docker exec jarvis-dashboard wget -qO- http://jarvis-engine-igpu:11435/health
    jarvis-helper --status   # served model + ctx from /props, brief freshness
    bash scripts/jarvis_helper_test.sh
    jarvis-helper --status
    # /health is 200 even while the device is wedged — check the crash count:
    jarvis-watchdog status | grep igpu        # "(device-lost crashes in 10m: N)"
    # the crash count is detection; -ub 128 is prevention, and it lives in the
    # container's args, not in the image — a compose edit or a container created
    # before PR #832 silently drops it. Assert it on the running container:
    docker inspect jarvis-engine-igpu \
      --format '{{json .Config.Cmd}}' | grep -q '"-ub","128"' \
      && echo "ubatch ok" || echo "REGRESSION: running without -ub 128"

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
  (job `fix-bench-nano-igpu-window-1`, PR #828) — that is detection.
  **Prevention is `-ub 128`** (PR #832): one Vulkan submission carries a whole
  prefill ubatch, and llama.cpp's default 512 is ~7 s of GPU work at depth 0
  (pp2048 = 71.6 tok/s) and ~18 s once the context is deep — past the ring's
  10 s timeout. Reproduced with `llama-bench -p 2048 -d 32768 -ub 512` inside
  the container (two ring resets 3 s apart, process dead); `-ub 128` runs the
  same case clean and costs 2% of the prefill throughput.
  **Recovery is automatic, verified 2026-12-22** (backlog
  `igpu-device-lost-recovery`): the driver's ring reset repairs the hardware
  (`device wedged, but recovered through reset` — all 9 amdgpu ring timeouts
  since 2026-12-16), but it does not save the process: the Vulkan context is
  lost, llama-server aborts, and the container exits — `restart:
  unless-stopped` brings it back within seconds (observed 1–5 s wedge →
  container restart). No wedge has ever needed a manual `docker restart`, so
  the watchdog's device-lost branch is detection-only: it never restarts a
  serving-but-crashed engine. If the container stays down the watchdog
  restarts it (≤3/h, then notifies — 2026-12-16 14:39 case) and escalates to
  Discord when restarts fail (2026-12-17 02:00 case: dockerd itself was down).
  The escalation reached the owner live 2026-12-21 16:00 via
  `jarvis-discord notify` (deduped 1 h per key). With `--log-disable` the
  crash signature still lands in `docker logs`: radv's "context is lost" line
  and the C++ `vk::DeviceLostError` terminate message bypass llama's logger.
- Small-model (4B) prose is weak; it is fine for tool use and mechanical steps only.
- `jarvis-helper --status` used to describe
  `/opt/jarvis-igpu/models/jarvis-igpu.gguf`, a legacy alias the engine
  does not load. It stayed symlinked to `qwen2.5-3b.gguf` after the
  Qwen3.5-4B upgrade, so `--status` reported a model that was not running
  (and printed size 0). It now reads `GET /props` for the served model
  and `--ctx-size`. The alias is also the file the documented model-swap
  procedure edits — editing it changes nothing while compose names
  `qwen3.5-4b.gguf` (2026-12-20).
- The deployed brief silently lags the repo when
  `scripts/install_helper.sh` is skipped after a brief change: four days
  after the Qwen3.5-4B upgrade the helper was still answering from the
  pre-upgrade brief, and told the agent to run `docker compose` from
  `/home/agent/ai-agent-build` — the working checkout the agent's own
  CLAUDE.md forbids. `--status` now compares the deployed copy against
  the repo's and prints `STALE`. The brief is read per question, so
  redeploying it needs no engine restart.
- **Stale model symlink.** `/opt/jarvis-igpu/models/jarvis-igpu.gguf` is a
  root-owned symlink to `qwen2.5-3b.gguf` left over from the 2026-10-28
  helper; nothing loads it. PR #722 repointed compose at `qwen3.5-4b.gguf`
  but left the docs, the helper brief, `install_helper.sh` and
  `jarvis-helper --status` naming the symlink, so the documented "replace the
  GGUF and restart" path was a silent no-op and `--status` printed the wrong
  model with a 0-byte size. Writing *through* the symlink overwrites
  Qwen2.5-3B while the helper keeps serving Qwen3.5-4B. Swap the model by
  editing compose `-m` (plus template + `--ctx-size`), never by replacing the
  file. `specs/helper_model_drift_test.go` fails when the named model and
  compose diverge again; accepted leftovers are in
  `config/helper-model-drift-allow.txt`.
