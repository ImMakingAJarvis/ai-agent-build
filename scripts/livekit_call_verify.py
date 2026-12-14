#!/usr/bin/env python3
"""End-to-end LiveKit voice-call verification (card livekit-7).

Places a real call into room `jarvis` without a browser or microphone:

  1. mints a room-join JWT the same way the browser page does
     (GET /livekit/token on jarvis-voice, Basic auth),
  2. synthesizes a test utterance with the persona voice
     (POST /v1/audio/speech) and decodes it to 48 kHz mono s16 PCM,
  3. joins the room with the Python RTC client and publishes the utterance
     as a MICROPHONE-source track — the default SOURCE_UNKNOWN is silently
     ignored by livekit-agents' audio input (docs/livekit-voice.md),
  4. waits for the agent's reply, recording anything non-silent,
  5. transcribes the recording back through /v1/audio/transcriptions and
     prints the agent's words.

A non-empty agent_reply_text with a matching utterance means the full
STT → LLM → TTS chain works on the live stack. Per-stage evidence lives in
the logs: the agent's STT/TTS calls show up in `docker logs jarvis-voice`
(POST /v1/audio/{transcriptions,speech}) and the dispatch/join in
`docker logs jarvis-livekit-agent`.

Run it inside the agent container (it resolves the compose hostnames
`voice` and `livekit`), e.g.:

    docker cp scripts/livekit_call_verify.py jarvis-livekit-agent:/tmp/
    docker exec jarvis-livekit-agent python3 /tmp/livekit_call_verify.py

Environment (all optional):
  VERIFY_VOICE_URL    jarvis-voice base URL   (default http://voice:8100)
  VERIFY_LIVEKIT_WS   SFU websocket URL       (default ws://livekit:7880)
  VERIFY_UTTERANCE    what to say             (default a hello/test line)
  VERIFY_WAIT_S       max seconds to wait     (default 100)
  VOICE_USER/VOICE_PASS  Basic auth for the voice API (the container's env)

Exit 0 = the agent replied with transcribable speech; 1 = a stage failed
(the log line names which).
"""
import array
import asyncio
import io
import json
import os
import sys
import time
import wave

import httpx
from livekit import rtc

VOICE = os.environ.get("VERIFY_VOICE_URL", "http://voice:8100")
LIVEKIT_WS = os.environ.get("VERIFY_LIVEKIT_WS", "ws://livekit:7880")
AUTH = (os.environ.get("VOICE_USER", ""), os.environ.get("VOICE_PASS", ""))
UTTERANCE = os.environ.get(
    "VERIFY_UTTERANCE",
    "Hey Jarvis, this is a test of the voice call. Can you hear me?")
WAIT_S = float(os.environ.get("VERIFY_WAIT_S", "100"))
TAIL_S = 6.0          # stop this long after the last non-silent reply frame
OUT_WAV = os.environ.get("VERIFY_OUT_WAV", "/tmp/livekit-verify-reply.wav")
SAMPLE_RATE = 48000
CHUNK = 1920          # 20 ms @ 48 kHz mono s16 = 960 samples


def log(stage: str, msg: str) -> None:
    print(f"[{time.strftime('%H:%M:%S')}] {stage}: {msg}", flush=True)


def decode_mp3_to_pcm48k(mp3: bytes) -> bytes:
    """MP3 (edge-tts output) → 48 kHz mono s16 little-endian PCM."""
    import av
    resampler = av.AudioResampler(format="s16", layout="mono", rate=SAMPLE_RATE)
    out = bytearray()

    def take(frame):
        out.extend(frame.to_ndarray().astype("<i2").tobytes())

    with av.open(io.BytesIO(mp3)) as c:
        stream = c.streams.audio[0]
        for frame in c.decode(stream):
            for rf in resampler.resample(frame):
                take(rf)
        for rf in resampler.resample(None):
            take(rf)
    return bytes(out)


