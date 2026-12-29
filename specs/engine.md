---
id: engine
name: Brain engine (Strata, Mistral 5 Nano)
summary: The local brain — Strata serving Mistral 5 Nano (NemoChonk-Nano-95B-A7B, Compact pack, DMTP5 drafting) on the 4090; every local round, chat and voice reply runs on it.
group: brain
kind: container
status: active
compose: [engine]
binaries: [scripts/engine_cutover, scripts/engine_cutover_mistral, scripts/engine_ctx_bump, scripts/install_engine.sh]
ports: ["11434 (127.0.0.1; container jarvis-engine, internal port 8080)"]
health: http://jarvis-engine:8080/health  # container-internal port; 11434 is host-published
docs: [docs/local-brain.md, docs/worker-moe-incident-2026-11-04.md, docs/brain-swap.md, docs/engine-choice.md]
assumes: [brain.model, brain.slots, brain.chat_slot, planner.default]
depends_on: []
---

## Purpose

The brain: Strata (`ghcr.io/niko1221/strata:0.2.37-cuda13`) serving
Mistral 5 Nano — NemoChonk-Nano-95B-A7B, a 95B MoE with ~7B active
parameters — as the Compact pack: hot experts in VRAM, the rest in system
RAM. 256K context, one request at a time, pictures off. It is the model
behind `agent-run` local rounds (Claude Code talks to it through
`ANTHROPIC_BASE_URL` + Bearer key), the Discord bot and voice. It replaced
Qwen4-35B-A3B on 2026-12-22 ("The Mistral 5 Nano cutover" below); Qwen4 is
the rollback.

Qwen4 had been swapped in from the llama.cpp Qwen3.8-27B dense brain on 2026-12-08
(job `chat-1796789476-a410`): the MoE is far faster per active
parameter, and Strata's MoE-only engine (which rejected the dense `qwen35`
GGUF — `docs/engine-choice.md`, "Strata evaluation") runs it natively
with MTP. Non-MOE models stay on llama.cpp: the iGPU helper
(`jarvis-engine-igpu`, :11435) and the voice call engine (:11436).

## Interfaces

- OpenAI-compatible `/v1/models`, `/v1/chat/completions` — Bearer key
  required (Configuration).
- Anthropic-native `/v1/messages` — the path Claude Code actually uses.
- `GET /health` — **keyless** (200 when ready). `/metrics` is **Bearer-key
  gated** (verified live 2026-12-09: 401 without the key) and only emits
  Prometheus text with `Accept: application/openmetrics-text` (without it,
  one giant JSON blob); metric names are `vllm:*`/`strata:*`. Prometheus
  scrapes `jarvis-engine:8080` with the key and token-ledger folds the
  counters.
- `strata status --json` (inside the container) shows `work.slots_effective` and per-slot `held_tokens`; the startup banner's "answers one request at a time, --parallel N is not used" is stale.
- `GET /slots` — Bearer key required (verified live 2026-12-28: 200 with the
  configured key, 401 without it). The dashboard's Machines view sends the
  `ENGINE_AUTH_FILE` key for the box engine; remote-node probes stay
  unauthenticated.
- No `/api/ps` either (verified live 2026-12-13: 404), and nothing loads
  or unloads a model from a client — the one model is loaded when the
  container starts. `/v1/models` is the only "what is loaded" probe, and
  it reports the served name `nemochonk-compact`, not the registry id
  `mistral-5-nano`; the registry entry's `served_name` ties the two together.
- It was the default **planner** from 2026-12-13 to 2026-12-22; planning now
  runs on the planner engine (specs/engine-tandem-planner.md) while this one
  is stopped. The registry entry keeps the `planner` role, so it can be picked
  again on `/settings`.
  Unrestricted plan jobs therefore run here **resident**: `internal/planworker`
  (`residentEngine`) checks `/v1/models` for the served name and never
  asks this engine to unload or load anything — a plan job can never
  evict the model every running round and chat depends on. A registry entry
  with `window: planning` is not resident here; the handler and `plan-verify`
  refuse it before any engine call, leaving it to the planner container's
  window (specs/planner.md).

