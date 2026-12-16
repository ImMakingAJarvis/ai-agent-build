---
id: facts
name: Shared facts
summary: One file of named values several services rely on, with retired old values.
group: plumbing
kind: cli
status: active
binaries: [config/facts.yaml, config/facts.go, config/facts-drift-allow.txt, specs/facts_drift_test.go]
docs: [docs/shared-facts.md]
---

## Purpose

`config/facts.yaml` holds the values more than one service repeats (the
brain model, slot counts, the planner and executor identities) so a change
is made in one place. It also lists `retired:` old values that must not
appear in active files and an `allow:` list of files that may spell a value
literally. `internal/facts` reads it. Plan: Shared facts (Nathan, 2026-12-12).
Specs list the facts they rely on in `assumes:` (fc-2); `go test ./specs/` fails
on a key this file lacks, and `/map` draws each fact as a node in a "Shared
facts" lane with an edge from every assuming spec. The drift test and
`jarvis-impact` come in later cards.

## Interfaces

Go package `internal/facts`:

- `Load(path) (*File, error)`; `Default() *File` — the copy embedded from
  `config/facts.go`, or the file named by `FACTS_FILE` when set and readable.
- `(*File).Get(key) (string, bool)` — scalar facts; `Int(key)`; `List(key)`
  for list facts (a scalar is a one-item list).
- `(*File).Retired() []Retired`; `(*File).Allowed(path) bool` — glob match
  on repo-relative paths (`*` stays in a segment, `**` crosses `/`).

## Configuration

- `FACTS_FILE` — optional path overriding the embedded facts. Not set in
  compose today.
- Facts are names and settings, never keys or tokens.

## Data

- `config/facts.yaml`, embedded into binaries at build time (a change needs
  a rebuild of every binary that reads facts, or `FACTS_FILE`).

## Deploy

Nothing runs on its own. A binary that imports `internal/facts` picks up a
changed value when it is rebuilt and restarted with its own deploy command.

## Drift test

`specs/facts_drift_test.go` (part of `go test ./specs/`) over `git ls-files`:
a retired value in any file outside `allow`; a fact value (≥ 6 chars)
spelled in `.go/.yaml/.yml/.md/.sh`/`prompts/` outside `allow` and outside a
spec that assumes it; a package calling `facts.Get("x")` whose owning spec
(cmd/<x> via `binaries`, else a spec naming the package path) lacks `x` in
`assumes`. Current hits are `file:fact` lines in
`config/facts-drift-allow.txt` (retired: `file:retired:<value>`); the list
only shrinks — a stale line fails too, and fc-5 empties it.

A fact whose value is a short common string (a model name, an owner id)
drifts widely: when `planner.default` took the brain's model name (649024d,
2026-12-13) every file already spelling that string — doc prose, comments,
test fixtures — became a hit at once, and the `users` fact does the same for
the default owner id in comments. Those are not runtime consumers of the
fact, so the resolution is an allowlist entry (`file:fact`), not `facts.Get`
(a comment cannot call it) and not `assumes` (that would claim the spec
consumes the fact at runtime). The 2026-12-14 pass re-listed those literals
so the gate is green; a 2026-12-15 pass added the `users` hits the multi-user
chat, resourced and postgres work brought in (default-owner comments, test
fixtures, the owner-named postgres LOGIN role, spec prose). The list still
only shrinks on future changes.

## Verify live

    go test ./internal/facts/ ./specs/

## Failure modes

- Bad `FACTS_FILE`: `Default()` logs to stderr and uses the embedded copy.
- `brain.slots` is the engine's total (4 on 2026-12-12); loopd uses only
  slots `[0, 1]` (`config/runtime.yaml`) — the two are different facts.
