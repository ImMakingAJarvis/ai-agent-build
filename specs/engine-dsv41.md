---
id: engine-dsv41
name: Planner engine (Xolotl DeepSeek-V4.1-Flash)
summary: DeepSeek-V4.1-Flash IST-DAS 2.00 bpw on the Xolotl Strata fork — the local planner candidate; spreads 257 GB of weights over the 4090, host RAM and the NVMe drive.
group: brain
kind: cli
status: disabled
compose: []
units: []
binaries: [scripts/dsv41-planner]
ports: ["11437 (127.0.0.1)"]
docs: [docs/dsv41-planner.md, docs/engine-choice.md]
assumes: []
depends_on:
  - to: engine
    why: "shares the one 4090: the brain holds ~23 GB of its 24 GB, so this engine only runs in a swap window"
  - to: resourced
    why: "the window controller stops and re-arms the brain around a run of this engine"
---

## Purpose

**Replaced on 2026-12-22** by specs/engine-tandem-planner.md; its weights are
deleted. Kept until `scripts/dsv41-planner` is removed.

The local **planner** candidate Nathan picked on 2026-12-21
(job `xolotl-dsv41-serve-1`): **DeepSeek-V4.1-Flash-1017**, IST-DASLab's
`GSQ-RCO` **IQ2_XXS / 2.00 bpw** set, served by **Xolotl** — the Indras-Mirror
Strata fork at `/mnt/data2t/v41-xolotl/xolotl-src`, engine
`strata-dsv41` 0.1.59 (CUDA 13, sm_86/89/120, needs driver ≥ 580.65; this box
runs 595.112.07). The first answer to "can it run here" was *no* and was
wrong: Strata, llama.cpp and FreeToken keep experts resident, Xolotl does not —
it puts ~2,338 of the 15,360 routed experts (≈20 GB) on the card, caches the
other 112 GB in host RAM and reads the 111 GB Engram n-gram table straight off
the SSD. `setup.sh --check` on this box says the 2.00 bpw set fits.

**Status: NOT installed — the weight set is gone. Scripted, indexed, never
run.** The 257 GB set did land on 2026-12-21 and setup SHA-256-checked it, but
the 138 GB of IQ2_XXS shards under `models/deepseek-v4.1-flash-IST-DAS-2.00bpw/`
were deleted on 2026-12-22, when this planner was replaced. What is left on `/mnt/data2t` is
113 GB — the shared Engram, drafter and vision tower — and an 8.6 MB pack.

**A pack is an index, not a copy of the weights.** `tensors.txt` names the
source GGUF shards and the engine reads the tensors from them at start-up, so
the pack's own metadata (`ds4.txt`, `tensors.txt`, `expert-profile.bin`,
`tokenizer/`) survives the deletion of the shards and looks complete. The
engine's own verdict on the live box, with the brain resident:

    strata-dsv41 --pack <pack> --pack-info
    7 of 7 files missing or short: this pack cannot load (build it again, or
    point model_dir at the weights)                       # exit 2

`scripts/dsv41-planner preflight` and `status` now run that check instead of
only listing the metadata files, so this state reports `[FAIL] pack cannot
load` rather than a green. Before 2026-12-22 the pack check was metadata-only
and passed on exactly this broken state.

Getting it running again would need the 138 GB of shards re-downloaded and the
pack rebuilt. `status: disabled` stays.

It is a host process started on demand, so `kind: cli` — no container and no
systemd unit on purpose: a unit would let something start a 20 GB-VRAM engine
while the brain is still holding the card, and the two cannot share it.

## Interfaces

- `http://127.0.0.1:11437/v1/chat/completions` — OpenAI-compatible, plus
  `/v1/messages` (Anthropic), streaming, stop and `/metrics`. Any API key, any
  model name. Loopback only: it has no auth, so it is never bound to the LAN.
- Thinking is on by default; `reasoning_effort: "none"` or
  `chat_template_kwargs.enable_thinking: false` turns it off.
- Managed by `scripts/dsv41-planner` (`status`, `preflight`, `packinfo`,
  `start`, `stop`, `smoke`). Port 8080 is the dashboard's — never use it here.
- `packinfo` is the engine's own `strata-dsv41 --pack <pack> --pack-info`:
  host only, no device, no weights, so it runs with the brain resident. The
  raw binary needs `--pack`; bare `--pack-info` prints the usage line and
  exits 0, which looks like a pass and checks nothing.

## Configuration

- `Xolotl-data/packs/deepseek-v4.1-flash-ist-das-2.00bpw/` — the engine's pack
  (`ds4.txt`, `tensors.txt`, `tokenizer/`, `expert-profile.bin` from
  `data/dsv41/profile-2.00.bin`). A few MB; no weights are copied.
- `xolotl-src/strata-deepseek-v4.1-flash-ist-das-2.00bpw.json` — the server
  config setup.sh writes (exe, args, port, `engine_ready_s: 3600`).
- Context: 8192, the size the engine was checked at; `--context` raises it, and
  the pack's own `max_position_embeddings` is the limit. Every position costs
  KV in graphics memory, so fewer experts stay on the card.
- `--dspark auto` (never `off`: off still loads the drafter and its 7 GB of
  experts), `--dspark-conf 0.65` for the ISTA recipe.
- Env overrides for the script: `JARVIS_DSV41_SRC`, `JARVIS_DSV41_DATA`,
  `JARVIS_DSV41_PORT`, `JARVIS_DSV41_FORCE`, `JARVIS_DSV41_CARD_FREE_MIB`.

## Data

- Weights: `Xolotl-data/models/deepseek-v4.1-flash-IST-DAS-2.00bpw/` — the 4
  IQ2_XXS shards (138 GB), each with a `.done` marker setup writes after its
  SHA-256 check.
