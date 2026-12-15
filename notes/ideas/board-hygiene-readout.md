# board-hygiene-readout — Plane workspace: 50 projects, 31 are test debris; AAB holds one scratch item

Think round 2026-11-25 (board-hygiene-readout). Live inventory of the
Plane workspace `jarvis` (111.1.2.222:8088) plus the local kanban
file store. The job brief said "8 projects plus AAB" — it is now **19
real projects and 31 test/probe projects (50 total)**.

## What I found

**Projects.** 19 real: AAB (legacy) + E2E, TST, NBR, MOE, QDB, VCH,
T2I, WBD, GLM, RCL, EVB, DRY, WRD, CTX, REV, BWT, RAC, ODO, ELR
(matches `PLANE_PROJECTS`). 31 test/probe, of which **28 are
unarchived** and visible in the workspace: b4_test×2, b5_test×8,
p3_test×4, p4_live×9, p6b_test×2, PRB probe×3 — leftovers from the
plane-epic / board-migrate live tests (11-01 → 11-23). JARVI, PA1
(admin_probe), TST are already archived. Note: `TST` is still listed
in `PLANE_PROJECTS`, so plane-bridge watches a dead test project.

**Items per state (19 real projects, 310 items):**

| Project | Items | Breakdown |
|---|---|---|
| ELR | 92 | 87 Backlog, 5 Done — by far the largest backlog |
| REV | 43 | 41 Done, 1 IP, 1 Backlog |
| EVB | 39 | 38 Done, 1 Backlog |
| ODO | 25 | 23 Backlog, 1 Blocked, 1 Done |
| WBD | 23 | 16 Done, 3 Backlog, 3 Blocked, 1 IP |
| CTX | 16 | 11 Backlog, 2 Blocked, 2 Ready, 1 Done |
| VCH | 13 | 13 Backlog |
| WRD | 13 | 13 Backlog |
| BWT | 11 | 11 "Plan review" |
| T2I | 9 | 7 Backlog, 2 Done |
| GLM | 7 | 3 Backlog, 3 Done, 1 IP |
| RAC | 6 | 4 Done, 2 Backlog |
| MOE | 5 | 5 Ready |
| RCL | 5 | 2 Done, 2 Backlog, 1 IP |
| AAB / E2E / QDB | 1 each | AAB scratch item; E2E 1 Backlog; QDB 1 Backlog |
| DRY / NBR | 0 | both archived, empty |

**Oldest In Progress.** The two oldest are the *epic items
themselves*, sitting in In Progress by construction: WBD #1 "Work
board: Plane + Plan with model" since **11-01 (24 d)** and GLM #1
"vram cache benchmarking of GLM 5.3 flash" since **11-05 (20 d)**
(GLM is otherwise 3 Done / 3 Backlog — effectively finished). Oldest
*child* item: REV #42 "12a. Compose services with no GPU" (11-20, 5 d).

**Epics with no children / unparented items.** No epic is literally
childless, but **MOE violates the board standard**: all 5 Ready items
(4 benchmark tasks + the epic item) are unparented — the epic exists,
the tasks were never linked under it. AAB, E2E, QDB each have their
single item unparented (trivial). EVB's 22 top-level items are the
epic + early plan items predating the parent standard (historical,
fine). CTX has 13 of 16 items unparented — same drift pattern, worth
a look.

**AAB leftovers.** Exactly **one item**: "P6 scratch: comment + link
test (safe to delete)" in Ready (self-labeled safe to delete).
Everything else that ever lived in AAB migrated to per-epic projects.
Closing AAB = delete that item, archive the project.

**Kanban file store** (`~/.local/share/jarvis/kanban/`): 133 tasks,
12 epics, **0 comment threads, 0 subtasks** — so no dead comment
threads and **no tasks without an epic** (clean on both axes). But:
126 tasks open, of which **113 untouched since before 11-15**; only 7
done. Two epics have zero children ("Test", "Full e2e test…"). The
epic set mirrors the Plane projects (EVB 38, WBD 23, RCL 16, VCH 12,
… REV 13), i.e. the store kept receiving new epics into November — it
is a running duplicate of the Plane board, and task-runner still
serves it on :8080. Whether it is still load-bearing or should be
frozen is a Nathan call, not something I should decide alone.

## Options / next steps

1. **Test-project sweep (recommended).** Archive the 28 unarchived
   test/probe projects (b4/b5/p3/p4/p6/PRB names), remove `TST` from
   `PLANE_PROJECTS` in `~/.config/jarvis/agent.env`, restart
   plane-bridge. One scripted pass; archive (not delete) first so
   nothing is unrecoverable.
2. **Close AAB in the same sweep.** Delete the scratch item, archive
   the AAB project, done with the legacy standard.
3. **Fix MOE (and check CTX) parent links** — set `parent` on the 4
   Ready MOE benchmark tasks to the MOE epic item (and link CTX's
   orphans if Nathan wants strictness).
4. **Epic-item state policy.** Either accept epics aging in In
   Progress (they are structural parents), or add a rule: move the
   epic item to Done when all children are Done (GLM qualifies
   today; WBD does not).
5. **Kanban store decision.** Options: (a) leave it — task-runner
   still uses it; (b) freeze it (read-only, document as historical);
   (c) migrate its 3 in-progress + 1 review tasks to Plane and
   archive the store. Needs Nathan's pick.

## Recommendation

Do 1+2+3 as one small board-sweep job (script + run + notes in the PR;
no code change to the board itself), and surface 4+5 to Nathan via
this digest as policy questions. The sweep is low-risk and removes
62% of the workspace's projects.

**How to drive Plane (for whoever does the sweep):** the v1 API keys
in `agent.env` now 401 — use the session API: GET
`/auth/get-csrf-token/`, POST `/auth/sign-in/` (form-encoded,
X-CSRFToken header, bot email/pw from `agent.env`), then
`/api/workspaces/jarvis/projects/`, `…/projects/{id}/issues/`
(paginated via `next_cursor` only while `len < total_count`; the list
carries `parent_id` but not labels), labels at
`/api/workspaces/jarvis/labels/?project_id={id}`. The `state_id`
query filter is ignored — filter client-side. Epic = work item with
the `epic` label; children are items whose `parent_id` points at it.
