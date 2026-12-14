# Plan flow upgrades: settings page, internal-first epics, executor policy

Nathan (voice, 2026-12-12). Separate from the LiveKit voice plan.
Checked against origin/main 42014cb and the live box the same day.

## What exists and works today

| Step | Code | Status |
|---|---|---|
| Upload plan.md on the dashboard | `internal/dashboard/plans.go` (`POST /api/plans`) | works — 8 plans, last `hermes-integration-plan` 2026-12-10, job done |
| Upload → internal job | same: ingests job `plan-<slug>-<ts>` (driver local) | works |
| Job files it on Plane as an epic | the job is an **LLM round** following a recipe: `plane-epic create`, `jarvis-board describe/assign`, state Planning | works but slow/fragile (needs a model slot just to file) |
| Planner choice | recipe hard-codes assignee `jarvis-bot2` (= qwen3.8-27b); other models only by re-assigning on Plane | **no default setting, no UI** |
| Breakdown | `internal/planworker` Plan → Decompose → Review (`prompts/*.md`) | works (Hermes → HERMES-n cards ran) |
| Tasks created | `planworker/deliver.go` creates **Plane** sub-items; `plane-bridge` then publishes them into the queue when Ready | works, but **Plane is in the creation path** |
| Internal → Plane mirror | `plane-sync` (`internal/planesync`) creates a Plane item per loop job (`task.submitted`), moves state on lifecycle events | works (live log: items created today) |
| Plane → internal | `plane-bridge` webhooks + catch-up → `planein` → queue; hand-made card in Ready = a job | works |
| Loop guard | bridge ignores bot-actor events; `plane-sync: ` comment prefix; deterministic job ids `plane-<trigger>-<item>`; `planesync` job→item map | exists |
| Executor choice | decompose prompt lets the planner pick any enabled executor id; no policy | **no "favor local" rule, no setting** |

## Gaps → what to build

1. **Settings page** — one place for defaults: default planner, default
   executor, executor policy (when not to use local), planner reasoning
   effort. Stored locally (job store is truth, never Plane).
2. **Upload uses the settings** — the default planner instead of the
   hard-coded `jarvis-bot2`.
3. **Internal-first epics** — upload creates the epic and the plan job
   in the internal store directly (no LLM filing round); the planner's
   tasks are ingested internally first; `plane-sync` mirrors epic + tasks
   to Plane. Plane-made items keep working through `plane-bridge`, with
   an "already internal" marker so nothing is created twice.
