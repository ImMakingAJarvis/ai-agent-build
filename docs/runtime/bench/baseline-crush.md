# Crush baseline (ELR-92, B2b)

Second baseline for the runtime benchmark: the S1 suite (six jobs, one
after another) driven by **Crush** against the local brain, next to the
**Claude Code** driver on the same brain.

`baseline-local.md` does not exist yet. The Claude Code numbers below come
from `results/local-S1-1.json` (one run, model file
`/opt/jarvis-engine/models/jarvis-brain.gguf`, taken before the Strata
cutover). One run gives no spread for Claude Code.

## Crush

- Version: **v1.0.0**, release `crush_1.0.0_Linux_x86_64.tar.gz`, installed for the
  agent user only at `~/.local/bin/crush`.
- sha256: `0f4b5c737e080a6d85dacc7b947523198732b543c89d98b686bf7a1d5dabb99e`
  (checked against the release `checksums.txt`).
- Config: `docs/runtime/bench/crush/crushrc` (provider `strata`, type
  `completions`, base URL `http://127.0.0.1:11434/v1`, model
  `qwen4-35b-a3b-ud-iq4_xs`, 131072 context, default mode yolo). The API key comes
  from `STRATA_API_KEY` in the environment, never from a file. The global
  Crush config is not touched: the driver sets `CRUSH_GLOBAL_CONFIG`,
  `CRUSH_GLOBAL_DATA` to bench-owned directories.
- One prompt without the TUI and without permission prompts:

      CRUSH_GLOBAL_CONFIG=docs/runtime/bench/crush STRATA_API_KEY=$(cat /var/lib/jarvis/engine/strata-api-key) \
        crush run -q -y -m strata/qwen4-35b-a3b-ud-iq4_xs "the prompt"

- Driver: `scripts/bench_runtime.sh crush S1 out.json`. Fresh temp workspace per
  job, 30 minute limit (`BENCH_CRUSH_TIMEOUT`), check after each job, no job
  queue. S3 is refused for Crush. Set `BENCH_KEEP=1` to keep the workspaces.
- Sampling: Crush v1.0.0 has no temperature or seed setting, so its defaults
  apply. The `sampling.temperature` and `sampling.seed` fields in the
  `crush-S1-*.json` files are the harness's requested values and were **not**
  applied to Crush; the file's `sampling.note` says so. Model file in the
  Crush runs: `/data/Strata-data/models/qwen4-35b-a3b/trunk40-UD-IQ4_XS.gguf`.
- Both runs: nothing else ran on the brain (`contaminated_by: []`, checked
  against the job list before and after).

## Results (S1)

| Job | Claude Code (local-S1-1) | Crush run 1 | Crush run 2 |
|---|---|---|---|
| edit-small | pass, 60.3 s | pass, 3.5 s | pass, 3.4 s |
| slow-test | pass, 126.5 s | pass, 63.9 s | pass, 64.1 s |
| slow-command | pass, 245.1 s | pass, 123.4 s | pass, 123.5 s |
| multi-file | pass, 86.4 s | **fail**, 3.4 s | **fail**, 5.3 s |
| big-log | pass, 78.4 s | pass, 5.1 s | pass, 4.9 s |
| docs | pass, 64.3 s | **fail**, 2.4 s | **fail**, 1.8 s |

| Totals | Claude Code | Crush run 1 | Crush run 2 |
|---|---|---|---|
| Jobs passed | 6 / 6 | 4 / 6 | 4 / 6 |
| Wall seconds | 661.0 | 202.2 | 203.6 |
| Prompt tokens (new, cache hits removed) | 123138 | 34612 | 34917 |
| Generated tokens | 15533 | 3809 | 4531 |

Prompt tokens for Crush are `prompt_tokens - reused` from the engine's
`/metrics`; the Claude Code figure is as recorded in its result file and may be
counted differently (taken before the cutover). Energy is GPU-only for Crush
(0.0024 and 0.0022 kWh, mean power x wall) against 0.0401 kWh for Claude Code, so
do not compare those two directly.

## First-request prompt size

- Crush: about **11.3k tokens** (smoke test against `/metrics`).
- Claude Code: **not measured cleanly.** A `say hi` run showed an ~11.4k request, but
  the brain was serving other rounds at the same time (the `/metrics` list holds only
  the last 12 requests and mixes in the other job's 12k-18k requests), so I cannot
  say which request was Claude Code's first. Treat the two as similar in size; this
  needs a quiet-brain repeat.

## Why the two failures

- **multi-file (both runs):** the edit was right (OldName renamed in all six
  files, `go build` passes) but the model ran `go build ./...`, which writes a
  `multifile` binary into the workspace. That binary contains the symbol name, so
  the check's `! grep -rn OldName .` matches it. The model ran a build it was not
  told to keep the output of: a wrong final state, partly a check artefact.
- **docs (both runs):** the model wrote its tool calls (`read` of `textkit.go` and
  `README.md`) as raw `<tool_call>` text instead of a real tool call, Crush did not
  run them, and the session ended without any edit: a bad tool call.

## Noise rule

A difference smaller than the spread between repeated runs counts as "no
change". Crush's two runs agree on pass/fail for every job (4/6 both) and wall
time differs by 1.4 s (0.7 %); that is the spread. The Claude Code vs Crush gap
(2 jobs, 458 s) is far larger than that, so it is a real difference. Claude Code
has one run, so its own spread is unknown.

## Decision

Crush is about 3x faster per suite but fails the two jobs that need a clean tool
call or a clean final state, and passing is the bar our own loop must match at
Gate B: Claude Code passes 6 of 6, Crush 4 of 6. The decision itself is Nathan's;
nothing in the running system was changed.

Fallback driver: claude-code
