#!/usr/bin/env python3
"""
voice_session_test.py — end-to-end test run of the voice call (docs/voice-call.md).

Runs INSIDE the voice container, where it can reach the service on
127.0.0.1:8100, the engines by compose name (engine:11434,
engine-voice:11436), and edge-tts for the synthetic speech:

    docker exec jarvis-voice python3 /opt/jarvis-voice/scripts/voice_session_test.py

Steps:
  0. If a call is already active (a previous run died mid-call), end it
     and wait for idle + window closed.
  1. Say "Okay, talk to me." (synthesized) via POST /voice. Expect the
     canned opening reply and state=opening.
  2. Poll GET /voice/session until state=active + window=open (the swap
     window: brain out, call engine up) — up to 6 minutes. When
     VOICE_CALL_ENGINE=moshi (the default), also confirm moshi itself is
     ready — any 2xx on GET moshi:8998/ (it has no /health endpoint) —
     before the first turn; the "brain" engine adds no extra check.
  2.5 (engine=moshi only) Live round-trip over /voice/ws: the synthesized
     turn is streamed as 16 kHz PCM16 frames; the MoshiBridge forwards it
     to moshi in real time and moshi's reply streams back as 24 kHz WAV
     chunks (no STT/LLM/TTS turn — kind "live").
  3. One normal turn via POST /voice -> expect a WAV reply. With engine=
     moshi this answers via the iGPU fallback (engine-voice is down in a
     moshi window) — the text-satellite path stays on the LLM.
  4. One quiet turn (attenuated to ~-45 dBFS, below the -40 gate) ->
     expect {"status": "ignored"} (background noise, no reply).
  5. Say "Okay, thanks, bye." -> expect the canned goodbye and state=idle.
  6. Poll until window=closed and the brain engine (compose name
     engine:11434) is healthy again — up to 6 minutes.

Prints one line per step with timestamps; the last line is "PASS ..." or
"FAIL: ..." and the exit code is 0/1.
"""

import asyncio
import contextlib
import io
import json
import os
import sys
import time
import urllib.parse

import edge_tts
import httpx
import numpy as np
import soundfile as sf

BASE = os.getenv("VOICE_TEST_BASE", "http://127.0.0.1:8100")
BRAIN_URL = os.getenv("VOICE_TEST_BRAIN", "http://jarvis-engine:8080")
USER = os.getenv("VOICE_USER", "")
PASS = os.getenv("VOICE_PASS", "")
TTS_VOICE = os.getenv("TTS_VOICE", "en-US-GuyNeural")

# The call's conversational engine — the same value the voice service and
# jarvis-swap read (VOICE_CALL_ENGINE in the container's env, from
# ~/.config/jarvis/local.env). "moshi": the full-duplex model in its own
# container (compose name moshi:8998 from here); "brain": the legacy
# engine-voice on :11436 (the turn path is unchanged, no extra check).
CALL_ENGINE = os.getenv("VOICE_CALL_ENGINE", "moshi").strip().lower()
MOSHI_URL = os.getenv("MOSHI_URL", "http://moshi:8998")
VOICECHAT_URL = os.getenv("VOICECHAT_URL", "http://voicechat:8125")
# Live-bridge engines: the round trip over /voice/ws applies to both.
LIVE_ENGINES = ("moshi", "voicechat")
MOSHI_READY_TIMEOUT_S = int(os.getenv("VOICE_TEST_MOSHI_READY_TIMEOUT_S", "60"))

OPEN_TIMEOUT_S = int(os.getenv("VOICE_TEST_OPEN_TIMEOUT_S", "360"))
CLOSE_TIMEOUT_S = int(os.getenv("VOICE_TEST_CLOSE_TIMEOUT_S", "360"))

OPENING_TEXT = "Okay, talk to me."
TURN_TEXT = "What time is it right now?"
QUIET_TEXT = "The weather looks okay for a walk later today."
GOODBYE_TEXT = "Okay, thanks, bye."


def log(msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)


def auth():
    return (USER, PASS) if USER else None