def is_speechy(data: bytes) -> bool:
    """True if the PCM chunk has any real amplitude (not the agent's idle track)."""
    a = array.array("h")
    a.frombytes(data[: len(data) // 2 * 2])
    if sys.byteorder != "little":
        a.byteswap()
    return bool(a) and max(abs(x) for x in a[::10]) > 200


async def main() -> int:
    report = {"utterance": UTTERANCE}
    async with httpx.AsyncClient(auth=AUTH, timeout=60) as cli:
        # 1. room-join token, minted exactly like the browser page's
        r = await cli.get(f"{VOICE}/livekit/token", params={"identity": "verify-call"})
        report["token_http"] = r.status_code
        if r.status_code != 200:
            log("token", f"HTTP {r.status_code}: {r.text[:200]}")
            return 1
        tok = r.json()
        log("token", f"minted ok (page's public url: {tok.get('url')!r})")

        # 2. the test utterance, through the persona TTS
        r = await cli.post(f"{VOICE}/v1/audio/speech", json={"input": UTTERANCE})
        if r.status_code != 200:
            log("input-tts", f"HTTP {r.status_code}: {r.text[:200]}")
            return 1
        pcm = decode_mp3_to_pcm48k(r.content)
        # two turns (utterance, 2 s gap, utterance) so VAD/turn detection
        # gets a clean start and end on each
        pcm = pcm + b"\x00" * (SAMPLE_RATE * 2 * 2) + pcm
        report["utterance_pcm_seconds"] = round(len(pcm) / 2 / SAMPLE_RATE, 2)
        log("input-tts", f"{len(r.content)}B mp3 -> {len(pcm)}B pcm "
                         f"({report['utterance_pcm_seconds']}s, two turns)")

        # 3. join the room; the worker is dispatched to it
        room = rtc.Room()
        agent_audio = bytearray()
        reply_at = None
        agent_ready = asyncio.Event()

        @room.on("participant_connected")
        def _pconn(p):
            log("room", f"participant connected: {p.identity}")

        def _aready(track, publication, participant):
            if participant.identity.startswith("agent-"):
                agent_ready.set()

        @room.on("track_subscribed")
        def _tsub(track, publication, participant):
            log("room", f"track_subscribed from {participant.identity}")
            if participant.identity == room.local_participant.identity:
                return

            async def _collect():
                nonlocal reply_at
                stream = rtc.AudioStream(track)
                async for ev in stream:
                    fr = getattr(ev, "frame", ev)
                    data = bytes(fr.data)
                    agent_audio.extend(data)
                    if reply_at is None and is_speechy(data):
                        reply_at = time.time()
                        log("agent-audio",
                            f"first NON-SILENT reply frame from {participant.identity}")
            asyncio.ensure_future(_collect())

        room.on("track_subscribed", _aready)
        await room.connect(LIVEKIT_WS, tok["token"])
        log("room", f"connected to {LIVEKIT_WS} as {room.local_participant.identity}")
        try:
            # the agent's session must be up before its input pipeline
            # hears anything (it dispatches on the participant join)
            await asyncio.wait_for(agent_ready.wait(), timeout=30)
            await asyncio.sleep(2.0)
            log("room", "agent present; feeding utterance")
        except asyncio.TimeoutError:
            log("room", "WARNING: no agent track within 30s; feeding anyway")

        # 4. publish as MICROPHONE (SOURCE_UNKNOWN is ignored by the agent)
        #    and feed the utterance, then silence, real-time paced
        source = rtc.AudioSource(SAMPLE_RATE, 1)
        track = rtc.LocalAudioTrack.create_audio_track("verify-mic", source)
        await room.local_participant.publish_track(
            track, rtc.TrackPublishOptions(source=rtc.TrackSource.SOURCE_MICROPHONE))
        log("publish", "audio track published (SOURCE_MICROPHONE)")

        deadline = time.time() + WAIT_S
        silence = b"\x00" * CHUNK
        pos = 0
        while time.time() < deadline:
            if pos < len(pcm):
                chunk = pcm[pos:pos + CHUNK]
                pos += CHUNK
                if len(chunk) < CHUNK:
                    chunk = chunk + b"\x00" * (CHUNK - len(chunk))
            else:
                if reply_at and time.time() - reply_at > TAIL_S:
                    break
                chunk = silence
            await source.capture_frame(rtc.AudioFrame(chunk, SAMPLE_RATE, 1, CHUNK // 2))
            await asyncio.sleep(0.02)

        await asyncio.sleep(0.5)
        await room.disconnect()
        log("room", "disconnected")

        report["agent_reply_seconds"] = round(len(agent_audio) / 2 / SAMPLE_RATE, 2)
        report["agent_audio_bytes"] = len(agent_audio)

        # 5. transcribe the recording back through the same STT the agent uses
        speechy = any(is_speechy(agent_audio[i:i + CHUNK])
                      for i in range(0, len(agent_audio), CHUNK))
        if not speechy:
            log("agent-audio", "reply track stayed silent — no STT/TTS turn happened")
            report["agent_reply_text"] = None
        else:
            with wave.open(OUT_WAV, "wb") as w:
                w.setnchannels(1)
                w.setsampwidth(2)
                w.setframerate(SAMPLE_RATE)
                w.writeframes(bytes(agent_audio))
            with open(OUT_WAV, "rb") as f:
                body = f.read()
            r = await cli.post(f"{VOICE}/v1/audio/transcriptions",
                               files={"file": ("reply.wav", body, "audio/wav")})
            report["reply_stt_http"] = r.status_code
            if r.status_code == 200:
                report["agent_reply_text"] = r.json().get("text", "")
                log("reply-stt", f"agent said: {report['agent_reply_text']!r}")
            else:
                log("reply-stt", f"HTTP {r.status_code}: {r.text[:200]}")

        print("REPORT " + json.dumps(report, indent=2), flush=True)
        return 0 if report.get("agent_reply_text") else 1


if __name__ == "__main__":
    sys.exit(asyncio.run(main()))
