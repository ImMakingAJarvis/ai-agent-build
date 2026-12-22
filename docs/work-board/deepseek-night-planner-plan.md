# DeepSeek V4 night planner — a local planner that runs before dawn

**Epic:** DSV — "DeepSeek V4 night planner" (2026-12-14). Planning only — this
PR installs nothing and changes no service.

## What this is, and what it is not

Nathan (2026-12-14): he wants planning done by a model much stronger than the
brain without spending API budget, and is happy for it to be slow. The brain
(Qwen on Strata) keeps building during the day; plan requests wait in their own
queue; early in the morning a local DeepSeek-V4.1-Flash-1214 plans them into
small cards that the brain builds the next day.

This is **not** the DSA super agent trial (`deepseek-superagent-plan.md`).
DSA trials DeepSeek's *harness* (dsh) as a driver. DSV runs DeepSeek's *model
weights* on HomeAI as a night-only planner. Neither depends on the other.

## The model, and why it can run here

- DeepSeek-V4.1-Flash-1214 (released 2026-12-14, MIT weights): MoE, 552B
  backbone + 196B Engram memory, ~16B active per token at decode (6 of 384
  routed experts per layer). Official FP8 weights are about 510 GB; the
  smallest community GGUF (IQ1_M) is about 261 GB.
- HomeAI: RTX 4090 24 GB, 122 GB RAM (~70 GB free beside the stack). The model
  does not fit in memory; it runs with the weights memory-mapped from NVMe,
  VRAM and RAM acting as caches for the hot experts.
- Reported speeds (secondhand, unverified): 14.2 tok/s on a 16 GB card + 64 GB
  RAM with the tandem.cpp llama.cpp patch; ~5 tok/s cold and ~21 tok/s warm on a
  5090 with an expert-streaming fork; one report of ~111 tok/s prefill. These
  need patched builds, not upstream llama.cpp. dsv-2 finds out what Strata can
  do; dsv-5 measures it here.
- Disk: `/` has ~223 GB free and `/mnt/ssd1t` ~192 GB free
  (`/mnt/win-backup` is NTFS mounted read-only). No single drive holds 261 GB,
  so the GGUF's split files go across both drives, with symlinks in one
  directory (dsv-3).

## How the night works

1. Plan jobs that name the night model (`NIGHT_PLAN_MODEL`) are published to
   their own RabbitMQ queue, `planning`, instead of `background` (dsv-1). In
   the job store they want that model, which is **suspended** by day, so the
   loop parks them (the existing per-model suspend, `runtime/loop/loop.go`
   `parkReadySuspendedModels`, `POST /v1/models/{id}/suspend|resume`).
2. `sched-tick` already fires `sched.hourly` every hour. The night planner
   (dsv-4) listens; outside `NIGHT_PLAN_HOUR` (default 5) it does nothing.
3. At the hour it checks the `planning` queue depth **and** the store for
   parked plan jobs on the night model. **Zero → no swap**, the brain keeps
   working.
4. Work found → wait up to `NIGHT_PLAN_WAIT` (default 30m) for any brain round
   in flight to end, then `jarvis-swap out --for <NIGHT_PLAN_MAX>` (the
   watchdog re-arms the brain at expiry even if everything else fails), start
   the DeepSeek engine, resume the night model, let the plan jobs run.
5. Queue empty, window time up, or **any interruption** (voice/chat preempt,
   a swap-out failure, the engine dying) → suspend the night model, stop the
   DeepSeek engine, `jarvis-swap in`. One try per night: an interrupted night
   is not retried until the next night's hour. Unfinished plan jobs stay
   parked.
6. The plan jobs write cards (plan → decompose → review, `internal/planworker`)
   that run on the brain the next day.

## Jobs

Drivers: **local** unless the card measures or swaps the brain (then
**sonnet**, reason in the heading). Every card: read the spec of every service
you touch first (`specs/`), update it in the same PR (add one for a new
service), `go build ./... && go vet ./... && go test ./...` green,
`jarvis-impact --base origin/main` before the PR with an `## Impact checked`
section, one PR per card, never commit `notes/**`.

| id | driver | depends | what |
|---|---|---|---|
| dsv-1 | local | – | `planning` queue: route night-model plan jobs there |
| dsv-2 | local | – | paper check: can Strata (or which build) serve V4.1-Flash with experts off-GPU |
| dsv-3 | local | dsv-2 says yes | split download of the GGUF across `/` and `/mnt/ssd1t` |
| dsv-4 | local | dsv-1 | the night planner service (hourly tick → check → swap → plan → swap back, one try) |
| dsv-5 | sonnet | dsv-3, dsv-4 | first night: load + benchmark + one real plan job (swaps the brain) |

