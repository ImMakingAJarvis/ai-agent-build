"""What a benchmark is asking and what the model is answering, live.

The bench clients call this; the dashboard's /benchmarks page shows it
(internal/dashboard/benchrunlive.go). The feed is one small JSON file,
$RUN_DIR/live.json, replaced whole. jarvis-benchrun sets RUN_DIR; without it,
or with BENCH_LIVE=0, nothing is written.

It must not change the numbers. add() is one list append, called after the
caller has taken its timestamp; a side thread does the joining, the JSON and
the disk, a few times a second. A feed that cannot be written is dropped
silently: a benchmark never fails over its live view.

    python3 bench/coding/livefeed.py step "what is happening"   # no text to show
"""
import json
import os
import sys
import threading
import time
import urllib.request

EVERY_S = 0.4        # how often new text reaches the file
BEAT_S = 3           # rewritten this often anyway, so readers can tell a dead client
PROMPT_HEAD, PROMPT_TAIL = 12000, 4000  # a full-window prompt is ~1 MB
REPLY_MAX = 200000


def clip(prompt):
    cut = len(prompt) - PROMPT_HEAD - PROMPT_TAIL
    if cut <= 0:
        return prompt
    return (prompt[:PROMPT_HEAD] + f"\n\n[... {cut:,} characters not shown ...]\n\n"
            + prompt[-PROMPT_TAIL:])


def live_path():
    run_dir = os.environ.get("RUN_DIR")
    if not run_dir or os.environ.get("BENCH_LIVE") == "0":
        return None
    return os.path.join(run_dir, "live.json")


class Feed:
    """One request. Create it before the clock starts, finish() it after."""

    def __init__(self, label, prompt="", state="waiting"):
        self.path = live_path()
        self.parts = []      # (is_thinking, text), appended by the caller only
        if not self.path:
            return
        now = time.time()
        self.taken = 0
        self.doc = {"label": label, "state": state, "prompt": clip(prompt),
                    "prompt_chars": len(prompt), "thinking": "", "reply": "",
                    "error": "", "started": now, "first": 0, "updated": now}
        self.done = threading.Event()
        self._write()
        self.thread = threading.Thread(target=self._run, daemon=True)
        if state == "waiting":
            self.thread.start()

    def add(self, text, thinking=False):
        self.parts.append((thinking, text))

    def finish(self, error=""):
        if not self.path:
            return
        self.done.set()
        self.thread.join(timeout=5)
        self._collect()
        self.doc["state"] = "failed" if error else "done"
        self.doc["error"] = str(error)[:500]
        self._write()

    def _collect(self):
        n = len(self.parts)
        if n == self.taken:
            return False
        for key, want in (("thinking", True), ("reply", False)):
            new = "".join(t for think, t in self.parts[self.taken:n] if think == want)
            self.doc[key] = (self.doc[key] + new)[:REPLY_MAX]
        self.taken = n
        self.doc["state"] = "answering"
        self.doc["first"] = self.doc["first"] or time.time()
        return True

    def _run(self):
        while not self.done.wait(EVERY_S):
            if self._collect() or time.time() - self.doc["updated"] >= BEAT_S:
                self._write()

    def _write(self):
        self.doc["updated"] = time.time()
        try:
            with open(self.path + ".tmp", "w") as f:
                json.dump(self.doc, f)
            os.replace(self.path + ".tmp", self.path)
        except (OSError, ValueError):
            pass


def chat(url, payload, label, timeout, api_key=None):
    """POST a chat completion, streamed into the live feed. Returns
    (content, finish_reason, usage). `timeout` bounds the whole reply, as it
    did when the reply came in one piece."""
    headers = {"Content-Type": "application/json"}
    if api_key:
        headers["Authorization"] = "Bearer " + api_key
    payload = dict(payload, stream=True, stream_options={"include_usage": True})
    req = urllib.request.Request(url, data=json.dumps(payload).encode(), headers=headers)
    feed = Feed(label, payload["messages"][-1]["content"])
    deadline = time.monotonic() + timeout
    content, finish, usage, ended = [], None, {}, False
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            if "event-stream" not in r.headers.get("Content-Type", ""):
                out = json.loads(r.read().decode())  # an engine that will not stream
                choice = out["choices"][0]
                text = choice["message"]["content"]
                feed.add(text or "")
                feed.finish()
                return text, choice.get("finish_reason"), out.get("usage") or {}
            for raw in r:
                if time.monotonic() > deadline:
                    raise TimeoutError(f"no complete reply in {timeout} s")
                line = raw.decode("utf-8", "replace").strip()
                if not line.startswith("data:"):
                    continue
                if line[5:].strip() == "[DONE]":
                    ended = True
                    break
                j = json.loads(line[5:])
                if j.get("error"):
                    raise ValueError(f"engine error: {j['error']}")
                usage = j.get("usage") or usage
                for choice in j.get("choices") or []:
                    finish = choice.get("finish_reason") or finish
                    delta = choice.get("delta") or {}
                    if delta.get("reasoning_content"):
                        feed.add(delta["reasoning_content"], thinking=True)
                    if delta.get("content"):
                        content.append(delta["content"])
                        feed.add(delta["content"])
            if not ended and not finish:
                raise ConnectionError("the reply stopped before it was complete")
    except Exception as e:
        feed.finish(f"{type(e).__name__}: {e}")
        raise
    feed.finish()
    return "".join(content), finish, usage


if __name__ == "__main__":
    if len(sys.argv) != 3 or sys.argv[1] != "step":
        sys.exit("usage: livefeed.py step <text>")
    Feed(sys.argv[2], state="step")
