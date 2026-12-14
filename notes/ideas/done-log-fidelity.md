# done-log-fidelity — the shipped log drifts: written at job-done time, never reconciled against merges

Think job 2026-12-09 (local brain). Evidence: `notes/agent/done.md` (706 lines),
job store `~/.local/share/jarvis/jobs/*/state.json` (1102 done), GitHub
`gh pr list --state merged` (327 merged PRs, repo ImMakingAJarvis/ai-agent-build).

## What I found

### 1. Coverage gap is large and widening
- Job store: 153 done jobs (Oct), 479 (Nov), 468 (Dec). done.md lines: 53 / 376 / 271.
- Dec coverage is ~58% of done jobs; Nov ~78%; Oct ~35% (Oct is partly the
  pre-seed era — the log was seeded 2026-10-28).
- Not every done job deserves a "shipped" line (think jobs, review jobs, smoke
  tests), but the gap is far bigger than the noise: ~143 merged PRs are not
  referenced anywhere in the log.

### 2. Missing merged PRs — including recent ones
- All of #1–56 (pre-seed era, understandable) plus ~85 scattered later PRs:
  #271, #272, #275, #279, #283, #296, #302, #309, #310, #311, #313, #314,
  #315, #324, **#329, #330** (the Strata cutover PRs merged 2026-12-09 —
  the most significant recent work, absent from the log).
- Root cause: the round that merged them either didn't run `jarvis-notes add
  done`, or ran it and the line went to a notes-only commit that never landed,
  or the job pushed to `epics/ELR-1` (39 "no PR" lines — the ELR convention,
  legitimate but unverifiable from GitHub).

### 3. Premature lines: PR cited as shipped while still open
- done.md:438 — "(PR #319)" plane-key; **#319 is still OPEN**. Flagged by the
  2026-12-07 weekly audit (line 706 of done.md itself!) and never fixed.
- done.md:651 — "(PR #334)" elr-membersync; OPEN.
- done.md:704 — "(PR #335, MERGEABLE)" — honestly hedged, but the log format
  has no provisional marker; a reader skims "(PR #335)" as shipped.
- done.md:705 — "(PR #336)" greet.py; OPEN.
- Contrast: lines 145/183/388 cite closed PRs #206/#79 but explicitly say
  "closed" — that's honest. The failure mode is the *unhedged* citation.
- One grep false positive: "PR #30306" is a llama.cpp upstream PR (Dory
  build), not this repo — any reconciliation must scope by repo.

### 4. The rule itself is the problem
The standing rule (CLAUDE.md "Keep notes") is: append at job end, via
`jarvis-notes add done`. But job-end happens **before merge** (Nathan merges
actively, often hours or days later), and nothing ever revisits the line. So
the log records *intent* as *shipped*. There is no reconciliation pass, no
schema (`[job-id]` tags appear only from ~Nov; 529/700 lines have them;
10 job ids appear twice, mostly legitimately — one job, multiple lines), and
no check ties a cited PR number to its merged state.

## Options

**A. Reconciliation script (recommended).** `scripts/done_log_audit.py`:
parse done.md lines, extract repo-scoped PR numbers, query
`gh pr list --state all`, join against the job store's done set; report
(1) merged PRs with no line, (2) lines citing OPEN/CLOSED PRs, (3) monthly
coverage. Fold into the weekly audit job (or think_digest) so drift is caught
in days, not flagged-and-forgotten. Deterministic, ~100 lines, no workflow
change.

**B. Provisional-marker rule.** Extend the convention: a line whose PR is not
yet merged must carry `(PR #n, open)` or `(PR #n, unmerged)`, and the weekly
audit (or the notes-only PR round) flips it to merged-with-timestamp when it
lands. Cheap honesty fix that fits the existing append-only flow; needs the
reviewer/hook to enforce or at least remind.

**C. Generate the log from evidence.** Treat job store + GitHub as the source
of truth; done.md becomes a thin curated index regenerated nightly. Most
faithful, but loses the human curation the header promises and churns the
append-only file (notes-only-PR rule makes regeneration awkward).

**D. Do nothing further.** The weekly audit already catches instances; but it
caught #319 on 12-07 and the line is still wrong on 12-10 — evidence that D
doesn't converge.

## Recommendation
**A + B, one small PR**: the audit script, plus a one-time cleanup that
annotates the four premature lines (#319, #334, #335, #336 — mark open/closed
with dates) and backfills the recent missing merged PRs (#329, #330, #324,
#315, #314, #313, #311, #310, #309, #302) with their real `mergedAt`
timestamps from GitHub, not job-done times. Skip C — the log's value is
curation; the fix is to keep curation *checkable*, not to replace it.