- Shared, in `Xolotl-data/models/deepseek-v4.1-flash-shared/` (downloaded once
  for every IST-DAS set): `DeepSeek-V4.1-Flash-Engram-IQ4_NL.gguf` (111 GB),
  `dspark-DeepSeek-V4.1-Flash-1017-Q8_0.gguf` (8 GB), `mmproj-BF16.gguf`
  (0.97 GB, the picture tower) and one 5.8 MB Unsloth metadata shard.
- Pack `Xolotl-data/packs/deepseek-v4.1-flash-ist-das-2.00bpw/`: `ds4.txt`,
  `tensors.txt` (48,786 tensors), `engram.bin`, `expert-profile.bin`
  (66 KB, from `data/dsv41/profile-2.00.bin`), `tokenizer/`. A few MB — no
  weights are copied, the engine reads the shards in place.
- Nothing else persistent; logs and the pid file go to
  `~/.local/share/jarvis/dsv41/`.

## Deploy

No container, no unit — a host process started by hand inside a swap window:

    scripts/dsv41-planner packinfo      # the pack, any round (no card needed)
    scripts/dsv41-planner preflight     # pack, config, port, card, RAM
    scripts/dsv41-planner start         # refuses while the brain is up
    scripts/dsv41-planner stop

The swap window around it is not this script's: the first launch is on the
**igpu** driver (the owner, 2026-12-21, q-23e6e554), and only an igpu round may
open and close the window by hand — a brain round never does. Procedure:
`docs/dsv41-planner.md`, "Serving it".

The install itself is `xolotl-src/setup.sh --family deepseek41 --model
IST-DAS-2.00bpw --yes --no-start --port 11437 --data-dir <Xolotl-data>` with
`HF_TOKEN` and **`STRATA_DSV41_NO_SMOKE=1`** (setup runs the GPU smoke test
even with `--no-start`; see Failure modes). It resumes and SHA-256-checks.

## Verify live

**Before anything else, check the install is still intact** — the pack is an
index into the shard GGUFs, so the weights can vanish while every pack file is
still there, and nothing else on this service notices:

    scripts/dsv41-planner preflight        # "[FAIL] pack cannot load" = the shards are gone
    du -sh /mnt/data2t/v41-xolotl          # ~257 GB installed, 113 GB = shards deleted

From the host, with the engine up (this is the check that turns `status`
active):

    scripts/dsv41-planner status                       # [ok] API healthy on 127.0.0.1:11437
    curl -s http://127.0.0.1:11437/v1/chat/completions -H 'Content-Type: application/json' \
      -d '{"model":"x","messages":[{"role":"user","content":"What is the capital of France?"}]}'

and the pack itself, which needs no card and so is checkable in any round:

    scripts/dsv41-planner packinfo         # exit 0 = every file present, every
                                           # tensor a device type

Last run 2026-12-21 with the brain resident: `no GPU kernel: none`,
`files: 7, all present and long enough`, 48,786 tensors + 7 `file` lines
(48,793 lines in `tensors.txt`), 132.1 GB of experts at 1.94 bpw over
40 layers × 384 experts with 6 picks a token.

With the card free and the server stopped, the pack test — the reply must
name Paris:

    scripts/dsv41-planner smoke

There is no `health:` probe in the front matter on purpose: the server binds
loopback and has no API key, so the dashboard container cannot reach it.

## Failure modes

- **The card is not free.** The brain holds ~23 GB of 24 GB; starting anyway
  leaves the engine unable to size its expert cache. `start` and `smoke`
  refuse while `:11434/health` answers. Never stop the brain by hand from a
  local round — the window controller does it (docs/brain-swap.md).
- **setup.py runs the smoke test even with `--no-start`** (it fails the install
  when the engine cannot allocate). Set `STRATA_DSV41_NO_SMOKE=1` for any run
  made while the brain is up, and run `scripts/dsv41-planner smoke` in the
  window instead.
- **The port is 8080 by default** — the dashboard's. Always pass `--port`.
- **A pack built with `--skip-tensors` or `--dense-override` loads and answers
  garbage.** The IST-DAS recipe is `pack_gguf.py --engram --engram-meta
  --dspark-gguf` and nothing else; `packinfo` plus the Paris test is the
  check.
- **Bare `strata-dsv41 --pack-info` (no `--pack`) prints the usage line and
  exits 0.** It reads as a pass and verifies nothing; the engine takes the pack
  path as an argument. `scripts/dsv41-planner packinfo` owns the invocation.
- **The shard GGUFs can be deleted and the pack still looks whole.** The pack
  is an index (`tensors.txt` names the source shards); its 8.6 MB of metadata
  survives, so a file-listing check passes on a pack that cannot load. This
  happened on 2026-12-22 (138 GB deleted). `preflight` and
  `status` now run `strata-dsv41 --pack-info` for this; do not add a check that
  only lists pack files.
- **Host RAM is the tighter budget, not VRAM.** The engine wants ~112 GB for the
  CPU side's experts on a 122.7 GiB machine; a swap window that only stops the
  brain leaves 55–67 GiB, and the rest is decoded off the NVMe. `preflight`
  warns below 112 GiB and fails below the 40 GiB floor.
- **Loading takes minutes** (`engine_ready_s: 3600`): the first experts are
  read from the SSD. A `start` that looks stuck is usually still loading.
- Reference speed on an RTX 4090 + 128 GB RAM (one user report, not measured
  here): 40.2 tok/s decode with `--dspark on --dspark-conf 0.65`, 16–22 tok/s
  with `--dspark auto`, 141 tok/s at a 1.2K prompt, 615 at 4.6K.