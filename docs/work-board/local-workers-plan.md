# Two local workers on the brain's slots

Nathan (2026-12-12): Strata now has more than one slot — run more than
one local worker at a time.

## Today (checked live 2026-12-12)

- Strata runs `PARALLEL=3` (set live by the mu-7 job; **not** in
  `docker-compose.yml`, so a container recreate falls back to the auto
  pick of 2). VRAM 23.6 / 24.5 GB.
- Only one local round ever runs: `agent-run`'s local lane is a single
  loop holding `~/.local/state/jarvis/brain-hold` for a whole round, and
  loopd's `config/runtime.yaml` has `slots: [0, 1]`, `chat_slot: 1`
  (slot 0 build, slot 1 chat). The third slot is idle.
- mu-7 was parked mid-measurement (mixes of ~71K-token prompts at
  PARALLEL=3); whether the slots share one KV pool — and so whether two
  big Claude Code rounds evict each other — is not recorded yet.
- Design already written: `docs/agent-lanes.md`, "Step 3: local work in
  parallel, by resources" — a local job needs one brain slot, leased
  from `resourced`.

## Control and safety (Nathan, 2026-12-12)

> "I'd rather do one thing fast than two things slow."

- **A worker count you set:** `local_workers` (1..build slots). **Default
  1** until lw-6 shows that 2 gets more work through. Stored in the job
  store (`<jobs>/settings/local_workers`), read on every dispatch, so a
  change applies at once: lowering it never kills a running round, it
  just starts nothing new until the count is under the cap.
  - CLI: `jarvis-jobs workers [N]`.
  - UI: a "Local workers: 1 / 2" switch on the dashboard's queue page
    (no wait for the settings page; pf-2 later shows the same value).
- **Insight:** a "Local throughput" panel — per local round: wall time,
  brain tokens in/out, decode tok/s (Strata metrics), slot; per hour:
  jobs finished, total tokens; split by how many local rounds ran at
  the same time, so 1-worker and 2-worker periods compare side by side.
- **Auto guard (on by default, `local_workers_guard`):** while 2+ rounds
  run, if over 30 min the combined decode tok/s is not above the
  1-worker baseline by ≥ 15%, or any round's tok/s drops below 50% of
  baseline, set `local_workers` back to 1 and post to Discord with the
  numbers. It never raises the count; only Nathan does.

## Jobs

Drivers (Nathan, 2026-12-12): every card runs on the local model
unless it benchmarks, restarts or swaps out the brain; those stay on
Sonnet, with the reason in the card heading.

| id | driver | depends | what |
|---|---|---|---|
| lw-1 | sonnet | mu-7 | persist the slot count mu-7 picked; loopd slots + chat slot |
| lw-2 | – | – | replaced by lw-4 (skipped 2026-12-12) |
| lw-3 | – | – | replaced by lw-6 (skipped 2026-12-12) |
| lw-4 | local | lw-1 | dispatcher runs up to `local_workers` local rounds, each with a slot lease |
| lw-5 | local | lw-4 | worker switch on the queue page + throughput panel + auto guard |
| lw-6 | sonnet | lw-5 | live check: 1 vs 2 workers, set the default from the numbers |

Every card: read the spec of each service you touch first (`specs/`),
update specs in the same PR, `go test ./...` passes, one PR per card.
Never leave the brain down; never restart the engine while a local round
or a chat reply is in flight (check `strata status` "In flight 0").

---

### lw-1 — persist the slot count (driver: sonnet — queued before the local-first rule, already run)

Read mu-7's result (`docs/engine-choice.md`, "Strata parallelism", and
the mu-7 job summary). If it recommends 3 or more slots:
- `docker-compose.yml` `engine` service: `PARALLEL: "<n>"` with a
  comment pointing at the measurement.
- `config/runtime.yaml`: `slots: [0 .. n-1]`, keep `chat_slot: 1`
  (chat always has its own slot — chat preempts everything).
