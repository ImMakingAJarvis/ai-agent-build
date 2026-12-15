# jarvis-state-dir-map — ownership map for ~/.local/share/jarvis/

Think job 2026-12-09. Premise checked: the job text said "most have no
owner" — **that turned out to be mostly wrong**. Grepping `origin/main`
found a code owner for almost every dir named in the job (artifacts,
board-outbox, plans, nobrakes, migrated.txt). Only the two `e2e-*`
fixture dirs and `benchmarks.csv` are genuinely unowned. The real problem
is that the ownership lives scattered across `cmd/`, `internal/` and
commit history, so nothing tells a fresh model (or Nathan) what the
store is. The map below is that record.

## The map (verified 2026-12-09; sizes via du, freshness via mtime)

| Dir / file | Size | Last touch | Writer | Reader | Status |
|---|---|---|---|---|---|
| `jobs/` + `jobs.jsonl` | 16G + 51M | today | agentjob store (`internal/agentjob`), agent-run/loopd | `jarvis-jobs`, dashboard | live, dominant |
| `workspaces/` | 2.0G (37 task dirs) | today | **loopd** per-task worktrees (ELR-104, `cmd/loopd/main.go:330`) | task workers | live, no GC found |
| `memory/` | 759M | today | jarvis-memory service (SQLite + snapshots) | `/search`, reindex container | live |
| `artifacts/` | 51M (425 entries) | today | capability workers (`internal/capworker` default `OutDirBase`; image-gen, audio-transcribe, image-describe, bench-worker, cap-echo) | requester via Result artifacts | live; nothing >30d old |
| `photos/` | 13M (64 files) | Dec 8 | `internal/photo` (jarvis-photo executor, `PromptSubdir`) | art gallery / bench | live-ish |
| `kanban/` | 612K | today | task-runner file store | dashboard `/api/kanban` | live |
| `plans/` | 244K (8 plans) | Nov 23 | dashboard plans state (`internal/dashboard/plans.go:61`) | dashboard | semi-stale |
| `plane-bridge/` | 236K | Nov 29 | `cmd/plane-bridge` `events.jsonl` (webhook log) | plane-bridge, debugging | semi-stale |
| `kshadow/` | 204K | today | `internal/kshadow` + `cmd/jarvis-kq` parity state | jarvis-kq | live |
| `inbox/` | 52K | today | mailboxes (`internal/inbox`) | `jarvis-mq inbox` | live (own audit job) |
| `secrets/` | 32K (0700) | — | `internal/secrets` via `jarvis-secrets` | local read only | live |
| `board-outbox/` | 20K (1 pending + syncer.lock) | Nov 30-ish | `internal/boardoutbox/outbox.go:118`, plane-bridge Syncer | plane-bridge drains to Plane | live |
| `token-ledger/` | 8K | today | token-ledger container | dashboard | live |
| `listeners/` | 8K | Dec 6 | switchboard listeners | — | live (own audit job) |
| `suspended-models/` | 4K (empty) | Dec 8 | agentjob suspended-model marker (ELR M6.2b, commit `cc2e3fc`) | agentjob | live, empty = nothing suspended |
| `nobrakes/` | 4K | Nov 4 | `internal/nobrakes/audit.go:53` `audit.jsonl` | nobrakes audit | **empty file** — nightly audit never wrote? |
| `bench/` | 172K (`bench.db`, `moe-128k/`) | Nov 20 / moe Dec 7 | bench-worker, moe-128k scripts | reports | semi-stale |
| `e2e-audio-transcribe/` | 6.3M | Nov 10 | **nobody** — hand-copied E2E fixtures (note 2026-11-09) | manual tests only | stale |
| `e2e-image-describe/` | 5.2M | Nov 9 | **nobody** — same | manual tests only | stale |
| `migrated.txt` | 139B | Oct 21 | `cmd/jarvis-migrate/main.go:40` (one-shot ledger, 32 ids) | jarvis-migrate only | done; keep as record |
| `benchmarks.csv` | 251B | Oct 21 | **nobody** — superseded by `bench/bench.db` | — | stale |
| `fix-memory.json` | 315B | today | loopd fix-memory store (ELR L2-5, `7096ffc`) | loopd deps | live |
| `loop.lock` | 23B | today | agent-run loop | agent-run | live |

Distinct from: listener-cleanup-audit (`listeners/`),
mailbox-staleness-audit (`inbox/`), disk-budget (sizes/retention).

## Findings

1. **Ownership is real but undiscoverable.** Every "unowned" dir named in
   the job has an owner in code; only `e2e-*` and `benchmarks.csv` don't.
   A model swap doesn't lose data, it loses the *map* — that's the gap.
2. **`workspaces/` (2.0G) has no GC.** 37 task worktrees, loopd-created.
   Overlaps disk-budget's territory but the owner is loopd/ELR-104.
3. **`nobrakes/audit.jsonl` is empty** since Nov 4 — the nightly nobrakes
   audit either never ran or writes elsewhere. Worth a check, not urgent.
4. **11.5M of dead fixtures** (`e2e-*`) + `benchmarks.csv` are safe to
   archive/delete; nothing in the repo references them except a note.
5. **`artifacts/` is healthy** (nothing >30d old) but unbounded — 425
   entries and growing with every capability run.

## Options

- **A. Document-only**: keep this table as `docs/state-dirs.md`, link from
  `specs/README.md`. Zero code, fixes discoverability.
- **B. Document + in-store README**: A, plus a generated
  `~/.local/share/jarvis/README.md` (one paragraph per dir) so anyone who
  `ls`es the store sees the map where they look. Still no code.
- **C. B + audit script**: `scripts/state-dir-audit` lists dirs not in the
  registry and exits non-zero; run from the 08:00 digest or a weekly job.
  Catches the next orphaned dir before it becomes a mystery.
- **D. Full lifecycle pass**: C plus retention — artifacts TTL in
  capworker or a nightly prune, workspaces GC in loopd, delete the stale
  fixtures. Biggest win for disk, biggest blast radius; overlaps
  disk-budget job.

## Recommendation

**B now, C when convenient, D folded into disk-budget.** The stated goal
is legibility after a model swap — that's a documentation problem, and B
solves it with no risk. The fixture cleanup (finding 4) is a 2-minute
`mv` to an archive dir if Nathan approves; don't delete unilaterally.
Skip building a separate retention mechanism (D) — disk-budget already
owns sizes, and this note hands it findings 2 and 5.