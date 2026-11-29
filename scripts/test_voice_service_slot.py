#!/usr/bin/env python3
"""Tests for the chat-slot pin in voice_service.py (ELR-122, M4.6d).

Every request the voice service makes to the engine's chat endpoint
carries id_slot = CHAT_SLOT_ID (default 0). chat_payload() is the one
place the body is built; these pin that contract with no network:

    python3 -m unittest scripts/test_voice_service_slot.py
"""

import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import voice_service  # noqa: E402


class ChatPayloadSlotTest(unittest.TestCase):
    def setUp(self):
        self._saved = os.environ.get("CHAT_SLOT_ID")
        os.environ.pop("CHAT_SLOT_ID", None)

    def tearDown(self):
        if self._saved is None:
            os.environ.pop("CHAT_SLOT_ID", None)
        else:
            os.environ["CHAT_SLOT_ID"] = self._saved

    def test_payload_has_id_slot_default_zero(self):
        payload = voice_service.chat_payload(
            [{"role": "user", "content": "hi"}]
        )
        self.assertEqual(payload["id_slot"], 0)

    def test_payload_uses_env_slot(self):
        os.environ["CHAT_SLOT_ID"] = "3"
        payload = voice_service.chat_payload(
            [{"role": "user", "content": "hi"}]
        )
        self.assertEqual(payload["id_slot"], 3)

    def test_payload_keeps_messages(self):
        messages = [
            {"role": "system", "content": "sys"},
            {"role": "user", "content": "hello"},
        ]
        payload = voice_service.chat_payload(messages)
        self.assertEqual(payload["messages"], messages)


if __name__ == "__main__":
    unittest.main()
