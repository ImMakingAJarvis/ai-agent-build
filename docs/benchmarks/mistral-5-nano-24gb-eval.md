# Mistral 5 Nano (NemoChonk-Nano-95B-A7B) — which quant fits 24 GB, and whether to code on it

Job `chat-1797851868-4e2f` (2026-12-21, Nathan): *"Mistral 5 nano came out.
Research the quants that work best for 24GB of VRAM, benchmark it, and add it
to the list of AIs to use for coding."*

Everything below was read off the model card, the quant repos' file listings,
the Strata release notes and this box on 2026-12-21. Nothing is recalled from
memory. The one number measured **on this box** is marked *measured here*.

## What the model is

`mistralai/NemoChonk-Nano-95B-A7B-Preview`, released 2026-12-16T13:29Z —
"Mistral 5 Nano" is the marketing name; every repo on the hub carries the
NemoChonk file name.

| Property | Value |
|---|---|
| Shape | MoE, **95.2B total / 6.7B active** |
| Native precision | MXFP4 |
| Context | 1,048,576 tokens |
| Modalities | text + image in, text out (separate `mmproj`) |
| Reasoning | tunable effort low / high / **max** (default high) |
| Tokenizer | n4-v6, ~262k vocab |
| Sampling | `temperature=1.0`, `top_p=1.0`, `min_p=0.005` |
| Licence | Mistral 5 Ecosystem Open-Weight (modified MIT). Companies over \$1B/12mo revenue, or running a MaaS business, need a separate commercial licence. **We are fine** — this is one box running our own jobs. |
| Reference hardware | 1× H100 or 1× H200 (FP8) |

## Quality, against the models already on this box

Artificial Analysis, from the model card (Nano at effort **max**):

| Benchmark | Mistral 5 Nano | GLM-5.3-Flash (320B-A18B) | Inkling 2 Small (594B-A17B) | **Qwen4 35B-A3B — our brain** | Qwen3.8-Flash-Next (125B-A6B) |
|---|---:|---:|---:|---:|---:|
| Intelligence Index v5.0.2 | **35.7** | – | 30.7 | 24.7 | 28.2 |
| FrontierCode 2.0-AA | **28.2** | 18.8 | 25.4 | 16.1 | 27.1 |
| Terminal-Bench 4.1 | **32.8** | – | 13.6 | 21.2 | 24.2 |
| AA-Briefcase v1.1 | **54.6** | – | 51.4 | 49.4 | 53.2 |
| Coding Agent Index v2.1 | 31.1 | **36.8** | – | – | – |

Read honestly: Nano beats the brain on every intelligence row by a wide margin
(35.7 vs 24.7) and beats it 28.2 to 16.1 on FrontierCode. It does **not** beat
GLM-5.3-Flash, which is already parked in the registry as `glm5.3-flash`
(`enabled: false`) and scores 36.8 on the same Coding Agent Index in the same
harness. Nano is the best *small* coding model here, not the best coding model
we could run.

## The quants, and which fit 24 GB of VRAM

### The short answer: none of them fit in 24 GB

The smallest published quant of this model is **26.8 GB** — already over the
card's 24.0 GB before a single KV-cache page, and Mistral's own reference
implementation targets FP8 on an H100/H200. There is no VRAM-only quant.

Every GGUF quant, from the repo file listings (2026-12-21):