## Configuration

- Engine settings are the container env in the compose `engine` block:
  `FAMILY=nemochonk`, `MODEL=Compact`, `MODEL_PATH=/data-nano`,
  `CONTEXT=262144`, `PARALLEL=1`, `DRAFTING=mtp`, `VISION=off`,
  `TUNE=skip`, `PORT=8080`, `API_KEY_FILE=/opt/strata-key/strata-api-key`.
- **One slot.** Strata answers one request at a time on this model, whatever
  `PARALLEL` says; others wait their turn. `config/runtime.yaml` `slots` /
  `sched.slots` must match: `[0]` and 1, so one local round runs at a time and
  chat waits for the answer being written. `chat_slot` stays 1 there, because
  the build slots are `slots` minus `chat_slot`.
- The registry keeps `qwen4-35b-a3b` enabled as an alias of the brain, so
  open board cards labelled with it still run. Disable it when none are left.
- **Drafting** applies to greedy requests only. A request that names no
  temperature gets the model card's 1.0 and is not drafted: the first agent
  round (2026-12-22) had 0 drafted tokens and wrote ~101 tok/s.
- API key: host file `/var/lib/jarvis/engine/strata-api-key` (0600),
  bind-mounted read-only at `/opt/strata-key` into the engine and voice
  containers. No endpoint returns it; `/health` needs no key, `/metrics`
  does (prometheus and token-ledger mount it read-only for their scrapes).
- Clients: `scripts/agent-local` exports the key as `ANTHROPIC_AUTH_TOKEN`
  (falls back to the old no-op token for the llama.cpp rollback engine);
  `scripts/voice_service.py` sends it on brain `/v1/*` calls (llama.cpp
  ignores it). The model id Claude Code sends is `LOCAL_MODEL` in
  `~/.config/jarvis/local.env`.

## Data

- Model: `/mnt/data2t/mistral-5-nano` (Compact, DMTP5, Vision and tokenizer),
  read-only at `/data-nano`. Engine state: `/mnt/ssd1t/strata-nano` at `/data`.
- The Qwen4 rollback's model and packs: `/mnt/ssd1t/strata-brain` (~120 GB).
  Keep it while Qwen4 is the rollback.
- API key: `/var/lib/jarvis/engine/strata-api-key`.
- VRAM: holds ~23.4 GiB of the 4090's 24 GiB, plus ~31 GiB of pinned RAM — photo
  generation still runs in the brain's swap window (the resourced
  window controller is unchanged).
