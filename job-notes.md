# Job notes: board-outbox notfound class (improve round)

**Status**: Complete — proposal imp-20261222-24b694 posted, PR #858 open (MERGEABLE).

## Decisions made and why
- **No redelivery.** All 5 dead entries are stale/undeliverable: RVB project never existed,
  QDB-27 card is gone, PR #806 merged, PR #658 auto-closed, ELR-69 comment obsolete.
  Requeueing them would just die again (notfound is permanent by design in the syncer).
- **System fixes proposed, not implemented** (improve rules): fail-fast `ResolveItemRef`
  diagnostics, enqueue-time ref validation in `jarvis-board`, per-entry dashboard
  requeue/drop → `jarvis-improve add` imp-20261222-24b694.
- **UI part applied** (bounded, low-risk): comment preview on board-outbox dead rows in
  `sections.html` — PR #858. The API already sent `comment_html`; the JS ignored it.

## Discoveries a future round needs
- The RVB-1 error `no work item "RVB-1" in project c9336196-…` — c9336196 is **AAB**.
  `ResolveItemRef` (internal/plane/plane.go:496) falls through to the default project when
  no project matches the prefix; the error then names the wrong project. Root cause of the
  confusion, fixed by proposal item (1).
- FIX-DASH caller: job `fix-dash-1797872308-c389-1` transcript line ~4135,
  `jarvis-board comment fix-dash-1797872308-c389 …` at 2026-12-21T17:07:56Z — errq fix
  job used its source job id as a board ref. RVB-1 ×2 are the same class (review-bot task
  slugs, epic never had a Plane project; RVB is absent from `PLANE_PROJECTS` and Plane).
- QDB project (8d3b9636) holds exactly 1 work item (seq 1) — QDB-27 was deleted or never
  created. Plane v1 work-items list is workspace-scoped:
  `/api/v1/workspaces/jarvis/projects/<id>/work-items/`.
- Dashboard Dead Letters: requeue/drop buttons are **AMQP-only** (`/api/dead-letters/…`);
  board outbox is read-only by design (board-outbox-retry-audit). CLI `jarvis-board outbox
  requeue` requeues ALL dead entries; there is no drop path anywhere.
- Syncer: `permanent()` treats `plane.ErrNotFound` as terminal → dead-lettered without
  retry (RVB entries died ~2s after enqueue).

## Gotchas
- `job-notes.md` is tracked on main (previous round committed it) — overwrite, don't
  create a second file.
- `strings.Cut(item, "-")` in ResolveItemRef takes the FIRST dash: `fix-dash-…` gets
  prefix `fix`; `WorkItemByRef` uses `LastIndex` — the two disagree on multi-dash ids.
- Node is available for `node --check` on extracted `<script>` blocks; go tests don't
  catch JS syntax errors.

## What is left
- PR #858 merge + dashboard image rebuild → verify the preview renders live (PR body
  carries NOT VERIFIED LIVE).
- imp-20261222-24b694 awaits approval; if approved, the planner implements items (1)-(4).
- The 5 dead entries stay listed until a drop path exists (designed behaviour).