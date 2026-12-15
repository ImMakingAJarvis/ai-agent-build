#!/usr/bin/env python3
"""Executable coverage for scripts/livekit_agent.py (card livekit-4).

The agent worker had no test at all: every change to it (#455 tts-1, #458
build abort 134, #462 page URL fallback) was only checked by rebuilding the
image and listening to a call. These tests run on the host with no LiveKit
server, no room, no brain and no jarvis-voice:

  * `livekit.agents` and `livekit.plugins.*` are stubbed in sys.modules
    before the import (the host has no livekit — only the agent image does),
    and the stubs record every constructor's kwargs, so the pipeline wiring
    the entrypoint builds is asserted rather than assumed;
  * the tool forwards go over a real httpx call to a throwaway
    http.server on 127.0.0.1, so the request shape jarvis-voice's
    /tools/{name} endpoints must accept is checked for real;
  * the engine key and the persona prompt are read from env/files only.

    python3 -m unittest scripts.test_livekit_agent
"""

from __future__ import annotations

import asyncio
import io
import logging
import json
import os
import sys
import tempfile
import threading
import types
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))


# ---------------------------------------------------------------------------
# livekit stubs — installed before livekit_agent is imported
# ---------------------------------------------------------------------------
class _Recording:
    """Base for the fakes: keeps the constructor kwargs for assertions."""

    def __init__(self, *args, **kwargs):
        self.args = args
        self.kwargs = kwargs


class FakeSTT(_Recording):
    pass


class FakeLLM(_Recording):
    pass


class FakeTTS(_Recording):
    pass


class FakeVAD(_Recording):
    @staticmethod
    def load():
        vad = FakeVAD()
        BUILT.append(vad)
        return vad


class FakeTurn(_Recording):
    pass


class FakeSession(_Recording):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.started_with = None

    async def start(self, agent, room):
        self.started_with = (agent, room)


class FakeAgent(_Recording):
    pass


class FakeCLI:
    def __init__(self):
        self.runs = []

    def run_app(self, opts):
        self.runs.append(opts)


class FakeJobContext:
    """Stands in for livekit.agents.JobContext (annotation + import only)."""


class _FillerHandle:
    async def wait_for_playout(self):
        return None


class _Session:
    """primary_session for get_job_context(); say() can be made to fail."""

    def __init__(self, fail=False):
        self.spoken = []
        self.fail = fail

    def say(self, text, allow_interruptions=False):
        if self.fail:
            raise RuntimeError("no session")
        self.spoken.append(text)
        return _FillerHandle()


# Everything the fakes were constructed with, in order. Cleared per test.
BUILT = []
SESSION = _Session()


def _install_livekit_stub():
    """Put the minimal livekit package tree in sys.modules."""
    lk = types.ModuleType("livekit")
    agents = types.ModuleType("livekit.agents")
    plugins = types.ModuleType("livekit.plugins")
    openai_p = types.ModuleType("livekit.plugins.openai")
    silero_p = types.ModuleType("livekit.plugins.silero")
    turn_p = types.ModuleType("livekit.plugins.turn_detector")
    multi_p = types.ModuleType("livekit.plugins.turn_detector.multilingual")

    silero_p.VAD = FakeVAD
    openai_p.STT = lambda **kw: _record(FakeSTT, **kw)
    openai_p.LLM = lambda **kw: _record(FakeLLM, **kw)
    openai_p.TTS = lambda **kw: _record(FakeTTS, **kw)
    turn_p.multilingual = multi_p
    multi_p.MultilingualModel = lambda **kw: _record(FakeTurn, **kw)

    agents.Agent = lambda **kw: _record(FakeAgent, **kw)
    agents.AgentSession = lambda **kw: _record(FakeSession, **kw)
    agents.JobContext = FakeJobContext
    agents.WorkerOptions = lambda **kw: _record(types.SimpleNamespace, **kw)
    agents.cli = FakeCLI()
    agents.function_tool = lambda fn: fn  # identity: the coroutine is tested
    agents.get_job_context = lambda: types.SimpleNamespace(primary_session=SESSION)

    plugins.openai = openai_p
    plugins.silero = silero_p
    plugins.turn_detector = turn_p
    lk.agents = agents
    lk.plugins = plugins

    # Assigned, not setdefault: test_voice_livekit_token.py installs its own
    # minimal `livekit` stub too, and whichever module imports first must not
    # leave the other without the names it needs. livekit_agent is already
    # bound by the time either runs, so overwriting is safe both ways.
    sys.modules["livekit"] = lk
    sys.modules["livekit.agents"] = agents
    sys.modules["livekit.plugins"] = plugins
    sys.modules["livekit.plugins.openai"] = openai_p
    sys.modules["livekit.plugins.silero"] = silero_p
    sys.modules["livekit.plugins.turn_detector"] = turn_p
    sys.modules["livekit.plugins.turn_detector.multilingual"] = multi_p


