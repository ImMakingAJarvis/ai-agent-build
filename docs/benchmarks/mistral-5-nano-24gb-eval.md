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