### dsv-1 — the `planning` queue (driver: local)

Files: `internal/queue/message.go`, `internal/planein/consumer.go`,
`internal/planein/consumer_test.go`, `cmd/loopd/main.go`,
`rabbitmq/definitions.json`, `specs/loopd.md`, `specs/rabbitmq.md`.

- `internal/queue/message.go`: add `PlanningQueue = "planning"` next to
  `BackgroundQueue`.
- `rabbitmq/definitions.json`: add a durable queue `planning` with
  `"x-max-priority": 10` (copy the `background` entry) and its binding
  `planning.#` on the same exchange as `background`'s binding.
- `internal/planein/consumer.go`: `Config` gains
  `NightPlanQueue PlanQueuePublisher` and `NightPlanModel string`. In
  `applyCreate`, when `c.cfg.NightPlanModel != ""` and
  `e.Model == c.cfg.NightPlanModel` and `c.cfg.NightPlanQueue != nil`, publish
  with `NightPlanQueue` and `Type: queue.PlanningQueue`; otherwise the code
  path is exactly today's. The store ingest is unchanged (the job keeps
  `WantModel: e.Model`, so it parks while that model is suspended).
- `cmd/loopd/main.go` (the `planein.New` call near line 590): set
  `NightPlanModel: os.Getenv("NIGHT_PLAN_MODEL")` and
  `NightPlanQueue: queue.NewPlanPublisher(conn, queue.PlanningQueue)`.
  Unset env = no change in behaviour.
- Tests first, in `consumer_test.go`, with two fake publishers: (a) env model
  set, event model matches → only the night publisher got the message, with
  `Type == "planning"`; (b) event model differs → only the background
  publisher; (c) `NightPlanModel` empty → only the background publisher.
- Specs: `loopd.md` Configuration gets `NIGHT_PLAN_MODEL`; `rabbitmq.md` lists
  the `planning` queue.
- Check: `go test ./internal/planein/ ./internal/queue/ ./specs/` green;
  `python3 -m json.tool rabbitmq/definitions.json >/dev/null`.

### dsv-2 — can Strata serve it? (driver: local, read-only)

Files: `docs/deepseek-v4-local.md` (new). No code, no installs, no engine
restarts.

- Our engine is Strata `ghcr.io/niko1221/strata:0.2.29-cuda13` (`specs/engine.md`).
  Find out, from Strata's repo, releases and issues (web), whether any Strata
  version loads the DeepSeek-V4.1-Flash GGUF architecture, and whether it can
  keep routed experts in CPU RAM / mmap (an "experts on CPU", `-ot`, or
  expert-streaming option). Quote the release note or code line, with links.