def _record(cls, **kwargs):
    inst = cls(**kwargs)
    BUILT.append(inst)
    return inst


_install_livekit_stub()
import livekit_agent  # noqa: E402

# The stubbed agent logs at INFO (and httpx logs every tool POST); keep the
# unittest output readable.
logging.getLogger("httpx").setLevel(logging.WARNING)
logging.getLogger("livekit-agent").setLevel(logging.CRITICAL)


def _by_type(cls):
    return [b for b in BUILT if isinstance(b, cls)]


class _Ctx:
    """JobContext stand-in: connect() + a room."""

    def __init__(self, name="jarvis"):
        self.room = types.SimpleNamespace(name=name)
        self.connected = False

    async def connect(self):
        self.connected = True


class AgentTestCase(unittest.TestCase):
    def setUp(self):
        del BUILT[:]
        SESSION.fail = False
        del SESSION.spoken[:]


# ---------------------------------------------------------------------------
# Config: engine key and persona prompt
# ---------------------------------------------------------------------------
class EngineKeyTest(AgentTestCase):
    def test_env_token_wins_and_is_stripped(self):
        with mock.patch.dict(os.environ, {"ENGINE_AUTH_TOKEN": "  tok  "}):
            self.assertEqual(livekit_agent._load_engine_key(), "tok")

    def test_key_file_is_used_when_env_is_unset(self):
        def fake_open(path, *a, **kw):
            if path == "/opt/strata-key/strata-api-key":
                return io.StringIO("filetok\n")
            raise OSError(path)

        env = {k: v for k, v in os.environ.items() if k != "ENGINE_AUTH_TOKEN"}
        with mock.patch.dict(os.environ, env, clear=True), \
                mock.patch("builtins.open", side_effect=fake_open):
            self.assertEqual(livekit_agent._load_engine_key(), "filetok")

    def test_no_env_no_file_is_empty_not_an_error(self):
        env = {k: v for k, v in os.environ.items() if k != "ENGINE_AUTH_TOKEN"}
        with mock.patch.dict(os.environ, env, clear=True), \
                mock.patch("builtins.open", side_effect=OSError):
            self.assertEqual(livekit_agent._load_engine_key(), "")


class InstructionsTest(AgentTestCase):
    def test_override_file_wins(self):
        with tempfile.NamedTemporaryFile("w", suffix=".txt", delete=False) as f:
            f.write("  custom persona  ")
            path = f.name
        try:
            with mock.patch.dict(os.environ, {"VOICE_PROMPT": path}):
                self.assertEqual(livekit_agent._resolve_instructions(),
                                 "custom persona")
        finally:
            os.unlink(path)

    def test_default_profile_is_jarvis(self):
        path = os.path.join(livekit_agent.PROMPT_DIR, "jarvis.txt")
        with open(path) as f:
            want = f.read().strip()
        with mock.patch.dict(os.environ, {"JARVIS_VOICE": "jarvis"}):
            self.assertEqual(livekit_agent._resolve_instructions(), want)

    def test_unknown_profile_falls_back_to_jarvis(self):
        path = os.path.join(livekit_agent.PROMPT_DIR, "jarvis.txt")
        with open(path) as f:
            want = f.read().strip()
        with mock.patch.dict(os.environ, {"JARVIS_VOICE": "hal9000"}):
            self.assertEqual(livekit_agent._resolve_instructions(), want)