- `specs/engine.md`, `specs/loopd.md`: state the slot layout (which are
  build slots, which is chat).
If mu-7 recommends staying at 2, write that down in `docs/agent-lanes.md`
with its numbers, set `PARALLEL: "2"` explicitly, and stop (lw-2/lw-3
then report "not worth it" and skip).
Check: `go test ./specs/ ./cmd/loopd/...`; after deploy, `strata status
--json` shows `slots_effective` = n.

### lw-4 — more than one local round at a time, capped (driver: local)

Implement `docs/agent-lanes.md` step 3 for the local lane:
- New setting `local_workers` in `<jobs>/settings/local_workers` (int,
  default 1, clamp 1..build slots); `jarvis-jobs workers [N]` reads/sets
  it; `GET/POST /api/local-workers` on the dashboard reads/sets it.
- `jarvis-jobs next -lane local` hands out a job only when fewer than
  `local_workers` local rounds run **and** a build-slot lease is free:
  ask `resourced` (`POST /lease`, resource `brain-slot`, count = build
  slots = runtime.yaml slots minus the chat slot). The lease id goes on
  the job's state; released when the round ends (done/failed/killed —
  also on owner-process death, like claims). Lowering the setting never
  stops a running round.
- Replace the single `brain-hold` with the per-slot leases for local
  rounds; jobs tagged `needs-brain` still take the whole brain and wait
  for the others to drain.
- `agent-run`: run up to `local_workers` local rounds concurrently (one
  child per lease), each pinned to its slot if Strata supports slot
  pinning (check `strata serve --help` / request fields; else rely on
  Strata's scheduler and only cap concurrency).
- Record per round on the job state: slot, start/end, concurrent local
  rounds at start (for lw-5's panel).
- `jarvis-jobs list running` shows each round's slot.
- Tests: setting 1 → only one handed out even with free slots; setting
  2 → two, a third waits; lowering 2→1 with two running starts nothing
  new until one finishes; `needs-brain` waits for both; crashed round's
  lease recovered.
Specs: agent-run, jarvis-jobs, resourced, dashboard.
Check: `go test ./...`; `bash -n scripts/agent-run`.

### lw-5 — switch, throughput panel, auto guard (driver: local)

- Dashboard queue page: "Local workers" switch (1 / 2 / … up to build
  slots) calling `/api/local-workers`; shows how many run now.
- "Local throughput" panel (and `/api/local-throughput`): last 24 h of
  local rounds — wall time, tokens in/out, decode tok/s (Strata
  `/metrics`, or the round's usage if exposed), slot, concurrency; hourly
  jobs finished and tokens; summary row "1 worker vs 2 workers" (median
  tok/s per round, combined tok/s, jobs/hour).
- Auto guard (setting `local_workers_guard`, default on, same settings
  dir): every 5 min while ≥ 2 local rounds ran in the last 30 min,
  compare with the 1-worker baseline (median over the last 7 days of
  1-worker rounds; skip when fewer than 5 samples). Combined tok/s not
  ≥ 115% of baseline, or any round < 50% → set `local_workers` to 1 and
  `jarvis-discord notify` "dropped to 1 local worker: <numbers>". Never
  raises it.
- Tests for the guard decisions with fixed samples.
Specs: dashboard (+ whichever service runs the guard).
Check: `go test ./...`; after deploy the switch and panel show.

### lw-6 — live check, pick the default (driver: sonnet — it benchmarks the brain (1 vs 2 local workers))

On the box: run 4 small local jobs (doc-only changes in a scratch
branch) with `local_workers` 1, then the same 4 with 2, sending a
Discord chat message during each. Compare from the panel: total wall
time for the 4, per-round tok/s, chat reply latency, VRAM. Set the
default to 2 only if the 4 finished ≥ 15% sooner and chat latency did
not get worse; otherwise leave 1. Record the numbers in
`docs/agent-lanes.md`, tell Nathan on Discord which default you picked
and how to flip it (the switch), and skip the test jobs.
