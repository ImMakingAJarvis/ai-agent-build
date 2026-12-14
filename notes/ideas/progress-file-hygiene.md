# progress-file-hygiene — five orphan agent-progress files, all from done jobs; point the context-guard nudge at the conversation note instead

Think job, 2026-12-05. Scope: inventory `notes/agent-progress-*.md`, find their
consumers, propose a lifecycle rule.

## What I found

**The five files** (all in `notes/`, all untracked in git, all owned by jobs
that are now **done** — verified with `jarvis-jobs show`):

| File (mtime) | Owning job | Job status | Content |
|---|---|---|---|
| `agent-progress-4739.md` (11-28) | `chat-1795918219-4739` — "think jobs shouldn't take over" | done, PR #304 | Diagnosis of stalled `waiting` jobs (failed switchboard wakes), root-cause candidates, 5 "remaining steps" with step 1 still "NOT DONE YET" |
| `agent-progress-elr-schedule.md` (12-02) | `chat-1796247847-3093` — "schedule all remaining ELR work" | done, PR #28 | Recon fact sheet (28 unscheduled cards, Plane API facts, `/tmp/elr_schedule.py` plan) + 7 next steps — all since executed |
| `agent-progress-elr-m6-5.md` (12-02) | `elr-m6-5-devices-poststeps` | done | Design of the 9-card m6-5a..i split + 11 exact next steps |
| `agent-progress-elr-m9-1.md` (12-03) | `elr-m9-1-plugin-contract` | done | 5 lines: board moved, 6-card split designed, one NEXT line |
| `agent-progress-elr-m9-5.md` (12-03) | `elr-m9-5-mcp` | done | All 8 checklist items `[x]` + the 10 sub-cards — a completion report, not progress |

Naming used three different ad hoc conventions: last-4 of the job id
(`4739`), an invented slug matching nothing (`elr-schedule`; the job id is
`chat-1796247847-3093`), and card slugs that don't equal job ids
(`elr-m6-5` vs `elr-m6-5-devices-poststeps`). Two of the five can't be mapped
back to a job without guessing.

**Nothing consumes them.** A repo-wide grep for `agent-progress` across
`*.go`, `*.sh`, `*.py`, `*.md` hits only the think-backlog entry and the
refill note. No script reads or writes them; round prompts don't inject them;
the resume path (CONTINUATION block from `jarvis-jobs yield
--in-flight/--next`) doesn't look at them. The vector graph *may* index them
as repo-doc (`scripts/memory_service.py:427` walks every `.md` under the
repo), but a test search for distinctive phrases from the files returned
`notes/agent/done.md` and job transcripts instead — they are not a reliable
recall channel. Being untracked, they also never enter the notes-only PR:
they live and die in the working tree, invisible to everything.

**Why they exist:** the context guard's trim tier (75%,
`scripts/context-guard-hook.sh:106`, `docs/context-window.md`) says
"Write your progress to `notes/` now … so a fresh conversation can resume" —
no filename, no location, no lifetime. Each round invents
`agent-progress-<something>.md`. The nudge duplicates channels the stack
already enforces:

1. **Yield continuation** (`jarvis-jobs yield --note/--in-flight/--next`) →
   CONTINUATION block in the next round's prompt — the canonical resume for
   a waiting job.
2. **`notes/conversations/agent-<date>.md`** — enforced by the Stop hook
   (`scripts/notes-stop-hook.sh`); the hard-tier (85%) block message already
   says "the next round resumes from the notes".
3. **Job state files + transcript** — indexed by the memory service
   (`jobs` source), so "what did we do in job X" is already answerable from
   the graph.

The progress file is a fourth, unread copy of what 1–3 already carry —
insurance against mid-round compaction that no round has ever needed to
read back.

## Options

- **A. Delete the five + name the destination in the nudge (recommended).**
  All five jobs are done and their content is already in the shipped
  artifacts: the m6-5/m9-1/m9-5 card designs live in
  `docs/runtime/tasks.json` on `epics/ELR-1` (source of truth), the 4739
  diagnosis shipped as PR #304, the elr-schedule facts became the queue
  itself. `rm` the five files; edit the guard's trim message and the
  `docs/context-window.md` tier table to name the exact destination:
  "append a `## HH:MM progress` section to
  `notes/conversations/agent-$(date +%F).md` — the Stop hook already requires
  it and the next round reads it." Zero new file kinds; one canonical
  location the existing hook and graph already cover.
- **B. Keep them, formalize name + archive on job finish.**
  `notes/agent-progress-<job-id>.md` (full `$JARVIS_JOB_ID`, no truncation);
  a Stop-hook or notes-sweep step moves it to
  `notes/archive/agent-progress/` when `jarvis-jobs show <id>` reports done.
  Keeps a human-readable history at the cost of a second resume channel
  nothing reads, and a second thing to keep in sync.
- **C. One disposable per-job file, explicit lifetime.** If the real fear is
  mid-round compaction (a fresh conversation *inside* one job, before any
  yield or stop hook fired), allow `notes/agent-progress-$JARVIS_JOB_ID.md`
  — one per job, overwritten each round, deleted at job finish. The guard
  message names the exact path so the file is findable by construction.
- **D. Auto-cleanup sweep.** A one-off (or think) job that scans
  `notes/agent-progress-*.md`, maps each to its job, archives the done
  ones. Subsumed by the lifecycle rule in A–C; not worth standing alone.

## Recommendation

**A, with C as the safety valve.** Delete the five orphans, and change the
guard's nudge to name the conversation-note file as the progress
destination — the hard tier already says "resume from the notes"; make the
trim tier consistent. If a round still wants a scratchpad at 85%+ (no yield
target, round ending anyway), the guard message may name
`notes/agent-progress-$JARVIS_JOB_ID.md`; the lifetime rule is:

> A progress file, when one is written, is named by the **full job id**,
> born at the trim tier, and deleted when the job finishes (Stop hook or
> the notes-only sweep). The canonical resumes are, in order: the yield
> continuation, then `notes/conversations/agent-<date>.md` — never an ad
> hoc file.

Concrete next step (real job, if Nathan approves): one small PR —
`scripts/context-guard-hook.sh` + `docs/context-window.md` message/tier
edits, `rm` the five files, and a Stop-hook line that removes
`notes/agent-progress-$JARVIS_JOB_ID.md` when the job is done. Update
`specs/` if the hook's behavior is spec'd there.
