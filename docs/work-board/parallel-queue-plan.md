# Parallel queue: many workers, pick any runnable job, epics don't hog

Nathan (2026-12-12): the queue shows blocked, blocked, blocked… and
independent work (LiveKit) sits far down. Workers should find any job
that can run now, more than one should run at a time (especially cloud
ones), and epics should not be sequential by default.

## Today (checked live 2026-12-12)

- **One round at a time.** Only `agent-run` runs (one `claude -p`
  process, pf-4 at the time). The cloud lane (`agent-cloud.service`,
  `docs/agent-lanes.md` step 1) is installed but **disabled**, and
  `AGENT_LANES=split` is not set, so sonnet/opus jobs wait behind local
  ones and behind each other.
- **The picker already skips blocked jobs**: `jarvis-jobs next` runs
  `SweepDeps` (unmet deps → dep-blocked) and skips jobs whose resource is
  down ("driver local engine is down (it stays ready)"). Order is band →
  priority → creation. So LiveKit is not blocked; it is just behind
  ~40 older ready jobs with one worker. Skipped jobs are re-scanned on
  every pick (no back-off).
- No fairness: one big epic queued first runs to the end before the next
  epic's first card.
- The queue page lists ready and dep-waiting jobs interleaved in store
  order, so it reads as "blocked, blocked, blocked".

## Design

1. **Cloud lane with N workers.** `agent-cloud` runs up to
   `cloud_workers` rounds at once (setting, default 3, `jarvis-jobs
   workers --lane cloud N`, a switch on the queue page next to lw-5's
   local switch). Each worker: its own detached worktree
   (`~/ai-agent-build-cloud-<n>`), its own NoBrakes marker
   (`nobrakes:running:cloud:<n>`), its own signal dir. Claims are atomic
   (store lock) so two workers never take the same job.
2. **Heads of epics, round-robin.** A job's group = its epic (Plane
   project / plan name / id prefix like `livekit-`, `pf-`). The **head**
   of a group is its first runnable job (deps done, resources fit). The
   picker takes heads in round-robin order across groups — least
   recently served group first, then priority — so LiveKit's head runs
   alongside pf's head instead of after all of pf. Within a group,
   independent cards (no dep between them) can all be heads at once:
   a group may have up to `per_epic_parallel` (default 2) running.
3. **Back-off, not re-scan** (the "hide it for 5 minutes" idea): a job
   skipped for a resource reason gets `not_before = now + 5m` (doubling
   to 30m), cleared when the resource comes back (engine healthy event)
   or by hand. A claimed job holds a lease with heartbeat; a dead worker's
   lease expires and the job returns to ready (today's claim recovery,
   kept).
