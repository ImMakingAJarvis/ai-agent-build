# Benchmarking on the 4090

Everything below is also on one page — <http://111.1.2.27:8080/benchmarks> —
which shows, top to bottom: the run box (pick recipes, **Run**), the live
prompt/reply while a run is in flight, the **Queue** table, **Results**, and
**Compare two runs**. Cancelling is a button there. Below that, the **Models**
section adds a model from Hugging Face (see the end of this doc).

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

`cascade3` runs on llama.cpp (scripts/bench-cascade-4090.sh); `qwen4` (the brain
model, scripts/bench-qwen-4090.sh) and the Nano
recipes run on Strata. Both score the same tasks (scripts/bench-lib.sh).
`tandem-load` is not a benchmark: it checks that the planner engine (DeepSeek
V4.1 Flash 1214, Unsloth 2-bit, tandem.cpp) loads and answers, inside the
runner's safe window. It ignores `CONTEXTS`.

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

- `recipes.json` — every recipe's `{name, description, timeout_minutes}`
  (rewritten every 60 s and at serve start).
- `queue.json` — the 30 newest runs plus all queued/running rows, plus an
  `updated` timestamp and a `service: "up"` field (rewritten at least every
  15 s, also during a run, and after every status change).

The page treats a `queue.json` older than 90 s as the runner being down and
refuses a submit (HTTP 409) rather than queueing a run nobody will pick up.

## Models (Hugging Face downloader)

The **Models** section of the same page adds a GGUF model to the machine with
no model in the path. The dashboard container does not mount the model drive,
so it writes a request and the host service `jarvis-modelfetch`
(scripts/jarvis-modelfetch, specs/jarvis-modelfetch.md) does the download:

- The section is owner-only; search goes to Hugging Face and answers with
  repositories that have `.gguf` files, most downloaded first. A pasted
  `huggingface.co` link or a bare `org/repo` opens that repository alone.
- It writes `~/.local/share/jarvis/modelfetch/requests/<unixnano>-<download|
  cancel>.json` — `{"action": "download", "repo": "org/name", "files":
  ["x.gguf"]}` or `{"action": "cancel", "id": N}` — taken within 2 s; a bad
  one lands in `requests/rejected/` with a `.reason` file.
- The service republishes `library.json` every 2 s: the downloads (with
  progress), the models already on the drives, and free space. One download at
  a time, into `<file>.part`, resumed after a drop; the real name lands only
  after its sha256 matches. A download refused when it would leave under
  100 GB free.

Downloading is not deploying: it does not load the model, register it in
`config/models.yaml`, or create a benchmark recipe. For that, add
`bench/recipes/<name>.json` above and run it.
