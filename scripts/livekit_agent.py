#!/usr/bin/env python3
"""LiveKit voice agent (card livekit-4 of the LiveKit voice plan,
docs/work-board/livekit-voice-plan.md).

A thin worker: it joins whatever room a participant is dispatched to (the
browser page joins `jarvis`), and runs LiveKit's stock voice pipeline with
jarvis-voice and the brain behind it:

    VAD          silero (onnx bundled in livekit-plugins-silero)
    turn detection  livekit turn-detector, multilingual model
    STT          POST http://voice:8100/v1/audio/transcriptions
    LLM          POST $AGENT_LLM_URL/chat/completions  (Strata brain,
                 same URL/model/key the voice service's resolve_llm uses)
    TTS          POST http://voice:8100/v1/audio/speech
    tools        POST http://voice:8100/tools/{schedule_job,search_jobs}

All tool logic stays in jarvis-voice — this file only wires the plugins and
forwards the two function calls over HTTP.

API pinned to livekit-agents 1.6.10 (the newest 1.6.x): AgentSession takes
the turn detector via turn_handling={"turn_detection": ...} (the bare
turn_detection= kwarg is deprecated in this version); Agent takes
instructions + tools; the worker entrypoint is cli.run_app(WorkerOptions(...))
and `download-files` (turn-detector weights, silero is bundled) is a cli
subcommand run at image build time (it exits via os._exit — see
_download_files_and_exit).

Env (compose `livekit-agent` service):
    LIVEKIT_URL / LIVEKIT_API_KEY / LIVEKIT_API_SECRET  (keys from local.env)
    VOICE_URL          default http://voice:8100
    AGENT_LLM_URL      default http://jarvis-engine:8080/v1 — the brain route
                       of scripts/voice_service.py (OLLAMA_URL + /v1; the
                       openai SDK appends /chat/completions itself)
    AGENT_LLM_MODEL    default jarvis-brain (voice's LOCAL_MODEL)
    AGENT_CALL_LLM_URL default http://engine-voice:11436/v1 — the call engine
                       the voice window starts while the brain is swapped
                       out; used for a room when its /health answers 200
    JARVIS_VOICE       persona profile, default jarvis (voice_service.py's
                       prompt resolution; the call prompt is read from
                       scripts/voice_prompts/<profile>.txt at startup)
"""

from __future__ import annotations

import logging
import os
import sys

import httpx
from livekit.agents import (
    Agent,
    AgentSession,
    JobContext,
    WorkerOptions,
    cli,
    function_tool,
    get_job_context,
)
from livekit.plugins import openai, silero, turn_detector

logging.basicConfig(level=logging.INFO, format="%(asctime)s [livekit-agent] %(message)s")
logger = logging.getLogger("livekit-agent")

# ---------------------------------------------------------------------------
# Config
# ---------------------------------------------------------------------------
VOICE_URL = os.getenv("VOICE_URL", "http://voice:8100").rstrip("/")
# The brain route, copied from scripts/voice_service.py: OLLAMA_URL is
# http://jarvis-engine:8080 (the container-internal Strata port — NOT the
# host's 11434) and voice posts to f"{base_url}/v1/chat/completions"; the
# openai SDK appends /chat/completions to base_url, so /v1 belongs here.
AGENT_LLM_URL = os.getenv("AGENT_LLM_URL", "http://jarvis-engine:8080/v1").rstrip("/")
AGENT_LLM_MODEL = os.getenv("AGENT_LLM_MODEL", "jarvis-brain")
# The voice window (POST /voice/session/start, which the LiveKit page sends
# before it connects) stops the brain and starts engine-voice — the same
# GGUF on :11436. Each room job probes it once at start: up -> replies go
# there, down -> the brain as before.
AGENT_CALL_LLM_URL = os.getenv(
    "AGENT_CALL_LLM_URL", "http://engine-voice:11436/v1").rstrip("/")


async def _pick_llm_url() -> str:
    """AGENT_CALL_LLM_URL when the call engine answers /health, else the
    brain's AGENT_LLM_URL. A 2 s probe: a down engine must not delay the
    room."""
    base = AGENT_CALL_LLM_URL
    health = base[:-3] + "/health" if base.endswith("/v1") else base + "/health"
    try:
        async with httpx.AsyncClient(timeout=2.0) as client:
            if (await client.get(health)).status_code == 200:
                logger.info("LLM: call engine %s (voice window open)", base)
                return base
    except Exception:
        pass
    logger.info("LLM: brain %s (call engine not up)", AGENT_LLM_URL)
    return AGENT_LLM_URL
# voice_service.py's profile resolution, same keys and same prompt files
# (scripts/voice_prompts/). JARVIS_VOICE picks the persona; VOICE_PROMPT
# overrides the file path.
PROMPT_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "voice_prompts")
PROFILE_PROMPTS = {"jarvis": "jarvis.txt", "glados": "glados.txt"}


def _load_engine_key() -> str:
    """Bearer key for the brain engine — the same logic and file mounts as
    voice_service.py's _load_engine_auth(): ENGINE_AUTH_TOKEN env wins, then
    the Strata key file bind-mounted at /opt/strata-key/ (host:
    /var/lib/jarvis/engine/), then the host path for local runs."""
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


