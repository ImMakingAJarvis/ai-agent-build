# Improve refill — 2026-12-14 (run 5)

Job `improve-refill-20261214-5`. The live backlog had 45 entries from four
earlier refills; this run appended **9 new ones** (54 total) and posted one
proposal (`imp-20261214-5b5a0f`).

## What I inspected

- `jarvis-stack-status` (round snapshot): 42 containers up, both engines
  healthy, queue = 103 failed / 109 parked / 6 waiting / 1404 done, no swap
  window open.
- The job store (`~/.local/share/jarvis/jobs`, 1754 job dirs) aggregated by
  status and error string — the cheapest source of "what is actually broken".
- Merged PRs (last 30) and the open PR pile with mergeability and review
  state, since Nathan's rule is that some targets must be about shipped work.
- The live backlog, `config/improve-backlog.md` and the 63 existing
  `improve-*` job ids, to keep slugs unique and avoid re-targeting.
- `~/.local/share/jarvis/improve/proposals` + `jarvis-improve list` — 21 open
  proposals, several already covering the obvious angles.
- Dashboard routes on `http://111.1.2.27:8080` (all 200 except `/queue`,
  which is not linked anywhere — the queue lives at `/`).
- Memory `/stats` (6852 docs, 421k chunks; sources job/jobs/kanban/queue/
  repo-doc — no conversation source).
- Repo-wide grep for LAN addresses and `/home/nathan` paths: 314 hits,
  relevant to the open-source plan in PR #483.

## Themes considered

**Rejected as already covered** (an entry or an open proposal owns them):
pq epic (three entries), multi-user UI + session security, lw-5 throughput
panel, errq settings, livekit end-to-end call, planner-local default,
resourced settings file, facts-drift gate, RabbitMQ queue leak, memory.db
retention, Prometheus alerting, Kafka decommission, github-bridge webhook,
deploy-apply, swap-state honesty, worktree prune, loopd/voice stale URL
(proposal), and `improve_topup.py` reading the live backlog — that one is
**fixed**: the script now reads both `config/improve-backlog.md` and
`LIVE_BACKLOG`, so this run's appends do feed the queue.

**Themes I weighed and dropped as too broad or unbounded**: a whole-stack
audit of the 42 containers; a "rewrite the docs" pass; anything needing the
owner's phone or ears (a real voice call) as the *only* verification — those
belong in the entries that also accept a proposal as the output.

## What I picked, and why

Four entries came straight out of the job store, because the store is the
one place that records what the machine actually did rather than what the
code intends to do:

1. `failed-jobs-exit-status-only` — 61 of 103 failures are the bare string
   `exit status 1`. This is the highest-value gap I found: it makes every
   past failure untriageable and will keep doing so. It also needs a
   decision (where the evidence should live), so it went in as a **proposal**
   as well as a backlog line.
2. `unusable-replies-triage` — 22 failures share one error string; a cluster
   with a repeated cause is a real bug, not noise.
3. `skip-reason-audit` — 129 skipped jobs, all with an empty reason. Cheap to
   fix, and it removes a category where operator cleanup and engine refusal
   look identical.
4. `open-pr-pile-triage` — 27 open PRs, one CONFLICTING for a day, four with
   mergeability UNKNOWN, six plan PRs with no review requested. The queue of
   *work about work* is itself unmaintained.

Four are about recently shipped work, per Nathan's 2026-12-12 rule:

5. `livekit-proxy-tls-lan` — three livekit fixes merged blind yesterday
   (#433 proxy, #434 browser page, #462 URL fallback); the browser path has
   still not been fetched from the LAN.
6. `voice-call-preemption-verify` — vc-4 (#437) merged 2026-12-13; nothing
   shows a preemption ever fired, and the preempted job's fate is unstated.
7. `oss-release-redaction-audit` — PR #483 plans a public release; 314
   private-address hits are a concrete, countable blocker.
8. `dashboard-route-sweep` — every route answers 200, so the remaining
   dashboard gaps are dead links and empty shells rather than outages.

Plus `discord-log-indexing`: the memory service has no conversation source,
so the verbatim Discord logs (1.7 MB) may be invisible to the search that
every round relies on.

## Output

- 9 entries appended to `~/.local/share/jarvis/improve/backlog.md`
  (operational data — no PR for this).
- Proposal `imp-20261214-5b5a0f` (failed-job evidence capture) for Nathan.
- No code changed this round; the worktree is otherwise untouched.