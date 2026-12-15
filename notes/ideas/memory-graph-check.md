# memory-graph-check — repo-doc is frozen at 2026-11-12: 10-question test scores 0 clean / 5 partial / 5 miss

**Method.** Ten real questions from rounds on 11-20 → 11-23 (what a resumed round
actually asks), top-3 hits each via `POST /search` (k=3). Each fall-through was
confirmed by grep against the working tree.

| # | Question (abridged) | Top hit | Verdict |
|---|---|---|---|
| Q1 | check the kafka parity gate status | notes/agent/done.md one-liner + job spec | partial (pointer, no "how") |
| Q2 | kafka-go StartOffset fix | done.md one-liner + job spec | partial (no fix content) |
| Q3 | RAC stacked PR merge order | random old chat transcript | **miss** → grep 11-22 notes |
| Q4 | RAC-6 wall-follower dead end + decision | sim-rac-demo-docs job spec only | partial (finding absent) |
| Q5 | Plane raw-API workaround for `jarvis-board done` timeout | work-board PLAN.md, system.md other lines | **miss** → grep 11-22 notes |
| Q6 | prometheus deleted-config-inode gotcha | generic docs/services.md line | **miss** (specs/prometheus.md not indexed) |
| Q7 | next reel job / gap analysis | build-plan job + think-reel-gap spec | partial (no analysis) |
| Q8 | brain upgrade gate decision | job spec + asked.md line | partial (no memo) |
| Q9 | what to do when context guard blocks | `autocompact_thrashing` transcript chunks | **miss** (docs/context-window.md not indexed) |
| Q10 | agent-run Redis OOM fix (PR #276) | nobrakes-1/2/3 state.json (PR-URL false positives) | **miss** |

**Root cause (structural, not embedding quality).** The `repo-doc` source is a
frozen snapshot from **2026-11-12 13:43** (136 docs, all `updated_at` on that
minute except three). The 15-min reindex runs in the `jarvis-memory-reindex`
container, which mounts only `~/.local/share/jarvis` + `/opt/jarvis-memory` —
`/home/agent/ai-agent-build` does not exist inside it (verified `docker exec`).
The code guard in `reindex()` ("a pass that sees zero files must not drop docs")
correctly makes the container's repo pass a no-op instead of a prune — so the
container never updates repo-doc, and the host timer that used to (`systemd/
jarvis-memory-reindex.timer`) is **disabled** (verified). Nothing on any
schedule reindexes the repo. Missing from the graph today:

- all **10** conversation notes 11-13 → 11-23 (latest indexed: discord-11-12)
- all **36** notes/ideas memos (0 indexed)
- **all of specs/** — the dir landed in the repo 11-19, a week after the freeze
- 15 of 93 docs/, incl. docs/context-window.md, docs/kafka-migration-plan.md

The only living repo-doc content is notes/agent/{done,system,asked}.md, pushed
whole-file by `jarvis-notes add` (POST /index). The `jobs`/`job`/`queue`/`kanban`
sources are fresh (job docs updated at the 15:05 reindex) — so "what was job X
*about*" works, "what happened *in* recent rounds" does not.

**Secondary quality issues (visible even in the fresh sources).**
1. Raw JSON is indexed verbatim: Q10's top-3 were unrelated jobs' state.json
   (score 0.699) matched on PR-URL/field structure. Embedding bytes of
   job.json/state.json is mostly noise.
2. 794 transcript.txt docs (old chat transcripts, up to 1 MB each) swamp
   information-dense notes — Q3 and Q9 landed in transcript chunks.
3. No recency or source weighting: a 3-week-old done.md line outranks anything
   newer; a one-line done entry beats a 30-line note that would answer the
   question.
4. Micro: `_invalidate()` runs per changed doc, rebuilding the embedding matrix
   (full table scan) once per changed doc during a reindex — batch it per pass.
   Latency itself is a non-issue: 58 ms/search at 100,861 chunks (cached
   matmul), ~2× that at the projected 175k.

**Options.**
- **A. Mount the repo read-only into the memory containers.** Add
  `- /home/agent/ai-agent-build:/home/agent/ai-agent-build:ro` to both `memory`
  and `memory-reindex` in docker-compose.yml, and extend the indexer's dir
  exclusion from `".worktrees"` to any `.wt*` prefix (two live worktrees hold
  233 md/txt files each — without this, docs triple). Hash-skip makes
  steady-state reindex cheap (only changed files re-embed; a day's notes ≈
  seconds); the first full pass is ~1,700 files / ~70k chunks / ~5 min CPU.
  One compose edit + one line of code, deploy with `compose build memory &&
  up -d memory memory-reindex`.
- **B. Re-enable the host timer** (unit exists, disabled). Same effect, more
  moving parts, and the container loop keeps duplicating jobs/queue/kanban
  work. Only if A is blocked.
- **C. Stop indexing raw JSON; render it.** Upsert a rendered one-paragraph
  summary (id, title, instructions, state's summary field, PR link) as the
  `jobs` doc text instead of raw bytes; index transcripts only as their final
  summary (or drop the source). Fixes the Q10-class false positives directly.
- **D. Recency/source weighting in /search** (`score = cosine × decay(age)`, or
  boost repo-doc-notes over transcripts). Measure against this same 10-question
  set before/after. Later; cheap to try.
- **E. Stopgap (no deploy):** make `jarvis-notes add` also push the day's
  `notes/conversations/agent-<today>.md` (it already pushes the three
  notes/agent files). Keeps the newest conversation note live until A lands.

**Recommendation.** **A + C**, with **E** as a stopgap if the compose change
slips. A restores the freshness the graph was designed for (the container
reindex already "works" — it just can't see the files); C removes the two noise
sources that made the fresh sources miss (Q3/Q9/Q10). D is the follow-on tuning
step, re-measured on this same 10 questions — a repeatable check: re-run after
the fix and expect Q3, Q4, Q5, Q6, Q9 to hit notes/specs/docs directly.
