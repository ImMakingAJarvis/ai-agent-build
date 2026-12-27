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
- **Spool directory**: `DATA/requests/` — the dashboard writes JSON request
  files here. Submit: `{"action":"submit","recipes":["name1","name2"],"priority":0}`.
  Cancel: `{"action":"cancel","id":12}`. Files are ingested on each poll tick;
  while a window is open only cancels are (submits wait for it to close and
  get a window of their own, so every run passes preflight and fits the
  watchdog deadline); valid requests are deleted, invalid ones moved to `requests/rejected/` with a
  `.reason` file next to them.
- **Snapshots**: `DATA/recipes.json` (array of `{name,description,timeout_minutes}`)
  and `DATA/queue.json` (`{updated,service,runs:[{id,recipe,status,...}]}`) are
  written atomically for the dashboard to read without touching SQLite. A
  second thread (`Publisher`) rewrites `queue.json` at least every 15 s, also
  while a run is in flight, so its age says whether the service is alive.
- `jarvis-benchrun compare [recipe...]` — the newest `done` run of each
  recipe (all of them with no arguments), one table: metric names as rows,
  recipes as columns, `-` where missing. Only the headline metrics:
  `coding.checks_passed` (label-prefixed counts too) and names ending in
  `.read` / `.write`. A run that ends `done` sends the same values in its
  Discord line.
- Recipes: `bench/recipes/<name>.json` — `cmd`, optional `preflight`
  (brain still up, must not touch the GPU), `cleanup`, `env`,
  `timeout_minutes`. The command writes `$RUN_DIR/metrics.jsonl` lines
  `{"name","value","unit"}`.
- The command gets `CONTEXTS="131072 262144"` and must run every one; a
  recipe cannot override it.
- **Live view**: the bench clients write `$RUN_DIR/live.json`
  (bench/coding/livefeed.py: `{label,state,prompt,thinking,reply,...}`) and
  `/benchmarks` shows it. The speed probe hands text over after taking its
  timestamp and a side thread writes the file at most every 0.4 s, so it stays
  out of the numbers. `BENCH_LIVE=0` turns it off. `strata_bench` does not
  expose its text, so that step shows a name only.
- Marker `~/.local/state/jarvis/bench-hold`, refreshed every 20 s; readers
  treat it as dead after 2 min.
- Window: `jarvis-swap out --wait --bare --for gpu-bench`.
- **A second request source: the dashboard.** `/benchmarks` (internal/
  dashboard/benchrunsubmit.go, specs/dashboard.md) writes
  `$DATA/requests/<unixnano>-<submit|cancel>.json` — `{"action":"submit",
  "recipes":[...],"priority":0}` or `{"action":"cancel","id":N}` — and the
  service ingests them on its poll tick alongside CLI submits. It reads
  `$DATA/recipes.json` for what it may offer and `$DATA/queue.json` for the
  table, and treats a `queue.json` older than 90 s as the service being
  down (submit then answers 409). The dashboard writes the files; only this
  service opens `bench.db`.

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
- `requests/` — spool directory; dashboard writes JSON requests here.
  `rejected/` — invalid requests moved here with `.reason` files.
- `recipes.json` — atomic snapshot of available recipes for the dashboard.
- `queue.json` — atomic snapshot of the 30 newest runs plus all queued/running
  rows for the dashboard.
- On finish — done or failed, including an interrupted run closed by
  `recover` — `runs/<id>-<recipe>/result.json`:
  `{"id","recipe","status","finished_at" (RFC3339),"error",
  "metrics":[{"name","value","unit"}]}`, written atomically (temp +
  rename). The dashboard's `/benchmarks` page lists the newest 20 from
  it (internal/dashboard/benchrunresults.go); a failed write is logged
  and never fails the run. Cancelled runs get no result.json.

## Deploy

    scripts/install_benchrun.sh     # binary + unit, daemon-reload, enable, start

The **first** install is by hand, and only by hand: the unit is not on the host
yet and its `ExecStart` binary comes with this script, so `jarvis-deploy-apply`
plans an unknown unit as a MANUAL step naming it (specs/jarvis-deploy-apply.md)
rather than restarting a unit that does not exist. Later merges that touch
`systemd/jarvis-benchrun.service` or `scripts/jarvis-benchrun` deploy as usual.

The repo's unit file names the deploy tree itself, so a hand install and
deploy-apply put the same unit on the host. The service reads recipes from the
deploy tree instead of from whatever branch the agent's working checkout happens
to be on — the default of `BENCHRUN_REPO` for hand-run commands is the deploy
tree for the same reason.

Run it from a checkout that is at or ahead of `origin/main` — the deploy
tree or a rebased feature branch. The script installs the unit as written
in the repo, so a stale checkout reinstalls a stale unit.

## Verify live

    jarvis-benchrun recipes && systemctl is-active jarvis-benchrun

`recipes` lists `bench/recipes/*.json` from `BENCHRUN_REPO` (nano-compact,
nano-ultra, …). It exits non-zero and says which directory it searched when it
finds nothing: `BENCHRUN_REPO` then points at a checkout without
`bench/recipes` — not that the runner is broken. The service
idle-polls the queue; it only takes the brain out when a run is queued, and
`/var/lib/jarvis/benchrun.disabled` stops it starting at all.

## Failure modes

- Preflight fails: the run fails, the brain is never stopped.
- The window will not open (a round stayed in flight 4 h): runs stay
  queued, retried after 10 min.
- A recipe exits and leaves a server running: the runner ends the command's
  whole process group before it closes the window. Before that (2026-12-22,
  run 13) the leftover kept the 4090 and `jarvis-swap in` could not load the
  brain.
- A game or voice call takes the card: the run is killed and requeued; the
  new owner's window is left open.
- The service dies mid-run: on restart it fails that run and runs
  `jarvis-swap in`; if it stays dead, the marker goes stale (resourced
  closes the window) and the watchdog deadline is the last resort.
