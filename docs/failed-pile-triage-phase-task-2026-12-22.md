# Failed-pile triage — phase-* and task-* families, 2026-12-22

The failed band held **112 jobs**; this triage covers the **12 `phase-*` and
20 `task-*`** jobs the improve job named (the 38-job `chat-*` family is covered
by the open `photo-failed-jobs-triage` job and is **not** re-triaged here).
The `error` field on these is empty or a bare `exit status N` — the real reason
lives in `state.json`'s `summary` / `output.txt`, which is what
`internal/dashboard/failed.go:failedTail` already reads.

**Method.** Each job's `state.json` (`error`, `summary`, `finished_at`) and
`output.txt` tail were read from the job store
(`~/.local/share/jarvis/jobs/<id>/`). Classification was cross-checked against
the live `/failed?cause=<slug>` page (`http://111.1.2.27:8080/failed`), which
runs the same rule list as `internal/dashboard/failed_cause.go`. Owner/source/
driver came from each `job.json`.

## What is already built (do not rebuild)

- **The cause classification is live.** PR #810 added
  `internal/dashboard/failed_cause.go` + the `GET /failed` page with per-cause
  filters and a summary bar. Every family below is already labelled correctly on
  the live page — verified by fetching each `?cause=` filter this round.
- **The lifecycle proposal already exists.** `imp-20261221-9c044c`
  ("failed pile: record the cause when the loop records the failure, then
  retire it by rule") was measured 2026-12-21 and covers exactly this gap:
  there is no `retire` verb and the cause is reconstructed from a tail, not
  stored. This triage adds **per-family decisions** to that proposal's scope,
  not a new system change.

So the only new output of this round is the **per-family decision** below.

## Per-family triage

### 1. `phase-3b-*` — 8 jobs — **stale-close** (engine-unreachable)

| | |
|---|---|
| Jobs | `phase-3b-{announce,expose-slot-state,optional-small-front-desk,research-llama-cpp,reserve-slot-0,swap-rule,test-new-engine,worker-route}-*` |
| Finished | 2026-10-22 (all) |
| Real cause | `API Error: Connection refused (ECONNREFUSED)` — the brain was down during the 2026-10-22 engine incident; `output.txt` tail confirms it for all 8, including the `research` job whose `summary` ends mid-`jarvis-discord ask` (the ask died with the engine, it was not waiting on Nathan). |
| Cause slug | `engine-unreachable` |
| Driver / owner | `local`, source `migrate`, no owner recorded |
| Decision | **Stale-close.** Two months old, the engine they failed against no longer exists in this form (the stack is now Strata on :11434, not the 2026-10 Ollama/llama.cpp layout these phase jobs targeted). The phase-3b work they describe (slot routing, swap rule, front-desk model) has since been built and shipped. Retire with reason `superseded`; do not requeue. |

### 2. `phase-5` / `phase-7-*` — 4 jobs — **stale-close** (context-thrash)

| | |
|---|---|
| Jobs | `phase-5-keep-ollama-*`, `phase-7-{discord-bot-internal-chat,keep-discord-github-ha-tokens,make-the-job-source-field}-*` |
| Finished | 2026-10-23 |
| Real cause | `Autocompact is thrashing: the context refilled to the limit within 3 turns … 3 times in a row` — the old 64K-window brain could not hold the phase context. |
| Cause slug | `context-thrash` |
| Driver / owner | `local`, source `migrate`, no owner |
| Decision | **Stale-close.** Same age and same superseded-by-events argument as family 1 (the Discord/HA/source-field work shipped; the context window is now 256K so the thrash cause is gone). Retire with reason `superseded`. |

### 3. `task-*` "model gave 3 unusable replies in a row" — 11 jobs — **systemic, already proposed** (harness-noop)

| | |
|---|---|
| Jobs | `task-{1796663184-bd57d522, 1796663517-88b7ecad, 1796714677-2cbf5088, 1796718853-f56ef53c, 1796757190-29e8340b, 1796757441-7adb5915, 1796757589-4103569f, 1796761350-4d558216-c1, 1796768083-12d49eb1, 1796935582-3e289bb7, 1796937148-3ca57977}` |
| Finished | 2026-12-08 (all) |
| Real cause | The loop driver sent a tool message with **empty content** to the engine; the engine rejected it: `HTTP 400: {"message":"All non-assistant messages must contain 'content'"}`. Three in a row → `model gave 3 unusable replies in a row`. These are **loop-driver probe jobs** (`driver: loop`, titles like "suspend-gate probe (card m6-2n)", "…gate probe 4") — diagnostic tests of the loop runtime, not real work. |
| Cause slug | `harness-noop` |
| Driver / owner | `loop`, source `api`, no owner |
| Decision | **Systemic — a loop-driver request-shaping bug, not a job to retry.** The fix belongs in the loop driver (drop or fill empty-content tool messages before the engine call), which is queue/runtime behaviour and is **not** implemented from an improve round. The probes themselves are throwaway: retire with reason `throwaway`. The underlying 400-shaping bug is worth folding into `imp-20261221-9c044c` part (1) (record the cause at failure time) so a future triage does not have to reconstruct it from `messages.jsonl`. |

### 4. `task-*` "budget: tick or token limit reached" — 6 jobs — **requeueable, but owner-gated** (budget)

| | |
|---|---|
| Jobs | `task-{1797417088-0ffd6195-c1, 1797440988-adce410d, 1797461321-c9360238, 1797467013-6f8aceb0, 1797471357-27a7d493, 1797471833-9fbf7d57}` |
| Finished | 2026-12-16 → 2026-12-21 |
| Real cause | `budget: tick or token limit reached` at ~90–105K tokens. These are **real loop task cards** ("Complete exactly one task card from an approved plan") for the **HERMES-1 epic** (`epic-HERMES-1--task-3` and `--task-4` workspaces) that ran out of the loop's per-job token budget mid-task. |
| Cause slug | `budget` |
| Driver / owner | `loop`; two belong to the owner, four have no owner recorded |
| Decision | **Requeueable in principle, but not by this agent.** The work is real and recent (within the last week), so `retry with a smaller scope` (the page's budget action) is the right call — but the jobs-MCP paid-driver/ownership rule refuses an `agent` token from requeueing a job it did not create, and four of the six have no recorded creator. The two cards that belong to the owner can be requeued by Nathan via `job_requeue`; the four owner-less ones need an owner decision first. **Do not requeue from this round.** Flag to Nathan: these 6 HERMES-1 task cards are the only genuinely-recent, genuinely-retryable failures in the phase/task band. |

### 5. `task-*` no error recorded — 3 jobs — **stale-close** (no-error / probe)

| | |
|---|---|
| Jobs | `task-{1796757873-1f02699f, 1796758194-5d10a3a8, 1796758481-87ab9092}` |
| Created | 2026-12-08 |
| Real cause | `state.json` has `status: failed` with **null** error/summary/finished_at. The `ops/` dir shows these are **loop-driver snapshot-tier probe jobs** ("m7-1m gate probe 4 (snapshot tiers)") whose first shell step `wc -l specs/loopd.md` failed with `No such file or directory` — the probe workspace had no `specs/loopd.md`. They never wrote a summary, so the live page classifies them `no-error`. |
| Cause slug | `no-error` |
| Driver / owner | `loop`, source `api`, no owner |
| Decision | **Stale-close.** Diagnostic probes whose target file did not exist in the probe workspace; the probe was testing snapshot-tier context behaviour, not producing work. Retire with reason `throwaway`. |

## Summary table

| Family | Count | Cause slug | Age | Decision |
|---|---|---|---|---|
| `phase-3b-*` | 8 | engine-unreachable | 2026-10-22 | stale-close (superseded) |
| `phase-5`/`phase-7-*` | 4 | context-thrash | 2026-10-23 | stale-close (superseded) |
| `task-*` unusable-replies | 11 | harness-noop | 2026-12-08 | systemic (loop 400 bug) + retire throwaway |
| `task-*` budget | 6 | budget | 2026-12-16→21 | requeueable, owner-gated — flag to Nathan |
| `task-*` no-error | 3 | no-error | 2026-12-08 | stale-close (throwaway probe) |
| **total** | **32** | | | 15 stale-close, 11 systemic, 6 requeue-gated |

## Honest caveats

- The classification is **computed at render time** from `output.txt`/`summary`
  tails, not stored as a fact. That is the gap `imp-20261221-9c044c` part (1)
  closes; until it lands, every triage is archaeology over the store.
- The "requeueable" verdict on the 6 budget jobs is **not actionable from an
  improve round** — the ownership rule blocks an agent token. It is a flag for
  Nathan, not a thing this round did.
- No job was requeued, retired, or otherwise changed by this triage. The
  `retire` verb does not exist yet (`imp-20261221-9c044c` part (2)); the
  decisions above are proposals for that pass, recorded here so the next
  round or Nathan can act on them without re-deriving the cause.