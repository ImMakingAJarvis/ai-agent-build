# model-swap-knowledge-gap — most of it survives a swap; the gap is in the guaranteed context, not the memory

## Where model knowledge actually lives (3 channels)

1. **Guaranteed context** — in every round for every model: the round
   prompt's "stable facts" (jarvis-jobs), the repo `CLAUDE.md`, and
   `docs/agent-claude.md` (installed to `~/.claude/CLAUDE.md` by
   `scripts/install_claude_md.sh` — source is in the repo, so it survives
   everything).
2. **Recalled memory** — 24 files (~715 lines) in
   `~/.claude/projects/-home-agent-ai-agent-build/memory/`. Project-scoped,
   loaded as an index every session, recalled on demand. **Not in the repo,
   not versioned, lives in the user's home dir** — the only copy.
3. **Per-model briefs** — the iGPU helper has no Claude Code memory at all;
   its whole world is `scripts/jarvis-helper-context.md` (in the repo) + the
   live snapshot.

## What each swap scenario actually loses

- **GGUF swap (new brain model, same box/user):** nothing in memory is lost
  — the files persist and the index loads every session. What *is* lost:
  tacit knowledge never written down; the context-guard thresholds and the
  round prompt are tuned to a 128K window (a smaller-window model breaks
  both silently); and any per-model behaviour tuning (how reliably this
  model follows CLAUDE.md, how aggressively it recalls).
- **Driver swap (sonnet/opus rounds):** same repo → same memory. The risk
  is recall, not loss: only the guaranteed channel is in-context for sure;
  whether a new model *queries* memory for the image-500 or gh-401 gotcha is
  model-dependent.
- **Helper swap (Qwen2.5-3B → Dory or other):** the helper never had this
  memory; the swap risk is a stale brief, not a lost memory. (The Dory
  facts are already in `docs/igpu-model-handler.md`.)
- **Machine/user rebuild or `.claude` wipe:** total loss of all 24 files —
  the only copy. This is the scenario the "promotion set" is really for.

## Inventory of the 24 memory files

Already promoted (no action): brain no-mmproj (`specs/engine.md:78`),
brain docker-only + kill-by-PID + PR-mergeable gate (`docs/agent-claude.md`),
`finish <id> <exit>` semantics (`specs/jarvis-jobs.md:90`), Dory
(`docs/igpu-model-handler.md`), workflows-permission double-grant +
`gh pr edit` broken (`specs/github.md:41-43`), Plane quirks
(`docs/work-board/NOTES.md`), two queue systems (`specs/worker.md`),
conversation-notes standing instruction (repo CLAUDE.md +
`docs/conversation-notes.md`).

**Missing from every guaranteed channel** (today only in recalled memory):

1. Discord logs + job `created_at` are **UTC**, local is PST (late-evening
   UTC messages land in the next day's file) — not in `specs/chat.md` or
   `docs/conversation-notes.md`.
2. **gh token goes stale**: `gh` 401s while `git push` still works
   (credential helper → `ghapp-token` is independent); `/user` 403s by
   design. The round prompt carries the `GH_TOKEN=$(ghapp-token)` command,
   but not the diagnosis.
3. `jarvis-discord notify` delivers to the **bot↔owner DM, not a guild** and
   is **silent on success** — a missing guild message ≠ failure; verify via
   the API before re-sending (spec has "DMs through the bot" only).
4. The **owner-message hook eats same-round briefs**: `jarvis-jobs message`
   mid-round is injected into and deleted from *this* round; round-to-round
   handoffs must use `jarvis-mq tell`.
5. **Conflict-marker contamination**: grep resolved files for `<<<<<<<`
   before `git add` (a merge commit once shipped markers into main).
6. **Nathan merges fast**: at the final gate check `state,mergedAt` too, not
   just `mergeable` — a mid-closeout merge strands late notes commits.

Stale/redundant to prune: `nathan-away-week-of-2026-11-12` (expired
2026-11-19 — recall would hand a future model a false fact),
`conversation-notes-standing-instruction` and `brain-deployment-docker-only`
(fully duplicated by repo CLAUDE.md / agent-claude.md).

## Options

1. **Promote the 6 one-liners into `docs/agent-claude.md`** (stable-facts /
   standing-rules area) + re-run `install_claude_md.sh`. Cheapest, highest
   value: recurring 500/401/silent-failure modes become in-context for any
   model, guaranteed, not recalled.
2. **Close the spec gaps** in the same PR: UTC into `specs/chat.md`
   (failure modes), DM+verify into `specs/jarvis-discord.md`, kanban POST
   endpoints into `specs/dashboard.md`. Specs are enforced by
   `go test ./specs` and feed the System map.
3. **Version the memory dir** (weekly tarball to a backup path, or a
   notes-style commit to a private repo) — the only protection for the full
   detail (incidents, why-lines) against a machine rebuild. After options
   1+2 the delta is small, so this is belt-and-braces.
4. **Prune** the 3 stale/redundant memories in place — keeps recall signal
   high for whatever model is next.
5. (Optional) a "swapping the brain" checklist in `docs/local-brain.md`:
   guard thresholds, stable-facts numbers, mmproj availability, helper
   brief refresh.

## Recommendation

Do **1 + 2 + 4** as one small PR (agent-claude.md one-liners, three spec
edits, memory prune in the working tree — no PR for the unversioned dir).
That is the minimal promotion set: after it, every recurring failure mode a
model could hit blind is in the guaranteed context, and the unversioned
memory dir holds only detail that would be expensive to re-learn. Option 3
only if Nathan wants rebuild-proofing; 5 only if a swap is actually planned.
