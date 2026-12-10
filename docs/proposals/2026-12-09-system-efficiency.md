# System efficiency proposals — 2026-12-09 nightly job

Written by the nightly "make the system better" round. Per the job's terms,
the system-side ideas below are **suggestions only** (no code changed for
them); the UI fix that shipped with this doc is listed first as done.
All measurements were taken on this box on 2026-12-09.

## Shipped with this doc (UI)

`/logs` (http://111.1.2.27:8080/logs) was showing a permanently broken
status bar: `engine jarvis-engine: unknown/ (result , exit , restarts )`
plus a raw JSON health blob. The cause: it ran `docker inspect` from inside
the dashboard container, which has neither the docker CLI nor a socket
(verified: `docker exec jarvis-dashboard sh -c 'which docker'` → not
found), and it echoed systemd-era fields (`unit`, `active_state`,
`result`, `exit`, `restarts`) for a service that is no longer a systemd
unit. The page now:

- builds its status purely from the engine `/health` probe that actually
  works — green `engine healthy — <model> · 128K ctx · strata`, or red
  `engine problem — unreachable: …` / the HTTP error;
- shows the selected log's size and last-modified time, so a stale log
  (e.g. `dashboard.log`, untouched since Oct 31 because the dashboard
  moved into a container) is obvious at a glance;
- offers the logs that exist and matter: watchdog, swap window, resource
  controller and context-window joins agent/dashboard/worker/ha;
- uses the same dark palette and topbar as the rest of the site.

## Proposal 1 — rotate `agent.log` (disk is at 94%)

**Evidence.** `~/.local/state/jarvis/agent.log` is **16.6 GB**, first line
dated 2026-10-21, still being appended (~49 days → **~340 MB/day**).
`/` is at **94% (55 GiB free of 915 GiB)**. The growth comes from
`systemd/agent-run.service`:

    StandardOutput=append:/home/agent/.local/state/jarvis/agent.log

`append:` never rotates — systemd just keeps the fd open forever.

**Why it matters.** At 340 MB/day the disk runs out in ~5 months even if
nothing else grows, and 94% full already slows docker (image layers,
build cache) and risks breaking the queue store, the vector graph DB and
the engines' model loads. Every round also appends to it, so the file is
the single largest thing on the box that nobody reads in full.

**Suggested fix (small, one PR).** A logrotate config, e.g.
`/etc/logrotate.d/jarvis-agent-run`:

    /home/agent/.local/state/jarvis/agent.log {
        daily
        size 200M
        rotate 7
        compress
        delaycompress
        copytruncate
        missingok
        notifempty
    }

`copytruncate` is the right directive here: agent-run holds the fd open,
so a `create`-style rotation would leave it writing to the renamed old
inode. Cost: log lines written during the copy window can be lost — an
acceptable trade for a debug log. Optionally cap `resourced.log` (9.6 MB,
same append pattern per the EVB deploy notes) the same way.

**Effort:** ~30 min (config + one live verification that the fd keeps
writing after a forced rotation). **Risk:** low.

## Proposal 2 — memory service: incremental reindex

**Evidence.** The `memory-reindex` container runs
`memory_service.py --reindex` every 15 minutes (compose: `sleep 900`
loop), and `reindex()` re-scans **every source** — all 999+ done job
specs/states/transcripts, the pending queue, repo docs — re-embedding
anything it does not already key on. The job store grows daily; the scan
grows with it.

**Why it matters.** Every 15 minutes the box re-reads and re-embeds a
corpus that changes by a handful of documents per day. It competes for
CPU exactly when brain rounds are starting, and it makes "search the
graph for prior work" slower to converge after a big batch of jobs.

**Suggested fix (medium).** Key chunks on `(path, mtime, size)`: on each
pass, stat everything first, re-embed only new/changed files, delete
chunks whose file disappeared, and skip unchanged ones entirely. The
store is SQLite, so a `indexed_at` column per chunk is all the schema
change needed. The 15-minute cadence can then stay (or even tighten) at
near-constant cost.

**Effort:** ~half a day. **Risk:** low (worst case: a missed file until
the next full pass — keep a `--full` flag and run one weekly).

## Proposal 3 — failed-job hygiene: classify, digest, archive

**Evidence.** The agent-job store holds **80 failed and 95 parked** jobs
against 81 ready (snapshot 2026-12-09). Failed jobs accumulate silently;
the dashboard's queue page shows counts but no history of *why* things
failed, so the same transient failure (engine down mid-round, Plane 429
storm, image-unsupported vision read) can recur without anyone seeing the
pattern.

**Suggested fix (medium).** A weekly digest job (itself a nightly-style
queue job): group failures by error signature from each job's state file,
post the top signatures to Discord (`jarvis-discord notify`), auto-requeue
jobs whose failure matches a known-transient list exactly once, and move
the rest to an `archive/` bucket so the live store stays readable. The
signatures live in a small YAML the digest appends to — that file becomes
the incident history.

**Effort:** ~half a day. **Risk:** low if auto-requeue is limited to an
explicit allowlist of transient signatures.

## Proposal 4 — dashboard: conditional fetches for log tails

**Evidence.** `/logs` polls `/api/engine/logs` every 5 s and the server
re-reads (seeks + reads up to 1 MB of) the file on every poll, per open
page. With `agent.log` at 16.6 GB the seek is cheap, but the response is
rebuilt in full each time and the page is often left open overnight.

**Suggested fix (small).** Return the file's `(size, mtime)` as an ETag
(or `Last-Modified`) and answer `304` when unchanged. The browser then
skips the body entirely on idle logs; active logs behave as today. Same
pattern applies to the machine/queue section polls if they ever hurt.

**Effort:** ~1–2 h. **Risk:** very low.

## Proposal 5 — idle capability workers: measure before merging

**Evidence.** Ten capability-worker containers run always
(`llm-small-worker-{gpu,cpu}`, `image-describe-worker-{gpu,cpu}`,
`image-gen`, `bench`, `audio-transcribe`, `cap-echo`, …) and every one of
them showed `depth=0` in this round's catalog. They are small, but each
is an image to rebuild on SDK changes (the EVB deploy lesson: 8 worker
images needed rebuilding for one SDK change) and a thing to keep healthy.

**Suggestion (observe first).** Don't tear them down yet. Instead, have
`jarvis-mq caps` (or the switchboard) log queue depth + last-activity per
capability for a week; capabilities that stay at zero for a month become
candidates for on-demand start (compose `--profile` or a start-on-submit
wrapper). The rebuild-cost argument above is the real payoff: fewer
images per SDK change.

**Effort:** measurement ~1 h; acting on it later per-capability.
**Risk:** medium if done blind — hence "measure first".

## The log flow today (what Proposal 1 fixes)

```mermaid
flowchart LR
  ar[agent-run\nsystemd unit] -->|append:, never rotated| al[agent.log\n16.6 GB]
  wd[jarvis-watchdog] -->|append:| wl[watchdog.log]
  rc[resourced\nwindow controller] -->|append:| rl[resourced.log 9.6 MB]
  al --> lg["/logs page\n(seek+tail — reads fine)"]
  wl --> lg
  rl --> lg
  al -.->|94% full disk| risk[(disk pressure)]
```

## Suggested order

1. Proposal 1 (rotation) — disk is at 94%, everything else depends on
   headroom. ~30 min.
2. Proposal 4 (304s) — small, and it makes the page I just fixed cheaper
   to leave open. ~1–2 h.
3. Proposal 2 (incremental reindex) — half a day, pays back daily.
4. Proposal 3 (failure digest) — half a day, turns the 80-failure pile
   into signal.
5. Proposal 5 (worker measurement) — whenever; it is deliberately last.