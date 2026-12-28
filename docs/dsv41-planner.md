# DeepSeek-V4.1-Flash as the local planner (Xolotl)

**Replaced** by docs/planning-window.md; the weights were deleted on 2026-12-22.

Runbook for the engine Nathan picked on 2026-12-21: **Xolotl** (the
Indras-Mirror Strata fork) serving **ISTA-DASLab
DeepSeek-V4.1-Flash-1017-GSQ-RCO IQ2_XXS / 2.00 bpw** — 257 GB — as the
local **planner**. Spec: `specs/engine-dsv41.md`. Decision record:
`docs/engine-choice.md`, "DeepSeek-V4.1-Flash as a local planner".

## Why this engine and not the brain's

The first answer to "does it fit here" was *no*, and it was wrong: it judged
the model against runtimes that keep experts resident (Strata, llama.cpp,
FreeToken pins them in host RAM). Xolotl is a DeepSeek-V4.1-specific engine
that spreads the routed experts three ways — ~2,338 of 15,360 (≈20 GB) on the
4090, the other 112 GB cached in host RAM, and the 111 GB Engram n-gram table
read a few rows per token straight off the NVMe drive. `setup.sh --check` on
this box: **it fits** (123 GB of RAM caches all of the CPU side's experts).

Reference point in the same doc: a user's RTX 4090 + 128 GB RAM ran the 2.00
set at 40.2 tok/s decode (141 tok/s at a 1.2K prompt, 615 at 4.6K) with
`--dspark on --dspark-conf 0.65`, and 16–22 tok/s with `--dspark auto`.

## What is on the box

| What | Where |
| --- | --- |
| Source + engine | `/mnt/data2t/v41-xolotl/xolotl-src` (engine `engine-dsv41/0.1.59-linux-x86_64-cuda-cuda13/strata-dsv41`) — present |
| Weights (the 4 IQ2_XXS shards) | `/mnt/data2t/v41-xolotl/Xolotl-data/models/deepseek-v4.1-flash-IST-DAS-2.00bpw/` — **gone, 2026-12-22** |
| Shared weights (Engram, drafter, vision tower) | `/mnt/data2t/v41-xolotl/Xolotl-data/models/deepseek-v4.1-flash-shared/` — present, 112 GB |
| Pack (8.6 MB index, cannot load without the shards) | `/mnt/data2t/v41-xolotl/Xolotl-data/packs/deepseek-v4.1-flash-ist-das-2.00bpw/` |
| Server config | `xolotl-src/strata-deepseek-v4.1-flash-ist-das-2.00bpw.json` — present |
| Logs / pid | `~/.local/share/jarvis/dsv41/` — **absent: the server has never started** |
| Control | `scripts/dsv41-planner` (`status`, `preflight`, `packinfo`, `start`, `stop`, `smoke`) |

Port **11437**, loopback only. Not 8080 (the dashboard); 11434/11435/11436 are
the brain, the iGPU helper and FreeToken. The engine has no API key, so it is
never bound to the LAN — there is no LAN URL for it.

## Install (2026-12-21, job `xolotl-dsv41-serve-1`)

    cd /mnt/data2t/v41-xolotl/xolotl-src
    HF_TOKEN=$(jarvis-secrets get hugging-face) STRATA_DSV41_NO_SMOKE=1 \
      setsid nohup ./setup.sh --family deepseek41 --model IST-DAS-2.00bpw \
        --yes --no-start --port 11437 --data-dir /mnt/data2t/v41-xolotl/Xolotl-data \
        >> /mnt/data2t/v41-xolotl/setup-iq2xxs-20261221b.log 2>&1 &

Two things that cost a round each:

1. **setup runs the GPU smoke test even with `--no-start`** (only
   `STRATA_DSV41_NO_SMOKE=1` skips it). Started without that flag while the
   brain held 23.1 of 24 GB, it would have failed the install on a CUDA
   allocation — the run was stopped (the download resumes from its chunk
   manifest) and restarted with the flag.
2. **The default port is 8080**, the dashboard's. Pass `--port 11437` so the
   config and the start script setup writes are right the first time.

The download is resumable and SHA-256 checked; setup then builds the pack
(`pack_gguf.py --engram --engram-meta --dspark-gguf`, no `--skip-tensors`, no
`--dense-override` — those pack without an error and give garbage), copies
`data/dsv41/profile-2.00.bin` in as `expert-profile.bin`, and runs
`strata-dsv41 --pack <pack> --pack-info` (the pack path is an argument — bare
`--pack-info` prints the usage line and exits 0, so it passes while checking
nothing; `scripts/dsv41-planner packinfo` is the same call, and it decides).

**It landed 2026-12-21 16:14** (log `setup-iq2xxs-20261221b.log`): 4 IQ2_XXS
shards (138 GB) + the Engram (111 GB) + the DSpark drafter (8 GB) + the vision
tower `mmproj-BF16.gguf` (0.97 GB), every file SHA-256 verified; the pack holds
48,786 tensors, Engram 2 layers × 24 hash columns, the drafter and the picture
tower, and `packinfo` reported every file present. The config setup wrote
has port **11437**, `--max-context 8192`, `--dspark auto --dspark-conf 0.65`,
`--vision on`, `engine_ready_s: 3600`. At that moment
`scripts/dsv41-planner preflight` passed everything except the two card checks —
the brain was up and held 23.6 GB of the 24 — which is exactly what the swap
window is for.

**The pack was re-verified 2026-12-21** with `scripts/dsv41-planner packinfo`,
which needs no card and so runs in any round, brain included:

    no GPU kernel: none (every tensor is a device type)
    files: 7, all present and long enough

plus 40 layers × 384 experts (6 picks a token), 132.1 GB of experts at 1.94
bpw, the 110.81 GB Engram and the 7.97 GB MTP head accounted for, and
`tensors.txt` holding 48,786 tensors over 7 `file` lines (48,793 lines). The
four IQ2_XXS shards each carry the `.done` marker setup writes after its
SHA-256 check. What is **not** verified is the part that needs the card: no
completion has ever been served by this engine on this box.

The 16-token Paris test was **skipped** (`STRATA_DSV41_NO_SMOKE=1`): it needs
the card, so it belongs to the window round, not to the install.

## Correction (2026-12-22): it is not installed, and it never ran

Everything above was true on 2026-12-21. It is not true now. Audited live:

| Claim above | Live box, 2026-12-22 |
| --- | --- |
| "4 IQ2_XXS shards (138 GB)" in `models/deepseek-v4.1-flash-IST-DAS-2.00bpw/` | **the directory is gone.** `models/` holds only `deepseek-v4.1-flash-shared/`; its mtime is 2026-12-22 00:21 |
| "`--pack-info` reported every file present" | **exit 2**: `7 of 7 files missing or short: this pack cannot load (build it again, or point model_dir at the weights)` |
| 257 GB on disk | **113 GB** under `/mnt/data2t/v41-xolotl` — the shared Engram (111 GB), drafter (8 GB) and vision tower, minus nothing |
| "preflight passes everything except the two card checks" | preflight passed — **and that was the bug** |
| the planner has run | it has not: `~/.local/share/jarvis/dsv41/` does not exist, so no server ever started |

Two things to carry forward.

**1. A pack is an index, not a copy of the weights.** `tensors.txt` names the
source GGUF shards and the engine reads the tensors from them at start-up; the
pack directory itself is 8.6 MB of metadata (`ds4.txt`, `tensors.txt`,
`expert-profile.bin`, `tokenizer/`). Deleting the shards leaves that metadata
intact, so *any* check that only lists pack files passes on a pack that cannot
load. The old preflight did exactly that, which is why a broken install looked
ready. `preflight` and `status` now ask the engine
(`strata-dsv41 --pack <pack> --pack-info`, ~0.1 s, metadata only, safe with the
brain resident) and report `[FAIL] pack cannot load` with its verdict.

Do not re-download them: this planner was replaced on 2026-12-22 by the one in
`docs/planning-window.md`.

**2. The RAM budget does not fit alongside the brain.** `setup.sh --check` sized
this box at "RAM: 123 GB … 123 GB of RAM keeps all 112 GB of the CPU's experts
cached" — i.e. the engine wants ~112 GB of host RAM for the CPU side's 13,022
routed experts, on a machine with 122.7 GiB total. With the brain resident the
box shows 55–67 GiB available, and 45 containers are up. So a swap window that
only stops the brain is **not** enough: the engine would decode the experts it
cannot hold off the NVMe, far below the 40 tok/s reference. The preflight RAM
gate now reports the design number (warn below 112 GiB, fail below a 40 GiB
floor) instead of passing at the old `RAM_FREE_GIB=20`.

## Serving it (needs the 4090, so a swap window)

The brain holds ~23.6 GB of the 24 GB card, so the engine only runs with it
down. **Never stop the brain from a local (brain) round.** The owner put this
one on the **igpu** driver (2026-12-21, answering q-23e6e554): the iGPU helper
runs on the Ryzen's integrated GPU and is untouched by the 4090, and an igpu
round is allowed to open and close the window by hand. The whole window:

    scripts/dsv41-planner packinfo         # before the window: the pack is good
    jarvis-swap handoff                    # "In flight" + "First thing on return"
    jarvis-swap out                        # the brain stops (~2 min bracket)
    scripts/dsv41-planner preflight        # pack, config, port 11437 free, card free, RAM free
    scripts/dsv41-planner start            # waits for /health; loading takes minutes
    scripts/dsv41-planner status
    # one real completion, and the tokens/s recorded from its usage block:
    curl -s http://127.0.0.1:11437/v1/chat/completions -H 'Content-Type: application/json' \
      -d '{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"Name the capital of France in one word."}]}'
    scripts/dsv41-planner stop             # the card goes back to the brain
    scripts/dsv41-planner smoke            # server stopped: the reply must name Paris
    jarvis-swap in                         # the brain comes back
    jarvis-swap status

Guard rails for that round:

- If the engine cannot size its expert cache, or anything else goes wrong:
  `scripts/dsv41-planner stop` and `jarvis-swap in` **before** anything else.
- The watchdog maintain window re-arms the brain at its deadline no matter what
  the round did — check `jarvis-swap status` before concluding the brain is
  down, and never start a second brain by hand.
- `--dspark auto` decides on its own; the 40.2 tok/s figure in the docs came
  from `--dspark on --dspark-conf 0.65` on an RTX 4090 48 GB, so record which
  one this box actually got before quoting a speed.

Register it only after that run — `config/models.yaml`, next to the other
planner candidates, `enabled: false` until the owner flips
`default_planner`:

```yaml
  - id: deepseek-v4.1-flash-xolotl
    display_name: DeepSeek V4.1 Flash (IST-DAS 2.00 bpw, Xolotl)
    location: local
    engine: openai-compatible
    endpoint: http://localhost:11437/v1
    roles: [planner]
    context_tokens: 8192          # raise only after a measured run at the new size
    vram_gb: <measured>
    ram_gb: <measured>
    cost_per_mtok: 0
    enabled: false
    home_location: gpu
    fallback_location: none       # the card is shared with the brain: no CPU fallback
    capabilities: [chat]
    arch: moe
    tool_protocol: openai
    start: "scripts/dsv41-planner start"
    stop: "scripts/dsv41-planner stop"
```

## What it is for once it serves

Six priority-5 **opus** plan jobs are the work to hand it: `dsh-plan-1`,
`plugin-arch-plan-1`, `rb-plan-1`, `dash-plan-1`, `m1-plan-1`, `oss-plan-1`.
As of 2026-12-21 all six are **`skipped`**, not ready — they were parked behind
the no-cloud flag — so handing them over means `jarvis-jobs requeue` on each
once the planner is proven, and that is the owner's call (it is the same call
as flipping `default_planner`), not the worker's.