def _resolve_instructions() -> str:
    """The voice-call system prompt, read at startup (card livekit-4: copy
    of the call system prompt from scripts/voice_service.py — same profile
    logic, same file). The prompt already describes both tools by name, so
    it is used verbatim."""
    override = os.getenv("VOICE_PROMPT")
    if override and os.path.exists(override):
        with open(override) as f:
            return f.read().strip()
    key = os.getenv("JARVIS_VOICE", "jarvis").strip().lower()
    if key not in PROFILE_PROMPTS:
        logger.warning("Unknown JARVIS_VOICE=%r; falling back to jarvis", key)
        key = "jarvis"
    path = os.path.join(PROMPT_DIR, PROFILE_PROMPTS[key])
    with open(path) as f:
        return f.read().strip()


async def _say_filler(text: str) -> None:
    """Speak a short filler through the session before a tool's HTTP call,
    so Nathan hears something while the tool runs. Best-effort: a missing or
    dead session must never fail the tool."""
    try:
        handle = get_job_context().primary_session.say(
            text, allow_interruptions=True)
        await handle.wait_for_playout()
    except Exception:  # noqa: BLE001 — filler is cosmetic, never fatal
        logger.debug("filler not spoken", exc_info=True)


async def _post_tool(name: str, args: dict) -> str:
    """Run one jarvis-voice tool: POST /tools/{name} with the arguments as
    the JSON body, return its `result` (card livekit-2's endpoint shape)."""
    async with httpx.AsyncClient(timeout=60) as client:
        resp = await client.post(f"{VOICE_URL}/tools/{name}", json=args)
        resp.raise_for_status()
        body = resp.json()
    result = body.get("result") if isinstance(body, dict) else None
    return str(result) if result is not None else f"Error: {name} returned no result"


# ---------------------------------------------------------------------------
# Tools — thin HTTP forwards to jarvis-voice, which owns the real handlers
# (VOICE_TOOLS / tool_schedule_job / tool_search_jobs in voice_service.py).
# ---------------------------------------------------------------------------
@function_tool
async def schedule_job(title: str, instructions: str, class_: str = "build") -> str:
    """Schedule a job for the coding worker. Use it whenever Nathan asks for
    something built, fixed, installed, or changed, or asks to queue/schedule
    something. The worker picks it up on its own. Returns the job id.
    `class` is fix (urgent repairs), build (new work, the default) or
    background (low priority)."""
    await _say_filler("One sec, scheduling that.")
    # The endpoint's argument is named `class` (the Python keyword forces the
    # underscore here); voice_service.py validates and defaults it.
    return await _post_tool("schedule_job", {
        "title": title,
        "instructions": instructions,
        "class": class_,
    })


@function_tool
async def search_jobs(query: str, k: int = 5) -> str:
    """Search all past work: every job's spec, transcript and output, plus
    the pending queue and repo docs. Use it when Nathan asks what was done
    about something, what happened in a job, or whether something is already
    queued. Returns the top matching excerpts."""
    await _say_filler("One sec, looking that up.")
    return await _post_tool("search_jobs", {"query": query, "k": k})


# ---------------------------------------------------------------------------
# Worker entrypoint
# ---------------------------------------------------------------------------
async def entrypoint(ctx: JobContext):
    await ctx.connect()

    # The turn detector resolves its ONNX from the HF cache (local_files_only),
    # so the weights must exist — `download-files` ran at image build. It also
    # needs the job context (inference executor), hence construction here.
    turn = turn_detector.multilingual.MultilingualModel()

    session = AgentSession(
        vad=silero.VAD.load(),
        # 1.6.x: the turn detector goes through turn_handling (the bare
        # turn_detection= kwarg is deprecated in this version).
        turn_handling={"turn_detection": turn},
        stt=openai.STT(
            base_url=f"{VOICE_URL}/v1", api_key="unused", model="whisper-1"),
        llm=openai.LLM(
            base_url=await _pick_llm_url(), model=AGENT_LLM_MODEL,
            api_key=_load_engine_key()),
        # model="tts-1": the plugin's default gpt-4o-mini-tts expects an SSE
        # stream, but jarvis-voice /v1/audio/speech returns raw MP3, so every
        # turn failed with "no audio frames were pushed" (docs/livekit-voice.md).
        tts=openai.TTS(
            base_url=f"{VOICE_URL}/v1", api_key="unused", voice="jarvis",
            model="tts-1"),
    )

    agent = Agent(
        instructions=_resolve_instructions(),
        tools=[schedule_job, search_jobs],
    )
    # No room pinned: the worker is dispatched to whatever room a participant
    # joins (the browser page's room is `jarvis`).
    await session.start(agent, room=ctx.room)
    logger.info("agent started in room %s", ctx.room.name)


def _download_files_and_exit() -> None:
    """`download-files` (image build) without interpreter teardown.

    Importing the plugins loads livekit.rtc's FFI library, whose tokio
    runtime keeps worker threads that call back into Python. At normal exit
    one of them can fire while the interpreter is finalizing; that panics
    inside an extern "C" callback ("panic in a function that cannot unwind")
    and aborts with exit 134 — after the weights are already on disk. It is
    a race, so the build failed only now and then (deploy 74643f6..4711440).
    Exit with os._exit once the files are written, skipping finalization.
    """
    code = 0
    try:
        cli.run_app(WorkerOptions(entrypoint_fnc=entrypoint))
    except SystemExit as e:
        code = e.code if isinstance(e.code, int) else (0 if e.code is None else 1)
    except BaseException:
        logger.exception("download-files failed")
        code = 1
    logging.shutdown()
    sys.stdout.flush()
    sys.stderr.flush()
    os._exit(code)


if __name__ == "__main__":
    if sys.argv[1:2] == ["download-files"]:
        _download_files_and_exit()
    cli.run_app(WorkerOptions(entrypoint_fnc=entrypoint))