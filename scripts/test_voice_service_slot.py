#!/usr/bin/env python3
"""Tests for the chat-slot pin (ELR-122, M4.6d) and the loop-runtime
routing (card m5-5m) in voice_service.py.

Every request the voice service makes to the engine's chat endpoint
carries id_slot = CHAT_SLOT_ID (default 0). chat_payload() is the one
place the body is built; when RUNTIME_URL is set, brain-route turns go
first to the runtime's /v1/chat (class 'voice') and fall back to the
engine with the same body. All of it is pinned here with no network:

    python3 -m unittest scripts/test_voice_service_slot.py
"""

import asyncio
import io
import json
import logging
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import httpx  # noqa: E402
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


def _completion(message):
    """A non-streamed OpenAI chat.completion body around one message."""
    return {
        "id": "chatcmpl-test",
        "object": "chat.completion",
        "choices": [
            {"index": 0, "message": message, "finish_reason": "stop"}
        ],
    }


def _response(status, body=None, text=""):
    """A real httpx.Response (so .json()/.text/raise_for_status work)."""
    content = (
        json.dumps(body).encode() if body is not None else text.encode()
    )
    return httpx.Response(
        status, content=content,
        request=httpx.Request("POST", "http://test/v1/chat"),
    )


class _FakeClient:
    """Stands in for httpx.AsyncClient: canned responses, no network."""

    def __init__(self, runtime=None, engine=None):
        self.runtime = list(runtime or [])
        self.engine = list(engine or [])
        self.posts = []  # (url, json_body, headers)

    async def post(self, url, json=None, headers=None, timeout=None):
        self.posts.append((url, json, headers))
        if url.endswith("/v1/chat"):
            if not self.runtime:
                raise AssertionError("unexpected runtime call: %s" % url)
            return self.runtime.pop(0)
        if not self.engine:
            raise AssertionError("unexpected engine call: %s" % url)
        return self.engine.pop(0)