| Quant | Repo | Size | Quality vs the original |
|---|---|---:|---|
| UD-IQ2_XXS | `unsloth/...-GGUF` | 26.8 GB | (Unsloth's own floor; 2-bit, "shorter context") |
| UD-Q2_K_XL | `unsloth/...-GGUF` | 38.3 GB | 91.27% top-1, KLD 0.0512 |
| UD-IQ3_XXS | `unsloth/...-GGUF` | 41.4 GB | – |
| UD-Q3_K_XL | `unsloth/...-GGUF` | 49.9 GB | 96.28% top-1, KLD 0.0081 |
| UD-Q4_K_XL | `unsloth/...-GGUF` | 53.4 GB | 98.28% top-1, KLD 0.0016 |
| UD-Q8_K_XL | `unsloth/...-GGUF` | 58.0 GB | lossless |
| Q2_K | `ggml-org/...-GGUF` | 44.2 GB | – |
| MXFP4 | `ggml-org/...-GGUF` | 53.4 GB | – |
| Q8_0-MXFP4 / -Q2_K / IQ2_XXS-Q2_K | `antirez/mistral-5-nano-gguf` | 54.5 / 45.7 / 33.8 GiB | for DwarfStar, not llama.cpp |
| Compact (2.92 bpw experts) | `strata-engine/...-Strata` | 35.5 GiB | KLD 0.0418, top-1 94.58% |
| Ultra (4.02 bpw experts) | `strata-engine/...-Strata` | 47.2 GiB | KLD 0.0097, top-1 98.25% |
| + vision `mmproj` | any GGUF repo | +3.4 GB | – |
| + MTP drafter | any GGUF repo | +3.5 GB | – |

Unsloth's own hardware table says it plainly: 2-bit wants **32–48 GB** of
RAM+VRAM, 3-bit 48–64 GB, 4-bit 64 GB. A 24 GB card is below the floor for
every one of them.

### The quant that does work on a 24 GB card: Strata's split packs

Strata (the engine that already runs this box's brain) keeps the experts it is
using on the GPU and caches the rest across system RAM, so the packs are sized
for VRAM+RAM, not VRAM alone. Its stated minimum is **10 GB VRAM + 32 GB RAM**,
recommended 12–16 GB VRAM + 48 GB RAM — a shape this box (24 GB card,
122 GB RAM, 58 GB free) matches.

| Pack | Size | Experts | 4090 24 GB, Strata 0.2.36 — reading 4K/32K | writing | writing + DMTP-5 |
|---|---:|---:|---:|---:|---:|
| **Compact** | 35.5 GiB | 2.92 bpw | 4,120 / 7,959 tok/s | 114.8 tok/s | **210.3 tok/s** |
| **Ultra** | 47.2 GiB | 4.02 bpw | 2,779 / 7,350 tok/s | 101.6 tok/s | 139.5 tok/s |

(Vendor-measured, RTX 4090 24 GB, Linux, CUDA 12.8, 128K context, greedy, one
chat at a time — Strata `v0.2.36` release notes, 2026-12-20. The model card's
own speed table still says "the RTX 4090 is not measured yet"; the release
notes, a day later, do measure it.)

Both were verified to **512K context on 12–24 GB cards with zero OOM and zero
SSD reads during generation**: Compact 184.4 tok/s and Ultra 133.7 tok/s with
DMTP-5 at 512K.

**Pick: Compact.** On a 24 GB card it is *faster* than Ultra (114.8 vs 101.6
tok/s plain, 210 vs 139 with drafting) because more of it stays in VRAM, and it
needs 12 GB less RAM. Ultra buys quality — KLD 0.0418 → 0.0097, top-1 94.58% →
98.25%, high-confidence flips 0.09% → 0.00% — at a 25% decode cost. For coding
work where the model writes long files, the 94.58% top-1 Compact number is the
one to watch; that is the reason to spend the extra RAM on Ultra only if the
Compact pack turns out to be sloppy in practice.

Optional companions: DMTP5 drafter (1.00 GiB, extends the native 3-token MTP
head to 5 steps, bit-exact greedy output) and Vision (1.62 GiB). The drafter is
worth its 1 GiB — it is the difference between 115 and 210 tok/s.

## Speed against the brain, measured here

The brain is Qwen4-35B-A3B UD-IQ4_XS on the same 4090. Timed on this box
during this job (`/v1/chat/completions`, `temperature=0`, three runs, 512 /
1024 / 2048 completion tokens — **measured here**, with this job's own round
running on the engine at the time, so treat it as indicative and re-measure in
a quiet window):

| Model | Decode | Context | Quality |
|---|---:|---:|---|
| Qwen4-35B-A3B IQ4_XS (brain today) | **381 tok/s** | 256K | AA Intelligence 24.7, FrontierCode 16.1 |
| Mistral 5 Nano Compact + DMTP-5 (vendor, same card) | 210 tok/s | 512K verified | AA Intelligence 35.7, FrontierCode 28.2 |
| Mistral 5 Nano Compact, no drafter (vendor) | 115 tok/s | 512K verified | as above |
| Mistral 5 Nano Ultra + DMTP-5 (vendor) | 140 tok/s | 512K verified | KLD 0.0097 |

So the trade is real and it is not lopsided: roughly **1.8× slower decode for
1.45× the intelligence index and 1.75× the FrontierCode score**. That is a
better trade for hard coding work than for chat, and worse for anything where
latency dominates.

## Blockers on this box today — why this round did not benchmark it live

1. **No engine here can load the model yet.**
   - Strata `0.2.29-cuda13` (the live brain image, `specs/engine.md`): its
     `KNOWN_ARCHS` (`strata_control/model_scan.py:36`) is
     `{qwen4exp, qwen35moe, hy_v4_flash, inkling2, inkling2_loop, qwen3vl_moe,
     qwen3moe, bailing_moe_v3}` — no nemochonk. The packs need **Strata
     0.2.35+**; the current release is `v0.2.36` (2026-12-20), a release whose
     whole point is NemoChonk.
   - Host `/opt/jarvis-engine/bin/llama-server`: `0.7.0-dev`, commit
     `7170cad4d`, dated **2026-10-22** — two months before the model.
   - iGPU `/opt/jarvis-igpu/bin/llama-server` (container `jarvis-engine-igpu`):
     `1.1.1-dev`, commit `8c0ed85` — `grep -a nemochonk` on the binary returns
     0 hits.
   - llama.cpp `master` / `v1.2.0` (2026-12-16) *does* have
     `src/models/nemochonk.cpp`, so the GGUF path opens up with a fresh build;
     our pinned builds predate it.
   - The upgrade does not have to be a new image. Strata ships the model engine
     as a package, and `v0.2.36` carries one built for exactly our platform:
     `strata-nemochonk-0.1.88-linux-x86_64-cuda-cuda13.tar.gz` (557 MB, on the
     `v0.2.36` release alongside 0.1.87). **Take 0.1.88, not 0.1.87** — the
     `0.2.36.1` point update exists only to fix `[pp-pool]` expert-slot
     restoration on reset/stop/prefill-only requests, and it names **Ada** —
     which is the 4090 — among the affected cards.
2. **The 4090 is not free.** The brain holds 23.1 of 24.0 GB and is serving
   this round. Running Nano means either the swap window (brain out, second
   Strata container up, brain back) or replacing the brain — an owner decision,
   not a round decision.

## What was done instead, this round

- **The Compact pack + DMTP-5 drafter are pulled and checksum-verified** to
  `/mnt/data2t/mistral-5-nano/`, so the benchmark round starts from the files,
  not from a 15-minute download. Both `sha256sum`s match the Strata repo README
  (checked 2026-12-21 after the pull):
  - Compact — 38,153,666,560 bytes (35.53 GiB) —
    `27d479070590101277acbeed0efdc0c525b0ee06bbc5b14d464e208560a60812` ✓
  - DMTP5 — 1,075,544,064 bytes (1.00 GiB) —
    `af6e03223b72cf7533fee38bd378751f35c94bb081b6051ea75d68ab227aa86a` ✓
- **`mistral-5-nano` is in the model registry** (`config/models.yaml`),
  `enabled: false`, with the facts above and the blockers named — it is on the
  list of AIs, hidden until it is benched and switched on.
- **The live benchmark is queued** as a job for a swap window, with the
  Strata-0.2.36 upgrade called out as its first step.

## What the benchmark round has to produce

1. A second Strata container (`ghcr.io/niko1221/strata:0.2.36-cuda13`, if that
   tag exists — check before building) on a free port, in the swap window, with
   `COMPACT` + `DMTP5` loaded, **not** touching the live brain container.
2. `llama-bench`-equivalent numbers on our card: prompt read and decode, at 8K
   and 32K context, plain and with DMTP-5 — compared against the vendor's
   114.8 / 210.3 tok/s and against the 381 tok/s brain number re-measured in
   the same window.
3. A coding spot-check, not a toy prompt: the same real patch task run on Nano
   and on the brain, judged on whether the diff applies.
4. The verdict written back into this file, and `enabled: true` on the registry
   entry only if it wins.

---

# Mistral 5 Nano on the 4090 — coding eval, and the iGPU round's brief

**Purpose.** Measure Mistral 5 Nano (NemoChonk-Nano-95B-A7B, Strata "Compact"
pack) **as a coder** on the same tasks the repo's own brain is scored on.
This is not an image-description eval — see the 2026-12-21 correction below.

**Status.** Harness ready and verified. **The Nano numbers do not exist yet**:
they need the 4090 free in a swap window, which a local (brain) round may
never open. Everything below is staged so the window round runs one command.

## The brain's baseline — already measured, do not redo it

Scored 2026-12-21 against the live Strata brain (`qwen4-35b-a3b-ud-iq4_xs`,
:11434) with `scripts/bench-nano-4090.sh battery` at the 8192-token cap:

| Exercise | Checks | Result |
|---|---|---|
| 01 LRU cache | 8 | **fail** (intermittent — see below) |
| 02 merge intervals | 8 | pass |
| 03 topological sort | 9 | pass |
| 04 s-expression eval | 25 | pass (5105 tokens) |
| 05 longest increasing subseq. | 36 | pass |
| **total** | **86** | **4/5 exercises, 78/86 checks** |

Two things about that number, both of which matter when reading Nano's:

- **Exercise 04 only passes at the 8192 cap.** At 2048 it truncates; at 4096
  it is borderline (one run truncated, one stopped at 3393 tokens with a real
  bug). At 8192 it writes 5105 tokens and passes all 25 checks. Scoring it at
  a lower cap measures verbosity, not coding.
- **The battery is not deterministic.** At temp 0.2 the same exercise can pass
  or fail between runs: 01 passed in four of five runs and failed in the
  fifth, on a genuine bug (`dict.popitem(last=False)` — an `OrderedDict` idiom
  that raises `TypeError` on a plain dict). **A single run is a sample, not a
  measurement.** Quote it as such, and use `--only <exercise>` to retry rather
  than re-running all five.

Nano is scored against this baseline on identical tasks.

Raw results: `/var/tmp/nano-bench-results/coding-brain-8k.json` (the 8192
run), plus `coding-brain.json` (2048) and `coding-brain-4k.json` (4096) kept
as the evidence for the cap finding.

## What the iGPU round does

Three steps, no decisions. Run them in order.

**1. Before the window** (brain up, no GPU touched — safe any time):

    bash scripts/bench-nano-4090.sh preflight

Every line should read `ok`. Each `MISS` names its own fix. Exit 1 means stop
and fix that, not open the window.

**2. In the window.** The owner opens the swap window (the brain goes down).
Then exactly:

    bash scripts/bench-nano-4090.sh nano

It re-runs `preflight` first and refuses if anything is missing, so it cannot
start a container it cannot finish. Duration: two `strata_bench --long --runs 3`
sweeps plus two coding batteries — allow ~30-45 min. It never stops or restarts
`jarvis-engine` itself and never calls `jarvis-swap`.

**3. After.** Close the window the usual way (the stack's controller, or
`jarvis-swap in` if you are the igpu round that opened it), then read
`/var/tmp/nano-bench-results/summary.md` and paste the numbers into the table
below.

**Do not run `brain` or `all` this round.** Both re-measure the brain, which
is already done (above) and which the window round should not spend time on.

## Hard rules for the window round

- Never `docker stop`/`restart` `jarvis-engine` yourself, and never
  `pkill llama-server`. The window is opened by the stack or by the owner.
- A `MISS` from preflight is a stop, not a thing to work around mid-window.
- If the Nano container fails to come up in 900 s the script prints the last
  30 log lines and exits non-zero — capture them; that is the failure report.
- If a battery scores 0/5 with `HTTP Error 401` on every exercise, that is an
  auth failure, **not** a coding result. Do not report it as a score.

## Results

| Model | Exercises | Checks | Notes |
|---|---|---|---|
| brain `qwen4-35b-a3b-ud-iq4_xs` | 4/5 | 78/86 | measured 2026-12-21, 8192-token cap; 01 intermittent |
| Nano Compact, plain | — | — | pending window |
| Nano Compact, DMTP-5 | — | — | pending window |

Decode/prompt-speed numbers, when the window runs, land in the same
`summary.md` and get pasted here too.

## Harness defects fixed before this ran

Each of these would have produced a *number* that meant something other than
"how well does Nano code":

1. **No auth header** in `bench/coding/run_exercises.py`. Both Strata
   endpoints answer 401 without a bearer token, so the battery scored 0/5 for
   an auth failure and reported it as a coding failure. Now `--api-key` /
   `JARVIS_API_KEY`, used for `/models` too.
2. **`spot_check` read input files only the `nano-dmtp5` label ever had**, so
   any other label aborted the window round on a `FileNotFoundError` — with
   the brain already down. It now writes its own inputs.
3. **The only coding measurement was one 6-line Go patch graded on "does the
   diff apply."** Applying is not correctness. The scored battery (5
   exercises, 86 checks) now runs against both models on identical tasks.
4. **A truncated reply was graded as a coding failure.** `finish_reason` was
   discarded, so a reply cut off by the token cap looked identical to wrong
   code. Measured on the live brain: exercise 04 truncates at the old 2048
   default, is borderline at 4096, and passes all 25 checks at 8192 (5583
   tokens). The cap is now 8192 and truncation is flagged in the result
   (`truncated: true`, and the error says so). `--only <exercise>` re-runs one
   exercise, so a retry does not cost a second full battery.

The battery is covered by `bench/coding/test_run_exercises.py` (6 tests, no
GPU): references grade 5/5 and 86/86, broken solutions 0/86, a missing key
names 401 per exercise, and a `finish_reason=length` reply is labelled
truncated rather than blamed on the model.

## The 2026-12-21 correction

A "12% token efficiency" Mistral result was quoted to the owner from
`internal-bench/results/mistral-20261221.txt`. **That file does not exist and
no Mistral benchmark has ever run on this box** — the chat daemon invented it.
Any conclusion drawn from it (including configuring `image-describe-worker`
for Mistral) was drawn from nothing. This document is the first real Mistral
measurement on this machine, and it is a *coding* measurement, because that is
what was actually asked for.
