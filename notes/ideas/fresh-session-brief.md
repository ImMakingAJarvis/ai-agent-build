# fresh-session-brief — the first five minutes spend on prior-round state, not machine layout — and the guaranteed text is installed, so it can drift

Complements `model-swap-knowledge-gap.md` (which audits *knowledge* that
survives or dies in a swap). This audits the *first-round experience*: what
a brand-new session re-derives, where each piece lives, and the one file
that closes the gap.

## Evidence

**Guaranteed context anatomy** (`internal/agentjob/run.go:509`):
brief → MACHINE SNAPSHOT → CAPABILITIES → MAILBOX → job header +
CONTINUATION (woken rounds only) → job text. On top, the harness adds the
repo `CLAUDE.md` (152 lines), `~/.claude/CLAUDE.md`
(`docs/agent-claude.md`, 466 lines) and the memory index. Measured cost:
median 26.2K tokens at session start, before any work
(`notes/ideas/round-context-budget.md`).

**The brief is installed text, and it is stale (verified).**
`run.go:281` reads `~/.config/jarvis/stage3-<driver>.txt`; the brain's
driver is `local`, so its brief is `stage3-local.txt` — dated **Nov 5**,
saying "the window is **64K** tokens". The repo source (`bootstrap.sh:446`,
which writes it at line 499) now says **128K**. bootstrap.sh was edited and
not re-run. The other installed briefs are just as old (sonnet Nov 5, opus
Nov 8, igpu Nov 21). Same drift class applies to `~/.claude/CLAUDE.md`
(installed from `docs/agent-claude.md` by `scripts/install_claude_md.sh`).
"Guaranteed in every round" ≠ "true": the guarantee is on *installed
copies*, and nothing checks them against the repo.

**Empirical first five minutes** (a model that never saw this box:
sonnet-5.5 on `plan-glm53-flash-vram-sweep-...-4`, 2026-11-10, round
completed successfully — `~/.local/share/jarvis/jobs/.../transcript.txt`):
- 12:06:14 first command: check for existing work (branch, worktrees, docs,
  `gh pr list --search glm`) — followed the rule, zero layout discovery
  (the snapshot did its job).
- 12:06:16-22: set up worktree, read the prior benchmark docs, `cd` into a
  worktree left by an earlier round, set kanban status via raw REST curl
  (not `jarvis-kanban`).
- 12:06:24-51: **re-derived the previous round's state** — probed two
  specific PIDs and engine port 11436 (the job's transient `ft serve` GLM
  engine, invisible to the snapshot), killed the stale ones (plain kill,
  then `kill -9` when it didn't take), relaunched the engine via an ftvenv
  PATH and model path it recovered from prior state/memory.
- 12:08:23: 4-minute wait for model load.
Pattern: machine layout cost nothing; *prior-round state* (worktrees, PIDs,
ports, model paths, earlier decisions) ate the first ~40 s and carried real
risk (stale PID → `kill -9`). It self-corrected — but that was a model
with the full memory index; a model that doesn't recall will not.

## Where each piece actually lives

| Fresh round re-derives | Where it lives | Guaranteed? |
|---|---|---|
| Machine layout, engines, VRAM, queue | snapshot in prompt | yes (live) |
| Identity, git/discord/reboot rules, "never kill brain" | `stage3-<driver>.txt` (installed from bootstrap.sh) | **no — drifts (64K proof)** |
| Notes/specs/kanban/Plane conventions | repo `CLAUDE.md` | yes |
| Standing rules, `jarvis-*` docs, HA, secrets, context guard | `~/.claude/CLAUDE.md` (installed from `docs/agent-claude.md`) | **no — same drift class** |
| Recurring gotchas (UTC logs, gh 401, silent Discord notify, owner-msg hook, conflict markers, fast merges) | 24 memory files, not in repo | index only — recall-dependent (the promotion set) |
| **Prior-round state of the job** (worktree, PIDs, model path, decisions) | `~/.local/share/jarvis/jobs/<id>/` state+transcript, day's conversation note, memory | **no — CONTINUATION block exists only for woken rounds** |
| Open/merged PRs | `gh pr list` (command in brief, state re-derived) | no |
| CLI flag surface | `--help` + per-tool `specs/` | documented, scattered |

## What the promotion set does not cover

The model-swap note's 6 gotchas close the *knowledge* gap. The first-round
experience adds two more:
- **G1 prior-round state**: a *new* session inheriting an in-flight job has
  no continuation digest — it reconstructs from state files/memory, as the
  sample did. Works, but it is the slowest, riskiest part of the first
  five minutes.
- **G2 installed-text drift**: the guaranteed context is installed copies
  that nothing verifies against the repo. One stale number (64K vs 128K)
  mis-budgets every round of every model until noticed.

## Options

1. **One orientation file, `docs/orientation.md`, injected at round time.**
   One page: (a) "what is already in your prompt" (so it isn't re-read);
   (b) first-five-minutes checklist — `jarvis-jobs show <id>`, then read the
   job's state dir + today's conversation note *before touching the
   machine*, `gh pr list` before building, spec per service, one-line
   CLI→spec map; (c) the 6 gotchas — only until the promotion set lands,
   then a pointer. Injected in `run.go` like the snapshot (read from the
   repo at round start): guaranteed *and* drift-proof, because it is repo
   text. Keep it ≤ ~1.5K tokens — session start already costs 26K median.
2. **Fix the drift now, no code**: re-run the bootstrap.sh stage3 writes
   (and `install_claude_md.sh`). The 64K→128K line is verifiable in the
   next round's own prompt.
3. **Prior-state digest (G1)**: when a novel session takes a job that has
   in-flight state, print a condensed RESUMING block — the
   `continuationBlock` machinery already exists; only the novel-session
   path is missing.
4. Do not duplicate the promotion set here — if it lands in
   `docs/agent-claude.md`, orientation.md shrinks by its gotchas section.

## Recommendation

Do **2** immediately (one bootstrap re-run, zero risk, verifiable next
round), then **1** as a small PR — ideally folded into the promotion-set
PR from `model-swap-knowledge-gap.md`, since both touch the same
"guaranteed context" area: one diff that makes the round prompt read repo
text for both the gotchas and the orientation page. **3** only if a new
session actually inherits an in-flight job and it stumbles — the sample
survived without it, but on memory recall a smaller model may not.
