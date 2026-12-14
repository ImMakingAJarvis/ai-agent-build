# memory-service-readout — 93% of the graph is unpruned transcripts; queue source dead, repo-doc still frozen

**Read back from** `/stats`, the reindex container's 2,881 logged passes, the DB
itself, and `scripts/memory_service.py`. Companion to `memory-graph-check.md`
(11-23, judged search quality) and `memory-index-hygiene.md` (11-26, agent
memory files — different layer).

## What I found

**Shape of the graph** (2026-11-26, `/stats` + sqlite): 2,892 docs / 143,564
chunks, `memory.db` 288 MB (+10 MB WAL).

| source | docs | chunks | share | state |
|---|---|---|---|---|
| `job` (transcripts/outputs) | 929 | **133,689** | **93%** | grows unbounded |
| `jobs` (specs + state.json) | 1,666 | 5,769 | 4% | fresh |
| `repo-doc` | 136 | 3,652 | 2.5% | **frozen at 2026-11-12** |
| `kanban` | 145 | 452 | — | fresh |
| `queue` | 2 | 2 | — | **dead** |

**Reindex health: good.** 2,881 passes since container start, each 0.5–3.9 s
(hash-skip works), zero crashes or tracebacks. The only recurring failure is
`queue index: <urlopen error [Errno 111] Connection refused>` — in **all 2,881
passes**. Cause: `DASHBOARD_URL` defaults to `http://127.0.0.1:8080`, which
inside the reindex container is its own loopback. Verified the fix live: from
`jarvis-memory-reindex`, `http://jarvis-dashboard:8080/api/pending` answers
(201 bytes). One env var on the service revives the source.

**Growth is the problem.** 100,861 chunks at the 11-23 check → 143,564 now:
**+42.7k in 3.5 days ≈ 12k chunks/day ≈ 50–60 MB/day of DB** (288 MB → ~1 GB
in ~3 months). Driver is the `job` source: every round's transcript gets
chunked in (~51 KB avg per transcript doc) and nothing ever removes them.
Root cause is a one-line-class gap: `index_jobs` writes transcripts under
source `"job"`, but `reindex()` only runs `forget_missing` for the four
`INDEXERS` keys (`jobs`, `queue`, `kanban`, `repo-doc`) — `"job"` docs are
never pruned, so they would survive even if the job dir were deleted.
On disk the same store has no retention: 836 job dirs / **9.0 GB** under
`~/.local/share/jarvis/jobs`, oldest Oct 21, ~47 dirs touched per day.

**Secondary findings.**
1. `repo-doc` is still frozen at the 2026-11-12 snapshot (11-23 option A was
   never taken): the reindex container mounts only `~/.local/share/jarvis`,
   and `specs/` — the docs every round is told to read — has **never** been
   indexed. It is now two weeks stale, and the gap is the top miss-class in
   the 11-23 ten-question test (Q3/Q5/Q6/Q9/Q10).
2. Micro-bug: `index_jobs` counts `upsert_doc(...) or 1`, so every *unchanged*
   doc adds 1 to the summary's `new_or_changed` (last pass: 2,562 = 1,666
   docs + ~896 genuinely re-embedded chunks). The reindex log overstates
   churn ~6×; the timing is still fine.

## Options

- **O1 — Retention rule for transcripts (the ask).** Index only job dirs
  younger than N days (one `os.path.getmtime` filter in `index_jobs` — active
  dirs stay fresh, finished dirs age out), and make `reindex()` prune *every*
  source present in `indexed_paths`, not just the four loop keys (closes the
  `"job"` gap). First prune after the change shrinks the graph from 143k to
  roughly 20–30k chunks; steady-state growth drops from +12k/day to the
  30-day rolling window. N=30 days is the suggested default; specs/notes
  (`jobs`, `repo-doc`, `kanban`) stay unbounded — they are small (9.9k chunks
  together) and are the "what was job X *about*" layer.
- **O2 — Revive the queue source.** Set
  `JARVIS_DASHBOARD_URL: http://jarvis-dashboard:8080` on `memory-reindex`
  (container name per the compose-alias rule). Verified reachable from inside
  the container. One line.
- **O3 — Land 11-23 option A (still pending, still the biggest quality
  lever).** Mount the repo read-only into `memory` + `memory-reindex`, extend
  the walk exclusion from `.worktrees` to any `.wt*` prefix (four live
  worktrees each hold hundreds of md files). Makes `specs/`, `docs/` and the
  conversation notes actually searchable; first full pass ~5 min, then
  seconds per pass.
- **O4 — Disk retention for the job store (9 GB).** Mirror the O1 horizon:
  delete finished job dirs older than N days. Do it *with* O1, not before —
  deleting dirs first makes the next reindex drop those transcripts from the
  graph too, which is the point of one shared horizon: decide once, apply to
  both. (Disk is not urgent — 216 GB free — so O4 can wait; the graph is the
  search-quality problem.)
- **O5 — Make the failure visible (micro).** Log the queue-index error into
  the reindex summary (e.g. `"queue": {"error": "connection refused"}`) and
  surface it in `/stats`, and fix the `or 1` count. Today the graph's own
  health endpoint says `status: ok` while a source has been dead for weeks —
  this readout only exists because someone looked.

## Recommendation

One small PR with **O1 + O2 + O3 + O5** (compose env + ~10 lines in
`memory_service.py` + rebuild the `memory` image): it caps the graph at a
~30-day transcript window, revives the two dead sources, and stops the
endpoint from lying about health. **O4** follows once the horizon is proven
for a week. Then re-run the 11-23 ten-question set as the before/after
instrument (it expects Q3, Q4, Q5, Q6, Q9 to turn into direct hits once
`specs/` and the notes are indexed) — and if misses remain, the 11-23 option C
(rendered job summaries instead of raw JSON) and option D (recency weighting)
are the next tuning steps, measured on the same questions.
