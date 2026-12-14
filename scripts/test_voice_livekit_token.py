#!/usr/bin/env python3
"""Tests for the /livekit/token URL contract (fix-livekit-url, 2026-12-13).

LIVEKIT_PUBLIC_URL is handed to the browser page verbatim: set -> passed
through, empty -> "" (the page then falls back to wss://<its own host>:7443
instead of erroring — see scripts/livekit.html). The handler mints a real
livekit-api JWT, which the test box does not have, so a stub `livekit`
module is injected into sys.modules before the call; the route function is
then called directly (no HTTP, no network), the same shape as
test_voice_service_slot.py.

    python3 -m unittest scripts.test_voice_livekit_token
"""

import asyncio
import os
import sys
import types
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import voice_service  # noqa: E402


def _install_livekit_stub():
    """Put a minimal `livekit.api` in sys.modules for the handler's import."""
    lk = types.ModuleType("livekit")
    api = types.ModuleType("livekit.api")

    class AccessToken:
        def __init__(self, key, secret):
            self.key = key
            self.secret = secret

        def with_identity(self, identity):
            return self

        def with_grants(self, grants):
            return self

        def with_ttl(self, ttl):
            return self

        def to_jwt(self):
            return "stub-jwt"

    class VideoGrants:
        def __init__(self, room=None, room_join=False):
            self.room = room
            self.room_join = room_join

    api.AccessToken = AccessToken
    api.VideoGrants = VideoGrants
    lk.api = api
    sys.modules["livekit"] = lk
    sys.modules["livekit.api"] = api


def _request(identity="browser"):
    from starlette.requests import Request

    scope = {"type": "http", "query_string": f"identity={identity}".encode()}
    return Request(scope)


class LiveKitTokenUrlTest(unittest.TestCase):
    def setUp(self):
        _install_livekit_stub()
        self._saved = (
            voice_service.LIVEKIT_API_KEY,
            voice_service.LIVEKIT_API_SECRET,
            voice_service.LIVEKIT_PUBLIC_URL,
        )
        voice_service.LIVEKIT_API_KEY = "test-key"
        voice_service.LIVEKIT_API_SECRET = "test-secret"

    def tearDown(self):
        (
            voice_service.LIVEKIT_API_KEY,
            voice_service.LIVEKIT_API_SECRET,
            voice_service.LIVEKIT_PUBLIC_URL,
        ) = self._saved

    def test_empty_url_returns_empty_string(self):
        voice_service.LIVEKIT_PUBLIC_URL = ""
        result = asyncio.run(voice_service.livekit_token(_request()))
        self.assertEqual(result["url"], "")
        self.assertEqual(result["token"], "stub-jwt")

    def test_set_url_is_passed_through(self):
        voice_service.LIVEKIT_PUBLIC_URL = "wss://111.1.2.27:7443"
        result = asyncio.run(voice_service.livekit_token(_request()))
        self.assertEqual(result["url"], "wss://111.1.2.27:7443")

    def test_missing_keys_still_503(self):
        # Guard: the url contract only matters once the keys are present.
        voice_service.LIVEKIT_API_KEY = ""
        from fastapi import HTTPException

        with self.assertRaises(HTTPException) as ctx:
            asyncio.run(voice_service.livekit_token(_request()))
        self.assertEqual(ctx.exception.status_code, 503)


if __name__ == "__main__":
    unittest.main()