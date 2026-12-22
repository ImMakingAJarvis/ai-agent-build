#!/usr/bin/env python3
"""
voice_service.py — FastAPI service that turns Home Assistant audio into Jarvis voice replies.

Endpoints:
  POST /voice        Full pipeline: audio file in → WAV audio out (STT → LLM → TTS).
                      Optional `model` form field overrides the brain for this turn.
  POST /voice/json   Full pipeline via JSON: {"text": "...", "model"?} → WAV audio out
  POST /chat         Stateless text chat: {"messages":[...], "model"?} →
                      {"reply", "scheduled", "actions"} (the mobile app's text/planning
                      path; runs the same schedule_job / search_jobs tools)
  GET  /models       List the conversation models the brain can use (model picker)
  GET  /tools        The tool catalog (VOICE_TOOLS) for the LiveKit agent
  POST /tools/{name} Run one tool: JSON body = its arguments → {"result": ...}
                     (unknown name → 404; same auth as /chat)
  GET  /voice/chat   Real-time 2-way voice chat web interface (WebSocket)
  GET  /livekit/     LiveKit browser voice page (card livekit-6): connects to
                      the LiveKit server via the wss proxy, mic in, agent audio out
  GET  /livekit/token  Room-join JWT + server URL for that page (same auth as /chat)
  GET  /app/         Mobile PWA (iOS/Android) — text + voice + planning, LAN/VPN only
  POST /stt          Speech-to-Text only: audio file in → {"text": "..."}
  POST /tts          Text-to-Speech only: {"text": "..."} → WAV audio out
  POST /history/reset  Clear conversation memory
  GET  /voice/session  Call-mode state (docs/voice-call.md)
  POST /voice/session/force-end  End the current call
  GET  /health       Health check (verifies Ollama + whisper model are ready)
  WS   /voice/ws     WebSocket for real-time 2-way audio communication

Call mode: saying "talk to me" starts a conversational call that takes the
machine over (the brain is swapped for a dedicated call engine via the
resourced swap window); it ends on "bye" or 5 quiet minutes. See
docs/voice-call.md.

Designed to sit between Home Assistant and the local LLM.  Home Assistant
sends an audio clip (wav/ogg/mp3); the service transcribes it with
faster-whisper, sends the text to Ollama's jarvis-brain, synthesizes a
reply with edge-tts, and streams the audio back.

Environment:
  OLLAMA_URL      LLM base URL, OpenAI-compatible (default http://localhost:11434;
                  works with the llama.cpp jarvis-engine or real Ollama)
  LOCAL_MODEL     default jarvis-brain
  MEMORY_URL      vector-graph job memory (default http://localhost:8101);
                  voice can search all past job history through it
  JOBS_CLI        job queue CLI (default jarvis-jobs); voice schedules
                  jobs through it
  WHISPER_MODEL   default small   (tiny/base/small/medium/large)
  JARVIS_VOICE    persona profile: "jarvis" (default) or "glados"
  FALLBACK_OLLAMA_URL  small-model engine used while the coding worker is
                  deep in a job (default http://host.docker.internal:11435,
                  the iGPU helper engine; point at a CPU engine to use one)
  FALLBACK_MODEL  model id on that engine (default jarvis-igpu)
  RUNTIME_URL     loop runtime (loopd) for brain-route turns (default
                  empty = off): when set, the turn goes first to its
                  POST /v1/chat at class 'voice' and falls back to the
                  engine on any failure (card m5-5m)
  RUNTIME_TOKEN_FILE  bearer token file for the runtime (read at call
                  time, never logged)
  JOBS_DIR        job store scanned for the "worker busy" signal
                  (default ~/.local/share/jarvis/jobs)
  VOICE_PROMPT    override: path to system prompt file
  TTS_VOICE       override: edge-tts voice (e.g. en-US-EmmaNeural)
  TTS_RATE        override: edge-tts rate (e.g. -10%)
  TTS_PITCH       override: edge-tts pitch (e.g. -2Hz)
  LISTEN_PORT     default 8100
  TLS_PORT        HTTPS listener for browser clients (default 8443). Browsers
                  only expose the microphone (getUserMedia) in secure contexts,
                  so the /voice/chat UI needs HTTPS on other LAN machines.
                  Enabled when TLS_CERT/TLS_KEY exist (see gen_voice_cert.sh);
                  the plain-HTTP port stays up for the Home Assistant
                  integration, which speaks http://.
  TLS_CERT / TLS_KEY  default ~/.config/jarvis/tls/voice.{crt,key}
  LIVEKIT_API_KEY / LIVEKIT_API_SECRET  mint /livekit/token JWTs (from
                  local.env — the same pair the livekit server validates);
                  unset → /livekit/token answers 503
  LIVEKIT_PUBLIC_URL  wss:// URL the browser page connects to (the
                  livekit-proxy TLS terminator on THIS box, e.g.
                  wss://111.1.2.27:7443 — 111.1.2.222 is the Plane host,
                  not the SFU; a wrong value here once sent browsers
                  elsewhere, see PR #462)

Call mode (docs/voice-call.md):
  RESOURCED_URL   swap-window controller (default http://172.17.0.1:9104 —
                  the bridge gateway; host.docker.internal does not resolve
                  inside the voice container)
  VOICE_ENGINE_URL  the call engine (default http://engine-voice:11436,
                  compose service name — the brain's 127.0.0.1:11434 is not
                  reachable from the container)
  VOICE_SESSION_IDLE_S  end the call after this many quiet seconds (300)
  VOICE_SESSION_MAX_S   fallback cap on call length (3600); a call started
                  with a time limit (the page's picker or
                  POST /voice/session/start, card vc-6) ends at its own
                  limit instead — 5..240 minutes, +15 extends, cap 240
  VOICE_LEVEL_MIN_DB    audio-path addressed threshold in dBFS (-40):
                  quieter utterances are background noise and are ignored
"""

import asyncio
import base64
import contextlib
import contextvars
import hmac
import io
import json
import logging
import os
import re
import signal
import subprocess
import time
import wave
from datetime import datetime, timedelta, timezone

import edge_tts
import faster_whisper
import httpx
import numpy as np
import soundfile as sf
import uvicorn

from fastapi import FastAPI, Depends, File, UploadFile, Request, Form, HTTPException, WebSocket, WebSocketDisconnect, Body, status
from starlette.requests import HTTPConnection
from fastapi.responses import Response, JSONResponse, HTMLResponse
from fastapi.security import HTTPBasic
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel

# ---------------------------------------------------------------------------
# Config
# ---------------------------------------------------------------------------
OLLAMA_URL = os.getenv("OLLAMA_URL", "http://localhost:11434")
LOCAL_MODEL = os.getenv("LOCAL_MODEL", "jarvis-brain")
# Worker-busy fallback: while the coding worker is deep in a job the 4090
# brain is saturated and voice turns queue behind its long context. In that
# case conversation LLM calls go to the small always-on helper model on the
# iGPU (or a CPU engine, if pointed at one). See resolve_llm() below.
FALLBACK_OLLAMA_URL = os.getenv(
    "FALLBACK_OLLAMA_URL", "http://host.docker.internal:11435"
)
FALLBACK_MODEL = os.getenv("FALLBACK_MODEL", "jarvis-igpu")
# Loop-runtime routing (card m5-5m): when RUNTIME_URL is set, brain-route
# turns go first to the loop runtime's POST /v1/chat at voice priority
# (class 'voice'); on any failure the same turn reaches the engine, and
# the iGPU fallback route stays direct. The runtime's bearer token is
# read from RUNTIME_TOKEN_FILE at call time and never logged.
RUNTIME_URL = os.getenv("RUNTIME_URL", "")
RUNTIME_TOKEN_FILE = os.getenv("RUNTIME_TOKEN_FILE", "")


def _load_engine_auth():
    """Bearer key for the brain engine, "" when absent (llama.cpp accepts
    anything). The Strata brain (2026-12-08 swap) requires it on /v1/* —
    /health stays keyless. The key file is bind-mounted into this container
    at /opt/strata-key/; on the host it lives at /var/lib/jarvis/engine/.
    An ENGINE_AUTH_TOKEN env var wins over both files."""
    tok = os.getenv("ENGINE_AUTH_TOKEN", "").strip()
    if tok:
        return tok
    for p in ("/opt/strata-key/strata-api-key",
              "/var/lib/jarvis/engine/strata-api-key"):
        try:
            with open(p) as f:
                return f.read().strip()
        except OSError:
            continue
    return ""


ENGINE_AUTH_TOKEN = _load_engine_auth()


def _auth_headers():
    # llama.cpp engines (iGPU fallback, rollback brain) ignore the header.
    return {"Authorization": f"Bearer {ENGINE_AUTH_TOKEN}"} if ENGINE_AUTH_TOKEN else {}
JOBS_DIR = os.getenv(
    "JOBS_DIR", os.path.expanduser("~/.local/share/jarvis/jobs")
)
WHISPER_MODEL_NAME = os.getenv("WHISPER_MODEL", "small")
LISTEN_PORT = int(os.getenv("LISTEN_PORT", "8100"))
VOICE_USER = os.getenv("VOICE_USER", "")
VOICE_PASS = os.getenv("VOICE_PASS", "")

# LiveKit token minting (card livekit-6): keys from local.env — the same
# LIVEKIT_API_KEY/LIVEKIT_API_SECRET pair the livekit server and the agent
# validate against. LIVEKIT_PUBLIC_URL is the wss:// endpoint the browser
# page connects to (the TLS proxy, card livekit-5). The room is fixed by
# the LiveKit voice plan: the agent joins whatever room a participant is
# dispatched to, and the browser page's room is `jarvis`.
LIVEKIT_API_KEY = os.getenv("LIVEKIT_API_KEY", "")
LIVEKIT_API_SECRET = os.getenv("LIVEKIT_API_SECRET", "")
LIVEKIT_PUBLIC_URL = os.getenv("LIVEKIT_PUBLIC_URL", "")
LIVEKIT_ROOM = "jarvis"

# TLS listener for browser clients (see module docstring). Enabled
# automatically when the cert + key exist; the plain-HTTP port above keeps
# serving the Home Assistant integration, which speaks http://.
TLS_PORT = int(os.getenv("TLS_PORT", "8443"))
TLS_CERT = os.getenv("TLS_CERT", os.path.expanduser("~/.config/jarvis/tls/voice.crt"))
TLS_KEY = os.getenv("TLS_KEY", os.path.expanduser("~/.config/jarvis/tls/voice.key"))

# Call mode (docs/voice-call.md). A call takes the machine over: the brain
# is swapped for a dedicated call engine (engine-voice) via the resourced
# swap window, and turns hit the call engine directly instead of queueing
# behind jobs. All URLs are from inside the voice container: resourced
# lives on the host's bridge gateway, the engines are compose service names.
RESOURCED_URL = os.getenv("RESOURCED_URL", "http://172.17.0.1:9104")
VOICE_ENGINE_URL = os.getenv("VOICE_ENGINE_URL", "http://engine-voice:11436")
VOICE_SESSION_IDLE_S = int(os.getenv("VOICE_SESSION_IDLE_S", "300"))
VOICE_SESSION_MAX_S = int(os.getenv("VOICE_SESSION_MAX_S", "3600"))
# Per-call time limit (card vc-6, the "VoiceChat call engine" plan): a call
# started from the page or POST /voice/session/start carries its own length
# in minutes (the picker offers 15/30/60/120/240, default 60; extend adds 15
# at a time). The same number is passed to resourced's POST /window/voice
# (vc-3), which releases the window at the deadline and arms the watchdog
# maintain to duration + 30 min. Clamped here exactly like resourced does,
# so both sides agree; a trigger-phrase call (no minutes given) keeps the
# old VOICE_SESSION_MAX_S behaviour.
CALL_MIN_MINUTES = 5
CALL_MAX_MINUTES = 240
CALL_DEFAULT_MINUTES = 60
CALL_EXTEND_MINUTES = 15
# The engines a call can run on (VOICE_CALL_ENGINE values); the start
# endpoint's optional "engine" field picks one per call.
CALL_ENGINES = ("moshi", "voicechat", "brain")
# Audio-path addressed gating: an utterance quieter than this (RMS dBFS) is
# background conversation, not Nathan — no reply, no idle-timer reset.
# The HA text path is already wake-gated, so it always counts as addressed.
VOICE_LEVEL_MIN_DB = float(os.getenv("VOICE_LEVEL_MIN_DB", "-40"))

# The call's conversational engine (docs/voice-call.md, "Moshi mode"):
# "moshi" (default) — Kyutai's full-duplex speech-to-speech model in its
# own container (compose service `moshi`); the brain is out and Moshi has
# the 4090. Audio turns stream straight into it (MoshiBridge) and its 24
# kHz output streams straight back — no STT/LLM/TTS per turn. "brain" —
# the legacy engine-voice 27B on :11436 (the usual STT -> LLM -> TTS
# turn path). jarvis-swap reads the same value from local.env, so one
# file switches both sides of the window.
VOICE_CALL_ENGINE = os.getenv("VOICE_CALL_ENGINE", "moshi").strip().lower()
MOSHI_URL = os.getenv("MOSHI_URL", "http://moshi:8998")
# "voicechat": NVIDIA NemotronLabs VoiceChat (compose service `voicechat`,
# NeMo-Speech.cpp, WebSocket /v1/realtime). Same live-bridge shape as moshi
# (VoiceChatBridge); its one tool, send_to_brain, hands requests to the
# normal tool loop.
VOICECHAT_URL = os.getenv("VOICECHAT_URL", "http://voicechat:8125")
VOICECHAT_API_KEY = os.getenv("VOICECHAT_API_KEY", "")
# The live-bridge engines: a call with one of these streams /voice/ws PCM
# straight through (no per-turn STT/LLM/TTS).
LIVE_ENGINES = ("moshi", "voicechat")

logging.basicConfig(level=logging.INFO, format="%(asctime)s [voice] %(message)s")
logger = logging.getLogger("voice")

# ---------------------------------------------------------------------------
# Voice profiles (JARVIS_VOICE)
# ---------------------------------------------------------------------------
# Each profile pairs a persona prompt with an edge-tts voice. Prompt files
# live in scripts/voice_prompts/ next to this file. Global overrides:
# VOICE_PROMPT (prompt file), TTS_VOICE / TTS_RATE / TTS_PITCH (TTS).
PROMPT_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "voice_prompts")

VOICE_PROFILES = {
    "jarvis": {
        "name": "Jarvis",
        "prompt": "jarvis.txt",
        "tts_voice": "en-US-GuyNeural",
        "tts_rate": "+0%",
        "tts_pitch": "+0Hz",
    },
    "glados": {
        "name": "GLaDOS",
        "prompt": "glados.txt",
        # Flat, dry delivery: a measured news-anchor voice, slowed down and
        # pitched down slightly for the deadpan.
        "tts_voice": "en-US-EmmaNeural",
        "tts_rate": "-10%",
        "tts_pitch": "-2Hz",
    },
}

ACTIVE_PROFILE_KEY = os.getenv("JARVIS_VOICE", "jarvis").strip().lower()
if ACTIVE_PROFILE_KEY not in VOICE_PROFILES:
    logger.warning(
        "Unknown JARVIS_VOICE=%r; falling back to %r",
        os.getenv("JARVIS_VOICE"), "jarvis",
    )
    ACTIVE_PROFILE_KEY = "jarvis"
ACTIVE_PROFILE = VOICE_PROFILES[ACTIVE_PROFILE_KEY]


