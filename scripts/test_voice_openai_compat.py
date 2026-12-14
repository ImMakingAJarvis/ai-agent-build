#!/usr/bin/env python3
"""Tests for jarvis-voice's LiveKit-facing endpoints.

OpenAI-compatible audio endpoints (card livekit-1):

    POST /v1/audio/transcriptions  ->  {"text": "..."}
    POST /v1/audio/speech          ->  audio bytes (audio/mpeg)

The LiveKit agent uses LiveKit's stock `openai` STT/TTS plugins against
jarvis-voice, so both endpoints must speak the OpenAI wire shapes while
reusing the existing transcribe()/synthesize() paths. transcribe,
synthesize and ensure_wav are monkeypatched — no whisper model, no
edge-tts network call, no ffmpeg.

Tool endpoints (card livekit-2):

    GET  /tools          -> the VOICE_TOOLS catalog, as-is
    POST /tools/{name}   -> {"result": <handler output>};
                            unknown name -> 404 {"error": "unknown tool"}

The LiveKit agent calls jarvis-voice's tools over HTTP instead of running
the in-service tool loop, so both endpoints must expose TOOL_RUNNERS.
TOOL_RUNNERS is monkeypatched with a fake async handler — no
jarvis-jobs subprocess, no memory service, no network:

    python3 -m pytest scripts/test_voice_openai_compat.py -q
"""

import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import pytest  # noqa: E402
from fastapi.testclient import TestClient  # noqa: E402

import voice_service  # noqa: E402

# A byte string with the RIFF/WAVE magic so ensure_wav() passes it through
# byte-for-byte (no ffmpeg subprocess) — transcribe() is patched anyway.
FAKE_WAV = b"RIFF\x00\x00\x00\x00WAVEfmt " + b"\x00" * 16
FIXED_TEXT = "fixed transcript from the test double"
FIXED_AUDIO = b"FAKE-MP3-BYTES"


@pytest.fixture()
def client(monkeypatch):
    """TestClient with auth off and fixed transcribe/synthesize doubles."""
    monkeypatch.setattr(voice_service, "VOICE_USER", "")
    monkeypatch.setattr(voice_service, "VOICE_PASS", "")

    async def fake_transcribe(audio_bytes: bytes) -> str:
        assert audio_bytes  # the endpoint must hand it real bytes
        return FIXED_TEXT

    async def fake_synthesize(text: str) -> bytes:
        assert text  # the endpoint must hand it the request input
        return FIXED_AUDIO

    monkeypatch.setattr(voice_service, "transcribe", fake_transcribe)
    monkeypatch.setattr(voice_service, "synthesize", fake_synthesize)
    # NOTE: no `with` — the app lifespan would load the whisper model.
    return TestClient(voice_service.app)


class TestTranscriptions:
    def test_returns_fixed_text_json(self, client):
        resp = client.post(
            "/v1/audio/transcriptions",
            files={"file": ("voice.webm", FAKE_WAV, "audio/webm")},
            data={"model": "whisper-1", "language": "en"},
        )
        assert resp.status_code == 200
        assert resp.headers["content-type"] == "application/json"
        assert resp.json() == {"text": FIXED_TEXT}

    def test_model_and_language_optional(self, client):
        resp = client.post(
            "/v1/audio/transcriptions",
            files={"file": ("a.wav", FAKE_WAV, "audio/wav")},
        )
        assert resp.status_code == 200
        assert resp.json()["text"] == FIXED_TEXT

    def test_missing_file_is_422(self, client):
        resp = client.post("/v1/audio/transcriptions", data={"model": "whisper-1"})
        assert resp.status_code == 422


class TestSpeech:
    def test_returns_audio_bytes_with_mpeg_content_type(self, client):
        resp = client.post(
            "/v1/audio/speech",
            json={"input": "hello", "voice": "jarvis", "model": "tts-1",
                  "response_format": "mp3"},
        )
        assert resp.status_code == 200
        # synthesize() produces MP3 (edge-tts), whatever response_format asks.
        assert resp.headers["content-type"] == "audio/mpeg"
        assert resp.content == FIXED_AUDIO

    def test_defaults_without_optional_fields(self, client):
        resp = client.post("/v1/audio/speech", json={"input": "hello"})
        assert resp.status_code == 200
        assert resp.headers["content-type"] == "audio/mpeg"
        assert resp.content == FIXED_AUDIO

    def test_missing_input_is_422(self, client):
        resp = client.post("/v1/audio/speech", json={"voice": "jarvis"})
        assert resp.status_code == 422


