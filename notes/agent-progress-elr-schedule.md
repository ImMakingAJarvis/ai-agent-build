# Progress: schedule all remaining ELR work (job chat-1796247847-3093)

Context ~75% — resuming from this file. Recon done; execution = run /tmp/elr_schedule.py.

## Facts established
- 28 cards in docs/runtime/tasks.json (origin/main) unscheduled: m5-1..m5-6, m6-1..m6-5,
  m7-1..m7-3, m8-1..m8-6, m9-1..m9-7, l1-review-loop, l2-fix-memory, l3-architectures.
  executor_model claude-sonnet-5-5 → driver sonnet, class build.
- 4 Moshi cards on Plane ELR-138..141 (Backlog, no queue jobs), chain 138→139→140→141.
  Body = Plane item `content`. Plan: docs/moshi-voice-plan.md (untracked in tree).
- Already in queue: elr-p-1-pilot (ready, ELR-85), elr-bm-2b-crush-baseline (ready),
  elr-bm-2-baseline (waiting, STUCK mid-run — requeue), elr-m4-7b-gate-b (waiting,
  STUCK, yielded with no wake — requeue; loopd container now up 46h at 127.0.0.1:9110).
- Parked 11-26 (marked done, empty results), to requeue as v2 successors with hard
  -depends (requeue has NO -depends flag — confirmed):
  elr-bm-3-after-gate-a (after pilot + elr-bm-2-baseline), elr-bm-4-after-gate-b
  (after elr-m4-7b-gate-b), elr-bm-5-after-m5 (after m5-6), elr-bm-6-after-m6
  (after m6-5), elr-bm-7-after-m7 (after m7-3).
- M chain: fully sequential (single epic branch epics/ELR-1, serial task-runner);
  m5-1 depends on elr-m4-7b-gate-b.
- Prompt template = elr-p-1-pilot (see that job): board state → work on epics/ELR-1 →
  acceptance check → board done/Blocked → discord notify → CARD body.
- Plane raw API from Python (Go CLIs hang in 429 storms): agent.env has PLANE_URL +
  key; header X-API-KEY + User-Agent; work items at
  /api/v1/workspaces/jarvis/projects/{pid}/work-items/ (hyphen); item fetch at
  /api/v1/workspaces/jarvis/work-items/{uuid}/; comments at
  /api/v1/workspaces/jarvis/comments/?work_item={uuid}.
- ELR project id: 3f194116-af0e-4b03-86c1-a7b1ea5bddc2. Item list cached
  /tmp/elr_items.json = [seq, state, name, labels, id].
- Open question: ELR-122 (Plane Blocked) + ELR-123 (Plane Backlog) have queue jobs
  done 11-29 — script prints their last Plane comments; if comments say done, move
  card to Done (state aecb62c7...) with model-prefixed comment.

## Next steps (in order)
1. Run /tmp/elr_schedule.py — creates 28 M/L jobs + 4 Moshi jobs + 5 B-v2 successors,
   requeues gate-b + B2, prints last comments for ELR-122/123.
2. Verify: `jarvis-jobs list | grep -i elr | head -50` (short output).
3. Fix anything the script errored (id collision / no title match).
4. Decide ELR-122/123 from comments.
5. jarvis-discord notify --item ELR-1 "<summary of schedule>".
6. Append section to notes/conversations/agent-2026-12-02.md.
7. jarvis-jobs finish chat-1796247847-3093 0 — then STOP.