4. **Executor policy** — local model by default; cloud only for tasks
   tagged as needing the local model as a tool (benchmarks, timing,
   self-tests that can't run while the model is busy running the task)
   or that the policy names. Creative / art-direction / design judgement
   belongs in the plan step, not in task cards. Cards sized for the local
   model.
5. **End-to-end check** of both directions and the loop guard.

Decided (Nathan, 2026-12-12): the live local executor is **Qwen4 on
Strata** — registry id `qwen4-35b-a3b`. The registry and the Plane
assignee map still say `qwen3.8-27b` (`jarvis-bot2`), and
`qwen4-35b-a3b` is `enabled: false` in `config/models.yaml`; pf-0 fixes
that.

## Jobs

| id | driver | depends | what |
|---|---|---|---|
| pf-0 | local | – | registry/assignee: local executor = `qwen4-35b-a3b` (Qwen4, Strata) |
| pf-1 | local | – | settings store `internal/settings` + `GET/PUT /api/settings` |
| pf-2 | local | pf-1 | dashboard `/settings` page |
| pf-3 | local | pf-1 | upload recipe reads the default planner |
| pf-4 | sonnet | pf-1 | executor policy in decompose + deliver |
| pf-5 | sonnet | pf-3,pf-4 | internal-first epics (design + build) |
| pf-6 | sonnet | pf-5 | end-to-end test: upload, hand-made card, no echo loop |
| pf-7 | local | pf-2 | settings: GPU priority list (drag to reorder, locked flag) |
| pf-8 | sonnet | pf-7,vc-4 | resourced reads the priority list from settings |

Every card: read the spec of each service you touch first (`specs/`),
update it in the same PR, `go test ./...` passes, one PR per card.

---

### pf-0 — local executor matches the live brain

Files: `config/models.yaml`, `internal/planeassign/planeassign.go`
(+ test), `specs/plane-bridge.md` and any doc/prompt that names
`qwen3.8-27b` as the local executor (`grep -rn qwen3.8-27b internal
prompts docs specs`).
In `config/models.yaml` set `qwen4-35b-a3b` `enabled: true`, roles
`[executor, planner]`, with the endpoint the brain uses now (Strata at
`http://jarvis-engine:8080`, Bearer key — copy from `config/runtime.yaml`
`engine:`). Set `qwen3.8-27b` `enabled: false` (keep the entry). In
`planeassign.go` map `QwenEmail` (`jarvis-bot2@nathan.homes`) to
`qwen4-35b-a3b` and update its comment. Fix the dashboard upload recipe
text that says "jarvis-bot2 is qwen3.8-27b".
Check: `go test ./internal/planeassign/ ./internal/registry/ ./specs/`.

### pf-1 — settings store and API

Files: new `internal/settings/settings.go`, `settings_test.go`;
`internal/dashboard/dashboard.go` (routes); `specs/dashboard.md`.

```go
package settings

type Settings struct {
    DefaultPlanner   string   `json:"default_planner"`   // registry id, role planner
    DefaultExecutor  string   `json:"default_executor"`  // registry id, role executor
    CloudExecutor    string   `json:"cloud_executor"`    // used when policy says not local
    CloudTags        []string `json:"cloud_tags"`        // e.g. ["benchmark","self-test","timing"]
    PlannerEffort    string   `json:"planner_effort"`    // off|low|medium|high
}

func Default() Settings // qwen4-35b-a3b planner+executor, claude-sonnet-5-5, ["benchmark","self-test","timing"], "high"
func Load(path string) (Settings, error)          // missing file → Default(), nil
func Save(path string, s Settings) error          // write tmp + rename
func (s Settings) Validate(reg *registry.File) error // ids exist, enabled, right role
```

Path: `<dataDir>/settings.json` (the dashboard's data dir).
Routes: `GET /api/settings` → JSON; `PUT /api/settings` → validate,
save, return saved JSON; 400 with the validation error otherwise.
Tests: default on missing file, round trip, validation rejects an
unknown id and a planner id without the planner role.
Check: `go test ./internal/settings/ ./internal/dashboard/ ./specs/`.

### pf-2 — `/settings` page

Files: new `internal/dashboard/templates/settings.html`,
`internal/dashboard/pages.go` (route `GET /settings`), nav link in
`templates/index.html`, `specs/dashboard.md`.
A form: dropdowns for planner / executor / cloud executor (options =
enabled registry models with that role), a comma text box for cloud
tags, a select for effort. Save → `fetch('/api/settings', {method:'PUT'})`,
show "saved" or the error. Follow the style of `kanban.html`.
Test in `pages_test.go`: GET /settings returns 200 and contains each
enabled planner id.
Check: `go test ./internal/dashboard/ ./specs/`.

### pf-3 — upload uses the default planner

Files: `internal/dashboard/plans.go`, `plans_test.go`.
`planJobInstructions` takes the planner's Plane email; the handler
loads settings, maps `DefaultPlanner` → email with a new
`planeassign.EmailForModel(id) (string, bool)` (add + test in
`internal/planeassign`), falls back to `QwenEmail`. Replace the
hard-coded `jarvis-bot2@nathan.homes` (both the assign line and the
notify line). Use `PlannerEffort` for the job's `ReasoningEffort`.
Test: with settings `default_planner: claude-sonnet-5-5` the recipe
contains `sonnet-bot@nathan.homes` and not `jarvis-bot2`.
Check: `go test ./internal/dashboard/ ./internal/planeassign/`.

### pf-4 — executor policy (driver: sonnet)

Files: `prompts/decompose.md`, `internal/planworker/pipeline.go`,
`deliver.go`, `schema.go` (+ tests).
- `{{EXECUTOR_MODELS}}` becomes the policy text built from settings:
  "Use `<DefaultExecutor>` for every task. Use `<CloudExecutor>` only
  for tasks whose `tags` include one of: <CloudTags> — tasks that need
  the local model as a tool (benchmarks, timing, self-tests), which it
  cannot do while it is running the task."
- Add optional `tags []string` to the task schema.
- deliver.go enforces it: a task not tagged with a cloud tag gets
  `DefaultExecutor` whatever the model wrote; a tagged one gets
  `CloudExecutor`. Log when it overrides.
- Prompt guidance (plan.md + decompose.md): creative, design and
  art-direction decisions are made in the plan step and written into the
  cards; each card is one small change the local model can finish
  (exact files, signatures, one runnable check — the house rule for the
  27B implementer).
Check: `go test ./internal/planworker/ ./specs/`.

### pf-5 — internal-first epics (driver: sonnet, design + build)

Goal: the job store is the source of truth; Plane only mirrors.
- Upload: dashboard ingests an internal epic record + a `plan_epic` job
  (planner = settings) directly — no LLM round to file it. The plane-sync
  listener creates the Plane project/epic from the epic's
  `task.submitted` (reuse `planeepic` for the project scaffold).
- planworker: ingest each task as an internal job first (deps,
  executor, acceptance check), then emit events; plane-sync creates the
  sub-items. Approval stays possible on the dashboard and on Plane.
- Loop guard: every mirrored Plane item carries the internal job id
  (the planesync job→item map already holds it; also put
  `jarvis-job: <id>` in the description). plane-bridge skips webhooks for
  items already in the map, in addition to the bot-actor check.
- Hand-made Plane cards (no map entry) keep today's path: Ready +
  model assignee → internal job → map entry.
- Write the design in `docs/plane-to-queue.md` first (one commit), then
  build. Update specs for dashboard, plane-bridge, plane-sync, loopd.
Check: `go test ./...`.

### pf-6 — end-to-end check (driver: sonnet)

On the box: upload a tiny plan ("add a /ping to cap-echo"), confirm:
epic + plan job internal, Plane epic appears, planner runs with the
default planner, tasks internal first then on Plane with the policy's
executor, no duplicate items after a `plane-bridge` restart (catch-up).
Then make a card by hand on Plane, move to Ready, confirm exactly one
job. Record results in `docs/plane-to-queue.md`; skip the test jobs.

### pf-7 — settings: GPU priority list

Added 2026-12-12 (Nathan): "I want to see all the priorities, drag and
drop them, and mark things locked."
Files: `internal/settings/settings.go` (+ test),
`internal/dashboard/templates/settings.html`, `specs/dashboard.md`.
1. Add to `Settings`:
   ```go
   type GPUTenant struct {
       Name   string `json:"name"`   // game, voice, photo, capability, round, chat
       Locked bool   `json:"locked"` // true: once running, nothing below OR equal may preempt it
   }
   GPUPriority []GPUTenant `json:"gpu_priority"` // index 0 = highest
   ```
   `Default()` order: game (locked), voice (locked), photo, capability,
   round, chat. `Validate`: each of the six names exactly once; `game`
   must stay first (refuse otherwise with a clear error).
2. Settings page: a "GPU priority" list, one row per tenant with a drag
   handle (HTML5 drag and drop, no library) and a "locked" checkbox;
   Save sends the whole settings JSON as the other fields do.
3. Tests: default order, validation rejects a duplicate, a missing
   name, and game not first.
Check: `go test ./internal/settings/ ./internal/dashboard/ ./specs/`.

### pf-8 — resourced reads the priority list (driver: sonnet)

Files: `cmd/resourced/window.go` (+ tests), `docker-compose.yml` or the
resourced unit (mount the dashboard's settings file read-only),
`specs/resourced.md`.
Replace `tenantRank` (added by vc-4) with a lookup in
`settings.GPUPriority`, re-read when the file's mtime changes; fall back
to the vc-4 default order when the file is missing or invalid (log it).
A `Locked` tenant that holds the window is never preempted by a lower
or equal tenant; a higher tenant may still preempt it (game is always
first). Tests: reordered list changes who wins; locked holder refuses
an equal-rank request; missing file → default order.
Check: `go test ./cmd/resourced/ ./specs/`.
