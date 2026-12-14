# Shared facts, declared assumptions, drift checks

Nathan (2026-12-12): changes keep landing in one place while the other
services that repeat the same fact go stale (the brain moved to Qwen4 on
12-08; on 12-12, 29 files on main still said `qwen3.8-27b`, and the
upload recipe still sent planning to it). Specs record what a service
*talks to* (`depends_on`), not what it *assumes*. Fix: one facts file,
specs declare the facts they assume, a test fails on drift, and every PR
runs an impact check.

## Design

- `config/facts.yaml` — named facts several services rely on, plus
  `retired:` old values that must not appear in active files:

  ```yaml
  facts:
    brain.model:      {value: qwen4-35b-a3b, why: "live brain since 2026-12-08 (specs/engine.md)"}
    brain.slots:      {value: 3}
    brain.chat_slot:  {value: 1}
    executor.local:   {value: qwen4-35b-a3b}
    planner.default:  {value: claude-opus-5-5}
    planner.default_email: {value: opus-bot@nathan.homes}
    executor.local_email:  {value: jarvis-bot2@nathan.homes}
    users:            {value: [nathan]}
  retired:
    - {value: qwen3.8-27b, was: brain.model, since: 2026-12-12}
  allow:   # files allowed to spell a fact's value literally
    - config/facts.yaml
    - config/models.yaml        # the registry entry itself
    - notes/**
    - docs/work-board/**        # plans are history
  ```

- `internal/facts`: `Load()`, `Get(key) string`, `List(key) []string`;
  embedded copy for binaries, `FACTS_FILE` override. Code reads facts
  from here instead of hard-coding them.
- Spec front matter gains `assumes: [brain.model, planner.default]`.
  The `/map` page draws facts as nodes linked to the specs that assume
  them.
- Drift test (in `go test ./specs/`):
  1. every `assumes` key exists in facts.yaml;
  2. a retired value appears in no tracked file outside `allow`;
  3. a fact value with ≥ 6 chars spelled literally in `.go`, `.yaml`,
     `.md`, `.sh`, prompt files outside `allow` and outside a spec that
     assumes that fact → failure listing file:line (start as a report
     with an allowlist of current hits, so it can land before cleanup;
     fc-5 empties the list);
  4. a package that calls `facts.Get("x")` belongs to a spec that lists
     `x` in `assumes`.
- `jarvis-impact [--base origin/main]`: from the diff, prints (a) specs
  claiming the changed files, (b) facts whose value changed and every
  spec assuming them, (c) repo-wide grep hits for any changed fact value
  or removed identifier/string literal ≥ 6 chars. Exit 0; it is a
  checklist, not a gate (the test is the gate).
- Rule (CLAUDE.md, agent CLAUDE.md, `prompts/review.md`): run
  `jarvis-impact` before opening a PR; the PR body has an
  `## Impact checked` section listing each hit as updated or why not.
  Changing a fact = edit facts.yaml, move the old value to `retired`.

## Jobs

Drivers (Nathan, 2026-12-12): every card runs on the local model
unless it benchmarks, restarts or swaps out the brain; those stay on
Sonnet, with the reason in the card heading.

| id | driver | depends | what |
|---|---|---|---|
| fc-1 | sonnet | - | facts.yaml + internal/facts |
| fc-2 | sonnet | fc-1 | `assumes` field, map fact nodes |
| fc-3 | sonnet | fc-1 | drift test (with starting allowlist) |
| fc-4 | sonnet | fc-1 | jarvis-impact + PR rule in CLAUDE.md/review prompt |
| fc-5 | local | fc-2,fc-3 | cleanup: stale refs, code reads facts, backfill assumes, empty the allowlist |

Every card: read the spec of each service you touch first (`specs/`),
update specs in the same PR, `go test ./...` passes, one PR per card.
No secrets in facts.yaml, notes or PRs — facts are names and settings,
never keys.

---

