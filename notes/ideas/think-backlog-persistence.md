# think-backlog-persistence — the file is a cache over an uncommitted tail; add a safety copy, let the notes-PR carry the diff

## What I found

- `config/think-backlog.md` holds **128 entries** in the working tree, but git
  carries only the original **12** (single commit fd81475, 2026-11-18). The 116
  lines appended by ~10 refill rounds are working-tree-only.
- The claim ledger is the job store: 137 `think-*` jobs (124 consumed slugs +
  13 `think-refill-*`). Every `job.json` carries the full prompt text, so a
  consumed entry is fully recoverable from the store even if the file dies.
- Only **4 entries are unclaimed** (the newest refill tail). That is the real
  loss set of a tree reset — not "every unclaimed entry of a 120-line file".
- The loop is **self-healing under exhaustion**: reset the file to the 12
  committed entries and every one is claimed, so `scripts/think_topup.py` sees
  an empty backlog, enqueues `think-refill-<day>`, and the loop continues. A
  reset costs the 4 unclaimed entries plus one refill round — not the loop.
- Why no-commit? The `notes/**` no-commit rule exists because *many* jobs
  append the same file, so per-job commits tail-conflict across parallel PRs.
  That rationale does **not** transfer: the backlog has one writer (at most one
  refill job per day). The file is stuck between two disciplines — it lives in
  `config/` (consumed by the loop, where files are normally versioned) but is
  treated like a note.
- The same exposure covers `notes/ideas/` (100+ notes) and the conversation
  notes, and there is currently **no notes-only PR open** (6 open PRs, none
  notes) — the established persistence path is dormant. The
  `notes-workflow-review` backlog entry owns that file set; this note owns the
  backlog file.
- `~/.local/share/jarvis/` is itself in the unbacked zone (backup-audit; the
  J1 series is dep-blocked), so "the store protects it" is protection only
  against tree-level accidents, not box-level ones.

## Options

- **A. Safety copy in the top-up + document the self-heal.**
  `think_topup.py` already reads the file every 15 min; have it also copy it to
  `~/.local/share/jarvis/think-backlog.md`, and add a "Persistence" subsection
  to docs/idle-work.md (exposure, restore = one `cp` back; safe because the
  store refuses duplicate ids and skips claimed slugs). ~5 lines of Python.
  Durability then equals the data dir's.
- **B. Ride the notes-only-PR path.** Extend the existing notes-only PR
  (worktree at origin/main, small, merged promptly) to also carry the
  `config/think-backlog.md` diff. Single writer ⇒ no tail conflicts. A PR that
  lags main for days breaks nothing (self-heal above). Cost: "notes-only"
  becomes "notes + backlog", and it depends on the notes-PR habit actually
  running (currently dormant).
- **C. Dedicated backlog PR from the refill round.** The refill job (sole
  writer) commits just that file from an origin/main worktree and keeps one
  long-lived PR open. Cleaner separation than B; one extra recurring PR for
  Nathan to merge.
- **D. Store as ledger, file as cache.** Refill writes entries to the
  data dir (canonical JSONL); the repo file is regenerated. Principled, but it
  moves the exposure from the tree to an unbacked data dir — premature until
  the J1 backup lands.
- **E. Move the canonical file to the data dir (kanban pattern).** Worst
  option: loses repo discoverability for a fresh session and the GitHub view
  of what the machine is thinking about.

## Recommendation

**A now, B as the standing rule.** A is ~15 minutes and covers the realistic
failure (careless `checkout -f`, reclone, branch switch in the shared dirty
tree) with zero policy change. B is the durable rule once the notes-PR habit
is running again: the backlog diff rides the same small promptly-merged PR,
and the single-writer property makes conflicts near-impossible. Defer D until
J1 lands; if Nathan wants the backlog reviewable on its own schedule, C
swaps into B's place (same mechanism, separate PR). One-line prompt change for
B: the refill round stages `config/think-backlog.md` into the notes-only PR.
