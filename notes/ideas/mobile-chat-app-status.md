# mobile-chat-app-status — the PWA is live and one step behind reality; the RN app is dead; two defects make its headline feature a lie

2026-11-27, think job. Sources: live probes (8443/8100), `docker logs
jarvis-voice`, specs/voice.md + specs/home-assistant.md, docs/mobile-chat-app.md,
docs/voice-call.md, PRs #76/#78/#79/#242/#303, job store (pr76-*), prior notes
`voice-latency-map.md` (11-20) and `voice-in-production.md` (11-23).

## What actually serves at :8443/app/ today

Live and working (probed this round): the `jarvis-voice` container serves the
PWA at `/app/` (200, manifest/sw.js/app.js/icons all up), alongside `/chat`,
`/voice`, `/voice/json`, `/models` (jarvis-brain + jarvis-igpu fallback),
`/voice/session`. The service itself is running **PR #303 code (deploy point
356ab85, PR still OPEN)** — streaming LLM + sentence-chunked TTS — so the PWA
inherits the current voice architecture automatically: it is served by the
same container that owns the call-mode state machine, the iGPU fallback, and
streaming. The PWA is **not architecturally stale**; it just never got the
session-awareness polish (it ignores `X-Session`, and doesn't handle the
`{"status":"ignored"}` reply a quiet mic tap returns).

Usage record (whole container log): **exactly one real session** — Nov 18
18:13–18:17 UTC from Nathan's phone (111.1.2.216): asset loads, 7× POST /voice
(200/400/502), 1× POST /chat. Nothing since — 9 days. The satellite path
(`/voice/json`) has had **zero real turns ever**; all `/voice/json` traffic in
the last 72 h is my own in-container PR #303 tests (Nov 26). The HA satellite
is online + idle; its end-to-end (wake → STT → HA TTS) was never verified in
production (known: Assist STT dead since ~10-23, "wake fires then nothing").

## Plan vs live voice path

The Oct-27 plan made the phone PWA *the* voice interface. Since Nov 18 the
live path is different: hands-free voice = HA Voice Preview satellite (wake
word + STT on the HA box) → wake-gated text → `/voice/json` → brain → HA's own
TTS; plus voice-call mode (docs/voice-call.md): "talk to me" → engine-voice
(27B, :11436) takes the GPU in a swap window for the session. The PWA remains
the phone surface (tap-to-talk + text chat), passively compatible with call
mode (trigger/goodbye phrases work server-side) but blind to it. **Gap =
adoption, not architecture**: no one is using either phone surface, and the
satellite is unused/broken.

## The defects that matter

1. **`schedule_job` has never worked in production** — the PWA's headline
   differentiator ("Queue that as a job", ⚙ chips). `tool_schedule_job`
   subprocesses `jarvis-jobs add`; the voice image installs no such binary and
   mounts no CLI (only the jobs state dir, ro). Confirmed twice Nov 18
   (FileNotFoundError, model retried + hallucinated success); still broken in
   the 356ab85 deploy. The pr76-app-verify checklist item "Queue that as a job
   actually schedules a job" could never pass.
2. **Deploy drift / orphaned feature**: the deployed PWA has client-side VAD
   auto-stop (5 s silence), but that code (PR #79, commit c0175fb) was
   **closed unmerged** — it exists only on branch `phase-pwa-mic-autostop` and
   in `/opt/jarvis-voice`. Any clean redeploy from main silently removes it.
   Repo `scripts/jarvis_app/app.js` (0 VAD refs) ≠ deployed (12).
3. **Production runs code that is not on main** (356ab85, PR #303 open).
   Fine short-term, but the next main-based redeploy must not lose #2's VAD.
4. The RN/Expo app (`jarvis-mobile/`) is a dead end: scaffold job failed,
   PR #242 merged, **pr76-app-verify skipped** (never ran), never used.
   Expo-Go-only distribution, zero traffic, ~10 files of maintenance.

## Options

1. **Kill the mobile direction outright** — drop `/app/` and `jarvis-mobile/`;
   text chat stays reachable via dashboard/Discord. Cheapest, but throws away
   the only phone surface and the (fixable) voice-queueing tool.
2. **Keep the PWA, fix the two real defects, drop the RN app** *(recommended)*.
   One small PR: (a) build `cmd/jarvis-jobs` into the voice image (multi-stage
   in docker/voice/Dockerfile — the source is in-repo; a ro host-binary mount
   is fragile across glibc versions) so `schedule_job` works; (b) cherry-pick
   c0175fb (VAD) into main to end the deploy drift; (c) delete/archive
   `jarvis-mobile/`. After PR #303 merges, redeploy voice from main and verify
   the PWA end-to-end (the pr76-app-verify WEB checklist, minus phone).
   Optional polish in the same or a follow-up PR: in-call banner from
   `X-Session`, handle `{"status":"ignored"}`.
3. **Keep as-is, touch nothing** — the PWA works; only fix `schedule_job` if
   Nathan actually asks voice to queue jobs. Costs nothing now, leaves the
   drift + broken headline feature in place.
4. **Invest in the satellite instead** — the unused hands-free path is the
   bigger gap; PWA stays a text-chat/job-queueing surface. (Separate decision;
   already flagged in `voice-in-production.md`.)

## Recommendation

Option 2. The PWA is small, live, and inherits the live voice path for free —
keeping it costs little. Its one honest defect is structural (the jobs CLI
missing from the image) and its one silent risk is the orphaned VAD commit;
both are one-PR fixes. Delete the RN app (verification was skipped, it was
never used, Expo Go is not a real distribution path for this). Leave the
satellite decision to the voice-in-production thread — it is a different job.