def resolve_prompt() -> tuple[str, str]:
    """Return (prompt_text, source_path) for the active profile."""
    override = os.getenv("VOICE_PROMPT")
    if override and os.path.exists(override):
        with open(override) as f:
            return f.read().strip(), override
    path = os.path.join(PROMPT_DIR, ACTIVE_PROFILE["prompt"])
    if os.path.exists(path):
        with open(path) as f:
            return f.read().strip(), path
    # Legacy fallback for the stock profile.
    if ACTIVE_PROFILE_KEY == "jarvis":
        legacy = os.path.expanduser("~/.config/jarvis/voice-prompt.txt")
        if os.path.exists(legacy):
            with open(legacy) as f:
                return f.read().strip(), legacy
    raise RuntimeError(
        f"No system prompt for voice {ACTIVE_PROFILE_KEY!r} in {PROMPT_DIR}"
    )


def tts_settings() -> tuple[str, str, str]:
    """Return (voice, rate, pitch); env overrides beat the profile."""
    return (
        os.getenv("TTS_VOICE") or ACTIVE_PROFILE["tts_voice"],
        os.getenv("TTS_RATE") or ACTIVE_PROFILE["tts_rate"],
        os.getenv("TTS_PITCH") or ACTIVE_PROFILE["tts_pitch"],
    )


VOICE_SYSTEM_PROMPT, VOICE_PROMPT_SOURCE = resolve_prompt()
logger.info(
    "Voice profile: %s (key %s), prompt from %s, TTS %s",
    ACTIVE_PROFILE["name"], ACTIVE_PROFILE_KEY,
    VOICE_PROMPT_SOURCE, tts_settings()[0],
)


def build_chat_prompt() -> str:
    """System prompt for the text/planning chat (the mobile app).

    Same persona as the voice profile, but tuned for text: a little longer
    than a spoken reply, light markdown allowed, and it drives planning plus
    the two tools (schedule_job, search_jobs) the same way voice does.
    """
    name = ACTIVE_PROFILE["name"]
    return f"""You are {name}, Nathan's home AI, chatting with him by text.

You help Nathan talk through ideas, make decisions, and plan work. This is
text, not speech: you may be a little longer than a one-line voice reply and
may use light markdown (bullets, a short numbered list) when it genuinely
helps, but stay concise by default. Do not describe your tone.

You can act through two tools:
- schedule_job: queue work for the coding worker. When Nathan asks for
  something built, fixed, installed, or changed, or asks to queue/plan it,
  first restate the plan in a sentence or two, then call schedule_job with a
  clear one-line title and the full instructions. You must actually call the
  tool; never say something is queued unless you called it this same turn.
- search_jobs: search all past work (every job's spec, transcript and result)
  and the pending queue. Use it when Nathan asks what was done about
  something, what happened in a job, or whether it is already queued. Answer
  from what the search returns; if it finds nothing, say so.

When planning something substantial, lay out the steps before you queue it,
and ask one quick clarifying question only if a missing detail would
genuinely change the work.
"""


CHAT_SYSTEM_PROMPT = build_chat_prompt()
# Text replies can be longer than spoken ones.
CHAT_MAX_TOKENS = 1200

# ---------------------------------------------------------------------------
# Whisper model (loaded once at startup on GPU)
# ---------------------------------------------------------------------------
whisper_model = None
whisper_ready = False

def load_whisper():
    """Load the model once (lifespan runs per listener when TLS is enabled)."""
    global whisper_model, whisper_ready
    if whisper_ready:
        return
    try:
        logger.info("Loading faster-whisper model: %s (CPU)", WHISPER_MODEL_NAME)
        whisper_model = faster_whisper.WhisperModel(
            model_size_or_path=WHISPER_MODEL_NAME,
            device="cpu",
            compute_type="int8",
        )
        whisper_ready = True
        logger.info("Whisper model loaded: %s on CPU", WHISPER_MODEL_NAME)
    except Exception as e:
        logger.error("Failed to load whisper model: %s", e)

# ---------------------------------------------------------------------------
# Audio helpers
# ---------------------------------------------------------------------------
def resample_with_ffmpeg(data: np.ndarray, sr: int, target_sr: int = 16000) -> np.ndarray:
    """Use ffmpeg binary to resample audio to target_sr mono."""
    in_buf = io.BytesIO()
    sf.write(in_buf, data, sr, format="WAV", subtype="PCM_16")
    in_buf.seek(0)
    proc = subprocess.run(
        [
            "ffmpeg", "-y",
            "-i", "pipe:0",
            "-acodec", "pcm_s16le",
            "-ar", str(target_sr),
            "-ac", "1",
            "-f", "wav",
            "pipe:1",
        ],
        input=in_buf.read(),
        capture_output=True,
        timeout=30,
    )
    if proc.returncode != 0:
        logger.error("ffmpeg resample failed: %s", proc.stderr.decode())
        raise RuntimeError(f"ffmpeg resample failed: {proc.stderr.decode()}")
    out, _ = sf.read(io.BytesIO(proc.stdout), dtype="float32")
    return out

def prepare_audio(data: np.ndarray, sr: int) -> np.ndarray:
    """Normalize audio to 16kHz mono float32 in [-1, 1]."""
    # Mono
    if data.ndim > 1:
        data = data.mean(axis=1)
    # Resample if needed
    if sr != 16000:
        data = resample_with_ffmpeg(data, sr, 16000)
    # Normalize peak
    peak = np.max(np.abs(data))
    if peak > 0:
        data = data / peak * 0.95
    return data