async def synth_wav(text: str, gain_db: float = 0.0) -> bytes:
    """Synthesize text with edge-tts, return a 16-bit PCM WAV.

    gain_db attenuates the result (negative = quieter) — used for the
    background-noise turn that must fall below the addressed gate.
    """
    communicate = edge_tts.Communicate(text, TTS_VOICE)
    buf = io.BytesIO()
    async for chunk in communicate.stream():
        if chunk["type"] == "audio":
            buf.write(chunk["data"])
    buf.seek(0)
    data, sr = sf.read(buf, dtype="float64")
    if gain_db:
        data = np.clip(data * (10.0 ** (gain_db / 20.0)), -1.0, 1.0)
    out = io.BytesIO()
    sf.write(out, data, sr, format="WAV", subtype="PCM_16")
    out.seek(0)
    return out.read()


async def post_voice(client, wav: bytes):
    return await client.post(
        f"{BASE}/voice",
        files={"file": ("test.wav", wav, "audio/wav")},
        timeout=200.0,
    )


async def get_session(client):
    r = await client.get(f"{BASE}/voice/session", timeout=10.0)
    r.raise_for_status()
    return r.json()


def is_audio(r) -> bool:
    return r.headers.get("content-type", "").startswith("audio")


async def moshi_round_trip() -> str:
    """Moshi-mode live round trip over /voice/ws (docs/voice-call.md,
    "Moshi mode"). Streams the synthesized turn to the service as 16 kHz
    PCM16 frames; while the session is live the MoshiBridge forwards every
    frame to moshi and moshi's reply streams back as small 24 kHz WAV
    binary frames (no STT/LLM/TTS turn — the "end" gets kind "live").

    Returns "ok (...)" on success, else an error string. Needs the session
    active + the window open + moshi ready (the caller checks all three).
    """
    import websockets  # in the voice image (uvicorn[standard] dependency)
    ws_url = BASE.replace("http://", "ws://") + "/voice/ws"
    if USER:
        ws_url += f"?token={urllib.parse.quote(PASS)}"
    try:
        async with websockets.connect(ws_url, max_size=None, open_timeout=10) as ws:
            init = json.loads(await ws.recv())
            if init.get("type") != "status":
                return f"ws init: {init}"
            await ws.send(json.dumps({"type": "start", "sampleRate": 16000}))

            # The turn as 16 kHz PCM16 (edge-tts is 24 kHz — resample).
            wav = await synth_wav(TURN_TEXT)
            data, sr = sf.read(io.BytesIO(wav), dtype="float64")
            if sr != 16000:
                n = int(len(data) * 16000 / sr)
                data = np.interp(
                    np.linspace(0, len(data) - 1, n), np.arange(len(data)), data
                ).astype(np.float32)
            pcm16 = (np.clip(data, -1.0, 1.0) * 32767.0).astype(np.int16).tobytes()

            got_audio = 0
            read_err = ""

            async def drain():
                nonlocal got_audio, read_err
                while True:
                    try:
                        msg = await ws.recv()
                    except websockets.ConnectionClosed:
                        return
                    if isinstance(msg, (bytes, bytearray)):
                        got_audio += len(msg)
                    else:
                        d = json.loads(msg)
                        if d.get("type") == "error":
                            read_err = str(d.get("message", d))
                            return

            drain_task = asyncio.create_task(drain())
            try:
                # Stream at real-time pace: 100 ms of audio per 100 ms.
                for i in range(0, len(pcm16), 3200):
                    await ws.send(pcm16[i:i + 3200])
                    await asyncio.sleep(0.1)
                await ws.send(json.dumps({"type": "end"}))
                # Moshi answers in a couple of seconds and speaks a few more;
                # give it time while the drain collects the reply.
                await asyncio.sleep(12)
            finally:
                drain_task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await drain_task
    except Exception as e:
        return f"ws: {e}"
    if read_err:
        return f"ws error: {read_err}"
    if got_audio < 2000:
        return f"only {got_audio} bytes of audio back (want a spoken reply)"
    return f"ok ({got_audio} bytes of 24 kHz WAV audio back from {CALL_ENGINE})"