- Rollback assets (llama.cpp era), inspected intact 2026-12-14:
  - `/opt/jarvis-engine/models/jarvis-brain.gguf` — Qwen3.8-27B,
    GGUF v3 magic, 16.4 GB, dated 2026-10-23 (the cutover's
    `OLD_MODEL`). Two unreferenced older quants sit beside it:
    `.bak.q4` (16.8 GB) and `.bak.q6` (22.0 GB) — no script or spec
    uses them (cleanup proposed via the improve loop).
  - `/opt/jarvis-engine/bin/llama-server` and
    `/opt/jarvis-engine/templates/qwen3.8-chat-template.jinja`
    (the cutover's `OLD_TEMPLATE`; a `-nothink` variant is beside it).
  - The old image `jarvis/engine:local` is still in the local docker
    store — `start_old_engine` runs it, not the `bin/` binary.
  - Slot state: the cutover mounts the host RAM tier
    `/dev/shm/jarvis-slots` at the container path
    `/var/lib/jarvis/slots-ram` — captured from the then-running
    standalone container (2026-12-08), **not** the compose disk tier
    `/var/lib/jarvis/slots` (tiers per specs/loopd.md; the disk tier
    keeps working as loopd's write-behind store).

## Deploy

The swap runs `scripts/engine_cutover` (gated, verified, auto-rollback):

    setsid nohup scripts/engine_cutover <JOB_ID> &

It waits until the round that launched it is over, the brain is idle
(no established connections to :11434) and no swap window is open, then
stops the old container, starts Strata (`docker run`, container name
`jarvis-engine`), verifies `/v1/models` and `/v1/messages` live and rolls
back to the old llama.cpp spec on any failure. Log:
`/var/lib/jarvis/engine-cutover.log`.

**Compose must own the container.** `jarvis-stack` stops the stack at
shutdown and runs `docker compose up -d` at boot. A `jarvis-engine` made by a
plain `docker run` (as `scripts/engine_cutover` does, and as the first Mistral
swap did) holds the name, so that `up` fails and the stopped services stay
down. Hand such a container to compose with
`scripts/engine_cutover_mistral --adopt`.

The watcher `scripts/engine_ctx_bump [JOB_ID] [NEW_CONTEXT]` works on the
Qwen4 brain only and refuses any other (for Mistral, change `CONTEXT` in
compose). It
(changes only the brain's `CONTEXT` env — default target 256k — removing
and re-creating the container; ~15 s of downtime while Strata loads) runs
the same gates as the cutover — the launching round over, the brain idle,
no swap window open — minus the model swap, verifies the new context live
and rolls back to the previous `CONTEXT` on any failure. Log:
`/var/lib/jarvis/engine-ctx.log`, exit 0 only when the new context is
serving and verified. Its round-status gate reads
`jarvis-jobs show -json <JOB_ID> | jq -r .status` instead of scraping the
job folder's `state.json` (card pgq-21 read seam), so it works in every
job-store backend mode; a job the store does not know reads as `missing`,
which is not `running` — gate 1 passes, as it always did for an
unreadable state file.

### The Mistral 5 Nano cutover

`scripts/engine_cutover_mistral [JOB_ID]` is the second model swap: it moves
the brain from Qwen4-35B-A3B to **Mistral 5 Nano** (`nemochonk`, the
NemoChonk-Nano-95B-A7B **Compact** pack), on the owner's instruction
(2026-12-22, job chat-1797973821-82f3). Same watcher shape and the same
gates as `engine_cutover` — launching round over, brain idle, no swap window
open — plus a preflight that checks the packs, the image's nemochonk engine
component and free RAM, and rolls back to the Qwen spec on any failure. Log:
`/var/lib/jarvis/engine-cutover-mistral.log`.

    scripts/engine_cutover_mistral --check <JOB_ID>   # preflight only, changes nothing
    setsid nohup scripts/engine_cutover_mistral <JOB_ID> &
    scripts/engine_cutover_mistral --adopt            # compose takes over a docker-run Mistral brain
    scripts/engine_cutover_mistral --restore          # back to Qwen4, now

All of them start the brain with compose from the deploy tree:
`docker-compose.yml` is Mistral, and `docker-compose.qwen4.yml` layered over it
is Qwen4. `--adopt` waits until the brain is idle, re-creates the container
(about a minute of downtime) and verifies it; it is a no-op when compose
already owns it. After `--restore`, a reboot or a plain `docker compose up -d`
brings Mistral back, so revert the switch PR to stay on Qwen4. Test:
`scripts/engine_cutover_mistral_test.sh`.

Facts it depends on, all measured or read off the image on 2026-12-22:

- **Packs** (never downloaded — already on the 2 TB drive):
  `/mnt/data2t/mistral-5-nano` — Compact 38,153,666,560 B, DMTP5
  1,075,544,064 B, Vision 1,742,110,720 B, plus `tokenizer/`. Sizes and
  sha256s are pinned by the image's own `strata_control/nemochonk_family.py`.
- **Image**: `ghcr.io/niko1221/strata:0.2.37-cuda13`, which bundles nemochonk
  engine **0.1.88**. The benchmark ran on 0.2.36, which bundles 0.1.87 — that
  one carries the `[pp-pool]` expert-slot restoration bug and names Ada (this
  4090) among the affected cards, so the cutover takes 0.2.37. Set
  `STRATA_IMAGE` to the 0.2.36 tag to run the benchmarked image instead.
- **Runtime settings** are the benchmarked ones, not guesses:
  `CONTEXT=262144`, `PARALLEL=1`, `VISION=off`, `DRAFTING=mtp`, `TUNE=skip`,
  packs mounted read-only at `/data-nano`, and the model in its own
  `/data` (`/mnt/ssd1t/strata-nano`) so the Qwen store is untouched and
  rollback is clean. `VISION=off` and one slot are **deltas from today's
  brain** (pictures on, 4 slots) — they were not part of the benchmark.
- **Measured** (jarvis-benchrun #9 vs the brain's #11, same window): Nano
  ~131-169 tok/s write with DMTP5 and 5/5 exercises / 86/86 checks; the Qwen
  brain ~267-330 tok/s and the same 5/5, 86/86. Research and the full tables:
  `docs/benchmarks/mistral-5-nano-24gb-eval.md`.

The swap ran on 2026-12-22 at 13:22 PST.

## Verify live

    curl -s 127.0.0.1:11434/health
    KEY=$(tr -d '[:space:]' < /var/lib/jarvis/engine/strata-api-key)
    curl -s -H "Authorization: Bearer $KEY" 127.0.0.1:11434/v1/models
    curl -s -H "Authorization: Bearer $KEY" -H "anthropic-version: 2023-06-01" \
        -X POST -H 'Content-Type: application/json' \
        -d '{"model":"<id-from-/v1/models>","max_tokens":32,
             "messages":[{"role":"user","content":"Reply with exactly: OK"}]}' \
        127.0.0.1:11434/v1/messages

`docker inspect -f '{{index .Config.Labels "com.docker.compose.service"}}' jarvis-engine`
prints `engine` when compose owns the container.

`/health` reports `"images": false` with `VISION=off`. With the picture reader
on (the Qwen4 brain, BOX-13), a full vision smoke: POST a small PNG to
`127.0.0.1:11434/v1/chat/completions` with an `image_url` data URI and a
"describe this" prompt — it should answer with what is in the picture
(verified 2026-12-13: a 900×300 sentence-card PNG answered correctly).

`jarvis-stack-status` reports model and VRAM;
`docker logs jarvis-engine | grep -iE 'mtp|draft'` shows the drafter.

## Failure modes

- **Newer Unsloth file revisions are not picked up**: Strata pins
  `GGUF_REVISION` + shard sha in `qwen4_family.py`. The upstream Dec 7 "Official
  MTP" re-upload (shard 1 sha `9ac1d6d2…`) prepares a byte-identical trunk, so
  there is nothing to gain (BOX-15, `docs/benchmarks/qwen4-unsloth-revision.md`).
  `MODEL_PATH=/data/<folder>` does switch files, and the saved run settings keep
  `own_gguf_dir` — roll back by restoring `/data/install` and `/data/state`.

- **VRAM exclusivity**: Strata needs ~20 GB free and cannot coexist with
  the old brain or photo generation — the swap happens between rounds via
  the cutover script, never mid-round; photo swap windows are unchanged.
- **Compose name clash**: before the swap PR is merged,
  `docker compose up -d engine` from the main tree (old spec) conflicts
  with the standalone container on the name `jarvis-engine` — merge the
  PR promptly, then formalize as above.
- **Rollback asymmetry**: after a rollback, prometheus still targets
  `jarvis-engine:8080` while the old engine serves 11434 — engine
  metrics are missing until the PR is reverted; the brain itself works.
- **Rollback leaves a standalone container (compose drift)**:
  `rollback()` runs `docker rm -f jarvis-engine` + a plain `docker run`
  of the old llama.cpp spec. Since mu-7 (2026-12-13) the live Strata
  container is compose-managed under that same name, so after a
  rollback the name is held by a container compose does not know and a
  later `docker compose up -d engine` clashes on the name. To put the
  Strata brain back after a rollback:
  `docker rm -f jarvis-engine && docker compose up -d engine`.
- **Watchdog**: probes the keyless `/health` and re-arms a dead brain
  with `docker start/restart jarvis-engine` (by container name, so it
  drives whichever engine holds the name); only when the container is
  *missing* does it fall to `docker compose start engine`, which starts
  whatever the main-tree compose says (the old engine pre-merge).
- **Vision (BOX-13, 2026-12-12)**: `VISION=gpu` loads
  `models/qwen4-35b-a3b/mmproj-BF16.gguf` (already in the store) on the
  4090. Measured on the 256K / q4_0 / MTP brain: ready 25 s after
  `docker run`; GPU 23.4-23.5 GB of 24.56 GB used (≈1.07 GB free; no
  measurable change vs `VISION=off`, 23.49 GB); text decode ≈236 tok/s
  (300 tokens in 1.27 s); short text chat answers in 20-65 ms; a 1024x1024
  PNG with a prompt answers in 0.5-1.8 s on both `/v1/chat/completions`
  (`image_url` data URI) and `/v1/messages` (`image` block). Vision tokens
  are a rounding error against the 256K ctx (`/health` `max_context`
  262144): a 900×300 PNG + one-line prompt measured 284 prompt tokens
  total (2026-12-13). Rollback:
  `VISION=off` (`VISION=off scripts/engine_cutover` or edit compose) and
  recreate the container; if free VRAM ever drops under ~300 MB use
  `VISION=cpu`.
- **No `engine` DNS alias (pre-2026-12-09)**: `engine_cutover` starts the
  container with plain `docker run --name jarvis-engine`, which registers
  only that name — compose services configured with `http://engine:11434`
  got `dial tcp: lookup engine ... server misbehaving` (jarvis-chat
  "brain stumbled", 2026-12-09). The script now passes
  `--network-alias engine`; consumers should still use the canonical
  `http://jarvis-engine:8080` + Bearer key (see specs/chat.md).
- **A round brief that outlives the engine**: the stage-3 briefs in
  `bootstrap.sh` (installed to `~/.config/jarvis/stage3-*.txt` by
  `agent-run`) tell the local model it *is* the brain and what it must
  not kill. After this cutover the local brief still read "llama.cpp on
  port 11434" with `pkill llama-server` protection for weeks — a
  protection over a process that no longer exists.
  `scripts/check-agent-loop-md.sh --templates` compares the briefs
  against this spec (engine name, container, port, context) and fails on
  retired prose; `go test ./scripts/` runs it, `--installed DIR` reports
  on the briefs a machine has actually installed.
- **Attributing a brain stop, and the journal's timestamps**: every
  legitimate stop is the swap window (`resourced` → `jarvis-swap out/in`),
  and both journals record it — `~/.local/state/jarvis/resourced.log`
  (`window: opening` / `window: closing`, RFC3339 *with* offset) and
  `~/.local/state/jarvis/swap.log`. `swap.log` now stamps with
  `date '+%Y-%m-%dT%H:%M:%S%z'` — host-local wall time **with a numeric
  offset**. Lines written before the offset fix are bare host-local stamps;
  grepping those for a UTC range finds nothing and a fully-journalled window
  reads as "a brain restart that bypassed the window controller" (this is
  how the 2026-12-21T18:32:28Z→18:35:00Z restart looked: it was an ordinary
  `image.generate` window, `10:32:27`/`10:34:57` local). Correlate legacy
  lines with an 8 h offset, or trust `resourced.log`, before concluding a
  bypass. A stop with **no** entry in either journal is a real bypass — check
  `docker events` and the round transcripts. The writer-side fix is
  imp-20261212-7aa5cb; the dashboard accepts both formats, renders zoned
  instants viewer-locally, and labels legacy naive stamps "host-local time,
  not UTC".
