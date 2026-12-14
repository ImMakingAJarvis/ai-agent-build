# note-index-coverage — 83% of notes/ is invisible to search, and the obvious fix just became 106× worse

**Scope.** Per-note-class coverage of `notes/` in the vector graph — what is
indexed, what is not, and the rule that would keep every durable note findable.
Distinct from `memory-service-readout` (service stats) and `knowledge-store-roles`
(who owns which fact). Builds on `memory-graph-check`, which found the freeze but
sized the fix when the repo held two worktrees.

## What is actually indexed

`GET /stats` at 2026-12-09 22:20 local: **4,701 docs / 331,222 chunks**, last
reindex `2026-12-10T06:17:06Z`. By source:

| source | docs | what it is |
|---|---|---|
| `jobs` | 2,842 | job dirs — spec, state, transcript, raw bytes |
| `job` | 1,576 | a second job store's dirs (`avatar-*`, `bench-*`) |
| `kanban` | 145 | epics, tasks, comments |
| `repo-doc` | **136** | the only source that can hold a note file |
| `queue` | 2 | pending snapshot + current job |

94% of the graph is job transcripts. `repo-doc` — the source every `notes/` file
would live in — holds 136 docs and has not grown from a scan since 2026-11-12.

**Why it is frozen** (confirmed from inside the container, not inferred):
`memory` and `memory-reindex` mount only `/opt/jarvis-memory` and
`~/.local/share/jarvis`. `docker exec jarvis-memory ls
/home/agent/ai-agent-build` → *No such file or directory*. So
`index_repo_docs` walks nothing, and the prune guard in `reindex()`
(`if keep is not None and keep`) deliberately refuses to drop what a fuller
environment indexed. The reindex log says it plainly, every 15 minutes:
`repo-doc: docs=136, new_or_changed=0, stale_removed=0`.

The systemd timer is `disabled`/`inactive`; the compose loop (`sleep 900`) is the
live reindexer. **`repo-doc` therefore only grows when a host-side `jarvis-notes
add` pushes that one file explicitly.** It is a push log wearing an indexer's name.

## Per-note-class coverage

260 `.md`/`.txt` files under `notes/` (after the indexer's `chat-prompt*`/`stage*`
filter); **43 indexed, 217 invisible — 83.5%**:

| class | on disk | indexed | invisible | how it gets in |
|---|---|---|---|---|
| `notes/agent/` | 4 | 4 | 0 | `jarvis-notes add` pushes ✓ |
| `notes/conversations/` | 85 | 36 | **49** | only days a note push touched |
| `notes/ideas/` | 157 | **0** | **157** | nothing ever pushes them |
| `notes/audits/` | 4 | **0** | **4** | nothing |
| `notes/*.md` (root progress) | 7 | 0 | 7 | nothing |
| `notes/archive`, `art`, `kanban` | 3 | 3 | 0 | indexed once, pre-freeze |
| `notes/samples/` | 2 | 0 | 2 | extension filter (`.json`) |

`notes/ideas/` is the whole think-job corpus — 157 files, 62 of them think-job
readouts — and **not one is searchable**. Coverage is not proportional to value:
the class most written per round has the worst coverage of any.

Outside `notes/`, the same freeze costs 16 of 95 `docs/` files, including
`docs/idle-work.md` (the doc this job's own workflow cites), `docs/context-window.md`
and `docs/render-network.md`. All are small, so the 256 KB `DOC_CAP` is not the
reason — they were simply never pushed.

## Spot-checks (the job's step 1, run before any grep)

Searching the exact topic of `notes/ideas/ask-vs-queue-gap.md`:

```
0.574 jobs  think-ask-vs-queue-gap/job.json
0.565 job   think-capability-usage-readout/output.txt
0.543 job   chat-1793070032-58c0/output.txt
```

The note never appears. Same shape for the audits: a backup-audit query returns
`think-backup-audit/job.json` and its transcript, never `notes/audits/audit-2026-12-07.md`.

**This is the sharpest form of the problem.** The *raw transcript of the job that
wrote the note* is indexed and ranks; the *distilled note* is not. So search returns
the 40 KB of raw rounds instead of the 4 KB conclusion — and a note edited after
the job finished is unreachable even though the job it came from is findable.
Recall is inverted: you can always find the mess, never the summary.

## Duplicates of docs/? None.

- 0 byte-identical files across `notes/` and `docs/` (md5 over all `.md`/`.txt`).
- 0 basename overlap between the 157 `notes/ideas/` files and `docs/`.

So `notes/ideas/` is not a stale copy of `docs/` — promoting a good idea into
`docs/` would create the first real duplicate, and nothing today prevents it.
The duplication that *does* exist is the transcript-vs-note pair above, plus 4,418
job docs that mostly restate each other.

## The fix just got 106× more dangerous

`memory-graph-check`'s option A (mount the repo `:ro` into both memory containers,
extend the exclusion from `.worktrees` to any `.wt*` prefix) is still the right
shape, but its sizing is badly stale. It said "two live worktrees … without this,
docs triple" and estimated a first pass of ~1,700 files. Today:

