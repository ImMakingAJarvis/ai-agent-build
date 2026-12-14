# reel-first-viewer — Day-one viewer session: the chain is stuck on -6, and -6's work is alive in the tree

State checked live 2026-11-25 (queue, git, working tree, container, code).

## What I found

1. **The whole chain is blocked on job -6, which "failed" without dying.** -6
   (web UI — browse/search/admin) is `failed` in the queue; -7 (direct play +
   resume) through -16 are all parked, dep-blocked behind it. But the -6 work
   exists, complete-looking and uncommitted: `reel/web/` (React: Home/Library/
   Item pages, SearchBox, api.js), `reel/internal/web/` (embed + built dist),
   `reel/internal/api/ui_test.go` (passes), `reel/docs/screenshots/` (4 shots),
   and the `server.go` change serving the UI at `/`. It builds green
   (`go build ./...` + `go test ./internal/api/` verified this round) on
   branch `phase-reel-web`, which has **zero commits** of its own (tip == old
   phase-reel tip, one merge commit behind `origin/phase-reel` after #289).
   The failure was mechanical: the round crashed on `500 image input is not
   supported` — the brain (llama.cpp, no mmproj) hit a `Read` of a screenshot
   (87 turns, 38 min in). The work was never committed, so the queue sees
   nothing.
2. **reeld has never run.** The job premise "the reel image already runs as
   evb37-demo" is misleading: `evb37-demo` runs `capworker-remote` (the EVB-37
   demo capability worker) and merely reuses the `reel:local` image. There is
   no compose service for reeld, no published :8122 anywhere — the only media
   service in docker-compose is stock Jellyfin (the baseline).
3. **No TMDB key on the box.** -5 asked Nathan via Discord on 11-21; no answer
   recorded. All TMDB tests use a fake server. Without the key the day-one
   browse shows no posters, overviews, or artwork — the metadata work is
   invisible.
4. **Nothing plays.** No `/play` in `server.go` or `openapi.yaml`; direct
   play is -7, NVENC HLS is -8. "scan → browse → play" cannot complete until
   -6 merges and -7 ships.
5. **Metadata backfill gap (code finding).** The scan fetcher only targets
   items the walk *added or changed*; a rescan of an unchanged library makes
   zero TMDB calls. An item that failed its fetch on the cold scan (429 after
   3 waits, blip) is **never retried** — its file didn't change. No backfill
   path exists. Small risk on testdata (7 items), real risk on the first big
   cold library (~10 req/10 s free tier ⇒ a 500-title scan is 10–20 min of
   rate-limit waiting with some items silently dropped).
6. **Auth is correctly absent** (auth is -9). Gate 1 said multi-user
   (family/tenants), so -9 + -15 stay in scope. For day one (Nathan only,
   LAN) an open port is tolerable; the gate is "not exposed beyond the LAN"
   until -9 lands.

## Day-one session checklist (scan → browse → play)

Prereqs, in order:
1. **Rescue -6** (Option A.1 below) → merge to `phase-reel`. Unblocks -7.
2. **TMDB key**: re-ask Nathan (it was ask #1 of -5, unanswered).
3. **Deploy reeld for real**: a compose service (port 111.1.2.27:8122, media
   root read-only, DB + cache on the box, RabbitMQ + resourced wired like the
   other queue consumers). This deploy step has never happened — "deploy what
   you changed" never had a reeld to deploy.

Then the first session (everything on the LAN address, never localhost):
- **Scan**: admin UI → add library (movies: `reel/testdata/movies` — or the
  real NAS only if the `Jarviss` share exists; the 11-20 gap note says it
  didn't) → trigger scan → status goes queued → running → done.
- **Browse**: home → poster grid (posters only with the key) → item detail
  (metadata, seasons/episodes for TV) → search returns matches.
- **Play**: **not possible until -7.** Honest day-one terminal state is
  scan → browse; the play step lands with -7's PR, and -7's acceptance should
  be the full loop (scan → browse → click play → video runs → seek/resume).

Riskiest untested steps, ranked:
1. **TMDB cold cache against the real API** (needs the key): 429 backoff via
   `X-RateLimit-Reset`, cache files created, rescan = zero calls.
2. **Direct play in a real browser**: Range requests, seek/resume. testdata
   is h264 mp4 (browser-friendly); the real library's HEVC/10-bit/DTS will
   fail direct play — transcode is the fallback for a large fraction of real
   files, not an exotic path.
3. **Transcode vs direct** (-8): NVENC needs `/dev/nvidia*` in the container;
   a game holds the VRAM but NVENC is a separate hardware unit (likely works
   mid-game — unverified). iGPU VAAPI h264 was verified 11-06; hevc/av1
   untested.
4. **Auth**: nothing to test until -9; until then "LAN-only port" is the gate.

## Acceptance gate the remaining -6..-16 jobs should clear

Add to every job's acceptance (cheap to state once, in the series note):
1. Standard stack gate: build + test + CI green on `phase-reel`, PR
   `MERGEABLE` (`gh-pr-wait` exit 0).
2. **Live-verified on the LAN path** (111.1.2.27:8122), with the exact
   curl/UI step that proves it named in the PR — tests are not enough.
3. **Screenshots: attach, never Read.** The brain has no image input; the
   500 that killed -6 will kill every UI job (-6, -11, -13, -16). Verify UIs
   with HTTP-level assertions (curl the page/JSON, assert on the DOM/contract)
   and, where a human eye matters, submit the screenshot to the
   `image.describe` capability and judge from the text.
4. **Commit discipline**: a round never ends with uncommitted job work — if
   context is running low, commit + push WIP to the branch first. A failed
   job with an unpushed tree is orphaned work (that is exactly what -6 is).
5. Deploy in the same PR where it applies (compose + rebuilt container,
   verified from inside the container).

## Options / next steps

- **A (recommended): a small "reel day-one" job, two stacked PRs on
  `phase-reel`.**
  1. PR 1 — rescue -6: commit the existing tree to `phase-reel-web` (rebased
     onto `origin/phase-reel`), `npm run build` + lint, go tests, attach the
     4 existing screenshots (no Read), open the PR. Mechanical, ~1 round.
  2. PR 2 — reel compose service + `docs/reel/day-one.md` runbook: deploy
     reeld with testdata, run the scan → browse checklist live, record
     results; optionally fold in the metadata backfill (refetch items with
     NULL meta, same rate-limited client — small).
  Plus: re-ask Nathan for the TMDB key in the same Discord message.
- **B: backfill fix as its own micro-PR** if it doesn't fit in PR 2's 500
  lines.
- **C: do nothing** until the digest — but the chain is dead until -6 merges,
  and the rescue is the cheapest unblock on the board.

**Recommendation: A.** The critical path is rescue -6 → -7 (direct play) →
day-one session; the TMDB key and the compose deploy are the other two
missing pieces. Nothing in -8..-16 can start until -6 merges, so unblocking
costs almost nothing and buys a full day of parallel progress.