### fc-1 — facts file and package (driver: sonnet — queued before the local-first rule, already run)

Files: `config/facts.yaml` (content as in Design, values checked against
the live system: `strata status --json` for slots, `config/runtime.yaml`
chat slot, `internal/planeassign` emails), `internal/facts/facts.go`,
`facts_test.go`, embed in the package (`//go:embed` via a copy step or
`config` package — follow how `config/models.yaml` is embedded today).
API: `Load(path) (*File, error)`, `Default() *File` (embedded, honours
`FACTS_FILE`), `(*File).Get(key) (string, bool)`, `List(key)`,
`Retired() []Retired`, `Allowed(path) bool` (glob match).
Tests: parse, unknown key, list facts, glob allow, retired.
Spec: add `specs/facts.md` (kind: cli/component per the template, or
document under an existing spec if the template has no fit) and list
it in `docs/` as the place to change shared values.
Check: `go test ./internal/facts/ ./specs/`.

### fc-2 — `assumes` and the map (driver: sonnet — queued before the local-first rule, already run)

Files: `specs/README.md` (document `assumes`), `specs/_template.md`,
the spec parser (`specs/*_test.go` / wherever front matter is parsed for
the map, `internal/dashboard` map code). Parse `assumes: [keys]`;
unknown key → test failure. Map: fact nodes in their own lane, edges
spec → fact, clicking a fact lists its value and the specs assuming it.
Seed `assumes` on the specs that obviously own these facts: engine
(brain.*), loopd (brain.slots, brain.chat_slot), plane-bridge and
dashboard (planner.default*, executor.local*), worker (planner.default,
executor.local).
Check: `go test ./specs/ ./internal/dashboard/`; open `/map` after
deploy and see the fact nodes.

### fc-3 — drift test (driver: sonnet — queued before the local-first rule, already run)

New `specs/facts_drift_test.go` implementing checks 1–4 from Design
over `git ls-files` (skip binaries, `vendor/`, `.git`). Today there are
hits; put every current hit in `config/facts-drift-allow.txt`
(`file:fact` per line, with a header comment "shrink only — fc-5 empties
this") so the test passes on landing, and fail on any **new** hit. Error
messages say exactly what to do ("read facts.Get(\"brain.model\") or
add brain.model to specs/<id>.md assumes").
Check: `go test ./specs/`; add a temp file containing `qwen3.8-27b`
locally and see it fail, then remove it.

### fc-4 — jarvis-impact and the PR rule (driver: sonnet — queued before the local-first rule, already run)

Files: `cmd/jarvis-impact/main.go` (+ test), spec `specs/jarvis-impact.md`,
install line wherever other CLIs are installed (follow `jarvis-kanban`),
`CLAUDE.md` (new short section "Before a PR: impact check"), the agent's
CLAUDE.md template if separate, `prompts/review.md` (reviewer flags a PR
with no `## Impact checked` section or an unaddressed hit),
`scripts/agent-run` PR template if it builds the body.
Output groups: specs claiming changed files; changed facts → assuming
specs; grep hits for changed fact values and removed string literals
(≥ 6 chars, max 50 hits, file:line). Tests with a temp git repo.
Check: `go test ./cmd/jarvis-impact/ ./specs/`; run it on this branch.

### fc-5 — cleanup (driver: local)

Work through `config/facts-drift-allow.txt` until it is empty and
delete it: replace stale `qwen3.8-27b` references (docs, prompts,
config comments, code) with the current fact or a facts read; code that
hard-codes a fact value (`planeassign` emails/model ids, dashboard
upload recipe, `config/runtime.yaml` slot comments, reviewplane keys)
reads `internal/facts` or is listed in the owning spec's `assumes`.
Backfill `assumes` across all specs that rely on a fact (grep the
values). Keep `config/models.yaml`'s rollback entry for qwen3.8 (it is
allowed). Split into two PRs if the diff passes ~800 lines.
Check: `go test ./...`; `jarvis-impact` clean.