# ---------------------------------------------------------------------------
# Tools — real httpx against a throwaway loopback server
# ---------------------------------------------------------------------------
class _ToolHandler(BaseHTTPRequestHandler):
    """Answers /tools/{name} the way jarvis-voice does (card livekit-2)."""

    status = 200
    body = {"result": "job-42"}
    seen = []

    def do_POST(self):  # noqa: N802 — http.server's name
        length = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(length) if length else b""
        type(self).seen.append((self.path, json.loads(raw or b"{}")))
        payload = json.dumps(type(self).body).encode()
        self.send_response(type(self).status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, *args):  # keep unittest output clean
        pass


class ToolCallTest(AgentTestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), _ToolHandler)
        cls.thread = threading.Thread(target=cls.server.serve_forever,
                                      daemon=True)
        cls.thread.start()

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()
        cls.thread.join(timeout=5)

    def setUp(self):
        super().setUp()
        _ToolHandler.status = 200
        _ToolHandler.body = {"result": "job-42"}
        del _ToolHandler.seen[:]
        patcher = mock.patch.object(
            livekit_agent, "VOICE_URL",
            f"http://127.0.0.1:{self.server.server_address[1]}")
        patcher.start()
        self.addCleanup(patcher.stop)

    def test_post_tool_sends_args_and_returns_result(self):
        out = asyncio.run(livekit_agent._post_tool(
            "search_jobs", {"query": "swap window", "k": 3}))
        self.assertEqual(out, "job-42")
        self.assertEqual(_ToolHandler.seen,
                         [("/tools/search_jobs",
                           {"query": "swap window", "k": 3})])

    def test_post_tool_without_result_is_an_error_string(self):
        _ToolHandler.body = {"ok": True}
        out = asyncio.run(livekit_agent._post_tool("search_jobs", {"query": "x"}))
        self.assertEqual(out, "Error: search_jobs returned no result")

    def test_post_tool_raises_on_http_error(self):
        _ToolHandler.status = 504
        with self.assertRaises(Exception) as ctx:
            asyncio.run(livekit_agent._post_tool("schedule_job", {"title": "t"}))
        self.assertIn("504", str(ctx.exception))

    def test_schedule_job_sends_class_not_class_underscore(self):
        # The endpoint's argument is `class`; the Python parameter is `class_`
        # because `class` is a keyword. A rename here silently sends the wrong
        # key and voice_service.py would default every job to `build`.
        out = asyncio.run(livekit_agent.schedule_job(
            "fix the doorbell", "check the wiring", class_="fix"))
        self.assertEqual(out, "job-42")
        self.assertEqual(_ToolHandler.seen[0][1], {
            "title": "fix the doorbell",
            "instructions": "check the wiring",
            "class": "fix",
        })

    def test_schedule_job_defaults_to_build(self):
        asyncio.run(livekit_agent.schedule_job("t", "i"))
        self.assertEqual(_ToolHandler.seen[0][1]["class"], "build")

    def test_search_jobs_forwards_query_and_k(self):
        asyncio.run(livekit_agent.search_jobs("brain swap", 7))
        self.assertEqual(_ToolHandler.seen[0],
                         ("/tools/search_jobs", {"query": "brain swap", "k": 7}))

    def test_tools_say_a_filler_before_calling(self):
        asyncio.run(livekit_agent.search_jobs("x"))
        self.assertEqual(SESSION.spoken, ["One sec, looking that up."])

    def test_dead_session_never_fails_a_tool(self):
        SESSION.fail = True
        out = asyncio.run(livekit_agent.search_jobs("x"))
        self.assertEqual(out, "job-42")

    def test_tools_have_llm_facing_docstrings(self):
        # function_tool builds the model-facing schema from the docstring.
        for fn, needle in ((livekit_agent.schedule_job, "Schedule a job"),
                           (livekit_agent.search_jobs, "Search all past work")):
            self.assertTrue(fn.__doc__, f"{fn.__name__} lost its docstring")
            self.assertIn(needle, fn.__doc__)


