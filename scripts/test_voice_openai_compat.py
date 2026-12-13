#!/usr/bin/env python3
"""Tests for the OpenAI-compatible audio endpoints (card livekit-1):

    POST /v1/audio/transcriptions  ->  {"text": "..."}
    POST /v1/audio/speech          ->  audio bytes (audio/mpeg)

The LiveKit agent uses LiveKit's stock `openai` STT/TTS plugins against
jarvis-voice, so both endpoints must speak the OpenAI wire shapes while
reusing the existing transcribe()/synthesize() paths. transcribe,
synthesize and ensure_wav are monkeypatched — no whisper model, no
edge-tts network call, no ffmpeg:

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