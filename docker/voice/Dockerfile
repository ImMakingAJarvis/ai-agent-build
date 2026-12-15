# Voice service runtime. The code itself is the pinned deploy point
# /opt/jarvis-voice (bind-mounted by docker-compose.yml), matching how the
# native jarvis-voice.service ran it.
# ffmpeg is required by the service itself: ensure_wav() decodes the PWA's
# audio/webm;codecs=opus uploads (and any other non-WAV/FLAC container) and
# prepare_audio()/resample_with_ffmpeg() resamples WAVs that are not already
# 16 kHz mono (2026-11-18: voice 500'd with "No such file or directory:
# 'ffmpeg'" because the slim image shipped without it).
# sphn + websockets are the MoshiBridge's stack (docs/voice-call.md,
# "Moshi mode"): opus encode/decode of the /api/chat stream (sphn — the same
# codec path as Moshi's own clients; a cp314 manylinux wheel, so plain pip
# works) and the WebSocket client to moshi:8998. websockets is also an
# uvicorn[standard] dependency; it is named here so the bridge does not
# depend on an extra's internals.
# livekit-api mints the browser room-join JWTs at GET /livekit/token
# (card livekit-6 of the LiveKit voice plan); it is imported lazily inside
# the route, so a missing package degrades to 503 instead of a dead service.
# psycopg[binary] is the jobsdb database read path (scripts/jobsdb.py, card
# jobsdb-python-reader): the worker-busy signal lists the queue through
# jobsdb, which needs the data dir mounted so <dataDir>/tls/jarvis-ca.crt
# and <dataDir>/settings/ (the backend mode file) are reachable.
FROM python:3.14-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends curl ffmpeg \
 && rm -rf /var/lib/apt/lists/*
RUN pip install --no-cache-dir \
    fastapi "uvicorn[standard]" faster-whisper edge-tts \
    soundfile numpy httpx pydantic python-multipart sphn websockets \
    livekit-api "psycopg[binary]"
USER 1001:1001
WORKDIR /opt/jarvis-voice
# No ENTRYPOINT: docker-compose.yml passes the full command, so an entrypoint
# here would duplicate the script path as an extra argument.
