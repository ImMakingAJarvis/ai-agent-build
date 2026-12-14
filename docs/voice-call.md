# Voice call — the conversational VRAM takeover

Nathan (voice, 2026-11-18): talk to the system like a call — wake word,
then a trigger phrase ("talk to me"), and the conversational model takes
over the GPU for the whole session: short back-and-forth, ending on
"okay, thanks, bye" or 5 minutes of no one talking to it. While it is
listening it hears the room but only responds when addressed (loud
enough); background conversation does not interrupt it.

This doc is the design. The mechanics live in `scripts/voice_service.py`
(session state machine), `scripts/jarvis-swap` (`--voice`), and
`cmd/resourced` (`POST/DELETE /window/voice`, `POST /window/voice/extend`); the runbook for a live
test is at the bottom.

The LiveKit Agents voice loop (real-time VAD/turn detection + tools, no
GPU swap) is a separate path: docs/livekit-voice.md.

## The pieces

- **Session owner** = the `jarvis-voice` container. It hears every
  utterance (satellite text turns, `/voice` audio, `/voice/ws` real-time
  audio), decides when a call starts/ends, and owns the idle timer.
- **Call engine** = a second brain: compose service `engine-voice`
  (container `jarvis-engine-voice`), the same 27B GGUF as the brain,
  fresh short context (`--parallel 1 --ctx-size 32768`), port 11436.
  Profile-gated (`profiles: ["voice"]`) so it never starts on its own —
  only `jarvis-swap out --voice` starts it.
- **The window** = a voice swap window, the same mechanism as the game
  window (resourced holds it open in steady state instead of the tick
  policy deciding). `jarvis-swap out --voice` stops the brain, starts
  engine-voice, waits for its health; `in` reverses. The voice service
  requests the window through resourced (`POST /window/voice`) and
  releases it (`DELETE /window/voice`); resourced's
  `AcquireForVoice`/`ReleaseFromVoice` run the swap under the same
  `swapMu` serialization the game path uses, and the 30s tick holds an
  open voice window steady (like game).
- **Failsafe** = two bounds, both from the call's own duration (vc-3).
  The call carries a time limit: `POST /window/voice` takes
  `{"minutes": N}` (default 60, clamped 5..240; extendable in 15-minute
  steps via `POST /window/voice/extend`, capped at 240 total). resourced
  holds the deadline in memory and its 30 s tick releases the window
  when it passes ("call time limit reached"); the watchdog maintenance
  window opened BEFORE the brain stops is armed at **duration + 30
  minutes** and re-armed on every extend. A wedged voice session, a
  dead jarvis-voice, or a crashed resourced can never strand the brain:
  at the maintain deadline the watchdog re-arms it.

## Session lifecycle

States in `voice_service.py` (single session at a time):

```
idle ──trigger phrase──▶ opening ──window open + engine-voice healthy──▶ active
 ▲                                                                  │
 └────────────── goodbye phrase / idle 5 min / max 60 min ◀──────────┘
```

