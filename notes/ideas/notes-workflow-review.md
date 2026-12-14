# notes-workflow-review — stop merging notes; make persistence a dumb pipe

## What I found

The notes-persistence path is the source of a recurring incident class, not a
one-off. From the vector graph + `notes/conversations/`:

- **#106 (2026-10-29)** — 4 notes-file conflicts because notes were committed
  inside a job PR.
- **2026-11-08 (PR #196)** — introduced the current rule: notes stay in the
  working tree, persist via a *notes-only* commit on a branch rebased onto
  `origin/main`, ≤1 notes PR open, "keep all entries from both sides."
- **#203 (2026-11-09, merge 4f3baad)** — **marker contamination**: a merge
  commit resolved the `notes/agent/*` conflict *with the `<<<<<<<`/`>>>>>>>`
  markers still in the file*, so **main itself** carried conflict markers and
  became "a conflict generator for every later merge."
- **#214 / #215 (2026-11-09/10)** — **line drop + CONFLICTING**: the working
  tree went stale (lost sections that existed only on the notes branch), and a
  hand-built "union against origin/main" dropped lines; a code PR's notes files
  then conflicted with main's newer notes.
- Ongoing — "the usual conflict is `notes/conversations/agent-<date>.md` —
  every round appends to it." The conflict-sweep jobs (fix-broken-PRs, #212
  cleanup) were real queue jobs burned on notes bookkeeping.

**Root cause (one sentence):** notes live in a shared, *uncommitted* working
tree whose committed state (`origin/main`) lags behind; persisting means a
human/agent **hand-builds a union** and **resolves two-sided conflicts**, and
that manual procedure keeps failing under context pressure. The workarounds are
already written into CLAUDE.md (union-against-main, marker grep, ≤1 PR,
rebase-onto-main) — and they still produced #203 and #214. Every new incident
adds another workaround rule; that is the smell.

**Source of truth is not git.** `jarvis-notes` pushes each line into the vector
graph immediately and the 15-min reindex reads the **working tree**; the Stop
hook checks a working-tree mtime. Git persistence is only a backup/history
layer. So the git layer is doing all the pain for a job (durability) that a
dumb, conflict-free backup could do.

## Options

**A. Append-only notes branch + fast-forward-only merges (harden the in-git pipe).**
One long-lived `notes` branch. Persist = commit the *whole* working-tree note
file as a new tip commit; a script verifies the diff is append-only (a
prefix/superset of the branch tip) and, if not, does a mechanical union — no
eyeballing. Code PRs never touch `notes/` (existing rule), so the notes branch
and main touch **disjoint files**: the notes branch periodically merges
`origin/main` (always clean, no resolution) and main advances by
`git merge --ff-only`. Keep one force-updated PR.
- *Kills:* #203 (no two-sided resolution ever → markers impossible), tail
  conflicts (linear + disjoint), most #214 (mechanical verify instead of
  hand-union).
- *Keeps:* notes in the build-repo git, per-line history/blame, Nathan still
  merges a (now trivially clean) notes PR.
- *Cost/effort:* medium — a persist script + rewrite of the CLAUDE.md notes
  rules + making `system.md` append-only (it's currently edited in place, which
  breaks "pure insertions"). Residual risk: a *genuinely* stale working tree
  still needs a union step.

**B. Single-writer process (serialize note writing/persist).**
`flock` around `jarvis-notes` writes + one designated persister.
- *Kills:* concurrent-write races.
- *Does NOT kill:* the actual incidents. Rounds already run **sequentially**
  (queue shows 1 running) — #203/#214 were **state divergence** (worktree vs
  branch vs main) and **manual-resolution errors**, not concurrent writes.
- *Verdict:* complementary hardening only. Cheap to layer on A or C; not a
  standalone fix.

**C. Notes out of the build repo's git + a dumb off-box backup.**
`git rm --cached -r notes/` + gitignore. Working tree + vector graph remain the
source of truth (they already are — untracking breaks nothing: the reindex and
`jarvis-notes` read the tree, not git). Durability comes from a conflict-free
backup: a cron (single writer) tars `notes/` (1.3 MB) and force-pushes to a
private repo (or `rclone` to S3). No PRs, no merges, no conflicts, no markers,
no rebases, no unions — **the entire incident class disappears by construction.**
- *Kills:* all three classes, with zero merge step left to fail.
- *Bonus:* lets me **delete** ~4 paragraphs of notes-workaround rules from
  CLAUDE.md (union-against-main, marker grep, ≤1 notes PR, the notes-conflict
  half of the `gh-pr-wait` section) instead of maintaining them.
- *Cost:* loses notes' in-repo git history/blame (old history stays); requires
  building the backup; and it is only a wash on durability unless the backup is
  actually added.

## Recommendation

**Do C, with the backup as the non-negotiable second half.** Rationale:

1. It eliminates the class rather than reducing it. A still leaves a union +
   verify step that a stale tree can trip; C has no merge at all.
2. It matches reality — the tree + graph are already the source of truth; git
   was only ever a backup, and the "reviewable notes PR" was never a review
   channel (it's a merge chore and a CONFLICTING-PR source).
3. It stops notes from generating queue jobs (the #203/#214/#215 sweeps were
   burned work) and lets the CLAUDE.md workaround rules be deleted.
4. It is honest about durability: the backup is missing for **everything**
   today, so C forces us to build the pipe that's actually needed.

**If Nathan wants notes to stay in the build repo's history, do A instead**
(append-only branch + ff-only + mechanical append-verify), and layer B's `flock`
on the writer. A is the right in-git design; C is the more durable one.

**Related gap this surfaces (flag, don't fix here):** `~/.local/share/jarvis/`
(~8 GB: job specs/transcripts, `memory.db`, kanban, secrets) is **not in git
and has no backup** (no restic/rclone/borg/cron found). That directory is the
real record — bigger and more at risk than `notes/`. Whatever backup C adds
should cover it (or be a follow-up job of its own).

## Next steps (for whoever picks this up)

1. Decide C vs A (Nathan's call — see 08:00 digest).
2. If C: (a) `git rm --cached -r notes/` + gitignore (keep `discord-*.md`
   ignored); (b) add a single-writer backup cron (tar `notes/` → private repo
   force-push, or rclone); (c) delete the notes-workaround sections from
   `docs/agent-claude.md` / CLAUDE.md; (d) confirm the reindex + Stop hook +
   dashboard still read the working tree (they should — verify live).
3. If A: write the persist script (commit whole file, append-only verify,
   mechanical union), make `system.md` append-only, rewrite the rules.
4. Either way: add a durability job for the 8 GB `~/.local/share/jarvis/`.