def pcm16_to_wav(pcm: bytes, sample_rate: int) -> bytes:
    """Wrap raw 16-bit mono PCM in a WAV container.

    The WebSocket path accumulates headerless PCM16 frames from the browser;
    transcribe() reads via soundfile, which needs a container header.
    """
    buf = io.BytesIO()
    with wave.open(buf, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(sample_rate)
        w.writeframes(pcm)
    return buf.getvalue()

def ensure_wav(audio: bytes) -> bytes:
    """Return upload audio as a WAV container soundfile can read.

    The PWA's MediaRecorder uploads audio/webm;codecs=opus (voice.webm), and
    other clients may send mp4/aac or ogg — soundfile only decodes WAV/FLAC,
    so anything that is not already RIFF/WAVE is transcoded via ffmpeg to
    16-bit PCM WAV at 16kHz mono (exactly what prepare_audio() expects).
    WAV uploads pass through byte-for-byte, which keeps the existing paths
    (including the WebSocket PCM16 -> pcm16_to_wav flow) untouched.
    """
    if len(audio) >= 12 and audio[:4] == b"RIFF" and audio[8:12] == b"WAVE":
        return audio
    logger.info("Transcoding non-WAV upload (%d bytes) to 16kHz PCM WAV via ffmpeg", len(audio))
    proc = subprocess.run(
        [
            "ffmpeg", "-y",
            "-i", "pipe:0",
            "-acodec", "pcm_s16le",
            "-ar", "16000",
            "-ac", "1",
            "-f", "wav",
            "pipe:1",
        ],
        input=audio,
        capture_output=True,
        timeout=30,
    )
    if proc.returncode != 0:
        stderr = proc.stderr.decode().strip()
        logger.error("ffmpeg audio decode failed: %s", stderr)
        last = stderr.splitlines()[-1] if stderr else "no error output"
        raise RuntimeError(f"Could not decode uploaded audio: {last}")
    return proc.stdout

# ---------------------------------------------------------------------------
# STT
# ---------------------------------------------------------------------------
async def transcribe(audio_bytes: bytes) -> str:
    """Transcribe audio bytes to text using faster-whisper."""
    if not whisper_ready:
        raise RuntimeError("Whisper model not loaded")

    audio_buf = io.BytesIO(audio_bytes)
    data, sr = sf.read(audio_buf, dtype="float32")
    data = prepare_audio(data, sr)

    segments, info = whisper_model.transcribe(
        data,
        language="en",
        vad_filter=True,
        vad_parameters={"min_silence_duration_ms": 500},
    )
    text = " ".join(seg.text for seg in segments).strip()
    logger.info("STT [%s] -> %s", info.language, text)
    return text

# ---------------------------------------------------------------------------
# LLM chat via the local brain (OpenAI-compatible API) with tools
# ---------------------------------------------------------------------------
chat_history: list[dict] = []
# Latency-map #4 (notes/ideas/voice-latency-map.md, imp-20261212-bca0e7):
# 20 -> 10 — a shorter history keeps the per-turn prompt prefix (and its
# cold-start cost) down; voice replies do not need 20 past exchanges.
MAX_HISTORY = 10

# Memory-graph service: vector DB over every past job (spec, transcript,
# output), the pending queue, and a snapshot of the repo docs.
MEMORY_URL = os.getenv("MEMORY_URL", "http://localhost:8101")
# Job queue CLI used to schedule work from voice.
JOBS_CLI = os.getenv("JOBS_CLI", "jarvis-jobs")
# Cap the tool loop so a chatty model can't spin forever.
MAX_TOOL_ROUNDS = 3
# Tool results are fed back into the model's context; keep them short.
SEARCH_RESULT_CAP = 2400

# The two abilities voice has on the machine. The brain picks them; the
# service executes them.
VOICE_TOOLS = [
    {
        "type": "function",
        "function": {
            "name": "schedule_job",
            "description": (
                "Schedule a job for the coding worker. Use it whenever Nathan "
                "asks for something built, fixed, installed, or changed, or asks "
                "to queue/schedule something. The worker picks it up on its own. "
                "Returns the job id."
            ),
            "parameters": {
                "type": "object",
                "properties": {
                    "title": {
                        "type": "string",
                        "description": "Short job title, one line.",
                    },
                    "instructions": {
                        "type": "string",
                        "description": "The full work to do, with every detail "
                        "Nathan gave.",
                    },
                    "class": {
                        "type": "string",
                        "enum": ["fix", "build", "background"],
                        "description": "fix for urgent repairs, build for new "
                        "work, background for low-priority. Default build.",
                    },
                },
                "required": ["title", "instructions"],
            },
        },
    },
    {
        "type": "function",
        "function": {
            "name": "search_jobs",
            "description": (
                "Search all past work: every job's spec, transcript and output, "
                "plus the pending queue and repo docs. Use it when Nathan asks "
                "what was done about something, what happened in a job, or "
                "whether something is queued. Returns the top matching excerpts."
            ),
            "parameters": {
                "type": "object",
                "properties": {
                    "query": {
                        "type": "string",
                        "description": "What to search for, in plain words.",
                    },
                    "k": {
                        "type": "integer",
                        "description": "Hits to return (default 5, max 8).",
                    },
                },
                "required": ["query"],
            },
        },
    },
]

# UI-facing status for each tool while it runs.
TOOL_STATUS = {
    "schedule_job": "Scheduling job in the queue…",
    "search_jobs": "Searching job history…",
}

async def tool_schedule_job(args: dict) -> str:
    """Run `jarvis-jobs add` for the requested work."""
    title = str(args.get("title") or "").strip()[:200]
    instructions = str(args.get("instructions") or "").strip()[:4000]
    cls = str(args.get("class") or "build").strip().lower()
    if cls not in ("fix", "build", "background"):
        cls = "build"
    if not title or not instructions:
        return "Error: schedule_job needs both a title and instructions."
    job_id = f"voice-{int(time.time())}-{os.urandom(2).hex()}"
    proc = await asyncio.to_thread(
        subprocess.run,
        [
            JOBS_CLI, "add",
            "-id", job_id,
            "-title", title,
            "-instructions", instructions,
            "-class", cls,
            "-source", "voice",
        ],
        capture_output=True, text=True, timeout=30,
    )
    out = (proc.stdout or "").strip()
    if proc.returncode != 0:
        logger.error("schedule_job failed: %s %s", out, proc.stderr)
        return f"Error: could not schedule the job: {proc.stderr.strip()[:200]}"
    if out == "exists":
        return f"The job already exists in the queue as {job_id}."
    logger.info("schedule_job: queued %s (%r) class=%s", job_id, title[:80], cls)
    return f"Scheduled job {job_id} ({cls} class) in the build queue: {title}"

async def tool_search_jobs(args: dict) -> str:
    """Query the memory-graph service and compact the hits for the model."""
    query = str(args.get("query") or "").strip()[:300]
    if not query:
        return "Error: search_jobs needs a query."
    try:
        k = int(args.get("k") or 5)
    except (TypeError, ValueError):
        k = 5
    k = max(1, min(k, 8))
    try:
        async with httpx.AsyncClient(timeout=15.0) as client:
            resp = await client.post(
                f"{MEMORY_URL}/search",
                json={"query": query, "k": k},
            )
            resp.raise_for_status()
            results = resp.json().get("results", [])
    except Exception as e:
        logger.error("search_jobs failed: %s", e)
        return "Error: the job memory service is unavailable right now."
    if not results:
        return f"No matches for {query!r} in the job history or queue."
    lines = []
    total = 0
    for r in results:
        text = " ".join(str(r.get("text", "")).split())[:280]
        line = (
            f"- [{r.get('source', '?')}] {r.get('title', '')} "
            f"(score {r.get('score', 0):.2f}): {text}"
        )
        if total + len(line) > SEARCH_RESULT_CAP:
            lines.append("- (more hits truncated)")
            break
        lines.append(line)
        total += len(line)
    return f"Top hits for {query!r}:\n" + "\n".join(lines)

TOOL_RUNNERS = {
    "schedule_job": tool_schedule_job,
    "search_jobs": tool_search_jobs,
}

# "I queued it" without a tool call is the failure mode to guard against:
# the user cannot verify voice claims, so a false promise is the worst
# outcome. Matches first-person claims only ("it is already queued" from a
# search result does not).
SCHEDULE_CLAIM_RE = re.compile(
    r"\bI(?:'ve| have| will|'ll| can)?\s+(?:just\s+)?(?:queued|scheduled|queue|schedule)\b",
    re.IGNORECASE,
)


# ---------------------------------------------------------------------------
# Worker-busy fallback routing
# ---------------------------------------------------------------------------
# The job store is the "is the worker deep in work" signal: agent-run marks
# a job's state.json status "running" for the whole round. Scanning a few
# hundred tiny files is cheap, so results are cached briefly instead of
# polled per request.
_worker_busy_cache = {"at": 0.0, "val": False}
WORKER_BUSY_TTL = 5.0
_fallback_up_cache = {"at": 0.0, "val": False}
FALLBACK_UP_TTL = 15.0
_brain_up_cache = {"at": 0.0, "val": True}
BRAIN_UP_TTL = 15.0
_last_route = {"key": None}


def _scan_worker_busy(jobs_dir: str) -> bool:
    """True if any job in the store has state status == "running"."""
    try:
        entries = os.listdir(jobs_dir)
    except OSError:
        return False
    for name in entries:
        try:
            with open(os.path.join(jobs_dir, name, "state.json")) as f:
                if json.load(f).get("status") == "running":
                    return True
        except (OSError, json.JSONDecodeError):
            continue
    return False


async def worker_busy() -> bool:
    now = time.monotonic()
    if now - _worker_busy_cache["at"] > WORKER_BUSY_TTL:
        val = await asyncio.to_thread(_scan_worker_busy, JOBS_DIR)
        _worker_busy_cache.update(at=now, val=val)
    return _worker_busy_cache["val"]


async def fallback_engine_up() -> bool:
    """Probe the fallback engine's llama.cpp /health, cached (a dead engine
    must not slow voice turns with a full timeout on every call)."""
    now = time.monotonic()
    if now - _fallback_up_cache["at"] <= FALLBACK_UP_TTL:
        return _fallback_up_cache["val"]
    val = False
    try:
        async with httpx.AsyncClient(timeout=2.0) as client:
            resp = await client.get(f"{FALLBACK_OLLAMA_URL}/health")
            val = resp.status_code == 200
    except Exception:
        val = False
    _fallback_up_cache.update(at=now, val=val)
    return val


async def brain_up() -> bool:
    """Probe the brain engine's llama.cpp /health, cached.

    True by default: while the brain is simply busy (a job is running) we
    must not treat it as down — only a genuinely unreachable engine (the
    swap window has stopped it) routes voice to the fallback. A dead brain
    must not slow voice turns with a full timeout on every call, hence the
    cache.
    """
    now = time.monotonic()
    if now - _brain_up_cache["at"] <= BRAIN_UP_TTL:
        return _brain_up_cache["val"]
    val = True
    try:
        async with httpx.AsyncClient(timeout=2.0) as client:
            resp = await client.get(f"{OLLAMA_URL}/health")
            val = resp.status_code == 200
    except Exception:
        val = False
    _brain_up_cache.update(at=now, val=val)
    return val


def _log_route(key: str, detail: str) -> None:
    """Log a routing decision once, and again only when it changes."""
    if _last_route["key"] != key:
        logger.info("LLM route: %s", detail)
        _last_route["key"] = key


# ---------------------------------------------------------------------------
# Per-turn stage timing (imp-20261212-bca0e7; notes/ideas/voice-latency-map.md
# #3). One `turn:` log line per conversation turn on /voice, /voice/json and
# the WebSocket: stt / llm (+ ttft when the answer streams) / tts in ms, the
# resolved route on EVERY turn (not only on change — a stale route used to
# hide behind _log_route), total seconds and the session state. The stages
# are stamped into a per-task dict held in a ContextVar, so the deep helpers
# (run_tool_loop, _stream_chat_round) can record what they measure without
# threading arguments through every caller.
# ---------------------------------------------------------------------------
_turn_ctx: contextvars.ContextVar[dict | None] = contextvars.ContextVar(
    "voice_turn", default=None)


def turn_begin() -> dict:
    """Start a fresh timing record for this turn (call at the top of one)."""
    turn = {"t0": time.monotonic(), "stt_ms": None, "llm_ms": None,
            "ttft_ms": None, "tts_ms": None, "tts_start": None,
            "route": None}
    _turn_ctx.set(turn)
    return turn


def _turn() -> dict | None:
    """The current turn's timing record, or None outside a turn."""
    return _turn_ctx.get()


def _fmt_ms(value: float | None) -> str:
    return f"{value:.0f}ms" if value is not None else "-"


def log_turn(session_state: str) -> None:
    """Emit the per-turn line: `turn: stt=.. llm=.. [ttft=..] tts=..
    route=<base_url model> total=<s> session=<state>`. Stages that did not
    run (no STT on /voice/json, no TTS with X-Audio: 0) log as `-`."""
    turn = _turn()
    if turn is None:
        return
    total = time.monotonic() - turn["t0"]
    parts = [
        f"stt={_fmt_ms(turn['stt_ms'])}",
        f"llm={_fmt_ms(turn['llm_ms'])}",
    ]
    if turn["ttft_ms"] is not None:
        parts.append(f"ttft={_fmt_ms(turn['ttft_ms'])}")
    parts += [
        f"tts={_fmt_ms(turn['tts_ms'])}",
        f"route={turn['route'] or '?'}",
        f"total={total:.1f}s",
        f"session={session_state}",
    ]
    logger.info("turn: %s", " ".join(parts))


async def resolve_llm(model: str | None) -> tuple[str, str]:
    """Pick (base_url, model_id) for a conversation LLM call.

    An explicit `model` (the app's model picker) always wins: ids naming
    the fallback model go to the fallback engine, everything else to the
    brain. Otherwise, while the worker is deep in a job OR the brain engine
    itself is down (a swap window has stopped it to free VRAM), and the
    fallback engine is up, the call goes to the small fallback model so
    voice stays responsive; if the fallback is down the brain is used (voice
    must not break because the helper model is down).
    """
    if model:
        if FALLBACK_MODEL and FALLBACK_MODEL in model:
            _log_route("picked-fallback", f"model picker -> {model}")
            return FALLBACK_OLLAMA_URL, model
        _log_route("picked-brain", f"model picker -> {model} @ {OLLAMA_URL}")
        return OLLAMA_URL, model
    if not (FALLBACK_OLLAMA_URL and FALLBACK_MODEL):
        _log_route("brain", f"brain {LOCAL_MODEL} @ {OLLAMA_URL}")
        return OLLAMA_URL, LOCAL_MODEL
    # Two independent triggers for the fallback: the worker is mid-job, or
    # the brain engine is unreachable. During a swap window the job is
    # `waiting` (not `running`) so worker_busy() is False — the brain probe
    # is what catches it. Probe the brain first; a down brain makes the
    # busy scan pointless.
    brain = await brain_up()
    if not brain:
        if await fallback_engine_up():
            _log_route(
                "brain-down-fallback",
                f"brain down -> fallback {FALLBACK_MODEL} @ {FALLBACK_OLLAMA_URL}",
            )
            return FALLBACK_OLLAMA_URL, FALLBACK_MODEL
        logger.warning(
            "brain engine down but fallback also down at %s — using the brain",
            FALLBACK_OLLAMA_URL,
        )
        _log_route("brain", f"brain {LOCAL_MODEL} @ {OLLAMA_URL}")
        return OLLAMA_URL, LOCAL_MODEL
    if await worker_busy():
        if await fallback_engine_up():
            _log_route(
                "busy-fallback",
                f"worker busy -> fallback {FALLBACK_MODEL} @ {FALLBACK_OLLAMA_URL}",
            )
            return FALLBACK_OLLAMA_URL, FALLBACK_MODEL
        logger.warning(
            "worker busy but fallback engine down at %s — using the brain",
            FALLBACK_OLLAMA_URL,
        )
    _log_route("brain", f"brain {LOCAL_MODEL} @ {OLLAMA_URL}")
    return OLLAMA_URL, LOCAL_MODEL


# A sentence ends at .!? followed by whitespace — the cut point for the
# streaming TTS: each completed sentence can start synthesizing while the
# model is still generating the rest of the reply.
_SENTENCE_BOUNDARY_RE = re.compile(r"(?<=[.!?])\s+")


async def _stream_chat_round(client, base_url, payload, on_sentence):
    """One streamed LLM round (OpenAI SSE). Accumulates the deltas into a
    message dict and emits completed sentences to on_sentence as they form,
    so the caller can start TTS while the model is still generating.

    Returns the assembled message: {"content": str|None, "tool_calls": [...]}.
    """
    content_parts = []
    tool_calls = {}  # index -> accumulated tool call
    buf = ""
    stream_t0 = time.monotonic()  # TTFT reference (per-turn line, #3)
    async with client.stream(
        "POST", f"{base_url}/v1/chat/completions",
        json=payload, headers=_auth_headers()
    ) as resp:
        resp.raise_for_status()
        async for line in resp.aiter_lines():
            line = line.strip()
            if not line.startswith("data:"):
                continue
            data = line[5:].strip()
            if data == "[DONE]":
                break
            try:
                chunk = json.loads(data)
            except json.JSONDecodeError:
                continue
            delta = (chunk.get("choices") or [{}])[0].get("delta") or {}
            for tc in delta.get("tool_calls") or []:
                idx = int(tc.get("index") or 0)
                slot = tool_calls.setdefault(idx, {"arguments": ""})
                if tc.get("id"):
                    slot["id"] = tc["id"]
                fn = tc.get("function") or {}
                if fn.get("name"):
                    slot["name"] = fn["name"]
                if fn.get("arguments"):
                    slot["arguments"] += fn["arguments"]
            c = delta.get("content")
            if not c:
                continue
            turn = _turn()
            if turn is not None and turn["ttft_ms"] is None:
                # Time to first token, measured from the stream request.
                turn["ttft_ms"] = (time.monotonic() - stream_t0) * 1000
            content_parts.append(c)
            buf += c
            while True:
                m = _SENTENCE_BOUNDARY_RE.search(buf)
                if not m:
                    break
                sent = buf[: m.end()].strip()
                buf = buf[m.end():]
                if sent:
                    await on_sentence(sent)
    if buf.strip() and not tool_calls:
        await on_sentence(buf.strip())
    tcs = [
        {
            "id": slot.get("id") or f"call_stream_{i}",
            "type": "function",
            "function": {
                "name": slot.get("name", ""),
                "arguments": slot.get("arguments", "") or "{}",
            },
        }
        for i, slot in sorted(tool_calls.items())
    ]
    return {"content": "".join(content_parts) or None, "tool_calls": tcs}
def chat_payload(messages):
    """The /v1/chat/completions body for one brain turn: the messages,
    pinned to a slot. id_slot = CHAT_SLOT_ID read at call time (default
    0 — the container sets no CHAT_SLOT_ID), so a deploy can point the
    voice turns at another slot without a code change. Every brain call
    in this file builds its body from here, so the slot pin has one
    place (docs/runtime/engine-callers.md, ELR-122)."""
    return {
        "messages": messages,
        "id_slot": int(os.environ.get("CHAT_SLOT_ID", "0")),
    }


async def runtime_chat(client, payload) -> dict | None:
    """Try one turn on the loop runtime first (card m5-5m).

    POSTs the turn — the messages, tools, max-token cap, thinking off —
    to RUNTIME_URL + /v1/chat as class 'voice', stream off, with the
    bearer token from RUNTIME_TOKEN_FILE (read at call time, never
    logged) and a 15 s timeout. Returns the decoded chat.completion dict
    on a 200 with choices, or None on any failure — connection error,
    timeout, a non-200 status, or no choices — after one logger.warning
    line that carries no token. The caller then sends the same turn to
    the engine, unchanged.
    """
    body = {
        "messages": payload.get("messages"),
        "max_tokens": payload.get("max_tokens"),
        "stream": False,
        "class": "voice",
        "chat_template_kwargs": {
            "enable_thinking": (
                payload.get("chat_template_kwargs") or {}
            ).get("enable_thinking", False),
        },
    }
    if payload.get("tools"):
        body["tools"] = payload["tools"]
    headers = {}
    if RUNTIME_TOKEN_FILE:
        try:
            with open(RUNTIME_TOKEN_FILE) as f:
                token = f.read().strip()
        except OSError:
            token = ""
        if token:
            headers["Authorization"] = "Bearer " + token
    try:
        resp = await client.post(
            RUNTIME_URL + "/v1/chat", json=body,
            headers=headers, timeout=15.0,
        )
        resp.raise_for_status()
        result = resp.json()
    except httpx.HTTPStatusError as e:
        logger.warning(
            "runtime chat returned %d: %s; using the engine",
            e.response.status_code, e.response.text[:200],
        )
        return None
    except Exception as e:
        logger.warning(
            "runtime chat failed (%s: %s); using the engine",
            type(e).__name__, e,
        )
        return None
    if not (result.get("choices") or []):
        logger.warning("runtime chat returned no choices; using the engine")
        return None
    return result


async def run_tool_loop(client, messages, on_action=None, model=None,
                        max_tokens=300, actions=None, base_url=None,
                        on_sentence=None):
    """One brain turn: LLM call, tool execution, repeat until a plain
    answer. Appends the exchange to messages. Returns (reply, scheduled).

    model overrides LOCAL_MODEL (the app's model picker); max_tokens sets the
    output cap (voice keeps a short cap, text chat a longer one); actions, if
    a list, is appended with {tool,label,result,scheduled} per tool run so a
    non-streaming caller (the /chat endpoint) can report what happened.
    base_url pins the engine (the call engine on a voice call) instead of
    letting resolve_llm() route the turn. on_sentence, when given, makes the
    final answer stream (stream: true) and is awaited with each completed
    sentence as it forms — the voice WebSocket uses it to start TTS before
    the reply is finished. When RUNTIME_URL is set and resolve_llm()
    chose the brain route, the LLM call goes first to the loop runtime
    at voice priority and falls back to the engine (card m5-5m).
    """
    reply = "(no reply)"
    scheduled = False
    tools_supported = True
    if base_url:
        base_url, model_id = base_url, (model or LOCAL_MODEL)
        use_runtime = False
    else:
        base_url, model_id = await resolve_llm(model)
        # Card m5-5m: brain-route turns go through the loop runtime
        # first, at voice priority. The iGPU fallback route and a
        # pinned engine (a voice call) stay direct on the engine.
        use_runtime = bool(RUNTIME_URL) and base_url == OLLAMA_URL
    # The resolved route goes on EVERY turn's log line (not only on change —
    # _log_route fires once per route flip, which hid a stale route for a
    # week; imp-20261212-bca0e7).
    turn = _turn()
    if turn is not None:
        turn["route"] = (
            f"{base_url} {model_id}" + (" via-runtime" if use_runtime else "")
        )
    for rnd in range(MAX_TOOL_ROUNDS + 1):
        payload = {
            **chat_payload(messages),
            "model": model_id,
            # Stream only when a caller wants the sentences early (voice);
            # a plain reply is cheaper to fetch in one shot.
            "stream": on_sentence is not None,
            "temperature": 0.7,
            # Cap the output; voice passes a short cap, text chat a longer one.
            "max_tokens": max_tokens,
            # The brain thinks by default; thinking burns the token cap
            # (empty replies) and adds latency. Voice does not need it.
            "chat_template_kwargs": {"enable_thinking": False},
        }
        # The final round goes out without tools so the model must answer.
        if tools_supported and rnd < MAX_TOOL_ROUNDS:
            payload["tools"] = VOICE_TOOLS
        try:
            result = (
                await runtime_chat(client, payload) if use_runtime else None
            )
            if result is not None:
                # The runtime answers in the OpenAI chat.completion shape
                # (tool calls included), unstreamed — feed its finished
                # sentences to the TTS pump like the streaming path does.
                msg = (result.get("choices") or [{}])[0].get("message") or {}
                if on_sentence is not None:
                    for sent in _SENTENCE_BOUNDARY_RE.split(
                        msg.get("content") or ""
                    ):
                        if sent.strip():
                            await on_sentence(sent.strip())
            elif on_sentence is not None:
                msg = await _stream_chat_round(
                    client, base_url, payload, on_sentence
                )
            else:
                resp = await client.post(
                    f"{base_url}/v1/chat/completions",
                    json=payload, headers=_auth_headers()
                )
                resp.raise_for_status()
                result = resp.json()
                msg = result.get("choices", [{}])[0].get("message", {})
        except httpx.HTTPStatusError as e:
            # An engine without tool support rejects the request; retry
            # the conversation plain rather than fail the utterance.
            if e.response.status_code == 400 and tools_supported:
                logger.warning(
                    "Engine rejected tools payload (%s); falling back to "
                    "plain chat", e.response.text[:200]
                )
                tools_supported = False
                continue
            raise
        tool_calls = msg.get("tool_calls") or []
        if not tool_calls:
            reply = msg.get("content") or "(no reply)"
            break
        messages.append({
            "role": "assistant",
            "content": msg.get("content") or None,
            "tool_calls": tool_calls,
        })
        for i, tc in enumerate(tool_calls):
            fn = tc.get("function", {})
            name = fn.get("name", "")
            try:
                args = json.loads(fn.get("arguments") or "{}")
            except json.JSONDecodeError:
                args = {}
            if on_action:
                await on_action(TOOL_STATUS.get(name, f"Working: {name}…"))
            runner = TOOL_RUNNERS.get(name)
            if runner is None:
                tool_result = f"Error: unknown tool {name!r}."
            else:
                try:
                    tool_result = await runner(args)
                except Exception as e:
                    logger.exception("tool %s failed", name)
                    tool_result = f"Error: {name} failed: {e}"
            if name == "schedule_job" and tool_result.startswith("Scheduled job"):
                scheduled = True
            logger.info("tool %s -> %s", name, tool_result[:120])
            messages.append({
                "role": "tool",
                "tool_call_id": tc.get("id") or f"call_{rnd}_{i}",
                "name": name,
                "content": tool_result,
            })
            if actions is not None:
                actions.append({
                    "tool": name,
                    "label": TOOL_STATUS.get(name, name),
                    "result": tool_result,
                    "scheduled": (
                        name == "schedule_job"
                        and tool_result.startswith("Scheduled job")
                    ),
                })
    return reply, scheduled


async def ask_brain(user_text: str, on_action=None, model=None, max_tokens=300,
                    history=None, system_prompt=None, base_url=None,
                    on_sentence=None) -> str:
    """Send text to the brain and get a spoken reply.

    The brain may call the tools in VOICE_TOOLS (schedule_job, search_jobs);
    this runs the tool loop: on tool_calls, execute each one, feed the
    results back, and let the model answer. on_action, if given, is awaited
    with a short status string when a tool starts, so the UI can show what
    voice is doing. on_sentence, if given, makes the final answer stream and
    is awaited with each completed sentence as it forms (the voice WebSocket
    starts TTS per sentence).

    Call-mode overrides (docs/voice-call.md): history (a separate list — a
    call keeps its own conversation, defaulting to the global chat_history),
    system_prompt (default VOICE_SYSTEM_PROMPT), and base_url (pin the call
    engine instead of routing through resolve_llm).
    """
    if history is None:
        history = chat_history
    if system_prompt is None:
        system_prompt = VOICE_SYSTEM_PROMPT
    messages = [
        {"role": "system", "content": system_prompt},
        *history[-MAX_HISTORY:],
        {"role": "user", "content": user_text},
    ]

    async with httpx.AsyncClient(timeout=180.0) as client:
        reply, scheduled = await run_tool_loop(
            client, messages, on_action, model=model, max_tokens=max_tokens,
            base_url=base_url, on_sentence=on_sentence,
        )

        # Guardrail: the model sometimes says "I queued it" without calling
        # schedule_job. One correction pass: either call the tool or say
        # plainly that nothing was queued.
        if not scheduled and SCHEDULE_CLAIM_RE.search(reply or ""):
            logger.warning(
                "Model claimed to schedule without calling schedule_job; "
                "running correction pass"
            )
            messages.append({"role": "assistant", "content": reply})
            messages.append({
                "role": "user",
                "content": (
                    "You just said you queued or scheduled a job, but you did "
                    "not call the schedule_job tool. If Nathan asked for a "
                    "job, call schedule_job now. If he did not, correct "
                    "yourself and say plainly that nothing was queued."
                ),
            })
            reply, scheduled = await run_tool_loop(
                client, messages, on_action, model=model, max_tokens=max_tokens,
                base_url=base_url,
            )

    history.append({"role": "user", "content": user_text})
    history.append({"role": "assistant", "content": reply})
    logger.info("LLM reply: %s", reply[:100])
    return reply


async def ask_ollama(user_text: str, model=None) -> str:
    """ask_brain under its old name (the REST endpoints call this)."""
    return await ask_brain(user_text, model=model)


async def ask_chat(messages: list[dict], model=None, actions=None):
    """One stateless text-chat turn for the mobile app.

    Prepends the chat system prompt to the client-supplied history and runs
    the same tool loop as voice (schedule_job / search_jobs) with a longer
    output cap, so a text conversation can plan work and queue jobs. Returns
    (reply, scheduled); each tool run is appended to actions when given.
    """
    full = [{"role": "system", "content": CHAT_SYSTEM_PROMPT}, *messages]
    async with httpx.AsyncClient(timeout=300.0) as client:
        reply, scheduled = await run_tool_loop(
            client, full, on_action=None, model=model,
            max_tokens=CHAT_MAX_TOKENS, actions=actions,
        )
        # Same guardrail as voice: catch "I queued it" without the tool call.
        if not scheduled and SCHEDULE_CLAIM_RE.search(reply or ""):
            full.append({"role": "assistant", "content": reply})
            full.append({
                "role": "user",
                "content": (
                    "You just said you queued or scheduled a job, but you did "
                    "not call the schedule_job tool. If Nathan asked for a "
                    "job, call schedule_job now. If he did not, correct "
                    "yourself and say plainly that nothing was queued."
                ),
            })
            reply, scheduled = await run_tool_loop(
                client, full, on_action=None, model=model,
                max_tokens=CHAT_MAX_TOKENS, actions=actions,
            )
    return reply, scheduled

# ---------------------------------------------------------------------------
# TTS
# ---------------------------------------------------------------------------
async def synthesize(text: str) -> bytes:
    """Synthesize text to speech using edge-tts, return audio bytes (MP3)."""
    voice, rate, pitch = tts_settings()
    communicate = edge_tts.Communicate(text, voice, rate=rate, pitch=pitch)
    audio_bytes = io.BytesIO()
    async for chunk in communicate.stream():
        if chunk["type"] == "audio":
            audio_bytes.write(chunk["data"])
    audio_bytes.seek(0)
    return audio_bytes.read()


async def synthesize_pcm(text: str) -> bytes:
    """Synthesize one sentence with edge-tts, return raw 24 kHz 16-bit mono
    PCM (no header). The voice WebSocket wraps each sentence's PCM in its
    own tiny WAV and sends it as soon as it is done, while the model is
    still generating the next sentence; synthesize() (full MP3) stays for
    the REST endpoints.
    """
    voice, rate, pitch = tts_settings()
    communicate = edge_tts.Communicate(text, voice, rate=rate, pitch=pitch)
    audio = io.BytesIO()
    async for chunk in communicate.stream():
        if chunk["type"] == "audio":
            audio.write(chunk["data"])
    audio.seek(0)
    # edge-tts emits 24 kHz 16-bit mono MP3; soundfile decodes it.
    pcm, _ = sf.read(audio, dtype="int16")
    return pcm.tobytes()

_HEADER_CONTROL_RE = re.compile(r"[\x00-\x1f\x7f]")

def ascii_header(value: str) -> str:
    """Make a string safe for use in an HTTP header.

    Header values must not contain control characters: h11 (uvicorn's
    HTTP layer) rejects them and aborts the whole response, so a reply
    with a newline in X-Reply drops the audio too and the client gets a
    reset connection (silence). Newlines are therefore collapsed to
    spaces; anything else non-latin-1 becomes '?'.
    """
    value = _HEADER_CONTROL_RE.sub(" ", value)
    return value.encode("latin-1", "replace").decode("latin-1")

# ---------------------------------------------------------------------------
# Call mode — the conversational "call" (docs/voice-call.md)
# ---------------------------------------------------------------------------
# "Okay, talk to me" starts a call: the VRAM window opens (brain out, the
# same 27B model in its own container on :11436) and the conversation runs
# on the call engine until "okay, thanks, bye" or five quiet minutes. The
# state machine lives here, in the voice service, because this is the only
# component that sees every utterance on every path (POST /voice,
# /voice/json, the WebSocket).
#
#   idle ──trigger / POST /voice/session/start──▶ opening ──window open──▶ active
#    ▲                                                          │
#    └── goodbye / 5 min quiet / the call's time limit ────────┘
#
# The time limit is per call (card vc-6): the length chosen at start (the
# page's picker, default 60 min) plus any POST /voice/session/extend (+15
# steps, capped at 240 total). It is passed to resourced's POST
# /window/voice (vc-3), which releases the window at the deadline.
#
# If resourced is unreachable or another tenant owns the window, the call
# runs DEGRADED on the normal LLM routing (resolve_llm) — it still works,
# just not on the dedicated engine.

CALL_TRIGGER_RE = re.compile(
    r"\b(?:talk to me|let'?s (?:talk|chat)|start (?:a |the )?(?:conversation|call)|"
    r"chat with me|i want to talk|have (?:a )?(?:conversation|chat))\b",
    re.IGNORECASE,
)
CALL_GOODBYE_RE = re.compile(
    r"\b(?:bye|goodbye|good night|see you|see ya|that'?s all|talk later)\b",
    re.IGNORECASE,
)

# Canned, no LLM: the trigger turn cannot wait for the window (minutes —
# the satellite times out at 120s), and the goodbye reply must be instant.
CALL_OPENING_REPLY = (
    "Let's do that. I'm moving over to the dedicated call engine — give me "
    "a couple of minutes and I'll be all yours."
)
CALL_GOODBYE_REPLY = "Talk soon. I'm handing the machine back."

# A higher-ranking tenant is taking the 4090 (card vc-4: a game beats the
# call). Spoken into the live call before the hang-up, canned like the two
# above — the call has no time for an LLM turn while the GPU goes away.
CALL_PREEMPTED_REPLY = "A game started — I have to hang up."

CALL_SYSTEM_PROMPT = (
    "You are Jarvis, on a voice call with Nathan. Keep replies to one or "
    "two spoken sentences — conversational, direct, no lists, no markdown, "
    "no filler. You have your usual tools (schedule_job, search_jobs); use "
    "them when asked and say plainly what you did."
)

_call_engine_cache = {"at": 0.0, "val": False}
CALL_ENGINE_UP_TTL = 15.0


async def call_engine_up() -> bool:
    """Probe the call engine's llama.cpp /health, cached (same pattern as
    brain_up — a down engine must not slow turns with a full timeout)."""
    now = time.monotonic()
    if now - _call_engine_cache["at"] <= CALL_ENGINE_UP_TTL:
        return _call_engine_cache["val"]
    val = False
    try:
        async with httpx.AsyncClient(timeout=2.0) as client:
            resp = await client.get(f"{VOICE_ENGINE_URL}/health")
            val = resp.status_code == 200
    except Exception:
        val = False
    _call_engine_cache.update(at=now, val=val)
    return val


def wav_rms_dbfs(wav_bytes: bytes) -> float:
    """Loudness of a 16-bit PCM WAV in dBFS (RMS relative to full scale).

    -120 (silence) for empty audio, and the gate threshold itself for audio
    that cannot be decoded — a decode failure must not swallow an utterance.
    """
    try:
        with wave.open(io.BytesIO(wav_bytes), "rb") as w:
            if w.getsampwidth() != 2:
                return VOICE_LEVEL_MIN_DB
            raw = w.readframes(w.getnframes())
    except Exception:
        return VOICE_LEVEL_MIN_DB
    pcm = np.frombuffer(raw, dtype=np.int16).astype(np.float64)
    if pcm.size == 0:
        return -120.0
    rms = float(np.sqrt(np.mean(pcm * pcm)))
    if rms < 1.0:
        return -120.0
    return float(20.0 * np.log10(rms / 32768.0))


# ---------------------------------------------------------------------------
# MoshiBridge — the live audio link to the moshi container (Moshi mode)
# ---------------------------------------------------------------------------
# Protocol (moshi.server /api/chat, docs/moshi-voice-plan.md): the server
# sends b"\x00" first; then binary frames both ways — b"\x01" + raw opus
# (24 kHz mono, the sphn codec, the same path as Moshi's own clients) — and,
# server -> client only, b"\x02" + UTF-8 (the model's inner-monologue
# tokens). One conversation at a time (a server-side lock), so the bridge
# holds at most one connection: a second would sit behind the lock. Audio in
# is the /voice/ws client's PCM (whatever rate it declared) linearly
# resampled to 24 kHz per frame; audio out is decoded opus, handed to every
# registered sink as 24 kHz int16 PCM (sinks wrap it in the same small WAV
# as the TTS worker).

def resample_linear(pcm: np.ndarray, from_sr: int, to_sr: int) -> np.ndarray:
    """Linear resample of 1-D float32 audio between rates (per frame — the
    /voice/ws live path: 16 kHz client PCM -> 24 kHz Moshi audio)."""
    if from_sr == to_sr or pcm.size == 0:
        return pcm
    n_out = int(len(pcm) * to_sr / from_sr)
    if n_out <= 0:
        return np.zeros(0, dtype=np.float32)
    x = np.linspace(0.0, len(pcm) - 1, n_out, dtype=np.float64)
    return np.interp(x, np.arange(len(pcm)), pcm).astype(np.float32)


class MoshiBridge:
    """One live conversation with the Moshi server (see the header above).

    Sinks are async callbacks taking an event dict: {"audio": int16 24 kHz
    PCM} or {"status": {...}} (pushed to every client, e.g. on a mid-call
    death). The bridge is owned by the CallSession and connects only while
    the window is open.
    """

    RATE = 24000  # moshi's native audio rate (the Mimi codec)

    def __init__(self, on_death=None):
        self._ws = None
        self._writer = None
        self._reader = None
        self._sinks: set = set()
        self._on_death = on_death
        self._lock = asyncio.Lock()
        self.connected = False
        # Throttle for the surfaced inner-monologue tokens (see _read_loop).
        self._last_token_push = 0.0
        self._last_token_text = ""

    def add_sink(self, cb):
        self._sinks.add(cb)

    def remove_sink(self, cb):
        self._sinks.discard(cb)

    async def connect(self) -> None:
        """Open /api/chat, wait for the b"\x00" handshake, start the reader.
        Raises on failure — the caller (CallSession) degrades."""
        async with self._lock:
            if self.connected:
                return
            import websockets
            uri = (MOSHI_URL.replace("http://", "ws://")
                   .replace("https://", "wss://") + "/api/chat")
            ws = await asyncio.wait_for(
                websockets.connect(uri, max_size=None, open_timeout=10),
                timeout=15,
            )
            try:
                hello = await asyncio.wait_for(ws.recv(), timeout=10)
            except Exception:
                await ws.close()
                raise
            if hello != b"\x00":
                await ws.close()
                raise RuntimeError(
                    f"moshi handshake: expected 0x00, got {hello!r}"
                )
            import sphn
            self._ws = ws
            self._writer = sphn.OpusStreamWriter(self.RATE)
            self.connected = True
            self._reader = asyncio.create_task(self._read_loop())

    async def send_pcm(self, pcm24: np.ndarray) -> None:
        """Push 24 kHz float32 PCM to moshi (dropped if not connected)."""
        ws, writer = self._ws, self._writer
        if not self.connected or ws is None:
            return
        try:
            packet = writer.append_pcm(pcm24)
            if packet:
                await ws.send(b"\x01" + packet)
        except Exception as e:
            logger.warning("MoshiBridge: send failed (%s)", e)

    async def push_status(self, status: dict) -> None:
        for sink in list(self._sinks):
            try:
                await sink({"status": status})
            except Exception:
                pass

    async def push_audio(self, pcm) -> None:
        """Push PCM the call's sinks, the way the engine's own replies do
        (card vc-4): a line spoken without an engine round — the
        preemption goodbye. `pcm` is int16 numpy, as the readers pass it."""
        for sink in list(self._sinks):
            try:
                await sink({"audio": pcm})
            except Exception:
                pass

    async def close(self) -> None:
        async with self._lock:
            reader, self._reader = self._reader, None
            ws, self._ws = self._ws, None
            self._writer = None
            self.connected = False
        if reader is not None:
            reader.cancel()
        if ws is not None:
            try:
                await ws.close()
            except Exception:
                pass

    async def _read_loop(self):
        import sphn
        ws = self._ws
        opus_reader = sphn.OpusStreamReader(self.RATE)
        try:
            while True:
                msg = await ws.recv()
                if not isinstance(msg, (bytes, bytearray)) or not msg:
                    continue
                if msg[0] == 1:
                    pcm = opus_reader.append_bytes(bytes(msg[1:]))
                    if pcm.size:
                        int16 = (np.clip(pcm, -1.0, 1.0)
                                 * 32767.0).astype(np.int16)
                        for sink in list(self._sinks):
                            try:
                                await sink({"audio": int16})
                            except Exception:
                                pass
                elif msg[0] == 2:
                    text = bytes(msg[1:]).decode("utf-8", "replace")
                    logger.info("Moshi: %s", text)
                    # Surface the inner monologue to the clients, throttled:
                    # tokens arrive every ~120 ms and a per-token status
                    # would flood the browser (card: "log + surface as
                    # 'Moshi is saying'").
                    now = time.monotonic()
                    if (text and text != self._last_token_text
                            and now - self._last_token_push >= 2.0):
                        self._last_token_push = now
                        self._last_token_text = text
                        await self.push_status(
                            {"type": "status", "state": "listening",
                             "text": f"Moshi is saying: {text}"})
        except asyncio.CancelledError:
            raise
        except Exception as e:
            self.connected = False
            self._ws = None
            self._writer = None
            if self._on_death is not None:
                try:
                    await self._on_death(str(e))
                except Exception:
                    pass
        finally:
            try:
                await ws.close()
            except Exception:
                pass


VOICECHAT_INSTRUCTIONS = os.getenv(
    "VOICECHAT_INSTRUCTIONS",
    "You are Jarvis, Nathan's home assistant, on a live voice call. Keep "
    "replies short and natural. Chat freely, but anything you cannot answer "
    "in conversation (scheduling, looking things up, building, the house) "
    "goes to send_to_brain; say a short acknowledgement and wait — the "
    "result comes back as the tool output, then tell Nathan in one line.",
)

# The one tool declared to VoiceChat (OpenAI Realtime tool shape).
SEND_TO_BRAIN_TOOL = {
    "type": "function",
    "name": "send_to_brain",
    "description": (
        "Pass Nathan's request to Jarvis's main brain; use it for anything "
        "you can't answer in conversation (scheduling, looking things up, "
        "building)."
    ),
    "parameters": {
        "type": "object",
        "properties": {
            "text": {
                "type": "string",
                "description": "Nathan's request, in his words.",
            },
        },
        "required": ["text"],
    },
    "ack_messages": ["One moment, passing that to the brain."],
}


async def send_to_brain(text: str) -> str:
    """The send_to_brain handler: Nathan's request through the existing tool
    loop (ask_chat — schedule_job / search_jobs). During a call the brain is
    out, so resolve_llm() routes it to the iGPU engine. Returns the short
    result line VoiceChat speaks back."""
    text = (text or "").strip()
    if not text:
        return "I did not get a request to pass on."
    actions: list = []
    try:
        reply, scheduled = await ask_chat(
            [{"role": "user", "content": text}], actions=actions)
    except Exception as e:
        logger.warning("send_to_brain failed: %s", e)
        return "Sorry, I could not reach the brain just now."
    reply = " ".join((reply or "").split())
    # When a job went in, lead with the tool's own result ("Done — Scheduled
    # job X ..."); else the brain's answer, trimmed to one breath.
    for a in actions:
        if a.get("scheduled") and a.get("result"):
            return "Done — " + " ".join(a["result"].split())[:200]
    if len(reply) > 300:
        reply = reply[:300].rsplit(" ", 1)[0] + "…"
    return reply or "Done."


class VoiceChatBridge:
    """One live conversation with the VoiceChat server — same interface as
    MoshiBridge (connect / send_pcm / push_status / add_sink / close, sinks
    get {"audio": int16 24 kHz} or {"status": {...}}; on_death on a
    mid-call drop). Protocol: specs/voicechat.md (OpenAI-Realtime shape on
    /v1/realtime: PCM16 in, base64 24 kHz PCM16 80 ms deltas out).
    """

    RATE = 16000      # input rate we declare (the /voice/ws rate; no resample)
    OUT_RATE = 24000  # VoiceChat's fixed output rate
    SILENCE_S = 0.2   # feed silence when no client audio for this long

    def __init__(self, on_death=None):
        self._ws = None
        self._reader = None
        self._filler = None
        self._sinks: set = set()
        self._on_death = on_death
        self._lock = asyncio.Lock()
        self._tool_tasks: set = set()
        self._last_send = 0.0
        self.connected = False

    def add_sink(self, cb):
        self._sinks.add(cb)

    def remove_sink(self, cb):
        self._sinks.discard(cb)

    async def connect(self) -> None:
        """Open /v1/realtime, send session.update (instructions + the one
        tool), start the reader. Raises on failure — the caller degrades."""
        async with self._lock:
            if self.connected:
                return
            import websockets
            uri = (VOICECHAT_URL.replace("http://", "ws://")
                   .replace("https://", "wss://") + "/v1/realtime")
            headers = ({"Authorization": f"Bearer {VOICECHAT_API_KEY}"}
                       if VOICECHAT_API_KEY else None)
            ws = await asyncio.wait_for(
                websockets.connect(uri, max_size=None, open_timeout=10,
                                   additional_headers=headers),
                timeout=15,
            )
            try:
                hello = json.loads(await asyncio.wait_for(ws.recv(), 10))
                if hello.get("type") != "session.created":
                    raise RuntimeError(f"voicechat handshake: {hello}")
                await ws.send(json.dumps({
                    "type": "session.update",
                    "session": {
                        "instructions": VOICECHAT_INSTRUCTIONS,
                        "tools": [SEND_TO_BRAIN_TOOL],
                        "audio": {
                            "input": {"format": {"type": "audio/pcm",
                                                 "rate": self.RATE}},
                            "output": {"format": "pcm16"},
                        },
                    },
                }))
            except Exception:
                await ws.close()
                raise
            self._ws = ws
            self.connected = True
            self._last_send = time.monotonic()
            self._reader = asyncio.create_task(self._read_loop(ws))
            self._filler = asyncio.create_task(self._silence_loop(ws))

    async def send_pcm(self, pcm: np.ndarray) -> None:
        """Push float32 PCM at RATE (dropped if not connected). Sent as
        binary little-endian PCM16."""
        ws = self._ws
        if not self.connected or ws is None or pcm.size == 0:
            return
        try:
            self._last_send = time.monotonic()
            await ws.send((np.clip(pcm, -1.0, 1.0) * 32767.0)
                          .astype("<i2").tobytes())
        except Exception as e:
            logger.warning("VoiceChatBridge: send failed (%s)", e)

    async def _silence_loop(self, ws):
        """The server advances in 160 ms steps and needs real-time input:
        when the client sends nothing, feed 80 ms of digital silence."""
        silence = bytes(int(self.RATE * 0.08) * 2)
        try:
            while True:
                await asyncio.sleep(0.08)
                if time.monotonic() - self._last_send >= self.SILENCE_S:
                    await ws.send(silence)
        except asyncio.CancelledError:
            raise
        except Exception:
            pass  # the reader sees the dead socket and reports it

    async def push_status(self, status: dict) -> None:
        for sink in list(self._sinks):
            try:
                await sink({"status": status})
            except Exception:
                pass

    async def push_audio(self, pcm) -> None:
        """Push PCM the call's sinks, the way the engine's own replies do
        (card vc-4): a line spoken without an engine round — the
        preemption goodbye. `pcm` is int16 numpy, as the readers pass it."""
        for sink in list(self._sinks):
            try:
                await sink({"audio": pcm})
            except Exception:
                pass

    async def close(self) -> None:
        async with self._lock:
            reader, self._reader = self._reader, None
            filler, self._filler = self._filler, None
            ws, self._ws = self._ws, None
            self.connected = False
        for t in (reader, filler, *list(self._tool_tasks)):
            if t is not None:
                t.cancel()
        if ws is not None:
            try:
                await ws.send(json.dumps({"type": "session.close"}))
                await ws.close()
            except Exception:
                pass

    async def _tool_call(self, ws, call_id: str, args_json: str):
        """Run send_to_brain off the audio path and speak the result back
        as the function_call_output."""
        try:
            args = json.loads(args_json or "{}")
        except ValueError:
            args = {}
        text = args.get("text", "") if isinstance(args, dict) else ""
        logger.info("VoiceChat tool send_to_brain: %r", text[:200])
        out = await send_to_brain(text)
        logger.info("VoiceChat tool result: %r", out[:200])
        await self.push_status({"type": "status", "state": "listening",
                                "text": f"Brain: {out}"})
        try:
            await ws.send(json.dumps({
                "type": "conversation.item.create",
                "item": {"type": "function_call_output",
                         "call_id": call_id, "output": out},
            }))
        except Exception as e:
            logger.warning("VoiceChatBridge: tool result not sent (%s)", e)

    def _spawn_tool(self, ws, call_id, args_json):
        t = asyncio.create_task(self._tool_call(ws, call_id, args_json))
        self._tool_tasks.add(t)
        t.add_done_callback(self._tool_tasks.discard)

    async def _read_loop(self, ws):
        try:
            while True:
                msg = await ws.recv()
                if isinstance(msg, (bytes, bytearray)):
                    pcm = np.frombuffer(bytes(msg), dtype="<i2")
                else:
                    ev = json.loads(msg)
                    typ = ev.get("type", "")
                    if typ == "response.output_audio.delta":
                        pcm = np.frombuffer(
                            base64.b64decode(ev.get("delta", "")), dtype="<i2")
                    else:
                        if typ == "response.function_call_arguments.done":
                            if ev.get("name") == "send_to_brain":
                                self._spawn_tool(ws, ev.get("call_id", ""),
                                                 ev.get("arguments", "{}"))
                        elif typ == "error":
                            logger.warning("VoiceChat error: %s", ev)
                        elif typ.endswith("transcript.done") or \
                                typ.endswith("transcription.completed"):
                            logger.info("VoiceChat: %s", ev.get("transcript", ""))
                        continue
                if pcm.size:
                    for sink in list(self._sinks):
                        try:
                            await sink({"audio": pcm.astype(np.int16)})
                        except Exception:
                            pass
        except asyncio.CancelledError:
            raise
        except Exception as e:
            self.connected = False
            self._ws = None
            if self._filler is not None:
                self._filler.cancel()
            if self._on_death is not None:
                try:
                    await self._on_death(str(e))
                except Exception:
                    pass
        finally:
            try:
                await ws.close()
            except Exception:
                pass


class CallSession:
    """State machine for the voice call (see the section header above)."""

    IDLE, OPENING, ACTIVE = "idle", "opening", "active"

    def __init__(self):
        self.state = self.IDLE
        self.since = None              # monotonic: session start
        self.last_addressed = None     # monotonic: last addressed utterance
        self.turns = 0
        self.window = "closed"         # closed | requested | open | error
        self.window_error = ""
        self.history: list[dict] = []  # the call's own conversation
        self._window_lock = asyncio.Lock()
        self._window_open = False      # we own the voice swap window
        self._watchdog_task = None
        # The call's time limit (card vc-6): minutes chosen at start (+ any
        # extend), 0 when no call is running; until_mono/until_wall are the
        # deadline the watchdog ends the call at. Passed to resourced with
        # the window request so both sides release at the same time.
        self.call_minutes = 0
        self.until_mono = None
        self.until_wall = None      # wall clock (UTC): what /voice/session shows
        # The engine this call runs on: VOICE_CALL_ENGINE by default, the
        # start endpoint's "engine" field per call. MoshiBridge (moshi) and
        # VoiceChatBridge (voicechat) share an interface, so they live in
        # the same attribute; "brain" has no bridge (the STT->LLM->TTS path).
        self.engine = VOICE_CALL_ENGINE
        self.moshi = self._bridge_for(self.engine)
        self.moshi_live = False

    def _bridge_for(self, engine: str):
        """The live-audio bridge for an engine name (None for "brain")."""
        if engine == "moshi":
            return MoshiBridge(on_death=self._on_moshi_death)
        if engine == "voicechat":
            return VoiceChatBridge(on_death=self._on_moshi_death)
        return None

    # -- state -------------------------------------------------------------

    def in_call(self) -> bool:
        return self.state in (self.OPENING, self.ACTIVE)

    def snapshot(self) -> dict:
        """State for GET /voice/session."""
        now = time.monotonic()
        snap = {
            "state": self.state,
            "window": self.window,
            "turns": self.turns,
            "live": self.is_live(),
            "engine": self.engine,
        }
        if self.since is not None:
            snap["running_s"] = int(now - self.since)
            snap["idle_s"] = int(now - (self.last_addressed or self.since))
        if self.in_call():
            # The call's time limit (card vc-6): how long it is, when it
            # ends (RFC3339) and how many minutes are left.
            snap["call_minutes"] = self.call_minutes
            if self.until_wall is not None:
                snap["until"] = self.until_wall.isoformat(
                    timespec="seconds").replace("+00:00", "Z")
            if self.until_mono is not None:
                snap["minutes_left"] = max(
                    0.0, round((self.until_mono - now) / 60.0, 1))
        if self.window_error:
            snap["window_error"] = self.window_error
        return snap

    # -- entry point: one transcribed utterance ----------------------------

    async def on_utterance(self, text: str, level_db: float | None,
                           on_action=None, live: bool = False
                           ) -> tuple[str, str | None]:
        """Route one transcribed utterance through the call state machine.

        level_db is the utterance's loudness (RMS dBFS); None means the path
        is already wake-gated (the HA text path) and always counts as
        addressed. Trigger and goodbye phrases count as addressed whatever
        their level — a quiet "talk to me" should still start a call.

        live: the utterance's audio was already streaming into Moshi in real
        time (the /voice/ws path while the bridge is live) — Moshi heard it
        and answered itself, so an in-call non-goodbye turn needs no
        STT/LLM/TTS pass. The satellite/file paths (POST /voice,
        /voice/json) are never live: their audio is not in the stream.

        Returns (kind, reply):
          ("ignored", None)   background noise — no reply
          ("normal", None)    not a call — the caller runs its usual path
          ("session", reply)  the call answered (canned or call-engine LLM)
          ("live", None)      Moshi already answered — back to listening
        """
        addressed = (
            level_db is None
            or level_db >= VOICE_LEVEL_MIN_DB
            or bool(CALL_TRIGGER_RE.search(text))
            or bool(CALL_GOODBYE_RE.search(text))
        )
        if not addressed:
            logger.info(
                "Call: ignoring quiet utterance (%.1f dBFS < %.1f): %s",
                level_db, VOICE_LEVEL_MIN_DB, text[:80],
            )
            return "ignored", None

        if not self.in_call():
            if CALL_TRIGGER_RE.search(text):
                await self.start()
                return "session", CALL_OPENING_REPLY
            return "normal", None

        # In a call: this utterance addresses us.
        self.last_addressed = time.monotonic()
        if CALL_GOODBYE_RE.search(text):
            await self.end()
            return "session", CALL_GOODBYE_REPLY

        self.turns += 1
        if live and self.moshi_live:
            # The audio is already in Moshi's stream and Moshi is answering
            # in real time — whisper was only the supervisor (trigger /
            # goodbye / gating). No STT/LLM/TTS turn.
            return "live", None
        reply = await self.ask(text, on_action=on_action)
        return "session", reply

    # -- lifecycle ----------------------------------------------------------

    async def start(self, minutes: int = 0, engine: str | None = None):
        """Start the call: request the window in the background, answer now
        with the canned opening (the window takes minutes to open).

        minutes: the call's time limit, clamped to CALL_MIN..CALL_MAX;
        0/None = CALL_DEFAULT_MINUTES (the trigger-phrase path and the
        start endpoint's default). engine: an optional per-call override of
        VOICE_CALL_ENGINE ("moshi" | "voicechat" | "brain"); the bridge is
        rebuilt when it differs from the configured one.
        """
        if not minutes:
            minutes = CALL_DEFAULT_MINUTES
        minutes = max(CALL_MIN_MINUTES, min(CALL_MAX_MINUTES, int(minutes)))
        if not engine:
            engine = VOICE_CALL_ENGINE   # no override: the configured default
        if engine != self.engine:
            old, self.moshi = self.moshi, self._bridge_for(engine)
            self.engine = engine
            if old is not None:
                await old.close()
        self.state = self.OPENING
        self.since = time.monotonic()
        self.last_addressed = self.since
        self.turns = 0
        self.history = []
        self.window = "requested"
        self.window_error = ""
        self.call_minutes = minutes
        self.until_mono = self.since + minutes * 60
        self.until_wall = datetime.now(timezone.utc) + timedelta(minutes=minutes)
        logger.info("Call: started (%d min limit, engine %s — window requested)",
                    minutes, self.engine)
        asyncio.create_task(self._acquire_window())

    async def say(self, text: str) -> None:
        """Speak a line into the live call without an engine round
        (card vc-4): synthesize and push it through the bridge's sinks,
        the way the engine's own replies get there. Best-effort — no live
        bridge or a failed synthesis is logged and skipped, because the
        caller is about to hang up anyway."""
        bridge = self.moshi
        if bridge is None or not self.in_call():
            return
        try:
            pcm_bytes = await synthesize_pcm(text)
            pcm = np.frombuffer(pcm_bytes, dtype=np.int16)
        except Exception as e:
            logger.warning("say: synthesis failed (%s) — hanging up silently", e)
            return
        await bridge.push_audio(pcm)
        logger.info("Call: said %r", text)

    async def preempted(self, reason: str, notice: str = "") -> None:
        """A higher-ranking tenant is taking the 4090 (card vc-4): say the
        short goodbye, then end the call (which releases the voice window
        in the background). Nothing here blocks the taker — a game always
        wins, and resourced waits a bounded grace for the window.
        mu-8: resourced may send a notice naming the game's owner ("Nathan
        started a game; your call ended"); spoken when non-empty, else the
        default goodbye."""
        if not self.in_call():
            logger.info("Preempted (%s): no call in progress", reason)
            return
        logger.info("Call: preempted (%s) — saying goodbye", reason)
        await self.say(notice or CALL_PREEMPTED_REPLY)
        await self.end()

    async def end(self):
        """End the call and release the window (in the background — the
        swap back takes minutes and must not hold up the goodbye reply)."""
        self.state = self.IDLE
        self.since = None
        self.last_addressed = None
        self.turns = 0
        self.history = []
        self.call_minutes = 0
        self.until_mono = None
        self.until_wall = None
        self.moshi_live = False
        if self.moshi is not None:
            await self.moshi.close()
        if not self._window_open:
            # No window to release (a degraded call, or the release already
            # ran): clear the stale window state. An in-flight acquire sets
            # it again when it lands — and its release clears it again.
            self.window = "closed"
            self.window_error = ""
        logger.info("Call: ended")
        asyncio.create_task(self._release_window())

    # -- the time limit ---------------------------------------------------------

    async def extend(self, minutes: int) -> int:
        """Add `minutes` to the running call's time limit (the page's
        "+15 min", card vc-6). The local deadline moves, and resourced's
        window deadline with it (POST /window/voice/extend, vc-3 — best
        effort: a resourced without the endpoint, a window that is not open
        or an unreachable resourced leaves the local limit as the only
        deadline, and the watchdog maintain still bounds the VRAM). The
        total caps at CALL_MAX_MINUTES from the call's start, like resourced
        caps its voiceUntil. Returns the minutes actually added (0 = the
        call is already at the cap, or not running)."""
        if not self.in_call():
            return 0
        minutes = max(0, int(minutes))
        added = min(minutes, CALL_MAX_MINUTES - self.call_minutes)
        if added <= 0:
            logger.info("Call: already at the %d min cap — extend ignored",
                        CALL_MAX_MINUTES)
            return 0
        self.call_minutes += added
        self.until_mono = (self.until_mono or time.monotonic()) + added * 60
        self.until_wall = (
            self.until_wall or datetime.now(timezone.utc)
        ) + timedelta(minutes=added)
        logger.info("Call: extended +%d min (%d min total, until %s)",
                    added, self.call_minutes,
                    self.snapshot().get("until", "?"))
        await self._resourced_extend(minutes)
        return added

    async def _resourced_extend(self, minutes: int) -> bool:
        """Ask resourced to move the window's deadline (vc-3's
        POST /window/voice/extend). Best effort — never fails the call."""
        try:
            async with httpx.AsyncClient(timeout=30.0) as client:
                resp = await client.post(
                    f"{RESOURCED_URL}/window/voice/extend",
                    json={"minutes": minutes},
                )
        except Exception as e:
            logger.warning("Call: resourced extend unreachable (%s) — the "
                           "local deadline stands alone", e)
            return False
        if resp.status_code == 200:
            logger.info("Call: window deadline extended +%d min", minutes)
            return True
        logger.warning("Call: resourced extend refused (%d): %s — the local "
                       "deadline stands alone", resp.status_code,
                       resp.text[:120])
        return False

    # -- the swap window ------------------------------------------------------

    async def _acquire_window(self):
        """Request the voice swap window from resourced (POST /window/voice).

        Blocks for minutes (brain swap + engine load), so it runs as a
        background task. Serialized with _release_window: a release that
        lands while the request is in flight waits on the same lock, then
        closes the window as soon as it opens — a late open can never
        orphan the window.
        """
        async with self._window_lock:
            if self.state == self.IDLE:
                return  # the session ended before we got here
            try:
                async with httpx.AsyncClient(timeout=1200.0) as client:
                    # The JSON body carries the call's time limit (vc-3:
                    # resourced releases the window at the deadline and
                    # arms its watchdog maintain to duration + 30 min).
                    # The X-Reason header stays for a resourced that only
                    # reads headers; it ignores the body.
                    resp = await client.post(
                        f"{RESOURCED_URL}/window/voice",
                        headers={"X-Reason": "voice call session"},
                        # engine: which call engine the window starts
                        # (jarvis-swap --voice-engine). Without it the
                        # swap used the box default (moshi) even for a
                        # "brain" call, leaving engine-voice down.
                        json={"reason": "voice call session",
                              "minutes": self.call_minutes,
                              "engine": self.engine},
                    )
            except Exception as e:
                self.window = "error"
                self.window_error = f"resourced unreachable: {e}"
                logger.warning(
                    "Call: %s — degrading to normal LLM routing",
                    self.window_error,
                )
                # The session may have ended (goodbye) while the request was
                # hanging — do not resurrect it.
                if self.state != self.IDLE:
                    self.state = self.ACTIVE
                return
            if resp.status_code == 200:
                self._window_open = True
                self.window = "open"
                logger.info("Call: voice window open — turns go to the call engine")
                if self.moshi is not None:
                    await self._moshi_live()
            else:
                # 409: another tenant owns the window (a game or the photo
                # queue) — voice does not steal a window it does not own.
                self.window = "error"
                self.window_error = (
                    f"window refused ({resp.status_code}): {resp.text[:150]}"
                )
                logger.warning(
                    "Call: %s — degrading to normal LLM routing",
                    self.window_error,
                )
            if self.state != self.IDLE:
                self.state = self.ACTIVE

    async def _release_window(self):
        """Close the voice window, if we own one. Waits out an in-flight
        acquire (same lock) so a late open cannot orphan the window. The
        watchdog maintain window (2h) re-arms the brain no matter what, so
        a failed release degrades — it never deadlocks."""
        async with self._window_lock:
            if not self._window_open:
                return
            self._window_open = False
            try:
                async with httpx.AsyncClient(timeout=600.0) as client:
                    resp = await client.delete(
                        f"{RESOURCED_URL}/window/voice",
                        headers={"X-Reason": "voice call ended"},
                    )
            except Exception as e:
                self.window = "error"
                self.window_error = f"release failed: {e}"
                logger.warning(
                    "Call: %s — the watchdog maintain window re-arms the "
                    "brain at the deadline", self.window_error,
                )
                return
            if resp.status_code == 200:
                self.window = "closed"
                logger.info("Call: voice window closed")
            else:
                self.window = "error"
                self.window_error = (
                    f"release refused ({resp.status_code}): {resp.text[:150]}"
                )
                logger.warning(
                    "Call: %s — the watchdog maintain window re-arms the "
                    "brain at the deadline", self.window_error,
                )

    # -- the live bridge (Moshi mode) ----------------------------------------

    def is_live(self) -> bool:
        """True while the bridge is connected and the call is active —
        /voice/ws frames stream to moshi and back (no per-turn LLM/TTS)."""
        return self.state == self.ACTIVE and bool(self.moshi and self.moshi_live)

    async def _moshi_live(self):
        """Open the live bridge now that the window is open. jarvis-swap
        already waited for moshi readiness before reporting the window open,
        so this is a fast connect; a failure degrades the call to normal
        routing (engine-voice is down in a moshi window, so turns fall to
        the iGPU — the call keeps working)."""
        try:
            await self.moshi.connect()
            self.moshi_live = True
            logger.info("Call: MoshiBridge live — /voice/ws streams both ways")
        except Exception as e:
            self.moshi_live = False
            logger.warning("Call: moshi bridge not live (%s) — degrading to "
                           "normal routing", e)

    async def _on_moshi_death(self, err: str):
        """The bridge dropped mid-call (moshi crashed / network). Degrade:
        whisper still supervises and the next turn takes the normal route."""
        self.moshi_live = False
        name = "VoiceChat" if self.engine == "voicechat" else "Moshi"
        logger.warning("Call: %s died mid-call (%s) — degrading to normal "
                       "routing; turns fall back to the iGPU", name, err)
        await self.moshi.push_status({
            "type": "status", "state": "listening",
            "text": f"{name} went quiet — the backup brain answers for now.",
        })

    # -- turns --------------------------------------------------------------

    async def ask(self, text: str, on_action=None) -> str:
        """One call turn: the call engine when it is up and we own the
        window, else the normal routing (brain, or the iGPU model while the
        brain is down or busy — the usual swap-window behavior)."""
        base, model = await self._llm_route()
        return await ask_brain(
            text, on_action=on_action, history=self.history,
            system_prompt=CALL_SYSTEM_PROMPT, max_tokens=200,
            base_url=base, model=model,
        )

    async def _llm_route(self):
        """(base_url, model) for a call turn, or None for normal routing."""
        if self.state == self.ACTIVE and self.window == "open":
            if await call_engine_up():
                return VOICE_ENGINE_URL, LOCAL_MODEL
        return None

    # -- the idle watchdog ----------------------------------------------------

    def start_watchdog(self):
        """Start the idle timer. Idempotent: lifespan runs once per
        listener, and TLS means two listeners in one process."""
        if self._watchdog_task is None or self._watchdog_task.done():
            self._watchdog_task = asyncio.create_task(self._watchdog())

    def stop_watchdog(self):
        if self._watchdog_task and not self._watchdog_task.done():
            self._watchdog_task.cancel()
        self._watchdog_task = None

    async def _watchdog(self):
        """Every 30s: end a call that has been quiet VOICE_SESSION_IDLE_S or
        has run its time limit (the minutes it started with plus any extend —
        card vc-6; VOICE_SESSION_MAX_S is the fallback when no limit is set).
        This is the only thing that ends a call Nathan simply walks away
        from; the swap-window side (resourced's deadline tick and the
        watchdog maintain, vc-3) bounds the VRAM."""
        while True:
            await asyncio.sleep(30)
            if not self.in_call():
                continue
            now = time.monotonic()
            quiet = now - (self.last_addressed or self.since)
            age = now - self.since
            if quiet > VOICE_SESSION_IDLE_S:
                logger.info("Call: %.0fs quiet — ending", quiet)
                await self.end()
            elif age > self.call_max_s():
                logger.info("Call: %.0fs elapsed — ending (time limit)", age)
                await self.end()

    def call_max_s(self) -> float:
        """The call's time limit in seconds: what start() set and extend()
        added to, else VOICE_SESSION_MAX_S."""
        if self.call_minutes:
            return self.call_minutes * 60.0
        return float(VOICE_SESSION_MAX_S)


session = CallSession()

# ---------------------------------------------------------------------------
# Request models
# ---------------------------------------------------------------------------
class TextRequest(BaseModel):
    text: str
    # Optional model override (the mobile app's model picker); None = LOCAL_MODEL.
    model: str | None = None


class ChatRequest(BaseModel):
    # Stateless text chat: the client owns the conversation and sends the full
    # history (system prompt is prepended server-side). Lets the mobile app
    # pick the model per conversation and survive reconnects.
    messages: list[dict]
    model: str | None = None


class SpeechRequest(BaseModel):
    # OpenAI-compatible TTS body (card livekit-1). `input` is the text to
    # speak; `voice`, `model` and `response_format` are accepted and ignored
    # (or defaulted) — the persona voice is fixed by tts_settings().
    input: str
    voice: str | None = None
    model: str | None = None
    response_format: str = "mp3"


class SessionStartRequest(BaseModel):
    # POST /voice/session/start (card vc-6): the call's time limit in
    # minutes (clamped CALL_MIN..CALL_MAX) and an optional engine override
    # ("moshi" | "voicechat" | "brain"; unset = VOICE_CALL_ENGINE).
    minutes: int = CALL_DEFAULT_MINUTES
    engine: str | None = None


class SessionExtendRequest(BaseModel):
    # POST /voice/session/extend (card vc-6): minutes to add to the
    # running call's limit (the page sends 15).
    minutes: int = CALL_EXTEND_MINUTES

# ---------------------------------------------------------------------------
# FastAPI app
# ---------------------------------------------------------------------------
from contextlib import asynccontextmanager

security = HTTPBasic(auto_error=False)

async def require_auth(request: HTTPConnection):
    """FastAPI dependency that enforces HTTP Basic Auth when credentials are set.

    Applied app-wide (see FastAPI(..., dependencies=...) below). Special cases:
    - /voice/chat, /livekit/ serve the static web-chat / LiveKit pages,
      which the browser must be able to load without a credentials prompt.
    - WebSockets are handled in voice_websocket() itself: browsers cannot set
      the Authorization header on a socket upgrade, and rejecting during the
      dependency phase surfaces as a 403 handshake instead of a clean
      close(1008) the client can react to.
    (HTTPConnection is the common base of Request/WebSocket so one dependency
    can be shared across HTTP and WS routes.)
    """
    if not VOICE_USER or not VOICE_PASS:
        return
    if isinstance(request, WebSocket):
        return
    # The voice-chat page, the LiveKit page and the mobile app's static
    # assets must load without a credentials prompt; the API they call
    # still needs auth — /livekit/token is NOT exempt (same auth as /chat;
    # a 401 there makes the browser show its Basic-auth prompt).
    path = request.url.path
    if (path in ("/voice/chat", "/livekit", "/livekit/")
            or path == "/app" or path.startswith("/app/")):
        return
    credentials = await security(request)
    if not credentials or credentials.username != VOICE_USER or credentials.password != VOICE_PASS:
        raise HTTPException(
            status_code=status.HTTP_401_UNAUTHORIZED,
            detail="Invalid credentials",
            headers={"WWW-Authenticate": "Basic"},
        )

def _ws_token_ok(ws: WebSocket) -> bool:
    """Check the WebSocket credential.

    Browsers cannot set the Authorization header on a socket upgrade, so the
    password is accepted as a ?token= query param (voice_chat.html prompts for
    it); programmatic clients may send a standard Basic Authorization header.
    """
    if not VOICE_USER or not VOICE_PASS:
        return True
    token = ws.query_params.get("token", "")
    header = ws.headers.get("authorization", "")
    if header.lower().startswith("basic "):
        try:
            user, _, password = base64.b64decode(header[6:]).decode().partition(":")
            token = password if user == VOICE_USER else ""
        except Exception:
            token = ""
    return hmac.compare_digest(token, VOICE_PASS)

@asynccontextmanager
async def lifespan(context_app):
    load_whisper()
    session.start_watchdog()
    if VOICE_USER and VOICE_PASS:
        logger.info("Basic auth enabled (user: %s)", VOICE_USER)
    logger.info("Voice service starting on port %d", LISTEN_PORT)
    yield
    session.stop_watchdog()

# NOTE: app-level dependencies must be passed at construction time; assigning
# app.dependencies afterwards is silently ignored by FastAPI.
app = FastAPI(
    title="Jarvis Voice Service",
    version="0.1.0",
    lifespan=lifespan,
    dependencies=[Depends(require_auth)],
)

@app.get("/health")
async def health():
    """Check that whisper is loaded and the brain is reachable."""
    llm_ok = False
    try:
        async with httpx.AsyncClient(timeout=5.0) as client:
            resp = await client.get(f"{OLLAMA_URL}/v1/models",
                                    headers=_auth_headers())
            if resp.status_code == 200:
                # llama.cpp reports the GGUF path; Ollama reports e.g.
                # "jarvis-brain:latest" — match by substring. llama.cpp
                # answers {"models": [...]}, Strata {"data": [...]}.
                body = resp.json()
                raw = body.get("models") or body.get("data") or []
                models = [m.get("id") or m.get("name") or "" for m in raw]
                llm_ok = any(LOCAL_MODEL in m for m in models) or bool(models)
    except Exception:
        pass

    # Memory-graph (job history) is a soft dependency: voice still works if
    # it is down, search_jobs just reports it as unavailable.
    memory_ok = False
    try:
        async with httpx.AsyncClient(timeout=3.0) as client:
            resp = await client.get(f"{MEMORY_URL}/health")
            memory_ok = resp.status_code == 200
    except Exception:
        pass

    # Fallback (small) engine + worker-busy + brain-up state: diagnostics
    # for the "voice is on the iGPU model right now" behavior. brain_up is
    # what routes voice to the fallback during a swap window (the job is
    # `waiting`, not `running`, so worker_busy alone would not catch it).
    fb = None
    if FALLBACK_OLLAMA_URL and FALLBACK_MODEL:
        fb = {
            "url": FALLBACK_OLLAMA_URL,
            "model": FALLBACK_MODEL,
            "up": await fallback_engine_up(),
            "worker_busy": await worker_busy(),
            "brain_up": await brain_up(),
        }

    status = "ok" if (whisper_ready and llm_ok) else "degraded"
    code = 200 if status == "ok" else 503
    return JSONResponse(
        status_code=code,
        content={
            "status": status,
            "whisper": whisper_ready,
            "llm": llm_ok,
            "llm_url": OLLAMA_URL,
            "model": LOCAL_MODEL,
            "memory": memory_ok,
            "memory_url": MEMORY_URL,
            "fallback": fb,
            "voice": ACTIVE_PROFILE_KEY,
            "tts_voice": tts_settings()[0],
        },
    )

@app.get("/models")
async def models_endpoint():
    """List the conversation models the brain can use (for the app's picker).

    Queries the configured LLM engine (OpenAI-compatible /v1/models). Today
    the llama.cpp engine serves one model (jarvis-brain); if more are loaded
    they appear here automatically. Falls back to the configured default if
    the engine is unreachable.
    """
    def _short_name(mid: str) -> str:
        # llama.cpp reports the GGUF path; Ollama reports e.g.
        # "jarvis-brain:latest". Derive a short display name.
        name = mid.rsplit("/", 1)[-1].rsplit(":", 1)[-1]
        if name.lower().endswith(".gguf"):
            name = name[:-5]
        return name

    models = []
    try:
        async with httpx.AsyncClient(timeout=5.0) as client:
            resp = await client.get(f"{OLLAMA_URL}/v1/models",
                                    headers=_auth_headers())
            if resp.status_code == 200:
                body = resp.json()
                for m in (body.get("models") or body.get("data") or []):
                    mid = m.get("id") or m.get("name") or ""
                    if not mid:
                        continue
                    models.append({
                        "id": mid,
                        "name": _short_name(mid),
                        "default": LOCAL_MODEL in mid,
                    })
    except Exception:
        pass
    # Offer the fallback (small) model too, so the picker can force it even
    # when the worker is idle. Its id is routed to the fallback engine by
    # resolve_llm().
    if FALLBACK_OLLAMA_URL and FALLBACK_MODEL:
        have = {m["id"] for m in models}
        try:
            async with httpx.AsyncClient(timeout=3.0) as client:
                resp = await client.get(f"{FALLBACK_OLLAMA_URL}/v1/models")
                if resp.status_code == 200:
                    for m in resp.json().get("models", []):
                        mid = m.get("id") or m.get("name") or ""
                        if not mid or mid in have:
                            continue
                        models.append({"id": mid, "name": _short_name(mid),
                                       "default": False})
        except Exception:
            pass
    if not models:
        models.append({"id": LOCAL_MODEL, "name": LOCAL_MODEL, "default": True})
    return JSONResponse({"models": models, "default": LOCAL_MODEL})


@app.post("/chat")
async def chat_endpoint(req: ChatRequest):
    """Stateless text chat for the mobile app: messages in -> text out.

    The client owns the conversation (localStorage) and sends the full
    history; this prepends the system prompt and runs the tool loop so the
    model can plan work and queue jobs. Returns {reply, scheduled, actions}.
    """
    msgs = []
    for m in req.messages or []:
        if not isinstance(m, dict):
            continue
        role = m.get("role")
        content = m.get("content")
        if role in ("user", "assistant") and isinstance(content, str) and content.strip():
            msgs.append({"role": role, "content": content.strip()})
    # Keep the context bounded; the newest messages matter most.
    msgs = msgs[-40:]
    if not msgs or msgs[-1]["role"] != "user":
        return JSONResponse(
            status_code=400,
            content={"error": "messages must end with a user message"},
        )
    actions = []
    try:
        reply, scheduled = await ask_chat(msgs, model=req.model, actions=actions)
    except httpx.HTTPStatusError as e:
        return JSONResponse(
            status_code=502,
            content={"error": f"LLM error: {e.response.text[:200]}"},
        )
    except Exception as e:
        logger.exception("Chat error")
        return JSONResponse(status_code=500, content={"error": str(e)})
    return JSONResponse({"reply": reply, "scheduled": scheduled, "actions": actions})


@app.get("/tools")
async def list_tools():
    """The tool catalog (VOICE_TOOLS, as-is) the agent may call.

    Card livekit-2: the LiveKit agent reads its function list from here
    instead of embedding one; auth is the app-level dependency, same as
    /chat.
    """
    return VOICE_TOOLS


@app.post("/tools/{name}")
async def call_tool(name: str, args: dict | None = Body(default=None)):
    """Run one voice tool by name: JSON body = the tool's arguments.

    Looks the name up in TOOL_RUNNERS (schedule_job / search_jobs) and
    awaits the handler; unknown names 404 with {"error": "unknown tool"}.
    Same auth as /chat (app-level dependency).
    """
    handler = TOOL_RUNNERS.get(name)
    if handler is None:
        return JSONResponse(status_code=404, content={"error": "unknown tool"})
    try:
        result = await handler(args or {})
    except Exception as e:
        logger.exception("Tool %s error", name)
        return JSONResponse(status_code=500, content={"error": str(e)})
    return JSONResponse({"result": result})


@app.post("/stt")
async def stt_endpoint(file: UploadFile = File(...)):
    """Speech-to-Text: upload audio file, get text back."""
    audio = await file.read()
    try:
        audio = ensure_wav(audio)
        text = await transcribe(audio)
    except Exception as e:
        logger.exception("STT error")
        return JSONResponse(status_code=500, content={"error": str(e)})
    return JSONResponse(content={"text": text})

@app.post("/tts")
async def tts_endpoint(req: TextRequest):
    """Text-to-Speech: send {"text": "..."}, get WAV audio back."""
    try:
        audio = await synthesize(req.text)
    except Exception as e:
        logger.exception("TTS error")
        return JSONResponse(status_code=500, content={"error": str(e)})
    return Response(content=audio, media_type="audio/wav")

# ---------------------------------------------------------------------------
# OpenAI-compatible audio endpoints (card livekit-1)
#
# The LiveKit agent (docs/livekit-voice.md plan) uses LiveKit's stock
# `openai` STT/TTS plugins, so it needs the standard /v1/audio/* shapes.
# These are thin aliases over the same transcribe()/synthesize() the
# /stt and /tts endpoints call — no new audio code. Auth comes from the
# app-level require_auth dependency, exactly like /stt and /tts.
# ---------------------------------------------------------------------------

@app.post("/v1/audio/transcriptions")
async def openai_transcriptions_endpoint(
    file: UploadFile = File(...),
    model: str | None = Form(None),
    language: str | None = Form(None),
):
    """OpenAI-compatible speech-to-text: multipart `file` in, {"text": ...} out.

    `model` and `language` are accepted and ignored (faster-whisper runs
    with its own fixed language/VAD settings). Any format ensure_wav()
    accepts is fine.
    """
    audio = await file.read()
    try:
        audio = ensure_wav(audio)
        text = await transcribe(audio)
    except Exception as e:
        logger.exception("OpenAI STT error")
        return JSONResponse(status_code=500, content={"error": str(e)})
    return JSONResponse(content={"text": text})

@app.post("/v1/audio/speech")
async def openai_speech_endpoint(req: SpeechRequest):
    """OpenAI-compatible text-to-speech: {"input": "..."} in, audio bytes out.

    synthesize() produces MP3 (edge-tts), so the response is always
    `audio/mpeg` whatever `response_format` asks for — the persona voice
    and codec are fixed by tts_settings(). `voice` and `model` are
    accepted and ignored.
    """
    try:
        audio = await synthesize(req.input)
    except Exception as e:
        logger.exception("OpenAI TTS error")
        return JSONResponse(status_code=500, content={"error": str(e)})
    return Response(content=audio, media_type="audio/mpeg")

@app.post("/voice")
async def voice_endpoint(file: UploadFile = File(...), model: str | None = Form(None)):
    """Full voice pipeline: audio file in -> WAV audio out.

    `model` (optional form field) overrides the brain model for this turn —
    the mobile app's model picker sends it here and in /voice/json.

    Call mode (docs/voice-call.md): the utterance goes through the call
    state machine first — a trigger phrase starts a call, a goodbye ends
    one, and an utterance quieter than VOICE_LEVEL_MIN_DB is background
    noise: {"status": "ignored", ...}, no audio, no idle-timer reset.
    """
    start = time.time()
    turn = turn_begin()
    audio = await file.read()

    try:
        audio = ensure_wav(audio)
        t_stt = time.monotonic()
        text = await transcribe(audio)
        turn["stt_ms"] = (time.monotonic() - t_stt) * 1000
        if not text:
            return JSONResponse(
                status_code=400,
                content={"error": "No speech detected in audio"},
            )

        kind, reply = await session.on_utterance(text, level_db=wav_rms_dbfs(audio))
        if kind == "ignored":
            return JSONResponse(content={
                "status": "ignored", "reason": "not addressed",
                "transcript": text,
            })
        if kind == "normal":
            t_llm = time.monotonic()
            reply = await ask_ollama(text, model=model)
            turn["llm_ms"] = (time.monotonic() - t_llm) * 1000
        t_tts = time.monotonic()
        reply_audio = await synthesize(reply)
        turn["tts_ms"] = (time.monotonic() - t_tts) * 1000

        elapsed = time.time() - start
        logger.info("Voice pipeline completed in %.1fs", elapsed)
        log_turn(session.state)
        return Response(
            content=reply_audio,
            media_type="audio/wav",
            headers={
                "X-Transcript": ascii_header(text),
                "X-Reply": ascii_header(reply),
                "X-Elapsed": f"{elapsed:.1f}",
                "X-Session": session.state,
            },
        )
    except RuntimeError as e:
        return JSONResponse(status_code=503, content={"error": str(e)})
    except httpx.HTTPStatusError as e:
        return JSONResponse(
            status_code=502,
            content={"error": f"Ollama error: {e.response.text}"},
        )
    except Exception as e:
        logger.exception("Voice pipeline error")
        return JSONResponse(status_code=500, content={"error": str(e)})

@app.post("/voice/json")
async def voice_json_endpoint(req: TextRequest, request: Request):
    """Full pipeline via JSON body: {"text": "..."} -> audio out.

    The Home Assistant satellite path — already wake-gated upstream, so
    every text here counts as addressed to the call state machine
    (trigger/goodbye handling applies; the level gate does not).

    Header X-Audio: 0 returns JSON instead of synthesizing audio: the
    satellite reads only X-Reply and speaks the text with HA's own TTS
    (tts.kokoro since 2026-12-20), so edge-tts here is dead weight
    (~1-6 s of network TTS per turn). A missing/other header keeps the
    old audio body.
    """
    start = time.time()
    turn = turn_begin()
    try:
        kind, reply = await session.on_utterance(req.text, level_db=None)
        if kind == "normal":
            t_llm = time.monotonic()
            reply = await ask_ollama(req.text, model=req.model)
            turn["llm_ms"] = (time.monotonic() - t_llm) * 1000
        if request.headers.get("x-audio") == "0":
            elapsed = time.time() - start
            log_turn(session.state)
            return JSONResponse(
                content={
                    "transcript": req.text,
                    "reply": reply,
                    "session": session.state,
                    "elapsed": round(elapsed, 1),
                },
                headers={
                    "X-Reply": ascii_header(reply),
                    "X-Elapsed": f"{elapsed:.1f}",
                    "X-Session": session.state,
                },
            )
        t_tts = time.monotonic()
        reply_audio = await synthesize(reply)
        turn["tts_ms"] = (time.monotonic() - t_tts) * 1000
        elapsed = time.time() - start
        log_turn(session.state)
        return Response(
            content=reply_audio,
            media_type="audio/wav",
            headers={
                "X-Reply": ascii_header(reply),
                "X-Elapsed": f"{elapsed:.1f}",
                "X-Session": session.state,
            },
        )
    except Exception as e:
        logger.exception("Voice JSON pipeline error")
        return JSONResponse(status_code=500, content={"error": str(e)})

@app.post("/history/reset")
async def reset_history():
    """Clear conversation history."""
    chat_history.clear()
    return JSONResponse(content={"status": "history cleared"})

@app.get("/voice/session")
async def session_status():
    """Call-mode state (docs/voice-call.md): state (idle/opening/active),
    swap window (closed/requested/open/error), turn count, engine health,
    and — while a call runs — the engine, the call's length (`call_minutes`),
    its deadline (`until`, RFC3339) and `minutes_left` (card vc-6)."""
    snap = session.snapshot()
    snap["engine_up"] = await call_engine_up()
    return JSONResponse(content=snap)


@app.post("/voice/session/start")
async def session_start(req: SessionStartRequest):
    """Start a call from the page or REST (card vc-6): the same path the
    trigger phrase takes, with an explicit time limit (`minutes`, clamped
    5..240, default 60) and an optional `engine` override. The limit rides
    along to resourced's POST /window/voice (vc-3). 409 when a call is
    already running."""
    if req.engine is not None and req.engine not in CALL_ENGINES:
        raise HTTPException(
            status_code=400,
            detail=f"engine must be one of {list(CALL_ENGINES)}",
        )
    if session.in_call():
        return JSONResponse(
            status_code=409,
            content={"status": "already in a call", **session.snapshot()},
        )
    await session.start(minutes=req.minutes, engine=req.engine)
    return JSONResponse(content={
        "status": "opening",
        "reply": CALL_OPENING_REPLY,
        **session.snapshot(),
    })


@app.post("/voice/session/extend")
async def session_extend(req: SessionExtendRequest):
    """Add time to a running call (the page's "+15 min"): moves the local
    deadline and asks resourced to move the window's (vc-3, best effort).
    Capped at 240 min total from the call's start."""
    if not session.in_call():
        return JSONResponse(status_code=409,
                            content={"status": "no active call"})
    added = await session.extend(req.minutes)
    return JSONResponse(content={
        "status": "extended" if added else "at limit",
        "minutes_added": added,
        **session.snapshot(),
    })


@app.post("/voice/session/preempt")
async def session_preempt(request: Request):
    """A higher-ranking tenant is taking the 4090 (card vc-4: a game
    beats the call). Says the short goodbye into the live call, then ends
    it — the window release runs in the background, as it does for any
    hang-up. Body is optional: {"reason": "...", "notice": "..."}. The
    notice (mu-8) names the game's owner and is spoken instead of the
    default goodbye when non-empty. Called by resourced
    (VOICE_SERVICE_URL); no auth beyond the service's own."""
    reason = ""
    notice = ""
    try:
        body = await request.json()
        if isinstance(body, dict):
            reason = str(body.get("reason", ""))[:200]
            notice = str(body.get("notice", ""))[:200]
    except Exception:
        pass
    if not session.in_call():
        return JSONResponse(content={"status": "no active call", "reason": reason})
    await session.preempted(reason or "preempted", notice)
    return JSONResponse(content={"status": "call ended", "reason": reason})


@app.post("/voice/session/touch")
async def session_touch():
    """Mark the running call as addressed now. The LiveKit page's
    keepalive: its speech goes browser -> LiveKit -> livekit-agent and never
    through this session, so without it the idle watchdog would end the
    call (and swap the brain back) after VOICE_SESSION_IDLE_S of talking.
    409 when no call is running (the page then stops pinging)."""
    if not session.in_call():
        return JSONResponse(status_code=409,
                            content={"status": "no active call"})
    session.last_addressed = time.monotonic()
    return JSONResponse(content={"status": "ok", **session.snapshot()})


@app.post("/voice/session/end")
async def session_end():
    """End the current call now (the window is released in the background)
    — the card vc-6 name for /voice/session/force-end, which stays as an
    alias."""
    if not session.in_call():
        return JSONResponse(content={"status": "no active call"})
    await session.end()
    return JSONResponse(content={"status": "call ended"})


@app.post("/voice/session/force-end")
async def session_force_end():
    """Alias of POST /voice/session/end (kept for existing clients)."""
    return await session_end()

@app.get("/voice/chat")
async def voice_chat_page():
    """Serve the real-time voice chat web interface."""
    from fastapi.responses import FileResponse
    import os
    html_path = os.path.join(os.path.dirname(__file__), "voice_chat.html")
    return FileResponse(html_path)


# ---------------------------------------------------------------------------
# LiveKit browser voice (card livekit-6) — the page + its token endpoint.
# ---------------------------------------------------------------------------
# The page (scripts/livekit.html) is static and auth-exempt like /voice/chat;
# the token endpoint rides the app-level auth exactly like /chat. The browser
# then connects to the LiveKit server itself over WebRTC (wss via the
# livekit-proxy TLS terminator, LIVEKIT_PUBLIC_URL) — nothing proxies media
# through this service.
@app.get("/livekit/token")
async def livekit_token(request: Request):
    """Mint a LiveKit room-join JWT for the browser page (card livekit-6).

    `?identity=` names the room participant (the page passes a per-visit
    id; default "browser"). Grants: join `jarvis` only, 1 h TTL, publish +
    subscribe on (VideoGrants defaults). Missing keys — or the livekit-api
    package — answer 503, never a dead route.
    """
    if not LIVEKIT_API_KEY or not LIVEKIT_API_SECRET:
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
            detail="LIVEKIT_API_KEY/LIVEKIT_API_SECRET not configured",
        )
    identity = (request.query_params.get("identity") or "browser").strip()[:64]
    try:
        from datetime import timedelta

        from livekit import api as livekit_api
    except ImportError:
        raise HTTPException(
            status_code=status.HTTP_503_SERVICE_UNAVAILABLE,
            detail="livekit-api is not installed",
        )
    token = (
        livekit_api.AccessToken(LIVEKIT_API_KEY, LIVEKIT_API_SECRET)
        .with_identity(identity)
        .with_grants(
            livekit_api.VideoGrants(room=LIVEKIT_ROOM, room_join=True)
        )
        .with_ttl(timedelta(hours=1))
    )
    # "url" is the env value verbatim: set -> handed to the browser as-is;
    # empty (LIVEKIT_PUBLIC_URL unset) -> "" — the page (scripts/livekit.html)
    # then falls back to wss://<the host it was opened from>:7443 instead of
    # erroring, so a missing env can never point the browser at another box.
    return {"token": token.to_jwt(), "url": LIVEKIT_PUBLIC_URL}