4. **Parallel by default when planning.** The decompose prompt adds a
   dependency only when a card needs another card's output (a file, an
   API, a measurement); otherwise none. Plans already written by hand
   (this repo's work-board plans) keep their explicit deps.
5. **Queue page shows it.** Three sections: *Running* (lane, worker,
   job), *Runnable now* (in the order the picker will take them),
   *Waiting* (each with why: "after pf-1", "engine down, retry 17:42",
   "needs brain"). `GET /api/queue/plan` returns the same.

Brain-bound cloud jobs must carry tag `needs-brain` before more cloud
workers run, so benchmarks never overlap local rounds (mu-7 is one).

## Jobs

Drivers (Nathan, 2026-12-12): every card runs on the local model
unless it benchmarks, restarts or swaps out the brain; those stay on
Sonnet, with the reason in the card heading.

| id | driver | depends | what |
|---|---|---|---|
| pq-1 | local | - | cloud lane runs N workers (worktree + marker each), atomic claims |
| pq-2 | local | - | picker: epic heads round-robin, per-epic parallel cap, not_before back-off |
| pq-3 | local | pq-2 | queue page: running / runnable now / waiting-with-reason; workers switch |
| pq-4 | local | - | decompose prompt: deps only for real inputs; needs-brain tagging rule |
| pq-5 | sonnet | pq-1,pq-2,pq-3 | live check with 3 cloud workers + local |

Every card: read the spec of each service you touch first (`specs/`),
update specs in the same PR, `go test ./...` passes, one PR per card.

---

### pq-1 — cloud lane with N workers (driver: local)

Files: `scripts/agent-cloud`, `scripts/agent_run_test.go` (or a new
test), `systemd/agent-cloud.service`, `specs/agent-run.md` (or the
agent-cloud spec), `docs/agent-lanes.md`, `cmd/jarvis-jobs`.
- Setting `cloud_workers` in `<jobs>/settings/cloud_workers` (default 3,
  1..6); `jarvis-jobs workers --lane cloud [N]`.
- agent-cloud forks one loop per worker index 1..N; each prepares its
  own worktree `~/ai-agent-build-cloud-<n>` at origin/main (leftovers
  stashed, never deleted, as today), uses `nobrakes:running:cloud:<n>`
  and `~/.config/jarvis/lanes/cloud-<n>/`. Lowering N stops nothing; a
  worker above N exits after its round.
- `jarvis-jobs next -lane cloud` claim is atomic under the store lock
  (verify; add a test that two concurrent `next` calls never return the
  same job).
- Job state records `lane` and `worker` (the dashboard Stop button uses
  them).
- Credit-low handling stays per lane, not per worker (one worker hitting
  it turns paid drivers off for all).
Check: `go test ./...`; `bash -n scripts/agent-cloud`.

### pq-2 — epic heads, round-robin, back-off (driver: local)

Files: `internal/agentjob` (picker used by `next`), tests, specs.
- Group of a job: `epic` field if set; else Plane project prefix; else
  the id prefix before the first `-<digit>` (`livekit-3` → `livekit`,
  `pf-2` → `pf`); else the job id itself (a one-off is its own group).
- Pick: among runnable jobs (status ready, deps done, lane matches,
  resource fits, `not_before` passed), group them; skip groups already
  running `per_epic_parallel` (setting, default 2); choose the group
  served least recently (`<jobs>/settings/served.json` records last
  claim time per group); within it, the best by band → priority →
  creation. Priority still wins across groups when it differs (urgent
  fix > build).
- Resource skip → set `not_before` (5m, then ×2 up to 30m) and the
  reason on the job state; an engine-healthy check clears local ones.
- Keep `ListReadyLoop`/overview in the same order as the picker.
- Tests: two groups alternate; a group at the cap is skipped; priority
  beats round-robin; not_before honoured and cleared; one-offs each
  their own group.
Check: `go test ./internal/agentjob/ ./cmd/jarvis-jobs/`.

### pq-3 — queue page (driver: local)

Files: `internal/dashboard` (queue page, templates, `/api/queue/plan`),
`specs/dashboard.md`.
Sections Running / Runnable now / Waiting with the reason text from the
store (deps not done → "after <ids>", not_before → "retry HH:MM:
<reason>", needs-brain → "waits for the brain"). Group chips show the
epic. Add the cloud workers switch next to the local one (lw-5 adds the
local one; if lw-5 has not landed, add only the cloud one).
Check: `go test ./internal/dashboard/`; open the page after deploy.

### pq-4 — planning makes parallel cards (driver: local)

Files: `prompts/decompose.md`, `prompts/review.md`, `internal/planworker`
tests if they pin prompt text.
Rule text: "Add `depends_on` only when a card needs something another
card produces (a file, an API, a measured number). Cards that touch
different files and can be checked on their own have no dependency.
Default is no dependency." Plus: "A card that benchmarks or measures the
brain, or needs the queue empty, gets tag `needs-brain`." Reviewer flags
chains of deps that the cards' contents don't justify.
Check: `go test ./internal/planworker/ ./prompts/...` (whatever pins
prompts).

### pq-5 — live check (driver: sonnet — it is a live test of parallel workers and measures the brain)

After pq-1..3 deploy and Nathan has turned the cloud lane on: queue 4
throwaway doc-only cloud jobs in 2 groups plus 1 local job. Confirm 3
cloud rounds run at once on separate worktrees, groups alternate, the
local round runs beside them, no job is claimed twice, the queue page
shows all three sections correctly. Skip the test jobs; record results
in `docs/agent-lanes.md`.
