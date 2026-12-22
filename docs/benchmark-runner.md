# Benchmarking on the 4090

Nothing here needs a model to orchestrate it.

    jarvis-benchrun recipes                    # what can be run
    jarvis-benchrun submit nano-ultra nano-compact
    jarvis-benchrun list
    jarvis-benchrun show 3                     # numbers and where the logs are

After `submit`: preflight → new brain rounds are held → the round in flight
finishes → brain out → every queued run, one after another in one window →
brain back → numbers in the database, one Discord line per run.

**A brain round that submits must end its turn right after.** The window
opens only when no brain round is running, so a round that waits for its
own benchmark would wait for itself.

`cascade3` runs on llama.cpp (scripts/bench-cascade-4090.sh); `qwen4` (the brain
model, scripts/bench-qwen-4090.sh) and the Nano
recipes run on Strata. Both score the same tasks (scripts/bench-lib.sh).

## Context windows

Every 4090 benchmark runs at **128K and 256K**, nothing smaller. The runner
sets `CONTEXTS="131072 262144"`; a script loops over it and fails if a window
will not load. Only small CPU or iGPU models (not run by this runner) may
use less.

## Adding a benchmark

Add `bench/recipes/<name>.json` and, if needed, a script it calls:

```json
{
  "description": "one line",
  "preflight": ["bash", "scripts/my-bench.sh", "preflight"],
  "cmd": ["bash", "scripts/my-bench.sh", "run"],
  "cleanup": ["docker", "rm", "-f", "my-bench-container"],
  "env": {"ANY": "value"},
  "timeout_minutes": 60
}
```

The command runs in the repo with the brain stopped. It writes results
under `$RUN_DIR` and numbers as `$RUN_DIR/metrics.jsonl`, one
`{"name": "write", "value": 101.6, "unit": "tok/s"}` per line. Exit 0 means
the run is good. Use a port other than 11434 and 11435.

## Live view

While a run is in flight, `/benchmarks` shows the prompt and the reply as it
is written. A new script gets this for free from `probes` and `coding_battery`
(scripts/bench-lib.sh); for its own requests use `livefeed.chat`, and
`live_step "text"` for work that has no text to show. When measuring speed,
take the timestamp first, then call `Feed.add`.

## Triggering from the dashboard

The dashboard container can write files but cannot run `jarvis-benchrun` (it
has no model and cannot touch SQLite). Instead, it writes a JSON request file
to `~/.local/share/jarvis/benchmarks/requests/`:

    {"action": "submit", "recipes": ["nano-ultra"], "priority": 0}

The runner ingests these on each poll tick (5 s), validates them, and either
queues the runs or moves the file to `requests/rejected/` with a `.reason`
file. Cancel works the same way: `{"action": "cancel", "id": 12}`. While a
window is open only cancels are ingested; a submit waits for it to close.

The runner also publishes two JSON snapshots the dashboard reads without
touching the database:

- `recipes.json` — every recipe's name, description, timeout (rewritten every
  60 s and at serve start).
- `queue.json` — the 30 newest runs plus all queued/running rows, plus a
  `service: "up"` field (rewritten at least every 15 s, also during a run, and
  after every status change).