@app.get("/livekit/", include_in_schema=False)
@app.get("/livekit")
async def livekit_page():
    """Serve the LiveKit browser voice page (card livekit-6)."""
    from fastapi.responses import FileResponse
    import os
    html_path = os.path.join(os.path.dirname(__file__), "livekit.html")
    return FileResponse(html_path)


# ---------------------------------------------------------------------------
# Mobile app (PWA) — served from scripts/jarvis_app/
# ---------------------------------------------------------------------------
# A single cross-platform installable app (iOS "Add to Home Screen" and
# Android "Install app") that talks to this service over the LAN/VPN. It is
# mounted under /app so its static assets (index.html, sw.js, manifest,
# icons) bypass the Basic-auth dependency — they contain no secrets; the API
# calls (/chat, /voice, /models) still enforce auth when it is enabled.
APP_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "jarvis_app")

if os.path.isdir(APP_DIR):
    app.mount("/app", StaticFiles(directory=APP_DIR, html=True), name="app")

# ---------------------------------------------------------------------------
# WebSocket endpoint for real-time 2-way audio communication
# ---------------------------------------------------------------------------
# Protocol:
#   Client → Server:
#     - Binary frames: 16-bit PCM audio, mono, at the rate declared in
#       "start" (16kHz on a healthy client; chunks of ~256ms = 8192 bytes)
#     - JSON: {"type": "start", "sampleRate": 16000}  — begin speaking
#     - JSON: {"type": "end"}    — finished speaking, process the buffer
#   Server → Client:
#     - JSON: {"type": "status", "state": "listening|processing|speaking|idle", "text": "..."}
#     - JSON: {"type": "action", "text": "..."}  — a tool is running
#       (scheduling a job / searching job history)
#     - Binary frames: TTS audio chunks (raw 16-bit PCM at 24kHz, mono)
#     - JSON: {"type": "error", "message": "..."}

