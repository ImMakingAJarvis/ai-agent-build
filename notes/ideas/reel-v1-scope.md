# reel-v1-scope — minimum watchable v1 = jobs -6 + -7 (web + direct play); the other eight defer (2026-11-23)

## What I found

Series state (16-job series `plan-jarvis-build-plan-open-s-1793478730-1..16`):

- **Done, on main:** -1 Jellyfin baseline, -2 Gate 1 (scratch Go, MIT, 4090 box, multi-user, TestFlight), -3 Go scaffold (reeld, SQLite, OpenAPI), -4 scanner (PR #287), -5 TMDB metadata + artwork cache (PR #289).
- **-6 (web UI) failed mid-round but left real code.** Uncommitted in the main working tree: a React+Vite SPA (Home/Library/Item pages, SearchBox, hash router incl. an `#/admin` route), a Go embed wrapper (`reel/internal/web/web.go` + `demo_test.go`), a prebuilt `dist/`, and a 5-line `server.go` diff mounting the SPA on `GET /`. Open questions: no `Admin.jsx` page file exists, so the admin screen (add library, trigger scan — acceptance 2) may be a stub or missing; no tests, no PR, nothing committed.
- **-7..-16 parked** in a linear dependency chain: -6→-7→-8→-9→-10→{-11→-12, -13→-14, -15}→-16.
- **Branch hygiene:** local `phase-reel` = `phase-reel-tmdb` = `phase-reel-web` = `bb8e8c0`, which **is in main**, but `origin/main` is 34 commits ahead (Kafka cutover etc.) and `origin/phase-reel` is stale. The uncommitted -6 tree sits on a base 34 commits behind main. `reel/` itself was untouched by those commits, so it should apply cleanly — but the requeue round must rebase onto `origin/main` before committing.
- **NAS still absent:** no CIFS/SMB/NFS mount anywhere (`/mnt`: jarvis, ssd1t, win-backup, windows). The `Jarviss` share blocker from `reel-gap.md` (11-20) is unresolved, so day-one media = the test library's demo clips until Nathan creates the share (human action, also holds the Jellyfin baseline to demo clips).

## The minimum watchable v1

A viewer on the LAN, day one, needs exactly this:

1. Open Reel in a browser, see the library with titles + posters, find something (search).
2. Click it, watch it (HTML5 direct play), and pick up where they left off (resume).

That is precisely **job -6 + job -7**. After -7, Reel is watchable: browser plays a H.264/MP4 clip with range seeking and a continue-watching position. Nothing else gates day one:

- **Transcoding (-8):** a browser direct-plays MP4/H.264; not needed for the first watch. Needed before H.265/MKV content plays in-browser and before any phone/TV client.
- **Auth/profiles (-9):** one household watches fine with per-item global resume; multi-user (Gate 1 decision #5: Nathan + family/tenants) needs it before family day, not first-watch day.
- **Apps (-11..-14):** a phone browser covers day one; the plan itself gates apps on "server API stable"; the Apple line also waits on Nathan's paid Developer account.
- **Tailscale (-15):** LAN first; remote is post-v1.

## Reordered sequence (remaining queue)

1. **Requeue -6 as "finish the existing web UI"** — do not rebuild: rebase the uncommitted tree onto `origin/main`, verify what exists, complete the admin screen, run acceptance (HTTP browse/detail test, screenshot, add-test-library + scan from the UI), PR on the shared branch.
2. **-7 (direct play + resume + `<video>`)** → **watchable v1 reached.**
3. Stop and let Nathan watch one test clip in a browser — that is the day-one bar, and it verifies live on the path the owner uses.
4. **-8 (NVENC HLS) and -9 (users/auth/watched)** — second wave, can run in parallel (both depend only on -7; the current chain makes -9 depend on -8 for no reason).
5. **-10 (Gate 2 parity report)** — after -8 + -9: a replace-Jellyfin/fork parity call only makes sense once Reel watches end-to-end.
6. **-11..-14 (Android, Apple) and -15 (Tailscale)** — third wave, deferred.
7. **-16 (field test, Gate 4)** — last; **rescope the field test to web-first** (desktop browser + phone browser watch sessions) and loosen its current dependency on -12 (Android playback) so it can run after -8/-9 without the native apps.

Queue mechanics: the order lives in each job's `depends_on`. Implementing the reorder = clear -6's failed state and requeue it, set -7 on -6, set -8 and -9 both on -7 (parallel), -10 on -8+-9, and drop -16's -12 dep in favour of -8+-9.

## What defers

-8 (short term), -9, -10, -11, -12, -13, -14, -15 — all defer past watchable v1. Only **-6 and -7** gate day one.

## Risks / flags

1. **-6's uncommitted tree is the main risk.** ~20 untracked files + a tracked diff on a branch 34 commits behind main. A careless round loses it or PRs a stale base. The requeue instruction must say: commit to `phase-reel` rebased on `origin/main` *first*, then finish admin + tests.
2. **Admin screen completeness unverified** — the router has `#/admin` but no page file; acceptance 2 (add the test library + trigger a scan from the UI) may need a real build, not a patch.
3. **Day-one content is demo-grade until the NAS share exists.** Watchable v1 is still worth shipping (it proves scan→metadata→stream→resume end-to-end), but the first *real* watch needs Nathan to create the `Jarviss` share (or grant read on `Plex`). Worth a line in the 08:00 digest.
4. **Codec expectation:** day-one watchability covers H.264/MP4. H.265 — likely most of the real library — is unwatchable in-browser until -8 lands. Set that expectation for the first watch.

## Recommendation

Requeue -6 scoped as "finish the existing web UI" (rebase → verify → admin → PR), then run -7, then stop for a live browser watch of one test clip. That is the day-one v1 — two jobs, not six. Queue -8 and -9 as a parallel second wave, -10 after them, and keep apps + Tailscale deferred exactly as the plan stages them. In parallel, ask Nathan for the NAS share so v1 can point at real media instead of three demo clips.