- If Strata cannot: name the alternatives that can (the tandem.cpp patch, the
  JigSawPT expert-streaming fork — `github.com/JigSawPT/deepseek-v41-flash-on-5090`,
  llama.cpp discussion #28766), each with its exact build/run command and
  whether it serves an OpenAI-compatible `/v1/chat/completions`.
- Pick the GGUF to download (repo, quant, total bytes, number of files) that
  fits 223 + 192 GB with at least 100 GB left over. IQ1_M (~261 GB) is the
  default; say if a bigger quant fits and is supported.
- Write it all in `docs/deepseek-v4-local.md` with a one-line verdict at the
  top: `VERDICT: strata <version>` or `VERDICT: <fork> (strata cannot)` or
  `VERDICT: not possible yet`.
- Check: the doc exists, its first line starts with `VERDICT:`, every claim has
  a link.

### dsv-3 — split download (driver: local)

Files: `scripts/dsv-download.sh` (new), `docs/deepseek-v4-local.md` (a status
line). Runs only if dsv-2's verdict is not "not possible yet".

- Target directory `/mnt/ssd1t/models/deepseek-v4.1-flash-1214/` (the one the
  engine will read). Download the GGUF's split files listed in dsv-2 with the
  runtime `download` tool (it resumes, checks free disk, verifies size or
  sha256). Put files on `/mnt/ssd1t` until less than 40 GB would remain there,
  the rest under `/var/lib/jarvis/models-overflow/deepseek-v4.1-flash-1214/`
  on `/`, and symlink each overflow file into the target directory.
- `scripts/dsv-download.sh --plan` prints which file goes where (no download);
  `--verify` checks every file in the target directory exists (through the
  symlink), has the expected size, and prints free space on both drives.
- Never delete or move anything already under `/mnt/ssd1t/models`.
- Check: `bash -n scripts/dsv-download.sh`; `scripts/dsv-download.sh --verify`
  exits 0; `df -h / /mnt/ssd1t` shows both with ≥ 40 GB free.

### dsv-4 — the night planner (driver: local)

Files: `cmd/night-planner/main.go` (new), `internal/nightplan/nightplan.go`
(new), `internal/nightplan/nightplan_test.go` (new),
`systemd/night-planner.service` (new — a host unit like `resourced`, because
it runs `jarvis-swap` on the host; copy `resourced`'s unit as the model),
`specs/night-planner.md` (new).

- Consumes `sched.hourly` (see `specs/sched-tick.md` for the message). On each
  tick, call `nightplan.Decide(now, in)` and act on its answer.
- `internal/nightplan` holds the logic as plain functions, tests first:
  - `Decide(now time.Time, in Inputs) Action` where `Inputs` has `Hour int`
    (`NIGHT_PLAN_HOUR`, default 5), `PlanningDepth int`, `ParkedPlanJobs int`,
    `TriedTonight bool`. Returns `Skip` unless `now.Hour() == Hour`,
    `!TriedTonight`, and `PlanningDepth + ParkedPlanJobs > 0`; then `Run`.
  - Tests: wrong hour → Skip; right hour, nothing queued → Skip; right hour,
    work, already tried tonight → Skip; right hour, work → Run.
- `Run` sequence in `main.go`, each step logged, any failure → go to Cleanup
  and record "tried tonight" (a file
  `/var/lib/jarvis/night-planner/last-try` holding today's date):
  1. wait until no brain round is in flight, at most `NIGHT_PLAN_WAIT`
     (default 30m); still busy → Cleanup.
  2. `jarvis-swap out --for <NIGHT_PLAN_MAX>` (default 3h).
  3. start the DeepSeek engine container/command from dsv-2's doc
     (`NIGHT_ENGINE_START`, `NIGHT_ENGINE_STOP` env, run as shell commands);
     wait for its `/health`.
  4. `POST <loopd>/v1/models/<NIGHT_PLAN_MODEL>/resume`.
  5. every 60 s: if the night model got suspended by someone else, the brain
     came back, or the engine died → Cleanup (that is an interruption); if no
     plan job on the night model is ready/running and the `planning` queue is
     empty → Cleanup; if `NIGHT_PLAN_MAX` passed → Cleanup.
- Cleanup (always runs, idempotent): suspend the night model, run
  `NIGHT_ENGINE_STOP`, `jarvis-swap in`.
- Do not wire the night model into loopd's devices here — dsv-5 does that
  live; the service only needs `NIGHT_PLAN_MODEL` to name it.
- Check: `go test ./internal/nightplan/ ./specs/` green; `go vet ./...`;
  `night-planner --dry-run` prints the decision for the current hour without
  acting.

### dsv-5 — first night: load, benchmark, one plan (driver: sonnet — swaps the brain and measures a model)

Files: `docs/deepseek-v4-local.md` (results), `specs/night-planner.md`, loopd
device config for the night model.

- Register the night model as a loopd device/backend pointing at the DeepSeek
  engine, suspended by default (`POST /v1/models/<id>/suspend`).
- In a manual window (`jarvis-swap out --for 2h`), start the engine with
  experts off-GPU and record: load time, prompt-read tok/s on a ~20K-token
  prompt, generation tok/s cold and warm, VRAM and RAM used.
- Queue one real plan request (a small, already-scoped epic) with the night
  model, run one night-planner cycle by hand, and judge the cards it wrote:
  are they small, spelled out, with a runnable check?
- Verdict line in the doc: keep / tune (what) / drop. On keep, set
  `NIGHT_PLAN_MODEL` in the live env and enable the service.
- Check: the brain is back (`jarvis-swap status` shows no window,
  `curl -s localhost:11434/health` is 200) and the doc has the numbers.

## Open questions

1. Should interrupted plan jobs stay parked for the next night (the default
   above), or fall back to the brain after N failed nights?
2. Strata support (dsv-2) decides whether the engine is one more Strata
   container or a separate fork build.