# Queue sentinel: end of the sentences for one turn (the TTS worker stops).
_TTS_SENTINEL = object()


async def voice_websocket(ws: WebSocket):
    await ws.accept()

    # Enforce auth: browsers can't set the Authorization header on a socket
    # upgrade, so the token arrives as ?token= (or a Basic header from
    # programmatic clients). close(1008) tells the client to re-auth.
    if not _ws_token_ok(ws):
        await ws.close(code=1008)
        return

    # Send initial idle state (with the call-mode state, docs/voice-call.md)
    await ws.send_json({"type": "status", "state": "idle", "session": session.state})

    audio_buffer = bytearray()
    processing = False
    declared_rate = 16000  # set from the client's "start" message

    # Moshi mode (docs/voice-call.md): while the session is live, this
    # client's binary frames are forwarded to the bridge in real time, and
    # moshi's reply streams back through this sink — the same small WAV
    # chunks the TTS worker sends.
    async def _moshi_sink(event: dict):
        if "audio" in event:
            await ws.send_bytes(pcm16_to_wav(
                event["audio"].tobytes(),
                getattr(session.moshi, "OUT_RATE", 24000)))
        elif "status" in event:
            await ws.send_json(event["status"])

    if session.moshi is not None:
        session.moshi.add_sink(_moshi_sink)

    try:
        while True:
            data = await ws.receive()

            if data.get("type") == "websocket.disconnect":
                break

            # Handle JSON control messages
            # (binary frames carry no "text" key — use .get or they raise KeyError)
            if data.get("type") == "websocket.receive" and isinstance(data.get("text"), str):
                try:
                    msg = json.loads(data["text"])
                except json.JSONDecodeError:
                    continue

                if msg.get("type") == "start":
                    audio_buffer.clear()
                    try:
                        declared_rate = int(msg.get("sampleRate") or 16000)
                    except (TypeError, ValueError):
                        declared_rate = 16000
                    await ws.send_json({"type": "status", "state": "listening"})

                elif msg.get("type") == "end":
                    if processing:
                        continue  # already processing a previous utterance

                    if len(audio_buffer) < 3200:  # <100ms of audio, ignore
                        await ws.send_json({"type": "status", "state": "idle"})
                        continue

                    processing = True
                    await ws.send_json({"type": "status", "state": "processing"})

                    try:
                        # STT (the buffer is raw PCM16 — wrap it in a WAV first)
                        turn = turn_begin()
                        utterance_wav = pcm16_to_wav(bytes(audio_buffer), declared_rate)
                        t_stt = time.monotonic()
                        text = await transcribe(utterance_wav)
                        turn["stt_ms"] = (time.monotonic() - t_stt) * 1000
                        if not text:
                            await ws.send_json({
                                "type": "status", "state": "idle",
                                "text": "",
                            })
                            processing = False
                            audio_buffer.clear()
                            continue

                        logger.info("WebSocket STT: %s", text)
                        await ws.send_json({
                            "type": "status", "state": "processing",
                            "text": text,
                        })

                        # LLM (with tools: schedule_job / search_jobs).
                        # Tool starts are surfaced as "action" messages so
                        # the UI can show what voice is doing while it works.
                        async def _action(label: str):
                            await ws.send_json({"type": "action", "text": label})

                        # Call mode (docs/voice-call.md): trigger/goodbye
                        # handling, and a quiet utterance in a call is
                        # background noise — no reply, no idle-timer reset.
                        kind, reply = await session.on_utterance(
                            text, level_db=wav_rms_dbfs(utterance_wav),
                            on_action=_action, live=session.is_live(),
                        )
                        if kind == "live":
                            # Moshi already answered this turn in real time —
                            # no STT/LLM/TTS pass. Back to listening; the
                            # bridge keeps streaming both ways.
                            await ws.send_json({
                                "type": "status", "state": "listening",
                                "text": text, "session": session.state,
                            })
                            continue
                        if kind == "ignored":
                            await ws.send_json({
                                "type": "status", "state": "idle",
                                "text": "(background noise — ignored)",
                                "session": session.state,
                            })
                            continue

                        # TTS as the reply arrives: completed sentences are
                        # queued (on_sentence) while a worker task
                        # synthesizes each one (edge-tts) and sends its
                        # audio as soon as it is done — the first frame
                        # lands after the first sentence, not after the
                        # whole pipeline (STT + full reply + full TTS).
                        tts_queue: asyncio.Queue = asyncio.Queue()
                        speaking_sent = False

                        async def _sentence(sentence: str):
                            if turn["tts_start"] is None:
                                # First sentence queued: the TTS span starts
                                # here (it overlaps the LLM — the turn line
                                # reports the drain, not the whole reply).
                                turn["tts_start"] = time.monotonic()
                            tts_queue.put_nowait(sentence)

                        async def _tts_worker():
                            nonlocal speaking_sent
                            while True:
                                sentence = await tts_queue.get()
                                if sentence is _TTS_SENTINEL:
                                    return
                                pcm = await synthesize_pcm(sentence)
                                if not pcm:
                                    continue
                                if not speaking_sent:
                                    await ws.send_json({
                                        "type": "status",
                                        "state": "speaking",
                                    })
                                    speaking_sent = True
                                # One tiny WAV per sentence: the browser
                                # decodes each frame as an independent clip.
                                await ws.send_bytes(pcm16_to_wav(pcm, 24000))

                        worker = asyncio.create_task(_tts_worker())
                        pipeline_failed = False
                        try:
                            if kind == "normal":
                                t_llm = time.monotonic()
                                reply = await ask_brain(
                                    text, on_action=_action,
                                    on_sentence=_sentence,
                                )
                                turn["llm_ms"] = (time.monotonic() - t_llm) * 1000
                            else:
                                # Session/call-mode replies are complete
                                # when on_utterance returns: one chunk.
                                _sentence(reply)
                        except Exception:
                            pipeline_failed = True
                            raise
                        finally:
                            tts_queue.put_nowait(_TTS_SENTINEL)
                            if pipeline_failed:
                                # The pipeline failed mid-way: stop TTS and
                                # drop whatever is still queued.
                                worker.cancel()
                            else:
                                # Success: let the drain finish — the
                                # sentinel stops the worker after the last
                                # sentence. The old code called
                                # worker.cancel() here unconditionally, so
                                # a reply that arrived in one burst (the
                                # fast fallback route) was cancelled before
                                # the worker ran once: zero audio frames
                                # (imp-20261212-bca0e7).
                                with contextlib.suppress(Exception):
                                    await worker
                            if turn["tts_start"] is not None:
                                # The worker is done: the TTS drain finished.
                                turn["tts_ms"] = (
                                    time.monotonic() - turn["tts_start"]
                                ) * 1000
                        log_turn(session.state)
                        await ws.send_json({
                            "type": "status", "state": "idle",
                            "text": reply, "session": session.state,
                        })

                    except Exception as e:
                        logger.exception("WebSocket pipeline error")
                        await ws.send_json({"type": "error", "message": str(e)})
                        await ws.send_json({"type": "status", "state": "idle"})

                    finally:
                        processing = False
                        audio_buffer.clear()

            # Handle binary audio frames
            elif data.get("type") == "websocket.receive" and isinstance(data.get("bytes"), bytes):
                audio_buffer.extend(data["bytes"])
                # Live mode (Moshi): forward the frame to the bridge in real
                # time — Moshi hears the room as it happens. whisper still
                # supervises the buffered segment (trigger/goodbye/gating)
                # on "end". The buffer keeps filling: the STT path is
                # unchanged.
                if session.is_live():
                    pcm = np.frombuffer(data["bytes"], dtype=np.int16)
                    if pcm.size:
                        pcm24 = resample_linear(
                            pcm.astype(np.float32) / 32768.0,
                            declared_rate, session.moshi.RATE,
                        )
                        if pcm24.size:
                            await session.moshi.send_pcm(pcm24)

    except WebSocketDisconnect:
        logger.info("WebSocket client disconnected")
    except Exception as e:
        logger.exception("WebSocket error")
    finally:
        if session.moshi is not None:
            session.moshi.remove_sink(_moshi_sink)

