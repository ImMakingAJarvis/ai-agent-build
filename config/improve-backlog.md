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