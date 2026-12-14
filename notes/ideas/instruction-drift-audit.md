# instruction-drift-audit — 4 stale lines in the guaranteed instruction files; a token guard test + de-dup keeps them current

Audit of the two per-round instruction files — `~/.claude/CLAUDE.md`
(== `docs/agent-claude.md`, the repo source) and repo `CLAUDE.md` —
against the live stack (snapshot 2026-12-02 13:18, nvidia-smi, systemctl,
docker-compose.yml, agent.env, endpoint probes). Complements
`model-swap-knowledge-gap` (knowledge surviving a swap),
`fresh-session-brief` (first-round experience) and `docs-drift-audit`
(docs/ + specs/); this one targets the instruction files themselves.

## Verified clean (leave alone)

- Installed personal file is **byte-identical** to `docs/agent-claude.md`
  (diff exit 0) — no install drift today, unlike the stage3 brief.
- Every named doc/script/config exists (20 checked); all 16 CLIs
  (`jarvis-*`, `ghapp-token`, `plane-epic`, `gh-pr-wait`,
  `agent-run-restart`) are on PATH; secrets/memory/kanban data dirs exist.
- Units: `jarvis-engine-igpu.service` disabled (rollback path) ✓;
  `jarvis-memory-reindex.timer` disabled with the compose container doing
  the 15-min loop ✓; no `jarvis-engine` unit (docker-only brain) ✓;
  `resourced.service` active with `LISTEN_ADDR=172.17.0.1:9104` ✓.
- Endpoints: `111.1.2.27:8080/map` 200, Plane `111.1.2.222:8088` 200,
  HA `111.1.2.200/api` 401 (up, auth-gated) ✓; memory :8101 search works;
  HA MCP tools live in this session; kanban `/api/kanban/{tasks,epics}`
  routes exist; `/map` route exists; `specs_test.go` +
  `config/review.yaml merge_allow` exist; all three hooks wired in
  `.claude/settings.json`.
- Brain name Qwen3.8-27B corroborated by `docs/benchmarks/`; iGPU facts
  (3.4B Q4_K_M, 32K ctx, `/opt/jarvis-igpu` bind mount,
  `container_name: jarvis-engine-igpu`) all match compose.

## Stale lines (file → claim → live value)

1. **Repo CLAUDE.md, "Work board (Plane)"**: "currently E2E, TST, NBR, MOE,
   QDB, VCH, T2I, WBD" — live `PLANE_PROJECTS` has **19**; missing GLM,
   RCL, EVB, DRY, WRD, CTX, REV, BWT, RAC, ODO, ELR.
   `docs/work-board/NOTES.md` is worse: still says "the 8" and contains
   none of the new ids (flagged 2026-11-19 in docs-drift-audit item 12,
   still unfixed).
2. **Personal, "stable facts"**: "Holds ~18.5 GB of the 4090's 24.5 GB at
   idle → ~6 GB free" — nvidia-smi: 20074 of 24564 MiB (19.6 / 24.0 GiB)
   → ~4.4 GiB free. Both numbers off by ~1 GB.
3. **Personal, "Services:" list** omits `resourced` — the fifth active
   host systemd service and the load-bearing swap-window controller named
   in the brain-swap section. `jarvis-stack-status` omits it too, so a
   round that trusts only the snapshot never sees the controller.
4. **Personal**: "task-runner (kanban; dashboard on :8080)" — :8080 is the
   `jarvis-dashboard` container; task-runner has no listener
   (`specs/task-runner.md`: "no listener"; it executes Plane cards).
   Flagged 2026-11-19, still present.

Cheap-to-verify = verified above. Judgment-level, leave but re-check on
the cadence: helper "~13 s / ~13 tok/s", "1.5–2.7 GB free in a
conversation", "photo needs ~12 GB".

## Duplicated lines

1. The spec rule appears **3×**: repo "Service specs (required)", personal
   "Service specs — one per service, kept true", personal DoD item 6.
2. "Never commit notes/** into a job PR" is stated fully in **both** files
   (rationale twice) — the repo copy already points at the personal one.
3. The "stable facts" block duplicates the **per-round MACHINE SNAPSHOT**,
   injected live every round. It is the only part of either file that can
   be wrong while looking current — and it is (item 2).
4. The never-kill-brain rule is in personal CLAUDE.md + stage3 brief + job
   preamble — intentional redundancy for a hard invariant; keep.

## Options — the rule that keeps the load current

1. **Token guard test** (core): extend `specs_test.go` (or sibling
   `instructions_test.go` under the same `go test ./...` gate) to extract
   every backticked token from both CLAUDE.md files + the stage3
   templates in `bootstrap.sh`, and check: repo paths exist, scripts
   exist, CLIs are on PATH, compose service names are in
   docker-compose.yml, unit names are in `systemd/` or installed, port
   literals match compose/units. Fails with the stale list. ~100 lines,
   same coverage pattern the specs already use; makes stale items 1–4
   regression-detected.
2. **Install-drift check in the same test**: fail when installed
   `~/.claude/CLAUDE.md` ≠ `docs/agent-claude.md` (and stage3-*.txt ≠
   bootstrap templates). Clean today; the 64K-vs-128K stage3 incident
   (fresh-session-brief) is the failure mode it prevents. The rule it
   encodes: *instructions are repo text with a verified install* — edits
   go to the source and the same PR re-runs
   `scripts/install_claude_md.sh` / the bootstrap stage3 writes.
3. **De-dup + ownership split**: repo CLAUDE.md = repo conventions (notes,
   specs, kanban, Plane, PR gates); personal = machine/owner rules.
   Collapse the 3 spec-rule statements to one + a 2-line pointer; collapse
   the notes-commit rule to a pointer; **delete the stable-facts VRAM /
   model numbers** (the live snapshot already carries them); keep the
   rules (photo 12 GB → swap window, iGPU stays up, never kill brain).
   Plane ids: stop hard-coding the list — "see `PLANE_PROJECTS` in
   agent.env". Saves ~1–2K tokens every round for every model.
4. **One-line snapshot fix**: add `resourced` to
   `jarvis-stack-status`' service list so the window controller is visible
   in every round prompt; fix the task-runner parenthetical (stale item 4).
5. **Cadence**: re-run this think job monthly (or trigger it when a PR
   touches docker-compose.yml / systemd/ / specs/ / bootstrap.sh) for the
   judgment-level lines the mechanical guard can't reach. Note: the
   2026-11-19 docs-drift-audit recommended exactly this guard for docs/ —
   it was never built (no `scripts/docs_drift_check.sh`, nothing in
   `specs_test.go`), and the Plane list drifted by 11 ids in the
   meantime.

## Recommendation

**1 + 2 as one guard-test PR, 3 + 4 as one small de-dup/fix PR** (fixes
the four stale lines while it is in the files). The standing rule that
results: *every backticked fact in a per-round instruction file is either
checked by the go gate or lives only in the live snapshot; installed
copies are verified build artifacts; a monthly think re-checks the rest.*
Option 5's cadence is a line in the think-topup list, not code.
