# reel-vs-jellyfin — keep Jellyfin as the household's live server; Reel inherits client-by-client; the retire call belongs at Gate 2/Gate 4 (2026-11-23)

## What I found (live state, 2026-11-23)

- **Jellyfin is the only live media server.** `jarvis-jellyfin` is healthy on
  :8096 with NVENC verified — but it serves the **demo library** (3 synthetic
  clips): the NAS `Jarviss` share still does not exist, so no real library is
  mounted anywhere yet. It is the day-1 system + reference + fallback by plan.
- **Reel is a build, not a running server.** Code is on main (scaffold,
  scanner, TMDB metadata — PRs #178, #287, #289), but there is no compose
  service, nothing listens on :8122, and no `/var/lib/jarvis/reel`. The
  `evb37-demo` container running the `reel:local` image is a red herring — it
  runs `capworker-remote` (EVB-37 demo). The web UI from job -6 is uncommitted
  in the main working tree (-6 is `failed`); -7..-16 are parked in a
  dependency chain. Job -10 is the "Gate 2: parity report +
  replace/fork decision" job.
- **Gate 1 (2026-11-06, docs/reel/decisions.md):** build from scratch in Go,
  MIT (no Jellyfin code may be copied into the repo), server on the 4090 box
  (iGPU is a spare VAAPI transcoder), multi-user (Nathan + family/tenants),
  name stays "Reel". The plan itself stages Jellyfin as reference/fallback and
  puts the replace-vs-fork decision at Gate 2.

## The split of duties

Key point: **the library does not migrate** — both servers point at the same
read-only NAS mount when the `Jarviss` share exists (Reel's scanner is built
for that layout and keeps items a partial mount hides). What actually
transfers is **clients, user/watch state, and transcode capacity**, and each
has a natural handover point in the existing queue:

| Duty | Today | Handover when |
|---|---|---|
| Real library | nobody (no NAS share) | first scan of the `Jarviss` ro mount — both can share it |
| Browse/search (web) | Jellyfin web | -6 (Reel web UI) lands |
| Browser playback + resume | Jellyfin | -7 (direct play + resume) |
| Transcoding (H.265/MKV) | Jellyfin NVENC (proven) | -8 (NVENC HLS) live-verified on a real H.265 title |
| Users / profiles / watched | Jellyfin (per-user, verified) | -9 (users/auth/watched) |
| Android | Jellyfin official app | -12 (Reel Android playback) |
| iPhone/Apple TV | Swiftfin (Jellyfin's) | -14 (Reel Apple app; gated on Nathan's paid Developer account) |
| Remote access | Jellyfin (LAN only) | -15 (Tailscale) |

So the split is **per client, per capability, in queue order** — no big-bang
switch, no data migration. Until each row flips, the duty stays on Jellyfin,
which also keeps its plan role: the reference whose 12.x API behaviour
(session-attached progress, play-state gotchas in `docs/reel/jellyfin-baseline.md`)
is the spec Reel's API is matched against.

## Options

1. **A — Staged inheritance, both run (recommended).** Household stays on
   Jellyfin until each Reel capability is live-verified; flip clients one at a
   time (web → -6/-7, transcode → -8, users → -9, native → -12/-14). Running
   both is cheap (Jellyfin's idle cost is negligible; one shared ro NAS
   mount). One operating rule: don't run heavy concurrent transcoding on both
   servers — one 4090, brain holds ~19.6 GB; single-stream NVENC is verified
   safe, simultaneous multi-stream transcode across two servers is the OOM
   risk. (Reel's scan consumer already pauses under the gaming watchdog; the
   transcoder should honour the same budget.)
2. **B — Reel-first once v1 lands.** Flip the household to Reel at -6/-7,
   Jellyfin on standby. Only works if the family mostly watches browser /
   H.264-MP4; an H.265-heavy real library plus no phone client would degrade
   the household experience. Revisit at Gate 2, not now.
3. **C — Permanent device split.** Jellyfin keeps TV/phone (mature clients),
   Reel keeps web + the agent-facing API. Acceptable but means two stacks to
   run forever and Reel never proves itself — the default if native clients
   stall.
4. **D — Fork/contribution pivot at Gate 2** (the plan's third option). If the
   -10 parity report says Reel's API is close to Jellyfin's, forking Jellyfin
   (a separate repo — Gate 1's MIT/scratch rule constrains *this* repo, not a
   fork) or contributing upstream inherits Swiftfin + the official Android app
   for free, and the retire question dissolves: we'd run the fork. Fastest
   route to a single server if parity is high.
5. **E — Retire Reel, keep Jellyfin.** If Gate 2 shows a big parity gap or the
   series stalls, the plan's honest fallback: "step 1 alone gets you there."
   Park -7..-16, keep Jellyfin as the permanent answer. An outcome, not a
   failure.

## Recommendation

Option A now; D or E are the real branches, and the call belongs at **Gate 2
(-10)** — the parity report only makes sense after -8/-9, once Reel watches
end-to-end — with no retirement before **Gate 4 (-16)** field-test sign-off.

Concrete trigger to take Jellyfin down (all of):
1. Reel serves the real NAS library (share exists, scanned, browsable).
2. -8 verified live: an H.265 title transcodes on a phone or TV.
3. -9 verified: every household member has a working Reel account (resume +
   watched state).
4. Gate 4: a week of real household watching on Reel (web-first field test,
   rescoped per `reel-v1-scope.md`).

Then: `docker update --restart=no jarvis-jellyfin` (kept stoppable as
fallback; config + 12.x API notes stay at `/var/lib/jarvis/jellyfin`), and
delete the compose service only after ~a month without needing the fallback.
Reverse trigger: Gate 2 parity gap or series stall → option E.

## Next steps that unblock the decision

1. **The NAS `Jarviss` share is the single biggest blocker** — until it
   exists, both servers are demo-grade and the split is theoretical. Human
   action (Nathan).
2. Requeue -6 as "finish the existing web UI" (rebase the uncommitted tree
   onto `origin/main` first — risk documented in `reel-v1-scope.md`), then -7,
   then one live browser watch (the day-one bar).
3. Run -8 + -9 in parallel, then -10 (Gate 2) — this memo is its input.
4. When Reel is first deployed as a compose service, its spec should record
   the shared NAS ro mount and the "no concurrent multi-stream transcode
   across both servers" rule (for a later job, not this think job).