- **Trigger** (starts a call, matched on the transcript): "talk to me",
  "let's talk", "let's chat", "start a conversation", "start a call",
  "chat with me", "I want to talk", "have a conversation". The trigger
  turn itself gets a canned reply ("On it — spinning up my conversation
  brain, give me a couple of minutes"), no LLM call: the window takes
  1–3 min (the satellite's 120 s timeout would otherwise time out the
  turn).
- **While `opening`**: normal turns still work, on the normal path
  (brain if it still answers — `out` may not have completed yet — else
  the existing iGPU fallback). No second window request.
- **While `active`**: turns go to the call engine — with
  `VOICE_CALL_ENGINE=moshi` (default) the audio is a live stream
  (MoshiBridge, see "Moshi mode" below); with `brain`, to engine-voice
  (`http://engine-voice: 11436`, model `jarvis-brain`) with a
  call-specific system prompt (short, conversational, 1–3 sentences) — and
  either way the call keeps a SEPARATE session history (the call does not
  pollute the normal voice history and vice versa).
  If engine-voice is down mid-call, the turn degrades to the normal
  `resolve_llm` path (brain/fallback) — the call keeps working, just
  slower, and `/voice/session` shows `engine: down`.
- **End**: a goodbye phrase ("bye", "goodbye", "see you", "that's all",
  "thanks, bye", "good night", "talk later", …) → a short canned
  goodbye, release the window, back to `idle`. Or 5 min
  (`VOICE_SESSION_IDLE_S=300`) with no *addressed* speech — the idle
  watchdog checks every 30 s. Or 60 min total (`VOICE_SESSION_MAX_S`).
- **Degraded mode**: if resourced is unreachable when a trigger lands,
  the session still starts (turns use the normal path — the brain is
  still up, no VRAM takeover). `/voice/session` says
  `window: not requested (resourced unreachable)`; the next trigger or
  watchdog tick retries.

## Addressed gating (the "is it for me" check)

The call hears everything the mics pick up. An utterance counts as
*addressed* — gets a reply and resets the idle timer — only if it is
loud enough:

- **Audio paths** (`POST /voice`, `/voice/ws`): RMS of the utterance
  buffer in dBFS. Below `VOICE_LEVEL_MIN_DB` (default −40) → the turn
  is ignored: no reply, no history, no timer reset. `/voice` answers
  `{"status": "ignored", "reason": "not addressed"}` (JSON, not audio);
  the WS sends a `{"type":"status","status":"ignored"}` frame.
  Normal speech at normal distance is roughly −30…−18 dBFS;
  background conversation at distance is below −40. The threshold is
  env-tunable per room (`VOICE_LEVEL_MIN_DB`).
- **Text path** (HA satellite, `/voice/json`): no audio level exists,
  but every satellite turn is already wake-gated ("okay jarvis, …") —
  background conversation never produces a satellite turn. So a text
  turn is always addressed.
- Trigger and goodbye phrases bypass the level check (they define the
  session's edges; a quiet "bye" should still end the call).

## Moshi mode (VOICE_CALL_ENGINE=moshi, the default)

The default call engine is Moshi (Kyutai's full-duplex speech-to-speech
model, the `moshi` container — specs/moshi.md, docs/moshi-voice-plan.md),
not the legacy 27B (engine-voice): while the window is open, audio is a
live stream, not a turn.

- **Live both ways.** `MoshiBridge` in `voice_service.py` opens moshi's
  `/api/chat` WebSocket when the window opens (moshi holds one
  conversation at a time — a server-side lock — so the bridge keeps at
  most one connection; a second would sit behind the lock). Every
  `/voice/ws` binary frame is linearly resampled 16→24 kHz and
  opus-encoded (sphn — the same codec path as Moshi's own clients)
  straight into moshi; moshi's reply opus is decoded and streamed back to
  the same client as the usual small 24 kHz WAV chunks. No STT/LLM/TTS
  per turn: the reply starts at the model's ~200 ms latency, not after a
  pipeline. moshi's inner-monologue tokens (`b"\x02"` frames) are logged and surfaced
to the clients, throttled (~2 s, as "Moshi is saying: …").
- **whisper stays the supervisor.** On "end" the buffered segment is
  still transcribed — that is what detects trigger/goodbye and applies the
  addressed level gate. An addressed non-goodbye utterance while live
  returns kind `"live"`: no LLM/TTS turn (Moshi already answered), the
  client goes back to listening and the bridge keeps streaming both ways.
  Trigger and goodbye still get their canned edge-tts replies.
- **The text satellite paths keep the LLM.** `POST /voice` (file audio)
  and `/voice/json` (HA text) are never "live" — their audio/text is not
  in the stream — so they take the turn path. In a moshi window
  engine-voice is down and the brain is out, so that path degrades to the
  iGPU model: the satellite keeps working, on the small brain.
- **Mid-call degradation.** If moshi dies mid-call the bridge's reader
  closes, the session pushes a status line to the clients and `live` goes
  false: whisper still supervises and the next turn takes the normal route
  (iGPU in a moshi window). If the bridge fails to connect when the window
  opens (moshi not ready), the call degrades the same way from the start —
  `/voice/session` shows `live: false`.

## VoiceChat mode (VOICE_CALL_ENGINE=voicechat, optional)

NVIDIA NemotronLabs VoiceChat (11B, full-duplex, tool calling) in the
`voicechat` container (specs/voicechat.md, docs/voicechat-spike.md). The
`VoiceChatBridge` in `voice_service.py` mirrors the Moshi bridge: it opens
`/v1/realtime` when the window opens and `/voice/ws` PCM streams both ways
(16 kHz PCM16 in, 24 kHz out as WAV chunks). Differences from Moshi:

- **One tool, `send_to_brain(text)`**, declared in `session.update`:
  "pass Nathan's request to Jarvis's main brain; use it for anything you
  can't answer in conversation (scheduling, looking things up, building)".
  The handler runs as a background task so the audio never waits: it calls
  `ask_chat` (schedule_job / search_jobs; the iGPU model while the brain is
  out) and returns a short line ("Done — Scheduled job …") as the
  `function_call_output`, which VoiceChat speaks. The line is also pushed
  to the clients as a status.
- **Silence is fed** when the client sends nothing (the server steps in
  160 ms and needs real-time input).
- whisper still supervises (trigger/goodbye/gating); a failed connect or a
  mid-call death degrades to the normal route, as for Moshi.

Status: written against the documented protocol; the vc-1 spike's server
did not hear its input yet, so the tool round trip is not verified live.

## The VRAM window

- `jarvis-swap out --voice --reason <r> --force`: like the game window
  (NO photo services — voice does not generate photos), plus:
  `docker compose --profile voice up -d engine-voice` + wait for
  `127.0.0.1:11436/health` (15 min, 27B Q4 load). The round guard
  counts only **driver-local** running jobs (see below), so a voice
  window can open while an igpu round is running.
- `jarvis-swap in`: stops `jarvis-engine-voice` (with art/bench) before
  starting the brain.
- resourced: `POST /window/voice` (optional `{"reason","minutes"}`
  body; minutes default 60, clamp 5..240) → `AcquireForVoice`
  (idempotent steady-state no-op if already open for voice) →
  `out --voice --maintain <duration+30>m`; `POST /window/voice/extend`
  `{"minutes": 15}` → `ExtendVoice` (deadline += minutes, capped at 240
  total from call start; maintain re-armed to new total + 30; answers
  `{"until": RFC3339}`); `DELETE /window/voice` → `ReleaseFromVoice`
  (only closes windows whose `for` list contains "voice"). The 30s tick
  holds an open voice window exactly like game — the queue policy never
  closes a window the voice service owns — but releases it when the
  call's own deadline passes (reason "call time limit reached", vc-3).

### The call preempts (card vc-4)

The 4090's tenants are ranked `game (0) > voice call (1) >
photo/capability (2) > local agent round (3)`, and the order lives in one
function — `tenantRank()` in `cmd/resourced/window.go` — so pf-8's
settings page can replace the constants with a configured list.

- **A call takes the window from photo/capability work.**
  `AcquireForVoice` no longer refuses when the window belongs to a lower
  rank: it revokes that window's GPU leases (a `lease.released` event per
  lease — the capability workers stop and requeue their work, EVB-30),
  publishes `window.preempted` / `window.closed`, closes the window and
  opens the voice one. Two brackets, not a conversion.
- **A game always wins.** `AcquireForVoice` still refuses against a game
  window (the call degrades to the normal LLM path), and
  `AcquireForGame` over a live call publishes `window.preempted
  {tenant: voice, by: game}`, drops the call's GPU lease, and POSTs
  `/voice/session/preempt` to the voice service.
- **The goodbye.** That POST makes `CallSession.preempted()` synthesize
  `CALL_PREEMPTED_REPLY` ("A game started — I have to hang up.") and push
  it through the live bridge's sinks (`Bridge.push_audio`, the same path
  the engine's own audio takes), then end the call. Canned, no LLM turn:
  the GPU is going away. resourced waits `VOICE_PREEMPT_GRACE` (default
  10s) for the window to stop being voice's and takes it regardless — the
  goodbye must not be able to strand the 4090.
- **A local round is asked to yield, not waited for.** When the round
  guard is what fails the open, resourced writes agent-run's
  `restart-signal` (`$JARVIS_CONF/restart-signal`, content `voice-call`)
  and retries. The cut round is requeued and re-runs in a fresh
  conversation; `jarvis-jobs next` skips driver-local jobs while the
  brain is out, so it resumes after the call. `VOICE_YIELD_TRIES` (3)
  asks, `VOICE_YIELD_WAIT` (5s) between them.
- **Nothing else closes a voice window**: the call ending, its time limit
  (vc-3), the watchdog maintain window, or a game.
- **Round guard narrowing** (this PR): the guard previously counted
  *any* running job as "a round is using the brain". That is only true
  for `driver: local` jobs — igpu rounds run on the iGPU and are
  unaffected by a brain stop. The guard now reads each running job's
  driver (`jarvis-jobs show`) and counts local ones. Invariant 1
  (never stop the brain mid-round) is unchanged for brain rounds; it
  lets voice/test windows open while igpu work runs.

## Failure modes — all bounded, none lose the brain

- **engine-voice fails to load** (27B won't fit, corrupt GGUF): `out`
  times out after the health wait → the window is not reported open;
  the voice service sees `window: requested, not open`, keeps the
  session on the degraded path, and retries on the next trigger. The
  maintain deadline re-arms the brain either way.
- **The voice service dies mid-call**: the session and its timer die
  with it; the window stays open until resourced's tick hits the call's
  deadline ("call time limit reached") or — if resourced died with it —
  the maintain deadline (duration + 30) re-arms the brain. Nothing
  polls forever.
- **resourced dies mid-call**: `AcquireForVoice`/`ReleaseFromVoice`
  are the only window drivers for voice; if resourced is down, the
  voice service retries on each trigger and the session degrades (no
  takeover). The in-memory call deadline is lost with it, so the tick
  holds a deadline-less window — the on-disk maintain deadline (duration
  + 30 from the last successful `out`) bounds the brain-down time.
- **A local job is queued mid-window**: `jarvis-jobs next` skips it
  (brain down); it runs after the window. Same as photo/game.
- **The call runs long**: the session ends itself (its own max, or the
  release path), or — if the session cannot — resourced's tick releases
  the window at the call deadline ("call time limit reached") and `in`
  re-arms the brain; the maintain (duration + 30) is the outer bound
  either way, so nothing else could have re-armed it first.
- **Trigger while a game window is open** (or vice versa): the swap
  is serialized by resourced's `swapMu`. A game is never preempted — the
  call's request reports not available and the session degrades (normal
  path). A capability window is the other way round: the call preempts
  it (vc-4, above), the displaced workers requeue. No double-stop either
  way.

## Endpoints

- `GET /voice/session` — `{state, window, turns, live, running_s?, idle_s?,
  window_error?}` (`live`: the MoshiBridge is connected and the call is
  active). Used by the test and the dashboard.
- `POST /voice/session/force-end` — kill switch: end the session and
  release the window, no goodbye phrase needed.
- `POST /voice/session/preempt` `{"reason": "..."}` (optional body) —
  called by resourced when a game takes the window (card vc-4): says
  `CALL_PREEMPTED_REPLY` into the live call, then ends it. No active call
  → `{"status": "no active call"}`.

## Test run (the "maybe we could do a test run")

`scripts/voice_session_test.py` runs inside the voice container
(`docker exec jarvis-voice python3 /opt/jarvis-voice/scripts/voice_
session_test.py`) — it has edge-tts, httpx, numpy, soundfile, reaches
the service on 127.0.0.1:8100 and the engines by compose name
(`engine:11434`, `engine-voice:11436`). It needs **no round running**
(it stops the brain), so it is queued as a `-driver igpu` job whose
instructions are: run the script, read its PASS/FAIL, notify Discord,
finish 0/1.

Steps: clean slate (force-end a call left open by a dead previous run)
→ synthesize "Okay, talk to me." → `POST /voice` (expect the canned
opening, `state=opening`) → poll `/voice/session` until
`state=active` + `window=open` (≤6 min: window + engine load) →
(engine=moshi) a live round-trip over `/voice/ws` (the turn is streamed
as 16 kHz frames and moshi's reply comes back as 24 kHz WAV chunks) → a
normal turn (expect WAV + `X-Reply`; with engine=moshi it is answered via
the iGPU fallback) → a quiet background turn at
~−45 dBFS, below the −40 gate (expect `{"status": "ignored"}`) →
"Okay, thanks, bye." (expect the canned goodbye, `state=idle`) → poll
until `window=closed` + brain healthy on `engine:11434` (≤6 min) →
PASS/FAIL on the last line, exit 0/1, each step logged with
timestamps.

A **live** run by Nathan: say "okay jarvis, talk to me" to a satellite,
wait for the "spinning up" reply (a couple of minutes), then just talk.
"Okay, thanks, bye" ends it. `jarvis-swap status` and
`/voice/session` show the whole time what is happening.
