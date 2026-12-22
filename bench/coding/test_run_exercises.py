#!/usr/bin/env python3
"""GPU-free tests for the coding battery runner.

The battery is scored against Strata endpoints — the brain on :11434 and the
Nano bench container on :11437 — and both demand a bearer token. A runner
that cannot authenticate scores 0/5 for a reason that has nothing to do with
the model, so the auth path and the grading path are tested here against a
stub OpenAI-compatible server instead of a real engine.

    python3 -m unittest discover -s bench/coding -p 'test_*.py'
"""

import http.server
import json
import os
import socketserver
import tempfile
import threading
import unittest
from unittest import mock

import livefeed
import run_exercises

HERE = os.path.dirname(os.path.abspath(__file__))
KEY = "test-bearer-token"


class StubHandler(http.server.BaseHTTPRequestHandler):
    """Serves /v1/models and /v1/chat/completions from a programmed queue."""

    protocol_version = "HTTP/1.0"
    serve_models = True
    finish_reason = None
    stream = False
    cut = False  # drop the connection before the end of the reply

    def _stream(self, content):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        chunks = [{"choices": [{"delta": {"reasoning_content": "hmm "}}]}]
        chunks += [{"choices": [{"delta": {"content": content[i:i + 7]}}]}
                   for i in range(0, len(content), 7)]
        if not type(self).cut:
            chunks += [{"choices": [{"delta": {}, "finish_reason":
                                     type(self).finish_reason or "stop"}]},
                       {"choices": [], "usage": {"completion_tokens": 42}}]
        for c in chunks:
            self.wfile.write(b"data: " + json.dumps(c).encode() + b"\n\n")
        if not type(self).cut:
            self.wfile.write(b"data: [DONE]\n\n")

    def log_message(self, *a):  # keep the test output readable
        pass

    def _send(self, code, body):
        raw = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        if self.path.rstrip("/") == "/v1/models" and self.serve_models:
            self._send(200, {"data": [{"id": "stub-model"}]})
        else:
            self._send(404, {"error": "not found"})

    def do_POST(self):
        if self.path.rstrip("/") != "/v1/chat/completions":
            self._send(404, {"error": "not found"})
            return
        if self.headers.get("Authorization") != "Bearer " + KEY:
            self._send(401, {"error": "missing or bad bearer token"})
            return
        length = int(self.headers.get("Content-Length", 0))
        json.loads(self.rfile.read(length) or b"{}")
        queue = type(self).responses
        content = queue.pop(0) if queue else "```python\npass\n```"
        if type(self).stream:
            try:
                self._stream(content)
            except BrokenPipeError:
                pass  # the client gave up, as the time-limit test does
            return
        choice = {"message": {"content": content}}
        if type(self).finish_reason:
            choice["finish_reason"] = type(self).finish_reason
        self._send(200, {"choices": [choice],
                         "usage": {"completion_tokens": 42}})


class BatteryTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.exercise_dirs = sorted(
            d for d in os.listdir(os.path.join(HERE, "exercises"))
            if os.path.isdir(os.path.join(HERE, "exercises", d))
        )
        socketserver.TCPServer.allow_reuse_address = True
        cls.server = socketserver.TCPServer(("127.0.0.1", 0), StubHandler)
        cls.port = cls.server.server_address[1]
        cls.base_url = f"http://127.0.0.1:{cls.port}/v1"
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def setUp(self):
        StubHandler.responses = []
        StubHandler.serve_models = True
        StubHandler.finish_reason = None
        StubHandler.stream = StubHandler.cut = False

    def _program(self, contents=()):
        StubHandler.responses = list(contents)

    def _reference(self, name):
        with open(os.path.join(HERE, "exercises", name, "reference.py")) as f:
            return "```python\n" + f.read() + "\n```"

    def _run(self, api_key):
        with tempfile.TemporaryDirectory() as out:
            path = os.path.join(out, "results.json")
            args = ["--base-url", self.base_url, "--out", path]
            if api_key:
                args += ["--api-key", api_key]
            import sys
            saved = sys.argv
            sys.argv = ["run_exercises.py"] + args
            try:
                rc = run_exercises.main()
            finally:
                sys.argv = saved
            with open(path) as f:
                return rc, json.load(f)

    def test_reference_solutions_score_full_marks(self):
        """The harness grades a known-good solution as passing.

        If this fails the battery would report a low score for a harness bug,
        which is exactly what makes a benchmark number useless.
        """
        self._program(self._reference(d) for d in self.exercise_dirs)
        rc, doc = self._run(KEY)
        self.assertEqual(rc, 0)
        self.assertEqual(doc["pass_count"], len(self.exercise_dirs))
        self.assertEqual(doc["model"], "stub-model")
        self.assertEqual(
            sum(e["checks"] or 0 for e in doc["exercises"]), 86,
            "the battery is documented as 86 checks; the references must "
            "exercise all of them")

    def test_broken_solutions_score_zero(self):
        """A wrong solution is not graded as a pass."""
        self._program("```python\nraise NotImplementedError\n```"
                      for _ in self.exercise_dirs)
        rc, doc = self._run(KEY)
        self.assertEqual(rc, 0)
        self.assertEqual(doc["pass_count"], 0)
        self.assertEqual(doc["checks_passed"], 0)
        self.assertTrue(all(e["error"] for e in doc["exercises"]))

    def test_truncated_reply_is_labelled_not_blamed_on_the_model(self):
        """A reply cut off by the token cap is a harness limit, not a bug.

        finish_reason=length means the model never finished writing. Grading
        that as a plain "tests failed" puts it in the same bucket as a model
        that wrote wrong code — measured 2026-12-21, exercise 04 truncates at
        2048 tokens and the reason was invisible in the result.
        """
        self._program("```python\ndef parse(text):\n    return 1\n```"
                      for _ in self.exercise_dirs)
        StubHandler.finish_reason = "length"
        rc, doc = self._run(KEY)
        self.assertEqual(rc, 0)
        self.assertEqual(doc["pass_count"], 0)
        for ex in doc["exercises"]:
            self.assertTrue(ex["truncated"], f"{ex['name']}: not flagged")
            self.assertIn("truncated", ex["error"] or "",
                          f"{ex['name']}: error does not say truncated")

    def test_missing_api_key_is_a_401_not_a_score(self):
        """Without a token every exercise 401s — the runner must say so."""
        self._program()
        rc, doc = self._run(None)
        self.assertEqual(doc["pass_count"], 0)
        for ex in doc["exercises"]:
            self.assertIn("401", ex["error"] or "",
                          f"{ex['name']}: expected a 401, got {ex['error']!r}")

    def test_env_api_key_is_used(self):
        """JARVIS_API_KEY works, so a window round can export it once."""
        self._program(self._reference(d) for d in self.exercise_dirs)
        with tempfile.TemporaryDirectory() as out:
            path = os.path.join(out, "results.json")
            import sys
            saved_argv, saved_env = sys.argv, os.environ.get("JARVIS_API_KEY")
            os.environ["JARVIS_API_KEY"] = KEY
            sys.argv = ["run_exercises.py", "--base-url", self.base_url,
                        "--out", path]
            try:
                run_exercises.main()
            finally:
                sys.argv = saved_argv
                if saved_env is None:
                    os.environ.pop("JARVIS_API_KEY", None)
                else:
                    os.environ["JARVIS_API_KEY"] = saved_env
            with open(path) as f:
                doc = json.load(f)
        self.assertEqual(doc["pass_count"], len(self.exercise_dirs))

    def _run_live(self):
        """The battery with a run directory, as jarvis-benchrun starts it."""
        with tempfile.TemporaryDirectory() as run_dir:
            with mock.patch.dict(os.environ, RUN_DIR=run_dir):
                _, doc = self._run(KEY)
            with open(os.path.join(run_dir, "live.json")) as f:
                return doc, json.load(f)

    def test_streamed_replies_score_the_same_and_feed_the_live_view(self):
        StubHandler.stream = True
        self._program(self._reference(d) for d in self.exercise_dirs)
        doc, live = self._run_live()
        self.assertEqual(doc["pass_count"], len(self.exercise_dirs))
        self.assertEqual(doc["checks_passed"], 86)
        self.assertEqual(doc["exercises"][0]["gen_tokens"], 42)
        last = self.exercise_dirs[-1]
        self.assertEqual(live["state"], "done")
        self.assertIn(last, live["label"])
        self.assertEqual(live["reply"], self._reference(last))
        self.assertEqual(live["thinking"], "hmm ")
        self.assertIn("Respond with exactly one fenced", live["prompt"])

    def test_streamed_truncation_is_labelled(self):
        StubHandler.stream = True
        StubHandler.finish_reason = "length"
        self._program("```python\nx = 1\n```" for _ in self.exercise_dirs)
        _, doc = self._run(KEY)
        self.assertTrue(all(e["truncated"] for e in doc["exercises"]))

    def test_a_dropped_stream_is_an_error_not_a_wrong_answer(self):
        StubHandler.stream = StubHandler.cut = True
        self._program("```python\nx = 1\n```" for _ in self.exercise_dirs)
        doc, live = self._run_live()
        for ex in doc["exercises"]:
            self.assertIn("stopped before", ex["error"])
        self.assertEqual(live["state"], "failed")

    def test_the_time_limit_covers_the_whole_reply(self):
        StubHandler.stream = True
        self._program(["x" * 70])
        with self.assertRaises(TimeoutError), \
                mock.patch.object(livefeed.time, "monotonic", side_effect=[0, 5, 11]):
            livefeed.chat(self.base_url + "/chat/completions",
                          {"messages": [{"role": "user", "content": "hi"}]},
                          "t", 10, KEY)

    def test_an_unwritable_feed_does_not_fail_the_battery(self):
        StubHandler.stream = True
        self._program(self._reference(d) for d in self.exercise_dirs)
        with mock.patch.dict(os.environ, RUN_DIR="/nonexistent/run"):
            _, doc = self._run(KEY)
        self.assertEqual(doc["pass_count"], len(self.exercise_dirs))

    def test_long_prompts_are_clipped(self):
        text = "a" * 500000 + "THE END"
        shown = livefeed.clip(text)
        self.assertLess(len(shown), 20000)
        self.assertTrue(shown.endswith("THE END"))
        self.assertIn("characters not shown", shown)

    def test_pick_model_falls_back_when_models_is_absent(self):
        """An engine without /models still runs, on a named model."""
        StubHandler.serve_models = False
        self.assertEqual(run_exercises.pick_model(self.base_url, KEY),
                         "default")


if __name__ == "__main__":
    unittest.main()