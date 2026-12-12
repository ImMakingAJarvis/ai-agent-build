# Improve backlog (idle-time improvement runs)

The improve loop (docs/improve-loop.md) tops up a low-priority queue from
this file. One entry per line, format:

    - <slug>: <what to inspect and what "better" would mean>

The slug becomes the job id `improve-<slug>` (kebab-case, unique — the job
store is the claim ledger: a job with that id in ANY status means the entry
is taken). Entries are consumed oldest-first. When the backlog runs out,
the top-up enqueues a daily "refill" improve job that inspects the stack
broadly and appends fresh targets, so the loop never dies.

Rules for new entries (the refill job enforces the same bar): concrete,
bounded, one inspection target per entry, closable in one round. The round
either ships a bounded UI fix as a PR, posts a system-improvement proposal
(`jarvis-improve add`) for Nathan's approval, or finishes as a no-op. No
secrets, no live config changes from the run itself.

## Entries

- dashboard-shell: inspect the dashboard shell and navigation (http://111.1.2.27:8080) — every page reachable, links use the LAN address, no localhost URLs, consistent header/footer; fix what is broken or confusing
- jobs-page: inspect the jobs/queue pages — status colours, ordering, the waiting/parked/failed counts legible at a glance, job detail page readable; apply bounded UI fixes
- map-page: inspect /map (the System map) — every spec'd service present, health dots accurate, depends_on edges readable; fix layout or labelling issues
- kanban-page: inspect the kanban board pages — task cards, epic grouping, comment thread rendering; apply bounded UI fixes
- machine-page: inspect the machine/state views — RAM/load/disk/queue numbers render with sensible units, moment-localised times (never raw UTC), refresh behaviour
- art-bench-ui: inspect the art (:8120) and bench (:8121) UIs from inside their containers — pages load, images render, no dead controls; propose fixes for anything structural
- voice-ux: inspect the voice stack's user-facing behaviour (jarvis-voice, chat replies) — latency notes, error messages Nathan would hear; system changes go to proposals, not direct edits
- secrets-page: inspect /secrets — add/remove flow clear, sizes/times legible, write-only guarantee visibly communicated; apply bounded UI fixes
- docs-ui-drift: inspect repo docs that describe UIs or pages against what the live UIs show; stale statements become proposals (docs fixes ride along in the PR that changes them)
- digest-readability: inspect the 08:00 morning digest message format — lengths, links (LAN address only), actionable asks; format changes are proposals unless purely cosmetic in scripts/think_digest.py
- worktree-cleanup-proposal: inspect the legacy worktree report (docs/legacy-worktrees-2026-12-12.md shows 187 dirs, 10.5 GiB, 51 with uncommitted changes); propose a cleanup procedure Nathan can approve — which are safe to delete, which need review, and how to prevent future drift
- failed-job-ui: inspect the failed band in the queue dashboard — it shows title/priority/driver but not why a job failed; the error field exists in the store and in recent-jobs.html but the failed band never receives it; add error context inline
- engine-health-verdict: inspect the machine panel — it shows VRAM used/free, swap state, and window status, but the operator must manually subtract to know if there's room for a 12 GB photo job; add a clear yes/no "can a photo job run now?" verdict with reasoning
- voice-stage-timing: inspect the voice latency path (jarvis-voice, docs/voice-call.md) — the 2026-11-20 latency map recommends per-turn stage-timing logs (STT→LLM→TTS breakdown), which would show where the latency is; propose the instrumentation
- kafka-shadow-ui: inspect the /kafka page — it renders shadow parity, queue depths, and history but the data may be stale or the layout unclear; verify the data loads, check if timestamps are localised (moment, not raw UTC), and propose fixes if needed
- kanban-comment-ux: inspect the kanban board comment thread rendering — comments are live (jarvis-kanban comment, task detail pages) but older docs say "no comment system yet"; audit the UI for clarity and propose improvements if the thread is hard to follow
- specs-completeness: inspect specs/ against the live stack — every compose service, systemd unit, and cmd/ package needs a spec; check for missing or stale specs (especially anything from the event-driven era: switchboard, cap workers, sched-tick/audit, token-ledger) and propose a gap list
- dashboard-health-endpoint: inspect GET /health on :8080 — stack-ideas-5 (2026-11-19) flagged it as still 404; check if it exists now, and if not, propose the endpoint shape (JSON with container count, engine status, queue depth, last error)
- improve-proposal-ui: inspect /improvements — it lists proposed/approved/rejected items but the workflow for Nathan to approve/reject may be unclear; audit the page for clarity on what approval does next (does it auto-schedule a job? where does Nathan see the result?)