# Benchmarking on the 4090

Nothing here needs a model to orchestrate it.

    jarvis-benchrun recipes                    # what can be run
    jarvis-benchrun submit nano-ultra nano-compact
    jarvis-benchrun list
    jarvis-benchrun show 3                     # numbers and where the logs are
    jarvis-benchrun compare                    # newest done run of every recipe
    jarvis-benchrun compare nano-ultra cascade3

After `submit`: preflight → new brain rounds are held → the round in flight
finishes → brain out → every queued run, one after another in one window →
brain back → numbers in the database, one Discord line per run.

## The Discord line and `compare`

A run that ends `done` puts its headline numbers in the Discord line, so the
result is readable without opening the dashboard: the coding score
(`coding.checks_passed`) and every throughput metric (a name ending in
`.read` or `.write`), as `name=value`. Everything else a recipe records stays
in the database.

`jarvis-benchrun compare [recipe...]` prints the same headline metrics for
several recipes at once — the **newest `done` run of each**, metric names as
rows, recipes as columns, `-` where a recipe has no value. With no arguments
it covers every recipe that has a done run.

    $ jarvis-benchrun compare
    metric                        cascade3   nano-ultra
    cascade3.coding.checks_passed        31            -
    cascade3.write                     98.125          -
    strata.coding.checks_passed           -           42
    strata.read                           -        101.5
    strata.write                          -        12.25

**A brain round that submits must end its turn right after.** The window
opens only when no brain round is running, so a round that waits for its
own benchmark would wait for itself.

`cascade3` runs on llama.cpp (scripts/bench-cascade-4090.sh); the Nano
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
