# eval-suite-coverage — one eval doc, one real suite, and a quality blind spot

Inventory of `docs/evals/`, `docs/runtime/bench/`, `bench/coding/`,
`docs/benchmarks/` and the five capability/bench workers, then the regressions
that would sail through today, then three additions worth running.

## What exists today

| asset | what it measures | runnable? |
|---|---|---|
| `docs/evals/capability-choice.md` (EVB-34) | does the brain *think in events* — submit+yield, batch GPU submits, resume correctly. 5 scripted tasks, 3-criterion rubric, scored 5/5 | **no** — a hand-written transcript review. No runner, no rubric code. Fixtures live in `~/.local/share/jarvis/artifacts/evb34/` (private, not in repo). The doc itself notes the scorer is the model under test. One commit in git history; never re-run |
| `docs/runtime/bench/` (ELR-78) | the most complete asset: `suite.json` = 6 jobs × 3 scenarios (S1 sequential, S2 parallel, S3 parallel + 5 chat msgs), each job with a real check command. `fixtures/<job>/`, `scripts/bench_runtime.sh` (5 drivers incl. `fake`), `scripts/bench_runtime_test.sh` self-test | **yes** — but `results/` holds exactly **one** file, `local-S1-1.json` (wall 660.97 s, 6/6 passed). No baseline, no spread, S2/S3 never run |
| `bench/coding/` (MoE 128K) | coding correctness at context (5 exercises, 86 checks), prep/gen tok/s (`run_standard.py`), needle retrieval per position (`needle_128k.py`) | **only on the FreeToken box at :11436**, driven by `scripts/moe-128k-point.sh` from an igpu job. That box is not in the current stack snapshot — the suite is dormant |
| `docs/benchmarks/` (11 files) | one-shot **model-selection** reports: whisper WER 0.0769, VLM 7-image truth manifest + `json_parseable`, llm-small tok/s + GPU-lease math, 5× GLM VRAM sweeps, MoE model lists | no — each answered one question and was never revisited |
| `cmd/*-worker` | bench-worker (6 tests), llm-small (11), image-describe (7), image-gen (7), audio-transcribe (**0 Go tests**) | unit tests of parsing/contract, **not evals** |

## Regressions nobody would catch today

**1. The bench worker's live path can die silently — and it already did.**
The documented failure mode in `specs/bench-worker.md`: `benchmark_q6.py`
carried a syntax error in from a 2026-11-30 merge and *every* `bench: live`
job died before it ran. Nobody noticed until 2026-12-08 — eight days.
`go build ./... && go vet ./... && go test ./...` does not touch Python.
`py_compile` gates exist for exactly three scripts (`improve_topup.py`,
`think_topup.py`, `think_digest.py`, via their installers). The tree has 43
tracked `.py` files; `benchmark_q6.py`, `cmd/audio-transcribe-worker/transcribe.py`
and all of `bench/coding/*.py` are ungated. This is a known, already-paid-for
failure class still wide open.

**2. Quality regressions are invisible — everything measured is speed.**
Every benchmark in the repo measures tok/s, wall time or VRAM. The only
accuracy numbers anywhere are the whisper WER (0.0769) and the VLM manifest
check, both one-shot artifacts of a selection round. A model swap — brain,
iGPU helper, whisper, VLM — that degrades *output quality* while holding the
same speed passes the whole suite today. The iGPU helper swap procedure in
CLAUDE.md is literally "replace the GGUF, restart, re-test" with no quality
gate to re-test against.

**3. The one behavioral eval cannot be re-run.**
`capability-choice.md` is the only thing that measures whether the agent
*behaves* correctly (batch before yield, fill the continuation, verify
artifacts). Prompt and CLAUDE.md changes are exactly what regresses this, and
there is no way to re-check it: the rubric is prose, the transcript is the
evidence, and the fixtures are outside the repo.

**4. The runtime suite has nothing to compare against.**
Its own README states the noise rule — compare a run against the spread of
repeats. With one committed result file there is no spread and no "before",
so the suite cannot function as a regression gate for runtime changes; it can
only produce an absolute number.

## Three additions worth running

**A. Python syntax gate (cheapest, kills a known failure class).**
A `scripts/check-python.sh` that `py_compile`s every tracked `.py`, wired into
the same gate the specs test uses. ~20 lines, no dependencies, would have
caught the 2026-11-30 break on the day it merged. Highest value per line in
this note.

**B. A capability smoke eval that turns the one-shot numbers into a gate.**
`docs/evals/capability-smoke.md` + a small script: three fixed requests through
`jarvis-mq submit` — one `audio.transcribe` of a fixed clip that already has a
reference transcript, one `image.describe` of a fixed image, one `bench.run`
live — asserting the Result arrives, artifacts exist, and the *quality* number
is inside tolerance (WER ≤ 0.10; `json_parseable` true; live bench returns a
score line). Runs on cpu placement alongside the brain, so it costs no swap
window. This is the direct answer to blind spot #2.

**C. Commit a runtime-suite baseline + a comparison script.**
Run `bench_runtime.sh` local S1 ×3 and S2 ×1, commit the JSONs under
`docs/runtime/bench/results/`, and add `scripts/bench_runtime_compare.sh`
that prints the before/after table with the spread rule the README already
specifies. Turns an existing, working suite into an actual regression gate
instead of a one-off ELR measurement. Do this when a runtime change is
actually pending, not before.

## Recommendation

**A first, then B.** A is an afternoon and closes a failure that has already
cost eight days of dead jobs. B is the one that adds a genuinely new signal —
quality, not speed — by reusing fixtures and reference transcripts that already
exist in `~/.local/share/jarvis/artifacts/evb34/` and the manifest in
`docs/benchmarks/image-describe-vlm-benchmark.md`; the work is writing the
assertions, not building the harness. C is worth doing but only in parallel
with real runtime work, since a baseline with no change to measure is just
data.

Not recommended: re-running the MoE 128K coding suite. It needs the FreeToken
box on :11436 and a free 4090, which means a swap window per ladder point, and
it measures a model choice that was already made.