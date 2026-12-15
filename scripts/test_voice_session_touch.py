#!/usr/bin/env python3
"""POST /voice/session/touch — the LiveKit page's keepalive.

LiveKit speech never passes through the voice session, so the page pings
this to reset the idle watchdog. Route functions are called directly (no
HTTP), the same shape as test_voice_livekit_token.py.

    python3 -m unittest scripts.test_voice_session_touch
"""

import asyncio
import json
import os
import sys
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import voice_service  # noqa: E402


class SessionTouchTest(unittest.TestCase):
    def setUp(self):
        self.s = voice_service.session
        self.saved = (self.s.state, self.s.since, self.s.last_addressed)

    def tearDown(self):
        self.s.state, self.s.since, self.s.last_addressed = self.saved

    def test_no_call_is_409(self):
        self.s.state = self.s.IDLE
        resp = asyncio.run(voice_service.session_touch())
        self.assertEqual(resp.status_code, 409)

    def test_touch_resets_idle(self):
        self.s.state = self.s.ACTIVE
        self.s.since = time.monotonic() - 600
        self.s.last_addressed = self.s.since
        resp = asyncio.run(voice_service.session_touch())
        self.assertEqual(resp.status_code, 200)
        self.assertEqual(json.loads(resp.body)["status"], "ok")
        self.assertLess(time.monotonic() - self.s.last_addressed, 5)


if __name__ == "__main__":
    unittest.main()
