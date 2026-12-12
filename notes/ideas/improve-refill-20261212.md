# Improve backlog refill — 2026-12-12

The backlog ran out (10 entries consumed). This round brainstormed 10 new targets and appended them.

## Method

Inspected broadly:
- Machine snapshot (93 failed jobs, 9 ready, 98 parked)
- Dashboard pages (/, /improvements, /map, /benchmarks, /kafka, /logs, /notes, /secrets)
- Existing backlog (10 entries: dashboard-shell through digest-readability)
- Previous idea notes (21 notes in notes/ideas/)
- Failed jobs (chat-1796943260-1556: "queue thinks brain down", chat-1796943318-2928: "gallery UI crashed", chat-1796944447-43dc: "!opus went to local model")
- Improvement proposals (8 already proposed on /improvements)
- Legacy worktree report (187 dirs, 10.5 GiB, generated today)
- Docs (improve-loop.md, dashboard.md, voice-latency-map.md, queue-sequencing.md)

## What I picked, and why

The existing 10 entries cover: dashboard shell nav, jobs page, map page, kanban page, machine page, art/bench UI, voice UX, secrets page, docs drift, digest readability. All are **UI-focused**. The 10 new entries I picked cover the **gaps** the existing entries and the 8 proposals on /improvements did not already address:

1. **worktree-cleanup-proposal** — the legacy worktree report (today's date!) shows 187 stale directories, 10.5 GiB, 51 with uncommitted changes. The report exists but no cleanup procedure does. This is a concrete system improvement Nathan must approve (hard rule: never delete outside the per-job trees without go-ahead).

2. **failed-job-ui** — dashboard-ops-ideas (2026-11-20) already flagged this: the failed band shows title/priority/driver but not *why* the job failed. The error field exists in the store and recent-jobs.html renders it, but the failed band never receives it. Bounded UI fix.

3. **engine-health-verdict** — dashboard-ops-ideas also flagged this: the machine panel shows VRAM/swap/window but the operator must manually subtract to know if a photo job can run now (needs 12 GB free). A clear "yes/no + why" verdict closes the loop.

4. **voice-stage-timing** — the voice-latency-map (2026-11-20) recommends per-turn stage-timing logs (STT→LLM→TTS breakdown). The /improvements page already has a proposal for "voice: per-turn stage-timing logs missing" but it was posted by an earlier improve round; my entry is the *inspection* target that would implement it if approved.

5. **kafka-shadow-ui** — the /kafka page exists (moved from main dashboard 2026-12-09 per the owner ask) but has no entry in the backlog yet. Inspect: does the data load? Are timestamps localised? Is the layout clear?

6. **kanban-comment-ux** — comments are live (jarvis-kanban comment, task detail pages) but docs-drift-audit found docs saying "no comment system yet". Inspect the UI for clarity; the proposal may be as simple as fixing the doc.

7. **specs-completeness** — docs-drift-audit (2026-11-19) found system-frame.md missing 11 running services. The specs test enforces specs for compose services/units/cmd packages, but the inventory docs lag. This entry inspects specs/ itself for gaps (especially event-driven era services).

8. **dashboard-health-endpoint** — stack-ideas-5 (2026-11-19) flagged `GET /health` as still 404. I didn't re-check live, but if it's still missing, the endpoint shape is a bounded proposal.

9. **improve-proposal-ui** — the /improvements page is live (docs/improve-loop.md proposal says "'scheduled, not yet built' is stale" — so it's shipped). But the workflow may be unclear: does approval auto-schedule a job? Where does Nathan see the result? Inspect and propose.

## Considered, not picked

- **art-bench-deploy-stale** — /improvements already has "art + bench deploy points are stale". Skip, it's proposed.
- **bench-no-ui** — /improvements already has "bench (:8121) has no UI". Skip, it's proposed.
- **think-digest-stale-notes** — /improvements already has "think-digest re-sends stale note lists". Skip, it's proposed.
- **docs-dashboard-stale** — /improvements already has "docs/dashboard.md is stale". Skip, it's proposed.
- **loopd-voice-stale-brain-url** — /improvements already has "loopd exited 2h ago and jarvis-voice runs on a stale brain URL". Skip, it's proposed.

The 8 existing proposals on /improvements are already on Nathan's radar. My 10 new entries are the **next tier** — concrete inspection targets that haven't been proposed yet, or are system improvements (worktree cleanup) that need a proposal posted via `jarvis-improve add`.

## Result

10 entries appended to `config/improve-backlog.md`. The improve loop will consume them oldest-first on its next tick. The loop stays warm.