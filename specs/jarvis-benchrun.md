---
id: jarvis-benchrun
name: Benchmark runner (jarvis-benchrun)
summary: Takes the brain off the 4090, runs queued benchmarks as code, stores the numbers, brings the brain back.
group: resources
kind: host-service
status: active
units: [jarvis-benchrun.service]
binaries: [scripts/jarvis-benchrun, scripts/install_benchrun.sh]
ports: ["— (no listener)"]
docs: [docs/benchmark-runner.md, docs/brain-swap.md]
depends_on:
  - to: engine
    why: "stops and restarts the brain through jarvis-swap"
  - to: resourced
    why: "the window controller holds the gpu-bench window while the runner is alive"
  - to: jarvis-jobs
    why: "jarvis-jobs next holds brain rounds while a benchmark wants the 4090"
  - to: jarvis-watchdog
    why: "the maintenance deadline brings the brain back if the runner dies"
---

## Purpose

4090 benchmarks with no model orchestrating them. A run is a row in a
database; the service does the rest. See docs/benchmark-runner.md.

## Interfaces

- `jarvis-benchrun submit <recipe>... [--priority N]`, `list`, `show <id>`,
  `cancel <id>`, `recipes`, `serve [--once]`.
- Recipes: `bench/recipes/<name>.json` — `cmd`, optional `preflight`
  (brain still up, must not touch the GPU), `cleanup`, `env`,
  `timeout_minutes`. The command writes `$RUN_DIR/metrics.jsonl` lines
  `{"name","value","unit"}`.
- The command gets `CONTEXTS="131072 262144"` and must run every one; a
  recipe cannot override it.
- Marker `~/.local/state/jarvis/bench-hold`, refreshed every 20 s; readers
  treat it as dead after 2 min.
- Window: `jarvis-swap out --wait --bare --for gpu-bench`.

## Configuration

- `BENCHRUN_REPO` — the checkout the recipes are read from; defaults to
  `/home/agent/deploy/ai-agent-build`, the detached origin/main checkout
  `jarvis-repo-refresh` keeps current. It is **not** the working checkout
  `/home/agent/ai-agent-build`: that one sits on whatever feature branch a
  job left it on and has no `bench/recipes` at all, so pointing the runner
  there makes every submit fail and `recipes` list nothing.
- `BENCHRUN_DATA`,
  `BENCHRUN_HOLD_FILE`, `BENCHRUN_POLL_S`, `SWAP_WINDOW_STATE`.
- Kill switch: `/var/lib/jarvis/benchrun.disabled`.

## Data

- `~/.local/share/jarvis/benchmarks/bench.db` (SQLite: `runs`, `metrics`),
  `runs/<id>-<recipe>/` (logs, raw results).

## Deploy

    scripts/install_benchrun.sh

Run it from a checkout that is at or ahead of `origin/main` — the deploy
tree or a rebased feature branch. The script installs the unit as written
in the repo, so a stale checkout reinstalls a stale unit.

## Verify live

    jarvis-benchrun recipes && systemctl is-active jarvis-benchrun

`recipes` exits non-zero and says which directory it searched when it
finds nothing, so an empty listing is not a silent pass.

## Failure modes

- Preflight fails: the run fails, the brain is never stopped.
- The window will not open (a round stayed in flight 4 h): runs stay
  queued, retried after 10 min.
- A game or voice call takes the card: the run is killed and requeued; the
  new owner's window is left open.
- The service dies mid-run: on restart it fails that run and runs
  `jarvis-swap in`; if it stays dead, the marker goes stale (resourced
  closes the window) and the watchdog deadline is the last resort.