app.websocket("/voice/ws")(voice_websocket)

# ---------------------------------------------------------------------------
# Entrypoint
# ---------------------------------------------------------------------------
def tls_enabled() -> bool:
    return os.path.isfile(TLS_CERT) and os.path.isfile(TLS_KEY)


async def serve_all(http_cfg: uvicorn.Config, https_cfg: uvicorn.Config) -> None:
    """Run the plain-HTTP and HTTPS listeners in one process.

    uvicorn's Server.serve() installs its own SIGINT/SIGTERM handlers, so
    two concurrent serve() calls on the main thread would mask each other
    and only one server would ever shut down. Drive the lifecycle manually
    instead: startup() both, wait for a signal ourselves, then main_loop()
    (the should_exit watcher) and shutdown() for each.
    """
    loop = asyncio.get_running_loop()
    servers = []
    try:
        for cfg in (http_cfg, https_cfg):
            cfg.load()
            server = uvicorn.Server(cfg)
            server.lifespan = cfg.lifespan_class(cfg)  # normally set by serve()
            await server.startup()
            servers.append(server)
    except Exception:
        for server in servers:
            server.should_exit = True
            await server.shutdown()
        raise

    stop = loop.create_future()

    def request_stop() -> None:
        if not stop.done():
            stop.set_result(None)

    for sig in (signal.SIGINT, signal.SIGTERM):
        loop.add_signal_handler(sig, request_stop)

    watchers = [asyncio.ensure_future(server.main_loop()) for server in servers]
    await stop
    for server in servers:
        server.should_exit = True
    await asyncio.gather(*watchers)
    for server in servers:
        await server.shutdown()


if __name__ == "__main__":
    if tls_enabled():
        http_cfg = uvicorn.Config(app, host="0.0.0.0", port=LISTEN_PORT, log_level="info")
        https_cfg = uvicorn.Config(
            app,
            host="0.0.0.0",
            port=TLS_PORT,
            ssl_certfile=TLS_CERT,
            ssl_keyfile=TLS_KEY,
            log_level="info",
        )
        logger.info(
            "Voice service starting: http on :%d (Home Assistant), https on :%d (browser UI)",
            LISTEN_PORT, TLS_PORT,
        )
        asyncio.run(serve_all(http_cfg, https_cfg))
    else:
        logger.info("No TLS cert at %s — plain HTTP only on :%d", TLS_CERT, LISTEN_PORT)
        uvicorn.run(app, host="0.0.0.0", port=LISTEN_PORT, log_level="info")