class RuntimeChatTest(unittest.TestCase):
    """Card m5-5m: brain-route turns go through the runtime first, at
    class 'voice', and fall back to the engine on any failure."""

    TOKEN = "sekrit-runtime-token-123"
    RUNTIME_URL = "http://runtime:9110"

    def setUp(self):
        self._saved = {
            name: getattr(voice_service, name)
            for name in (
                "RUNTIME_URL",
                "RUNTIME_TOKEN_FILE",
                "brain_up",
                "fallback_engine_up",
                "worker_busy",
            )
        }
        self._saved_runners = dict(voice_service.TOOL_RUNNERS)
        self._saved_slot = os.environ.get("CHAT_SLOT_ID")
        os.environ.pop("CHAT_SLOT_ID", None)
        self._token_file = tempfile.NamedTemporaryFile(
            mode="w", suffix=".token", delete=False
        )
        self._token_file.write(self.TOKEN)
        self._token_file.close()
        voice_service.RUNTIME_URL = self.RUNTIME_URL
        voice_service.RUNTIME_TOKEN_FILE = self._token_file.name

    def tearDown(self):
        for name, value in self._saved.items():
            setattr(voice_service, name, value)
        voice_service.TOOL_RUNNERS.clear()
        voice_service.TOOL_RUNNERS.update(self._saved_runners)
        if self._saved_slot is None:
            os.environ.pop("CHAT_SLOT_ID", None)
        else:
            os.environ["CHAT_SLOT_ID"] = self._saved_slot
        os.unlink(self._token_file.name)

    @staticmethod
    def _run(coro):
        return asyncio.run(coro)

    async def _force_brain_route(self):
        """resolve_llm() takes the brain route (engine up, worker idle)."""

        async def _up():
            return True

        async def _idle():
            return False

        voice_service.brain_up = _up
        voice_service.worker_busy = _idle

    async def _force_igpu_route(self):
        """resolve_llm() takes the iGPU fallback route (brain down)."""

        async def _down():
            return False

        async def _up():
            return True

        voice_service.brain_up = _down
        voice_service.fallback_engine_up = _up

    def test_runtime_answer_brain_not_called(self):
        async def go():
            await self._force_brain_route()
            client = _FakeClient(
                runtime=[
                    _response(
                        200,
                        _completion(
                            {"role": "assistant", "content": "from runtime"}
                        ),
                    )
                ],
            )
            messages = [{"role": "user", "content": "hi"}]
            reply, scheduled = await voice_service.run_tool_loop(
                client, messages
            )
            return reply, scheduled, client

        reply, scheduled, client = self._run(go())
        self.assertEqual(reply, "from runtime")
        self.assertFalse(scheduled)
        # The brain was never called; the one post went to the runtime.
        self.assertEqual(
            [u for u, _, _ in client.posts if u.endswith("/v1/chat/completions")],
            [],
        )
        url, body, headers = client.posts[0]
        self.assertEqual(url, self.RUNTIME_URL + "/v1/chat")
        self.assertEqual(body["class"], "voice")
        self.assertFalse(body["stream"])
        self.assertEqual(body["max_tokens"], 300)
        self.assertFalse(body["chat_template_kwargs"]["enable_thinking"])
        self.assertEqual(body["messages"], [{"role": "user", "content": "hi"}])
        self.assertEqual(body["tools"], voice_service.VOICE_TOOLS)
        # The bearer comes from the token file, read at call time.
        self.assertEqual(
            headers.get("Authorization"), "Bearer " + self.TOKEN
        )

    def test_runtime_503_falls_back_to_engine(self):
        async def go():
            await self._force_brain_route()
            client = _FakeClient(
                runtime=[_response(503, text="loop busy")],
                engine=[
                    _response(
                        200,
                        _completion(
                            {"role": "assistant", "content": "from brain"}
                        ),
                    )
                ],
            )
            messages = [{"role": "user", "content": "hi"}]
            reply, _ = await voice_service.run_tool_loop(client, messages)
            return reply, client

        reply, client = self._run(go())
        self.assertEqual(reply, "from brain")
        engine = [
            (u, b)
            for u, b, _ in client.posts
            if u.endswith("/v1/chat/completions")
        ]
        self.assertEqual(len(engine), 1)
        url, body = engine[0]
        self.assertEqual(
            url, voice_service.OLLAMA_URL + "/v1/chat/completions"
        )
        # The engine gets the old body, slot pin and all.
        self.assertEqual(body["id_slot"], 0)
        self.assertEqual(body["messages"], [{"role": "user", "content": "hi"}])
        self.assertEqual(body["model"], voice_service.LOCAL_MODEL)
        self.assertEqual(body["tools"], voice_service.VOICE_TOOLS)

    def test_runtime_off_unchanged(self):
        async def go():
            await self._force_brain_route()
            voice_service.RUNTIME_URL = ""
            client = _FakeClient(
                engine=[
                    _response(
                        200,
                        _completion(
                            {"role": "assistant", "content": "from brain"}
                        ),
                    )
                ],
            )
            messages = [{"role": "user", "content": "hi"}]
            reply, _ = await voice_service.run_tool_loop(client, messages)
            return reply, client

        reply, client = self._run(go())
        self.assertEqual(reply, "from brain")
        self.assertEqual(len(client.posts), 1)
        self.assertEqual(
            client.posts[0][0],
            voice_service.OLLAMA_URL + "/v1/chat/completions",
        )

    def test_igpu_route_never_sent_to_runtime(self):
        async def go():
            await self._force_igpu_route()
            client = _FakeClient(
                engine=[
                    _response(
                        200,
                        _completion(
                            {"role": "assistant", "content": "from igpu"}
                        ),
                    )
                ],
            )
            messages = [{"role": "user", "content": "hi"}]
            reply, _ = await voice_service.run_tool_loop(client, messages)
            return reply, client

        reply, client = self._run(go())
        self.assertEqual(reply, "from igpu")
        self.assertEqual(
            [u for u, _, _ in client.posts if u.endswith("/v1/chat")],
            [],
        )
        url, body, _ = client.posts[0]
        self.assertEqual(
            url, voice_service.FALLBACK_OLLAMA_URL + "/v1/chat/completions"
        )
        self.assertEqual(body["model"], voice_service.FALLBACK_MODEL)

    def test_token_never_logged(self):
        async def go():
            await self._force_brain_route()
            client = _FakeClient(
                runtime=[_response(503, text="loop busy")],
                engine=[
                    _response(
                        200,
                        _completion(
                            {"role": "assistant", "content": "from brain"}
                        ),
                    )
                ],
            )
            messages = [{"role": "user", "content": "hi"}]
            await voice_service.run_tool_loop(client, messages)

        stream = io.StringIO()
        handler = logging.StreamHandler(stream)
        voice_service.logger.addHandler(handler)
        try:
            self._run(go())
        finally:
            voice_service.logger.removeHandler(handler)
        logged = stream.getvalue()
        self.assertNotIn(self.TOKEN, logged)
        # The failure was logged (one warning line) without the token.
        self.assertIn("runtime chat returned 503", logged)

    def test_runtime_tool_call_executed(self):
        async def go():
            await self._force_brain_route()
            calls = []

            async def fake_search(args):
                calls.append(args)
                return "3 jobs found"

            voice_service.TOOL_RUNNERS["search_jobs"] = fake_search
            tool_msg = {
                "role": "assistant",
                "content": None,
                "tool_calls": [
                    {
                        "id": "call_rt_1",
                        "type": "function",
                        "function": {
                            "name": "search_jobs",
                            "arguments": json.dumps({"query": "photo"}),
                        },
                    }
                ],
            }
            client = _FakeClient(
                runtime=[
                    _response(200, _completion(tool_msg)),
                    _response(
                        200,
                        _completion(
                            {
                                "role": "assistant",
                                "content": "There are 3 jobs.",
                            }
                        ),
                    ),
                ],
            )
            messages = [
                {"role": "user", "content": "what jobs are queued?"}
            ]
            reply, _ = await voice_service.run_tool_loop(client, messages)
            return reply, client, calls, messages

        reply, client, calls, messages = self._run(go())
        self.assertEqual(reply, "There are 3 jobs.")
        # The tool_call reply was executed by the voice tool loop.
        self.assertEqual(calls, [{"query": "photo"}])
        # Both rounds went to the runtime; the engine was never called.
        self.assertEqual(len(client.posts), 2)
        self.assertTrue(
            all(
                u == self.RUNTIME_URL + "/v1/chat"
                for u, _, _ in client.posts
            )
        )
        # The tool exchange is appended in the OpenAI shape.
        self.assertEqual(messages[1]["role"], "assistant")
        self.assertEqual(messages[1]["tool_calls"][0]["id"], "call_rt_1")
        self.assertEqual(messages[2]["role"], "tool")
        self.assertEqual(messages[2]["content"], "3 jobs found")


if __name__ == "__main__":
    unittest.main()
