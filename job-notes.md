# Job notes: board-outbox notfound class (improve round)

**Status**: Complete — proposal imp-20261222-24b694 posted, PR #858 open (MERGEABLE).

## Decisions made and why
- **No redelivery.** All 5 dead entries are stale/undeliverable: RVB project never
  existed, QDB-27 card is gone, PR #806 merged, PR #658 auto-closed, ELR-69 comment
  obsolete. Requeueing would just die again (notfound is permanent by design).
- **System fixes proposed, not implemented** (improve rules): fail-fast `ResolveItemRef`
  diagnostics, enqueue-time ref validation, per-entry dashboard requeue/drop →
  imp-20261222-24b694.
- **UI part applied** (bounded, low-risk): comment preview on board-outbox dead rows in
  `sections.html` — PR #858. The API already sent `comment_html`; the JS ignored it.

## Discoveries a future round needs
- The RVB-1 error `no work item "RVB-1" in project c9336196-…` — c9336196 is **AAB**.
  `ResolveItemRef` (internal/plane/plane.go:496) falls through to the default project
  when no project matches the prefix, so the error names the wrong project. Proposal
  item (1) fixes it.
- FIX-DASH caller: job `fix-dash-1797872308-c389-1` transcript ~line 4135,
  `jarvis-board comment fix-dash-1797872308-c389 …` at 2026-12-21T17:07:56Z — an errq
  fix job used its source job id as a board ref. RVB-1 ×2 are the same class (review-bot
  task slugs; RVB absent from `PLANE_PROJECTS` and from Plane's 39 projects).
- QDB project (8d3b9636) holds exactly 1 work item (seq 1) — QDB-27 deleted or never
  created. Plane v1 work-items list is workspace-scoped:
  `/api/v1/workspaces/jarvis/projects/<id>/work-items/`.
- Dashboard Dead Letters: requeue/drop are **AMQP-only**; board outbox read-only by
  design. CLI `jarvis-board outbox requeue` requeues ALL dead entries; no drop path.
- Syncer `permanent()` treats `plane.ErrNotFound` as terminal → dead-lettered without
  retry (RVB entries died ~2s after enqueue).

## Gotchas
- `job-notes.md` is tracked on main (a previous round committed it) — overwrite it.
- `strings.Cut(item, "-")` in ResolveItemRef takes the FIRST dash (`fix-dash-…` → prefix
  `fix`); `WorkItemByRef` uses `LastIndex` — they disagree on multi-dash ids.
- Node is available for `node --check` on extracted `<script>` blocks; go tests don't
  catch JS syntax errors.

## What is left
- PR #858 merge + dashboard image rebuild → verify the preview renders live (PR body
  carries NOT VERIFIED LIVE). imp-20261222-24b694 awaits approval.
- The 5 dead entries stay listed until a drop path exists (designed behaviour).