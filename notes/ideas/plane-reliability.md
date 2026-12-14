# plane-reliability — the flakiness is mostly self-inflicted: a shared-key 429 herd plus one permanent 409 loop

Think job 2026-11-23. Question: what is actually rate-limiting Plane (the 11-22
round lost over an hour to 429s), what is the minimum fix set, and when is the
flakiness just "live with it".

## What is actually rate-limiting

Plane CE (on the NAS, 111.1.2.222:8088) enforces a **per-API-key request rate
limit** — `{"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}` — on
**reads and writes alike**, and the trigger window is short. Every client on
this box shares one bot key: plane-bridge (webhook checks, 15-min catch-up over
~14 projects, the label watcher), `jarvis-board`, `plane-epic`, ad-hoc /tmp
scripts, and the live `go test` suite. The window is seconds-to-a-minute scale:
during this think round, 3–4 of my own probe requests inside a couple of minutes
429'd — on top of the bridge's steady drip (below). So the 11-22 hour-long
outage was not Plane being slow; it was this machine's own aggregate traffic
tripping its own key, repeatedly.

Three design choices make it self-sustaining:

1. **Fixed 30 s 429 pause, no jitter** (`internal/plane/plane.go`, `do`/`doList`:
   `rateLimitPause = 30s`, `maxRateAttempts = 10`). Every 429'd client sleeps the
   same 30 s and wakes at the same instant → synchronized re-burst → 429 again.
   With 2–4 clients retrying in a round (CLI + /tmp script + bridge boot burst),
   the limit stays tripped even after every individual attempt has given up.
2. **The CLI's budget is smaller than the client's.** `jarvis-board` caps the
   whole command at **2 min** (`cmd/jarvis-board/main.go:102`), but one client
   call can need up to ~5 min to ride a throttle window (10 × 30 s), and
   `jarvis-board done` makes 4+ sequential calls (resolve ref, fetch item,
   PATCH state, POST comment). During a throttled round the CLI *cannot*
   succeed — it is guaranteed to die at 2 min no matter how short the window.
   `plane-epic` (5–10 min) sometimes does, which is why 11-22 saw "raw API /
   CLI path answers, the other doesn't".
3. **A permanent 409 loop is a standing tenant of the key's budget** (below) —
   ~1 API call pair every ~2 min, 24/7, each 429-prone, each able to burn
   10 × 30 s of the shared budget.

## The 409 loop (verified live, still running at 08:11 today)

`journalctl -u plane-bridge`: 6,398 409 lines since Oct 31, latest:

    placement: creating label "model:qwen3.8-27b": POST .../projects/d3dd1700-.../labels/:
    HTTP 409: {"error":"Label with the same name already exists in the project",
               "id":"1a56a09e-1861-4bab-8825-03b5407112bc"}

probing that live project: `GET .../labels/` returns **total_results: 0** — no
labels at all — yet `POST` create says the name exists. Two hidden rows:
`1a56a09e…` for `model:qwen3.8-27b`, `809f1c73…` for `plan:qwen3.8-27b`
(the loop started on `plan:` on Nov 19, moved to `model:` after PR #277 gave
`planlabels.Sync` 409 tolerance — `placement.Sync` at
`internal/placement/placement.go` got none, and still errors on 409). The
symptom — list hides the row, name-uniqueness still collides with it — is
consistent with **soft-deleted label rows in Plane's DB** (list filters
`deleted_at`, the uniqueness check does not). Not verified against Plane's
source (its DB is on the NAS); no "label removed" events exist in the
plane-bridge journal, so our sync did not delete them — most likely a UI
deletion or pre-logging code. Either way the name is **permanently blocked**
in that project: list (empty) → create (409) → error → retry, forever. The
watcher retries on every 15 s tick after a failure, and each failed attempt
itself takes ~2 min of 429 pauses — hence one storm iteration per ~2 min.

Consequence beyond the log noise: the loop is a 429 *amplifier*. It is the
baseline traffic my probes collided with, and it will keep taxing the shared
key during every future throttle window, including the 409-free ones.

## Minimum fix set (in priority order)

1. **Stop the 409 loop** — it is a bug, not flakiness.
   a. Give `placement.Sync` the same 409-tolerant create `planlabels.Sync`
      got in #277 (on 409: log "already exists", continue). Kills the storm
      immediately; the missing label on that one project is cosmetic.
   b. Unblock the names properly: hard-delete the two hidden rows
      (`1a56a09e…`, `809f1c73…`) in Plane's Postgres (docker exec on the NAS).
      Until then, (a) is enough — or rename the label scheme for that project.
   c. Make the watcher back off on repeated *identical* failures (exponential,
      cap ~15 min, dedupe on the error string) so any future permanent failure
      costs 1 request per 15 min instead of 1 per 2 min.
2. **Jitter the 429 backoff**: fixed 30 s → 30 s ± random (or 30/60/120 s
   capped, with jitter) in `waitRateLimit`. A few lines; breaks the
   synchronized re-burst; the single change most likely to end
   self-sustaining 429s.
3. **Fix the CLI budget**: `jarvis-board` 2 min → ≥7 min (or env-tunable) so
   one call can actually ride the client's 5-min 429 budget. (The alternative
   — shrinking the client budget to fit the CLI — just moves retries onto
   agent rounds.)
4. **Dedup the boot burst** (cheapest last): extend #277's staggering to
   `planeepic.SyncMembers` and the first webhook-triggered check; optionally
   reuse `plane.AcquireLiveLock` so CLIs and /tmp scripts serialize with the
   bridge for mutations.

## When it is "live with it"

- **Live with it:** short 429 bursts under genuine concurrent load (boot
  catch-up, a migration, two tools at once). The client's backoff rides
  windows of a few minutes; the board is a *mirror* — a few minutes of lag is
  invisible, and the queue + git remain the source of truth. Rule: keep bursts
  short, don't add pollers.
- **Not live with it:** (a) any persistent retry loop (same error string more
  than a few times an hour in the bridge journal = a bug, e.g. the 409 storm);
  (b) an agent round that cannot complete its own board transition because of
  the 2-min CLI cap — the board update is part of job-done; (c) 429s that
  persist across rounds — that is the herd problem, fixed by jitter, not
  endurance.

Recommendation: do items 1a + 2 + 3 as one small PR (all in
`internal/plane` / `internal/placement` / `cmd/jarvis-board`, each a handful
of lines), then 1b as a one-time NAS operation. 1c and 4 are follow-ups only
if the journal shows they earn their keep.
