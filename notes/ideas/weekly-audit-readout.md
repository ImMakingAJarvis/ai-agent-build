# weekly-audit-readout — the audits work, but nothing closes the loop: one of three was applied, and the rest re-derive the same findings every week

## What each audit actually caught

Three weekly audits exist (`notes/audits/`), all read-only, all three-bucket
(Still needed / Could use changing / Should be removed), all written by a
normal brain round via `sched-audit` (`cmd/sched-audit/main.go:88` — the
instructions end with a one-paragraph Discord notify and "a later job or
Nathan applies them").

- **11-16 (first)** — the richest: pre-EVB-27 "queue watcher" photo-window
  wording still in `~/.claude/CLAUDE.md`, `docs/brain-swap.md`,
  `docs/agent-run.md`; jarvis-memory systemd-unit wording (it is a compose
  container); ~10 stale `system.md` lines; 4 gaps in the iGPU helper brief;
  7 duplicated note lines; a 15.5 MB stray `resourced` ELF at repo root; a
  tracked `.pyc`. **Applied** — done.md 207, 2026-11-18: a manual apply round
  did the dedup, in-place updates and helper-context rewrite (PR #258), two
  days later.
- **11-23** — reel-plex memory stale (#287 merged, -5 shipped), dory memory
  path dead (`bin-dory` gone), helper brief missing the kafka family +
  `jarvis-kq` + the parity-gate rule, 7 dated one-off captures in `docs/`
  that are not runbooks, `nathan-away-week` memory expired (delete), dead
  `enqueue` pointer in the helper brief. **Not applied** (verified 12-05).
- **12-02** — 5 "resolved-but-unmarked" `system.md` entries (dual-brain,
  API-key, Discord 403, S2 orphan bench, kernel), 2 dead pointers
  (`scripts/plane-key`, `scripts/cast_audio.py`), 3 memory issues (nathan-away
  expired *again*, reel stale *again*, notes-pr pair duplicated). **Not
  applied** (verified 12-05: system.md L78/L184/L203 still unmarked; the
  nathan-away file and both notes-pr files still exist).

## The trend

1. **The apply step happened exactly once.** PR #258 was a one-off manual
   round. The instructions never create the "later job" they promise.
2. **Findings repeat instead of closing.** The same items are re-derived
   weekly: reel-plex memory (flagged 3×, still stale — reel has shipped
   TMDB/web work since), nathan-away memory (flagged for deletion 2×, still
   present), notes-pr pair, unmarked resolved entries. A large share of the
   12-02 report is a repeat of 11-23.
3. **Coverage is degrading.** 11-16 fully checked 25 memory files; 11-23, 27;
   12-02 was blocked by the context guard at 86 % and shipped a "Not checked"
   section. The scope is fixed while the corpus grows (memory is now 35 files
   — 7 more than last audit; done.md 441+ lines) in a fixed 128K window.
4. **Recommendations pile up in parallel with no shared tracking.** The
   11-27 think note `memory-index-hygiene` already proposed the 6 prune/
   refresh rules the audit's memory findings need (TTL, status-vs-provenance,
   one-home) — never landed. The 11-28 `ideas-landing-audit` found only ~7 of
   89 idea-note recommendations ever landed: "no note lifecycle exists". The
   audit is the same disease with a weekly pulse.
5. **Findings split into four classes with different right owners:**
   A. mechanical (dedup, mark RESOLVED/SUPERSEDED) — deterministic, safe;
   B. one-off removals (expired memory, dead pointers, stray artifacts);
   C. living staleness (status memories like reel-series / Nathan-away that
   go stale by design — deletion doesn't fix, needs a refresh convention);
   D. doc/runbook drift (CLAUDE.md, docs/, helper brief — the only class
   that changes agent behaviour; the PR #258 class).

## Options

- **O1 — Digest-only (status quo).** Report + one Discord paragraph; Nathan
  decides. Evidence says this is what's failing: 2 of 3 audits unapplied,
  repeats re-derived.
- **O2 — The audit queues its own apply job.** One small background job per
  week: work the Could-use-changing + Should-be-removed buckets, notes in
  the working tree (no PR for `notes/`), PR only when tracked docs/
  CLAUDE.md/scripts change (the #258 precedent). The three-bucket report is
  already the triage; note edits are low-risk. The apply round writes a
  `## Applied` section back into the report (per item: applied/skipped +
  why), and next week's instructions gain one line: *read last week's report
  first; verify each Applied item still holds*. This breaks the re-derivation
  loop and gives repeats a visible age.
- **O3 — Feed the think backlog.** Only for class-C/design findings (e.g.
  the memory TTL convention, adopting the `memory-index-hygiene` rules).
  Too coarse for mechanical edits, and the backlog already sits at 40+
  entries — mechanical audit items would drown in it.
- **O4 — One digest line.** `think_digest.py` already scans
  `notes/ideas/`; add `notes/audits/` as one line (date, bucket counts, "N
  items still open from last week"). The 08:00 DM is the one channel Nathan
  reliably reads; the audit's own end-of-round notify gets lost.
- **O5 — Fix the audit's scope.** The 86 % guard block means the audit is
  eating itself. Either split it (odd week: standing notes + conversations;
  even week: memory + pointer sweep + docs/helper) or pre-compute the
  dead-pointer sweep in a script the round runs in one command, so the model
  reads findings instead of burning context on path checks.

## Recommendation

**Queue as the primary feed (O2), digest for visibility (O4), think backlog
only for the rare design finding (O3), plus the scope fix (O5-lite).**

1. `sched-audit`'s instructions gain a fourth closing step: enqueue
   `apply-audit-<week>` (class background, priority 1) whose brief is the
   report path itself.
2. The apply round edits in place and appends `## Applied` to the report;
   the audit's next round reads last week's report first (one instruction
   line). Repeats then carry an age ("flagged 3 weeks") instead of looking
   new.
3. `think_digest.py`: one line for a new/changed audit report.
4. Class-C status memories get the `memory-index-hygiene` convention instead
   of deletion: `as of <date>` on the status line; audit marks >14 days
   stale, apply round refreshes or deletes.
5. Until that lands, ~10 small fixes from the two unapplied audits are
   pending (A1–A4 marks, 2 dead pointers, nathan-away delete, reel memory
   update, notes-pr consolidation, docs captures archive) — one apply round
   clears all of them, and the next audit (week of 12-09) will re-derive
   every one of them again unless the loop closes.
