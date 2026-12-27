---
id: engine-tandem-planner
name: Planner engine (tandem.cpp, DeepSeek-V4.1-Flash-1214)
summary: DeepSeek-V4.1-Flash-1214 (Unsloth 2-bit, 312 GB) on tandem.cpp, streaming its experts from RAM and NVMe; runs only in a planning window.
group: brain
kind: container
status: optional
compose: [planner-engine]
units: []
binaries: [scripts/tandem-load-test.sh]
ports: ["11437 (127.0.0.1)"]
docs: [docs/planning-window.md]
assumes: [planner.default]
depends_on:
  - to: engine
    why: "shares the one 4090: it only starts after the brain has stopped"
  - to: resourced
    why: "jarvis-swap out --planning starts it and in stops it"
  - to: planner
    why: "exits by itself when the planner's marker goes stale"
---

## Purpose

The model behind planning jobs. The 2-bit file is 312 GB and the box has
122 GB of RAM, so the weights stay memory-mapped: the 4090 caches the
most-used experts, the CPU computes a share of the misses, and the rest is
read from RAM or `/mnt/data2t`. tandem.cpp (`github.com/ewhacc/tandem.cpp`,
MIT, a llama.cpp fork) is pinned to
`b22c7816ae031456c0d6879bf46075822ae67af5`.

It replaces the Xolotl planner (specs/engine-dsv41.md).

## Interfaces

- `http://127.0.0.1:11437/v1/chat/completions`, OpenAI-compatible, with tool
  calls (`--jinja`) and the thinking in `reasoning_content`. Compose name:
  `planner-engine:11437`. No auth, so it is published on loopback only.
- `GET /health` answers 200 once the model has loaded.
- One conversation at a time (`-np 1`). A conversation that only grows at its
  end re-reads nothing between turns.

## Configuration

- Flags are in `docker-compose.yml`; `tandem-server` adds the expert cache
  and prints why. Context 131072.
- **Never pass KV-cache quantisation flags** (`-ctk`, `-ctv`): they garbled
  this model's output in a report. The load check refuses a plan that has them.
- `HOLD_FILE` / `HOLD_STALE_S` (300): the entrypoint stops the server when
  the planner has not refreshed its marker for that long.

## Data

- `/mnt/data2t/deepseek-v4.1-flash-1214-ud-q2_k_xl/` (7 shards), mounted
  read-only. Never modify or delete it.
- Nothing is written; tandem.cpp's tuning cache goes to the container's
  `/tmp`.

## Deploy

    docker compose --profile planner build planner-engine

By hand, with the brain up, after a change to `docker/planner-engine/`: a
deploy never touches a service with a profile. The CUDA build takes about
10 minutes; `jarvis-swap out --planning` never builds and refuses, with the
brain untouched, when the image is missing. A changed `command` needs no
build: the next window recreates the container.

It builds inside the CUDA image because the host's glibc is newer than the
images'.

## Verify live

    jarvis-benchrun submit tandem-load && jarvis-benchrun list

Loads the model in its own window, asks three prompts and one tool call, and
brings the brain back. First run, 2026-12-22 (host build, run 13): loaded in
46 s, 17 × 23 = 391, the tool call parsed, 6440 prompt tokens read at
241 tok/s, about 10 tok/s written.

## Failure modes

- Started next to the brain: neither fits. Only `jarvis-swap` starts it.
- tandem.cpp crashes (`CUDA error: an illegal memory access`, kernel `Xid 31`;
  once in the first five hours, 2026-12-23): the entrypoint starts it again,
  up to 3 times per window (`MAX_RESTARTS`). The planner waits for it and goes
  on from its saved draft.
- The planner dies: resourced closes the window after 2 minutes, and the
  engine exits by itself after 5 in case resourced is down as well.