class TestAuth:
    """Same Basic auth as /stt and /tts (app-level require_auth dependency)."""

    def test_401_without_credentials_when_set(self, monkeypatch):
        monkeypatch.setattr(voice_service, "VOICE_USER", "jarvis")
        monkeypatch.setattr(voice_service, "VOICE_PASS", "secret")
        client = TestClient(voice_service.app)
        for path, kwargs in (
            ("/v1/audio/transcriptions",
             {"files": {"file": ("a.wav", FAKE_WAV, "audio/wav")}}),
            ("/v1/audio/speech", {"json": {"input": "hello"}}),
        ):
            resp = client.post(path, **kwargs)
            assert resp.status_code == 401, path
            assert resp.headers.get("www-authenticate") == "Basic", path

    def test_200_with_credentials(self, monkeypatch):
        monkeypatch.setattr(voice_service, "VOICE_USER", "jarvis")
        monkeypatch.setattr(voice_service, "VOICE_PASS", "secret")

        async def fake_transcribe(audio_bytes: bytes) -> str:
            return FIXED_TEXT

        async def fake_synthesize(text: str) -> bytes:
            return FIXED_AUDIO

        monkeypatch.setattr(voice_service, "transcribe", fake_transcribe)
        monkeypatch.setattr(voice_service, "synthesize", fake_synthesize)
        client = TestClient(voice_service.app)
        auth = ("jarvis", "secret")
        resp = client.post(
            "/v1/audio/transcriptions",
            files={"file": ("a.wav", FAKE_WAV, "audio/wav")},
            auth=auth,
        )
        assert resp.status_code == 200
        assert resp.json() == {"text": FIXED_TEXT}
        resp = client.post("/v1/audio/speech", json={"input": "hello"}, auth=auth)
        assert resp.status_code == 200
        assert resp.content == FIXED_AUDIO



# ---- tool endpoints (card livekit-2) ----
@pytest.fixture()
def tools_client(monkeypatch):
    """TestClient with auth off and a fake async tool handler.

    Returns (client, calls): calls collects the argument dicts the
    endpoint handed the handler, so the tests can pin the passthrough.
    """
    monkeypatch.setattr(voice_service, "VOICE_USER", "")
    monkeypatch.setattr(voice_service, "VOICE_PASS", "")
    calls = []

    async def fake_handler(args: dict) -> str:
        calls.append(args)
        return f"fake-result:{sorted(args)}"

    monkeypatch.setattr(
        voice_service, "TOOL_RUNNERS", {"fake_tool": fake_handler}
    )
    # TestClient outside a `with` block does not run the lifespan, so no
    # whisper model is loaded for these tests.
    return TestClient(voice_service.app), calls


def test_post_tool_returns_result(tools_client):
    c, calls = tools_client
    resp = c.post("/tools/fake_tool", json={"title": "t", "k": 2})
    assert resp.status_code == 200
    assert resp.json() == {"result": "fake-result:['k', 'title']"}
    # The endpoint must hand the handler the JSON body untouched.
    assert calls == [{"title": "t", "k": 2}]


def test_post_unknown_tool_404(tools_client):
    c, calls = tools_client
    resp = c.post("/tools/no_such_tool", json={})
    assert resp.status_code == 404
    assert resp.json() == {"error": "unknown tool"}
    assert calls == []


def test_get_tools_lists_schedule_job(tools_client):
    c, _ = tools_client
    resp = c.get("/tools")
    assert resp.status_code == 200
    names = [t["function"]["name"] for t in resp.json()]
    assert "schedule_job" in names
    assert "search_jobs" in names


def test_tools_auth_same_as_chat(monkeypatch):
    """With credentials set, /tools demands the same Basic auth as /chat."""
    monkeypatch.setattr(voice_service, "VOICE_USER", "u")
    monkeypatch.setattr(voice_service, "VOICE_PASS", "p")

    async def fake_handler(args: dict) -> str:
        return "ok"

    monkeypatch.setattr(
        voice_service, "TOOL_RUNNERS", {"fake_tool": fake_handler}
    )
    c = TestClient(voice_service.app)
    assert c.get("/tools").status_code == 401
    assert c.post("/tools/fake_tool", json={}).status_code == 401
    assert c.post("/tools/fake_tool", json={}, auth=("u", "p")).status_code == 200
    # /chat enforces the same credentials — one auth for both.
    assert c.post("/chat", json={"messages": []}).status_code == 401