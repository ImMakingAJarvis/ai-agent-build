# voice-in-production — four days of silence: one test burst, a broken schedule_job, and a verify blocked on a re-ask

2026-11-23, think job. Follows `notes/ideas/voice-latency-map.md` (2026-11-20).
Sources: `docker logs jarvis-voice` (container up since 2026-11-18 18:04 UTC,
4d 16h — the whole live window), HA entity states for the VPE satellite,
`notes/conversations/discord-2026-11-*.md`, job store, PR #244.

## Actual call volume: one session, then nothing

- **9 total POST /voice in the window** (7 × 200, 1 × 400, 1 × 502), **all
  between Nov 18 18:05–18:17 UTC** — the single test session from job
  chat-1795022578 ("I'm home and want to test the voice chat" → PR #263):
  7 requests from 111.1.2.216 (Nathan's phone, PWA), 2 from the host/docker
  side. **Zero voice turns for the other 4+ days.**
- **Satellite path (`/voice/json`): zero requests in the window.** The VPE
  satellite is online and idle on HA (assist_satellite `idle`, device
  `home`, assistant selected = `Jarvis`, wake word "Hey Jarvis") — so it is
  not down, it is unused (or HA routing silently drops; either way no
  traffic). The jarvis-chat Discord logs (Nov 19–23) contain no voice
  conversations, consistent.
- Log volume is dominated by the service's own 20 s TTL health probes to
  engine/memory/igpu (they fire in bursts around requests) and an
  unidentified docker-internal client (172.18.0.2) polling `/health`.
  Real turns are invisible at a glance in this noise.

## Failures and causes (all from the Nov 18 session)

1. **`schedule_job` is broken in production — confirmed twice.** Nathan
   asked the voice to queue work; the tool ran
   `FileNotFoundError: [Errno 2] No such file or directory: 'jarvis-jobs'`
   (18:18:11 and 18:18:31, the model retried). Root cause is structural,
   not drift: `voice_service.py` runs `JOBS_CLI` (default `jarvis-jobs`) as
   a subprocess, the voice Dockerfile never installs that binary, compose
   sets no `JOBS_CLI` and mounts only the jobs *state* dir (ro, for the
   worker-busy signal). Voice-side "queue a job for me" has **never worked**.
2. **502 on POST /voice (18:17:21):** the 27B engine returned 500 on a
   chat/completions mid tool-loop; the service maps that to 502. One-off,
   same contention window as the map's cold-TTFT probe (slots=2, my agent
   round running). Not systemic in the log.
3. **The map's 12 s turn was a correction pass** (model claimed it queued a
   job without calling the tool) — same session, right after schedule_job
   actually failed, so the model may have hallucinated success after the
   tool failure. The prompt guard exists but does not cover "report the
   failure honestly."
4. 1 × 400 (18:16:21): malformed client request, no detail logged.

## Real E2E latency vs the map's stage estimates

There is **no new latency data**: the only turn samples in production are
exactly the map's own n=7 (Nov 18 session) — service-side audio-path
pipeline **min 3.4 / p50 5.2 / max 12.0 s**. The map's per-stage numbers
(warm TTFT 0.29 s, cold ~3 s, edge-tts 0.7–1.2 s, whisper 1.3–1.9 s CPU)
were live probes on Nov 20 and remain the best available. The satellite
E2E (wake → first word, ~12 s per the stale README) is **still unverified**
— zero satellite turns means the satellite-side stages (wake, endpointing,
device STT, HA routing, HA Piper TTS) have no production data at all.
Instrumentation gap: no per-turn stage stamps in the service log, no
X-Elapsed on `/voice/json` (map option #3 was never implemented), and the
**deployed voice service is 268 commits behind main** (`/opt/jarvis-voice`
DEPLOYED_FROM = 58042da, an old dashboard commit) — so anything main has
gained, the running service lacks.

## Where Piper TTS verify (PR #244 follow-up) fits

`voice-tts-verify` is `waiting` (driver local), parked since Nov 12 on
Nathan's 3-choice answer (agent gets SSH to the HA box / he sets Piper
`length_scale` ≈ 0.65 in the HA UI / leave queued). That ask timed out
while he was away (~Nov 12–19); the Discord logs show **no reply through
Nov 23**. He is back, so it is one re-ask away. It is the only open item on
the satellite *audio* path — but with 0 satellite turns in 4.3 days, the
verify's AC4 "live sample + Nathan approval" needs him at the satellite
anyway. Natural shape: re-ask now, and do fix + A/B re-measure
(`tts_get_url` → ffprobe, PASS ≈ 3.5–4.2 s vs the 2.45 s measured) + a live
satellite sample in one interaction. The persona half of #244 (edge-tts
GuyNeural, `JARVIS_VOICE=jarvis`) is deployed and is what the Nov 18 PWA
turns heard.

## Options / next steps

1. **Re-ask Nathan the Piper choice on Discord (with buttons)** — unblocks
   `voice-tts-verify`; batch fix + re-measure + live sample into the one
   interaction that needs his ears. Cheapest unblock; he is back.
2. **Fix voice `schedule_job`: bake the `jarvis-jobs` CLI into the voice
   image** (build `cmd/jarvis-jobs`, or mount the installed binary + set
   `JOBS_CLI`). One Dockerfile/compose change + rebuild; verify with a real
   voice turn asking to queue a job. The only *confirmed* production bug —
   and it silently broke a feature the voice prompt actively advertises.
3. **Redeploy the voice service from current main** (268 commits behind)
   and add the map's option #3 there: log `stt/llm/tts` ms + route per turn
   in both endpoints (5 lines). Makes every future cut verifiable and gives
   the satellite path its first measurable data. Same PR as #2.
4. **Defer the big latency cuts** (stream LLM+TTS in sentence chunks, kill
   the double TTS — map options #1/#2). With 0 satellite turns in 4.3 days
   there is no usage to pay for the work, and the own-voice-channel design
   (`docs/voice-channel-design.md`) supersedes the HA routing path in the
   end. Revisit when usage exists or T11's harness lands.
5. Minor: extend the voice prompt guard to "if a tool fails, say so" (the
   12 s correction turn), and identify/quiet the `/health` poller when the
   service is redeployed.

## Recommendation

Do **#2 + #3 as one small voice PR** (bake the CLI, deploy from main,
per-turn stage logging) — it fixes the confirmed breakage and finally makes
the satellite path measurable. **Re-ask the Piper choice today (#1)**; when
he answers, run the verify in one pass. **Hold #4** — the volume data says
the satellite is not being used, and building for the direct voice channel
is the durable bet.
