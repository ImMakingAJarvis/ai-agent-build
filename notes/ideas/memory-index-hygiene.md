# memory-index-hygiene — the index is cheap; the rot is in recall (stale state, expired facts, duplicates)

**Setup (corrects the job's premise).** Only the *index* loads into every
session: `MEMORY.md`, 29 entries / 6.1 KB / 32 lines (≈1.5 K tokens). The
29 fact files (55.9 KB total, ≈14 K tokens if all were recalled) are read on
demand. So the per-session fixed cost is small and under target; the real
risk is (a) stale index lines misdirecting recall, and (b) a recalled fact
being trusted because it sounds current. Companion note:
`model-swap-knowledge-gap.md` — its **promotion set** moves recurring
failure modes *up* into guaranteed context (CLAUDE.md/specs); the rules
below keep the memory layer itself healthy *in place*. Its inventory is
already stale (24 files then, 29 now) — the drift itself is the problem
this note addresses.

**Audit results (2026-11-26, PR states and paths verified live).**

Counts: 29 fact files + 6.1 KB index. Largest: `plane-api-quirks` 10 KB,
`discord-notify-delivery-verification` 3.5 KB,
`reel-plex-clone-plan-series` 3.4 KB. Oldest entries from 2026-10-26/27,
newest 11-24/25 — no entries died on their own in 5 weeks; growth is
unpruned.

Dead/stale citations found (6):
1. `reel-plex-clone-plan-series` — "PR #287 open, CI green, awaiting
   merge": #287 is **MERGED**; job -5 (TMDB metadata) has also shipped
   (PR #289, merged). The status block is stale on two counts; the rest
   (branch, plan path, hard rules) is still true.
2. `evb-done-line-via-jarvis-notes` — instructs committing
   `notes/agent/done.md` into the job's PR; contradicts the standing rule
   since 2026-11-08 (both CLAUDE.md files: never commit notes/** into a
   job PR). **Actively harmful** — a recall would reintroduce the exact
   conflict class Nathan banned.
3. `nathan-away-week-of-2026-11-12` — expired 2026-11-19 (a week ago); the
   file itself says it is stale after the week. Recall would hand a future
   model a false fact.
4. `dory-needs-llama-ppr-30306-build` — cites `/opt/jarvis-igpu/build-dory`
   (+`bin-dory`): build-dory exists, **bin-dory does not** (binary lives
   under build-dory/bin). Minor path error.
5. `compose-alias-scrape-targets` — "The iGPU unit runs `--ctx-size
   32768`": the iGPU is a compose container (`jarvis-engine-igpu`), not a
   host unit. Core rule (pin `container_name` in Prometheus targets) is
   durable; the wording is not.
6. `queue-priority-two-systems` — system 1 named "raw RabbitMQ scheduler";
   the Kafka cutover is mid-flight (shadow parity, PRs #290–293 merged,
   both brokers running per the 11-26 snapshot). Cited paths still exist;
   needs a "re-verify at cutover" flag, not deletion.

Duplicates (2 classes):
- **Subsumed by always-loaded CLAUDE.md:** `conversation-notes-standing-instruction`
  (repo CLAUDE.md "Conversation notes"), `pr-merge-conflict-check-before-done`
  (agent CLAUDE.md "Before you call a PR done", incl. `gh-pr-wait` exit
  codes), `brain-deployment-docker-only` ("The brain runs in docker only"),
  `kill-throwaway-by-pid-or-port` (rule 8). model-swap-knowledge-gap already
  flagged two of these as prune candidates.
- **Split across files:** `notes-pr-union-against-main` +
  `notes-pr-worktree-origin-main` are one workflow in two (why-union /
  where-worktree). "Silent on success = delivered, don't re-run" and
  "never pipe these CLIs through head/tail" are each stated in two files
  (`discord-notify-delivery-verification` + `plane-api-quirks`; the pipe
  one twice within plane-api-quirks).
- **Bloat:** `plane-api-quirks` grew to 10 KB by same-day incident
  appends (11-22, 11-25 ×4, 11-26 ×4): durable API facts mixed with
  dated 401/429-storm/session-API history, and its "Key IDs" list
  (RCL/AAB/EVB/WRD/ELR) is already behind the board-standard project set
  (E2E, TST, NBR, MOE, QDB, VCH, T2I, WBD).

**Prune/refresh rules (steady state).**
- **R1 State vs provenance.** Memory records facts, not live state. Cite
  PRs as provenance ("shipped in #287"); any live-state claim carries
  "verified \<date\>" and is suspect at recall if >14 days old — verify
  live or delete the line.
- **R2 TTL on date-bound facts.** Any memory with a date range ends in a
  validity line ("valid until X" / "re-verify by Y"). The hygiene pass
  deletes expired ones (nathan-away is the template).
- **R3 Screen before saving.** If the rule already lives in repo
  CLAUDE.md, agent CLAUDE.md, or the round prompt's stable facts, save
  only the delta — never the rule again. This is the standing complement
  to the promotion set: promotion moves things up, R3 stops re-saving
  what is already up.
- **R4 One fact, one home.** Merge the notes-PR pair; duplicated lines get
  a single home, other files carry a `[[link]]` instead of a copy.
- **R5 4 KB cap, durable/incident split.** A fact file >4 KB keeps the
  durable rule only; dated incident history moves to `notes/` (vector
  graph searchable) and is cited by date. Three appends to one file in a
  week = it is a log, not a fact — move it. `plane-api-quirks` is the
  first split.
- **R6 Cadence.** Monthly (or an idle think round) pass: recount entries,
  `gh` re-verify every live-state claim, `test -e` cited paths, check TTL
  lines; drift goes to the 08:00 digest. Targets: ≤30 index lines, ≤4 KB
  per file, zero state claims older than 14 days.

**Concrete actions for an execution job** (est. 29 → ~22 files):
1. Delete `nathan-away-week-of-2026-11-12` (+ its index line).
2. Rewrite `evb-done-line-via-jarvis-notes` to match the notes-only-PR
   rule, or delete it (the rule is in both CLAUDE.md files already).
3. Refresh the `reel-plex-clone-plan-series` status block against the live
   queue; keep the CI gotcha entry until the series finishes.
4. Shrink the four subsumed entries to their delta, or delete where the
   delta is already promoted (model-swap-knowledge-gap options 1+2).
5. Merge the notes-PR pair; split `plane-api-quirks`; fix the dory
   `bin-dory` path and the compose-alias "unit" wording.

**Recommendation.** Run the promotion PR first (model-swap-knowledge-gap
options 1+2), prune what got promoted, then apply R1–R6 to the remainder —
R1/R2/R3 become the standing save-and-refresh rule so the index stays
cheap and true without a human watching it.
