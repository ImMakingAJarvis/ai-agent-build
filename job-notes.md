# job-notes: improve-bench-code-recipes-smoke

## Decisions
- The job's premise was off: `jarvis-benchrun recipes` lists only the four 4090
  recipes (cascade3, nano-compact, nano-ultra, qwen4), and scripts/jarvis-benchrun
  opens a swap window for EVERY queued run (session() has no windowless path).
  The CPU-placed code-run path is the `bench.run` capability (`--location cpu`,
  bench-worker container, never touches the 4090). Smoke-tested that instead.
- The smoke run exposed a real bug, fixed it (bounded UI/dashboard fix → apply
  per improve rules) rather than filing a proposal.

## Discoveries for future rounds
- bench-worker default OutDir is NESTED: `<artifacts>/cap-<capability>/<corr>/`
  (internal/capworker/capworker.go:580). The /benchmarks live section
  (internal/dashboard/benchruns.go loadBenchRuns) used to scan top-level dirs
  only, so default-OutDir results were invisible — only the explicit-out-dir
  `bench-gate-1794356619` row showed since 2026-11-11. PR #872 fixes the scan
  (top-level + one level inside cap-bench.run/).
- Nested results that will appear once #872 deploys: smoke1 (cpu, 2026-12-22),
  brsmoke1 (igpu, 2026-12-21), cas1 (igpu, 2026-12-21) — earlier smoke attempts
  that "disappeared" for this same reason.
- Smoke evidence: bench.run cpu, llama3.2:1b, p512/n512 r2 → 1m10s, pp512
  296.6 tok/s, tg512 16.3 tok/s; Result status=ok on flow queue; swap window
  stayed `none`, engine StartedAt unchanged (brain untouched).

## Gotchas
- `jarvis-mq listen <queue>` needs exactly one of --wake/--forward/--notify;
  bare listen exits immediately with a usage error (the docs' 4-command pattern
  assumes --wake $JARVIS_JOB_ID).
- `jarvis-discord notify --item none` fails ("none" is not a valid item) —
  omit --item when there is no board item.
- `jarvis-mq results <queue>` 404s while nothing has been published to it yet.
- Verification recipe used: build the branch's cmd/dashboard, run with
  DASHBOARD_ADDR=:8097 BENCH_ARTIFACTS_DIR=<real tree>, curl /benchmarks —
  live-equivalent check without touching the compose container.

## What is left
- After merge: `docker compose build dashboard && docker compose up -d
  dashboard`, then confirm http://111.1.2.27:8080/benchmarks lists smoke1
  (live container runs the old image until rebuilt).
- Nothing else; PR #872 open, MERGEABLE (gh-pr-wait 0), Discord notified.