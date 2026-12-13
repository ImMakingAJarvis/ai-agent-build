#!/usr/bin/env python3
"""Tests for the tool endpoints (card livekit-2):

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


@pytest.fixture()
def client(monkeypatch):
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


def test_post_tool_returns_result(client):
    c, calls = client
    resp = c.post("/tools/fake_tool", json={"title": "t", "k": 2})
    assert resp.status_code == 200
    assert resp.json() == {"result": "fake-result:['k', 'title']"}
    # The endpoint must hand the handler the JSON body untouched.
    assert calls == [{"title": "t", "k": 2}]


def test_post_unknown_tool_404(client):
    c, calls = client
    resp = c.post("/tools/no_such_tool", json={})
    assert resp.status_code == 404
    assert resp.json() == {"error": "unknown tool"}
    assert calls == []


def test_get_tools_lists_schedule_job(client):
    c, _ = client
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