- **172 `.wt-*` worktree dirs**; 22,687 of their `.md`/`.txt` files within depth 3.
- Real repo, excluding every worktree: **435** `.md`/`.txt` files.
- Naive mount + reindex with today's exclusion list: **46,155** files.

That is **106×**, not 3×. Forget the one-line exclusion and the first pass tries to
embed ~1.8M chunks instead of ~18k — hours of CPU, a DB several times its current
size, and a search space where every fact appears in 100 near-identical copies.
The failure mode flipped from "mild bloat" to "unusable index", and it is silent:
`reindex()` catches per-source exceptions and only logs them.

The 172 worktrees are themselves debris (cf. `board-hygiene-readout`): they are
checkout copies of branches, most long merged. Cleaning them is the cheapest way to
make the mount safe, and it is independent of the index question.

## Options

- **A. Mount the repo `:ro` + fix the exclusion** (as `memory-graph-check` proposed,
  but with the worktree count corrected). One compose line on `memory` and
  `memory-reindex`, one exclusion change, `compose build memory && up -d memory
  memory-reindex`. Restores a real periodic scan; `repo-doc` goes 136 → ~435 and
  every class above becomes covered automatically.
- **A′. Mount + prune the worktrees first.** A, after `git worktree remove` on the
  stale `.wt-*` dirs. Same end state, smaller first pass, and removes 22.7k files
  of noise from every future `find`/grep the agent runs. **Preferred sequencing.**
- **B. Push-on-write instead of mount.** Extend `jarvis-notes` to push any durable
  note class on write. No container change, no worktree risk — but it only covers
  files written *after* the change, so the 217 existing files stay invisible unless
  backfilled by a one-off host-side loop (which is option A running on the host,
  with the same exclusion hazard).
- **C. Coverage rule, so this cannot silently regress.** A `jarvis-memory coverage`
  subcommand (or a `./specs`-style test) that walks the durable note classes,
  diffs them against `repo-doc` paths in the DB, and prints the invisible count
  per class — failing when a class drops to 0. Today nothing would have caught a
  month-long freeze; the reindex container has logged 4,132 passes since
  2026-10-28, each one printing `repo-doc … new_or_changed=0`, and nobody read
  any of them. Cheapest durable win, and the piece no sibling note covers.
- **D. Backfill once, then rely on C.** A one-off host-side pass over the 217
  invisible files (`POST /index` per file, honouring the exclusion list) so the
  existing corpus becomes findable regardless of whether A lands.

## Recommendation

**A′ + C, with D as the immediate stopgap.**

Order matters: prune the worktrees (A′) *before* mounting, because the mount is
only safe once the exclusion has something to exclude — and the prune is worth
doing on its own merits. Then add the coverage check (C) in the same change, so
the fix is verified by a mechanism rather than by a think note; re-running it is
how you know `repo-doc` moved from 136 to ~435.

D first if the compose change slips: a host-side backfill makes the 157 idea files
and 4 audits searchable today, which is the actual pain — `memory-graph-check`
measured 0 clean hits out of 10 real questions, and the ideas corpus is where the
rounds' conclusions live.

Do not do B alone. Push-on-write without a coverage check reproduces the exact
failure this note documents: a class that looks handled because its writes are
indexed, while the corpus that already exists stays invisible.

**Verification for whoever picks this up:** after the change, re-run the three
spot-checks above and expect `notes/ideas/ask-vs-queue-gap.md`,
`notes/audits/audit-2026-12-07.md` and `docs/idle-work.md` to appear in their own
results — not just the job transcripts that produced them.