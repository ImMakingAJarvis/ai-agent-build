#!/usr/bin/env python3
"""Benchmark the live brain (llama.cpp or Strata) via /v1/chat/completions.

Usage: benchmark_q6.py [base_url] [runs] [fill_tokens]
fill_tokens>0 adds a long-context run: a prompt of about that many tokens ending in a question.
Reports the engine's own timings (llama.cpp) or wall-clock tok/s derived from
the response usage (Strata and other OpenAI-shaped runtimes), plus a tool-call
check and a few small correctness tasks.

The Strata brain (2026-12-08) guards /v1/* with a Bearer key: when the key
file named by ENGINE_AUTH_FILE (default /opt/strata-key/strata-api-key)
exists, it is sent, and the llama.cpp-only request kwargs (top_k,
cache_prompt) are dropped — OpenAI-shaped runtimes reject unknown fields.
"""
import json, os, sys, time, urllib.error, urllib.request

BASE = sys.argv[1] if len(sys.argv) > 1 else "http://localhost:11434"
RUNS = int(sys.argv[2]) if len(sys.argv) > 2 else 3
FILL = int(sys.argv[3]) if len(sys.argv) > 3 else 0

KEY = ""
for _p in (os.environ.get("ENGINE_AUTH_FILE", ""), "/opt/strata-key/strata-api-key"):
    if _p and os.path.exists(_p):
        with open(_p) as _f:
            KEY = _f.read().strip()
        break

REVIEW = "Review this Python code for bugs, performance and style, and propose a fixed version:\n\n" + '''
import os, json, threading
cache = {}
lock = threading.Lock()
def load(path):
    f = open(path)
    data = json.loads(f.read())
    return data
def get(path):
    if path in cache:
        return cache[path]
    data = load(path)
    cache[path] = data
    return data
def walk(root):
    out = []
    for d, _, files in os.walk(root):
        for n in files:
            if n.endswith(".json"):
                out.append(get(d + "/" + n))
    return out
def merge(items):
    res = {}
    for it in items:
        for k, v in it.items():
            if k in res and type(v) == list:
                res[k] = res[k] + v
            else:
                res[k] = v
    return res
''' * 3

TASKS = [  # (prompt, checker)
    ("Reply with only the number: what is 17*23 + 4?", lambda s: "395" in s),
    ("Write a Python function is_palindrome(s) ignoring case and non-alphanumerics. Output only a code block.",
     lambda s: "def is_palindrome" in s),
    ("Reply with only the word: what is the capital of Australia?", lambda s: "canberra" in s.lower()),
]

TOOL = {"type": "function", "function": {"name": "bash", "description": "Run a shell command",
        "parameters": {"type": "object", "properties": {"command": {"type": "string"}}, "required": ["command"]}}}


def chat(messages, **kw):
    body = {"messages": messages, "temperature": 0.6, "top_p": 0.95, "max_tokens": 1024, **kw}
    if not KEY:  # llama.cpp accepts the extras; strict runtimes reject them
        body["top_k"] = 20
        body["cache_prompt"] = False
    req = urllib.request.Request(BASE + "/v1/chat/completions", json.dumps(body).encode(),
                                 {"Content-Type": "application/json"})
    if KEY:
        req.add_header("Authorization", "Bearer " + KEY)
    t = time.time()
    try:
        r = json.load(urllib.request.urlopen(req, timeout=1800))
    except urllib.error.HTTPError as e:
        sys.exit(f"HTTP {e.code}: {e.read().decode()[:300]}")
    return r, time.time() - t


def timings_of(r, wall):
    """(prompt_n, prompt_tps, gen_n, gen_tps). llama.cpp reports its own
    timings; OpenAI-shaped runtimes only give usage counts, so the rates
    fall back to wall-clock math (wall includes the round trip)."""
    t = r.get("timings")
    if t:
        return t["prompt_n"], t["prompt_per_second"], t["predicted_n"], t["predicted_per_second"]
    u = r.get("usage", {})
    pn, gn = u.get("prompt_tokens", 0), u.get("completion_tokens", 0)
    return pn, (pn / wall if wall else 0.0), gn, (gn / wall if wall else 0.0)


def main():
    print("| Run | Prompt tok | Prompt tok/s | Gen tok | Gen tok/s | Wall s |\n|---|---|---|---|---|---|")
    for i in range(RUNS):
        r, wall = chat([{"role": "user", "content": REVIEW}])
        pn, pts, gn, gts = timings_of(r, wall)
        print(f"| {i+1} | {pn} | {pts:.0f} | {gn} | {gts:.1f} | {wall:.1f} |")
    print()
    for p, ok in TASKS:
        r, wall = chat([{"role": "user", "content": p}])
        out = r["choices"][0]["message"].get("content") or ""
        _, _, gn, _ = timings_of(r, wall)
        print(f"task {'PASS' if ok(out) else 'FAIL'} ({gn} tok, {wall:.1f}s): {p[:50]}")
    r, wall = chat([{"role": "user", "content": "List the files in /tmp using the bash tool."}], tools=[TOOL])
    tc = r["choices"][0]["message"].get("tool_calls") or []
    good = bool(tc) and tc[0]["function"]["name"] == "bash" and "command" in json.loads(tc[0]["function"]["arguments"])
    print(f"tool_call {'PASS' if good else 'FAIL'}: {json.dumps(tc)[:200]}")

    if FILL:
        # ~10 tokens per line; the needle sits at the very start so the whole context must be attended.
        lines = ["SECRET CODE: tangerine-4471. Remember it."] + [f"Log line {i}: worker {i % 97} processed batch {i * 7 % 1013} ok." for i in range(FILL // 24)]
        r, wall = chat([{"role": "user", "content": "\n".join(lines) + "\n\nWhat was the SECRET CODE at the start? Reply with only the code."}], max_tokens=256)
        pn, pts, _, dts = timings_of(r, wall)
        out = r["choices"][0]["message"].get("content") or ""
        print(f"\nlong-context: prompt {pn} tok at {pts:.0f} tok/s, "
              f"decode {dts:.1f} tok/s, wall {wall:.1f}s, needle {'PASS' if 'tangerine-4471' in out else 'FAIL'}")


main()