# ---------------------------------------------------------------------------
# The turn the fixes broke: entrypoint wiring
# ---------------------------------------------------------------------------
class EntrypointTest(AgentTestCase):
    def _run(self, ctx):
        with mock.patch.object(livekit_agent, "VOICE_URL", "http://voice:8100"), \
                mock.patch.object(livekit_agent, "AGENT_LLM_URL",
                                  "http://jarvis-engine:8080/v1"), \
                mock.patch.object(livekit_agent, "AGENT_LLM_MODEL", "jarvis-brain"), \
                mock.patch.dict(os.environ, {"JARVIS_VOICE": "jarvis"}, clear=False):
            asyncio.run(livekit_agent.entrypoint(ctx))

    def test_pipeline_is_wired_for_1_6_x(self):
        ctx = _Ctx()
        self._run(ctx)
        self.assertTrue(ctx.connected, "entrypoint never connected to the room")

        sessions = _by_type(FakeSession)
        self.assertEqual(len(sessions), 1)
        session = sessions[0]

        # 1.6.x: the turn detector goes through turn_handling; the bare
        # turn_detection= kwarg is deprecated in this version.
        self.assertIn("turn_handling", session.kwargs)
        turns = _by_type(FakeTurn)
        self.assertEqual(len(turns), 1)
        self.assertIs(session.kwargs["turn_handling"]["turn_detection"], turns[0])
        self.assertNotIn("turn_detection", session.kwargs)

        # silero VAD is loaded, not constructed inline.
        self.assertEqual(len(_by_type(FakeVAD)), 1)

        # STT + TTS point at jarvis-voice's OpenAI-compatible endpoints.
        stt, tts = _by_type(FakeSTT)[0], _by_type(FakeTTS)[0]
        self.assertEqual(stt.kwargs["base_url"], "http://voice:8100/v1")
        self.assertEqual(tts.kwargs["base_url"], "http://voice:8100/v1")
        # #455: the plugin default (gpt-4o-mini-tts) expects an SSE stream and
        # jarvis-voice returns raw MP3 — every turn died with "no audio frames
        # were pushed" until model was pinned to tts-1.
        self.assertEqual(tts.kwargs["model"], "tts-1")

        # The LLM is the brain route, not a hosted provider.
        llm = _by_type(FakeLLM)[0]
        self.assertEqual(llm.kwargs["base_url"], "http://jarvis-engine:8080/v1")
        self.assertEqual(llm.kwargs["model"], "jarvis-brain")
        self.assertIsInstance(llm.kwargs["api_key"], str)

        # The agent carries the persona prompt and both tools.
        agent = _by_type(FakeAgent)[0]
        self.assertIn("tools", agent.kwargs)
        self.assertEqual(len(agent.kwargs["tools"]), 2)
        names = {t.__name__ for t in agent.kwargs["tools"]}
        self.assertEqual(names, {"schedule_job", "search_jobs"})
        self.assertTrue(agent.kwargs["instructions"].strip())

        # No room pinned: the session starts in the dispatched room.
        started_agent, room = session.started_with
        self.assertIs(started_agent, agent)
        self.assertEqual(room.name, "jarvis")


# ---------------------------------------------------------------------------
# #458: download-files must not die in interpreter finalization (exit 134)
# ---------------------------------------------------------------------------
class DownloadFilesExitTest(AgentTestCase):
    def _exit_code(self, side_effect):
        with mock.patch.object(livekit_agent.cli, "run_app",
                               side_effect=side_effect), \
                mock.patch.object(livekit_agent.logger, "exception"), \
                mock.patch("os._exit") as exit_, \
                mock.patch("logging.shutdown"):
            livekit_agent._download_files_and_exit()
        return exit_.call_args.args[0]

    def test_clean_run_keeps_cli_exit_code(self):
        self.assertEqual(self._exit_code(SystemExit(0)), 0)

    def test_system_exit_without_code_is_success(self):
        self.assertEqual(self._exit_code(SystemExit(None)), 0)

    def test_failure_is_reported_as_one(self):
        self.assertEqual(self._exit_code(RuntimeError("no weights")), 1)

    def test_it_exits_rather_than_returning(self):
        # The whole point of #458: os._exit skips finalization, so the tokio
        # worker cannot panic in an extern "C" callback on the way out.
        with mock.patch.object(livekit_agent.cli, "run_app",
                               return_value=None), \
                mock.patch("os._exit") as exit_, \
                mock.patch("logging.shutdown"):
            livekit_agent._download_files_and_exit()
        self.assertEqual(exit_.call_count, 1)


if __name__ == "__main__":
    unittest.main()