async def main() -> int:
    failures = []
    async with httpx.AsyncClient(auth=auth()) as client:
        # -- 0. clean slate: end a call left open by a previous run ---------
        s = await get_session(client)
        log(f"Initial session: {json.dumps(s)}")
        if s.get("state") != "idle" or s.get("window") not in (None, "closed"):
            log("Call already in flight — force-ending before the test")
            await client.post(f"{BASE}/voice/session/force-end", timeout=10.0)
            deadline = time.monotonic() + CLOSE_TIMEOUT_S
            while time.monotonic() < deadline:
                s = await get_session(client)
                if s.get("state") == "idle" and s.get("window") in (None, "closed"):
                    break
                await asyncio.sleep(5)
            else:
                failures.append(f"clean-slate: still not idle/closed: {s}")

        # -- 1. trigger ------------------------------------------------------
        log("Trigger: " + OPENING_TEXT)
        r = await post_voice(client, await synth_wav(OPENING_TEXT))
        if r.status_code != 200:
            failures.append(f"trigger: HTTP {r.status_code} {r.text[:200]}")
        else:
            log(f"Trigger: X-Transcript={r.headers.get('X-Transcript')!r} "
                f"X-Reply={r.headers.get('X-Reply')!r}")
        s = await get_session(client)
        log(f"Session after trigger: {json.dumps(s)}")
        if s.get("state") not in ("opening", "active"):
            failures.append(
                f"trigger: state={s.get('state')!r} (want opening/active) — "
                "whisper likely misheard the trigger phrase"
            )

        if not failures:
            # -- 2. wait for the window: state=active + window=open ----------
            log(f"Waiting for the swap window (<= {OPEN_TIMEOUT_S}s)...")
            ok = False
            s = {}
            deadline = time.monotonic() + OPEN_TIMEOUT_S
            while time.monotonic() < deadline:
                s = await get_session(client)
                if s.get("state") == "active" and s.get("window") == "open":
                    ok = True
                    break
                if s.get("state") == "idle":
                    break  # the call ended on its own
                await asyncio.sleep(5)
            if not ok:
                failures.append(
                    f"window: not active+open within {OPEN_TIMEOUT_S}s: {s}"
                    + (f" (window_error: {s.get('window_error')})"
                       if s.get("window_error") else "")
                )
            else:
                log(f"Window open, call active: {json.dumps(s)}")
                if CALL_ENGINE == "voicechat":
                    # voicechat readiness: 2xx on /v1/realtime/health once the
                    # bundle is loaded (jarvis-swap waited for it already).
                    log(f"Checking voicechat ready at {VOICECHAT_URL}/v1/realtime/health ...")
                    vcode, verr = 0, ""
                    deadline = time.monotonic() + MOSHI_READY_TIMEOUT_S
                    while time.monotonic() < deadline:
                        try:
                            vr = await client.get(
                                VOICECHAT_URL + "/v1/realtime/health",
                                timeout=10.0)
                            if vr.status_code < 300:
                                vcode = vr.status_code
                                break
                            verr = f"HTTP {vr.status_code}"
                        except Exception as e:
                            verr = str(e)
                        await asyncio.sleep(2)
                    if vcode:
                        log(f"voicechat ready (HTTP {vcode})")
                    else:
                        failures.append(
                            f"voicechat: not ready within "
                            f"{MOSHI_READY_TIMEOUT_S}s ({verr})")
                if CALL_ENGINE == "moshi":
                    # moshi readiness: any 2xx on / (it has no /health
                    # endpoint — same signal jarvis-swap's wait_http uses).
                    # jarvis-swap already waited for this before the window
                    # reported open, so this is a fast confirmation: if moshi
                    # is not up here, the turns would silently route around
                    # it, which is exactly what this check exists to catch.
                    log(f"Checking moshi ready at {MOSHI_URL}/ ...")
                    mcode, merr = 0, ""
                    deadline = time.monotonic() + MOSHI_READY_TIMEOUT_S
                    while time.monotonic() < deadline:
                        try:
                            mr = await client.get(MOSHI_URL + "/", timeout=10.0)
                            if mr.status_code < 400:
                                mcode = mr.status_code
                                break
                            merr = f"HTTP {mr.status_code}"
                        except Exception as e:
                            merr = str(e)
                        await asyncio.sleep(2)
                    if mcode:
                        log(f"moshi ready (HTTP {mcode} on {MOSHI_URL}/)")
                    else:
                        failures.append(
                            f"moshi: not ready within {MOSHI_READY_TIMEOUT_S}s "
                            f"({merr})"
                        )

            if not failures:
                if CALL_ENGINE in LIVE_ENGINES:
                    # -- 2.5 live round-trip over /voice/ws -------------------
                    log(f"{CALL_ENGINE} live round-trip over /voice/ws: " + TURN_TEXT)
                    rt = await moshi_round_trip()
                    if rt.startswith("ok"):
                        log(f"{CALL_ENGINE} live round-trip: " + rt)
                    else:
                        failures.append(f"{CALL_ENGINE} live round-trip: {rt}")

                # -- 3. one normal turn --------------------------------------
                log("Turn: " + TURN_TEXT)
                r = await post_voice(client, await synth_wav(TURN_TEXT))
                if r.status_code != 200 or not is_audio(r):
                    failures.append(f"turn: HTTP {r.status_code} {r.text[:200]}")
                else:
                    log(f"Turn reply: {r.headers.get('X-Reply')!r} "
                        f"(X-Session={r.headers.get('X-Session')!r})")

                # -- 4. one quiet turn: background noise, must be ignored ----
                log("Quiet turn (~-45 dBFS): " + QUIET_TEXT)
                r = await post_voice(client, await synth_wav(QUIET_TEXT, gain_db=-45))
                if r.status_code == 400 and "No speech" in r.text:
                    failures.append(
                        "quiet turn: too quiet even for STT — raise the gain "
                        "in voice_session_test.py"
                    )
                elif r.status_code != 200:
                    failures.append(f"quiet turn: HTTP {r.status_code} {r.text[:200]}")
                elif is_audio(r):
                    failures.append(
                        f"quiet turn was ANSWERED (gate failed): "
                        f"X-Reply={r.headers.get('X-Reply')!r}"
                    )
                else:
                    body = r.json()
                    if body.get("status") != "ignored":
                        failures.append(f"quiet turn: expected ignored, got {body}")
                    else:
                        log("Quiet turn ignored as expected")

                # -- 5. goodbye ------------------------------------------------
                log("Goodbye: " + GOODBYE_TEXT)
                r = await post_voice(client, await synth_wav(GOODBYE_TEXT))
                if r.status_code != 200 or not is_audio(r):
                    failures.append(f"goodbye: HTTP {r.status_code} {r.text[:200]}")
                elif "Talk soon" not in (r.headers.get("X-Reply") or ""):
                    failures.append(
                        f"goodbye: unexpected reply {r.headers.get('X-Reply')!r}"
                    )
                else:
                    log(f"Goodbye reply: {r.headers.get('X-Reply')!r} "
                        f"(X-Session={r.headers.get('X-Session')!r})")

        # -- 6. wait for the window to close and the brain to come back ------
        log(f"Waiting for the window to close + brain back (<= {CLOSE_TIMEOUT_S}s)...")
        s = {}
        closed = False
        deadline = time.monotonic() + CLOSE_TIMEOUT_S
        while time.monotonic() < deadline:
            s = await get_session(client)
            if s.get("state") == "idle" and s.get("window") in (None, "closed"):
                closed = True
                break
            await asyncio.sleep(5)
        if not closed:
            failures.append(
                f"close: window not closed within {CLOSE_TIMEOUT_S}s: {s}"
            )
        try:
            br = await client.get(f"{BRAIN_URL}/health", timeout=10.0)
            if br.status_code != 200:
                failures.append(f"brain: /health on {BRAIN_URL} -> {br.status_code}")
            else:
                log("Brain engine healthy again")
        except Exception as e:
            failures.append(f"brain: unreachable at {BRAIN_URL}: {e}")

    if failures:
        log("FAIL:")
        for f in failures:
            log(f"  - {f}")
        return 1
    log("PASS: trigger opened the call, one turn on the call engine, "
        "quiet turn ignored, goodbye closed the window, brain back up")
    return 0


if __name__ == "__main__":
    sys.exit(asyncio.run(main()))
