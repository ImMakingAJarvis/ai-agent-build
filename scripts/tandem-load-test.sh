#!/usr/bin/env bash
# Does the planner engine load? tandem.cpp serving the Unsloth 2-bit
# DeepSeek-V4.1-Flash-1214 on the 4090 (specs/engine-tandem-planner.md).
#
#   tandem-load-test.sh preflight   brain still up: binary, all shards, the flag plan
#   tandem-load-test.sh run         brain out: load, three prompts, one tool call
#
# Run it as the `tandem-load` recipe (jarvis-benchrun submit tandem-load): the
# runner waits for rounds to finish, opens the watchdog window and always
# brings the brain back. A bare `docker stop jarvis-engine` would be undone by
# the watchdog within a minute, with two models then fighting for the card.
# This is a load check, not a speed benchmark, so CONTEXTS is not used.
set -uo pipefail

BIN="${TANDEM_BIN:-/var/tmp/tandem-test/src/build/bin/tandem-server}"
SRC="${TANDEM_SRC:-/var/tmp/tandem-test/src}"
PIN="${TANDEM_PIN:-b22c7816ae031456c0d6879bf46075822ae67af5}"
MODEL="${TANDEM_MODEL:-/mnt/data2t/deepseek-v4.1-flash-1214-ud-q2_k_xl/DeepSeek-V4.1-Flash-1214-UD-Q2_K_XL-00001-of-00007.gguf}"
PORT="${TANDEM_PORT:-11437}"
CTX="${TANDEM_CTX:-65536}"
LOAD_WAIT_S="${TANDEM_LOAD_WAIT_S:-2700}"
OUT="${RUN_DIR:-.}"
export LD_LIBRARY_PATH="/usr/local/cuda/lib64${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

metric() { printf '{"name":"%s","value":%s,"unit":"%s"}\n' "$1" "$2" "$3" >> "$OUT/metrics.jsonl"; }

preflight() {
  [[ -x "$BIN" ]] || { echo "no binary at $BIN"; return 1; }
  local head; head=$(cat "$SRC/.git/HEAD")
  [[ "$head" == "$PIN" ]] || { echo "source is at $head, want $PIN"; return 1; }
  local i f
  for i in 1 2 3 4 5 6 7; do
    f="${MODEL/-00001-of-/-0000$i-of-}"
    [[ -r "$f" ]] || { echo "missing shard $f"; return 1; }
  done
  # Prints the flags tandem-server would add, then exits. It must not choose a
  # quantised KV cache: that garbled DeepSeek output in a report.
  timeout 300 "$BIN" -m "$MODEL" -c "$CTX" --tandem-plan 2>&1 | tee "$OUT/plan.txt"
  [[ "${PIPESTATUS[0]}" == 0 ]] || { echo "--tandem-plan failed"; return 1; }
  if grep -Eq -- '(^|[[:space:]])(-ctk|-ctv|--cache-type-[kv])' "$OUT/plan.txt"; then
    echo "the plan quantises the KV cache; refusing"; return 1
  fi
}

run() {
  if curl -s -m 3 -o /dev/null "http://127.0.0.1:11434/health"; then
    echo "the brain is still up"; return 1
  fi
  "$BIN" -m "$MODEL" -c "$CTX" --host 127.0.0.1 --port "$PORT" --jinja \
    --alias deepseek-v4.1-flash-1214-q2 > "$OUT/server.log" 2>&1 &
  srv=$!   # global: the trap runs after this function has returned
  local start loaded=0
  trap 'kill "$srv" 2>/dev/null; sleep 5; kill -9 "$srv" 2>/dev/null; wait "$srv" 2>/dev/null' EXIT
  start=$(date +%s)
  while kill -0 "$srv" 2>/dev/null && (( $(date +%s) - start < LOAD_WAIT_S )); do
    curl -s -m 3 "http://127.0.0.1:$PORT/health" | grep -q '"ok"' && { loaded=1; break; }
    sleep 3
  done
  if [[ $loaded != 1 ]]; then
    echo "FAILED to load; last lines:"; tail -40 "$OUT/server.log"; return 1
  fi
  metric load_seconds "$(( $(date +%s) - start ))" s
  echo "loaded in $(( $(date +%s) - start )) s"
  nvidia-smi --query-gpu=memory.used --format=csv,noheader; free -g | sed -n 2p
  python3 - "$PORT" "$OUT" <<'PY'
import json, sys, urllib.request
port, out = sys.argv[1:3]

def ask(name, body, timeout=1500):
    req = urllib.request.Request(f"http://127.0.0.1:{port}/v1/chat/completions",
                                 json.dumps(body).encode(), {"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        d = json.load(r)
    json.dump(d, open(f"{out}/{name}.json", "w"), indent=1)
    t = d.get("timings", {})
    with open(f"{out}/metrics.jsonl", "a") as f:
        for key, unit in (("prompt_n", "tokens"), ("prompt_per_second", "tok/s"),
                          ("predicted_n", "tokens"), ("predicted_per_second", "tok/s")):
            if t.get(key) is not None:
                f.write(json.dumps({"name": f"{name}_{key}", "value": t[key], "unit": unit}) + "\n")
    m = d["choices"][0]["message"]
    print(f"--- {name}: finish={d['choices'][0].get('finish_reason')} timings={t}\n{json.dumps(m)[:1500]}", flush=True)
    return m

def user(text, n, **extra):
    return {"messages": [{"role": "user", "content": text}], "max_tokens": n, "temperature": 0, **extra}

m = ask("arithmetic", user("What is 17 * 23? Answer with the number.", 1024))
ok = "391" in (m.get("content") or "")
ask("code", user("Write a Python function that reverses a string.", 1024))
long = "The quick brown fox jumps over the lazy dog while the engineers discuss GPU memory. " * 400
ask("long_prompt", user(long + "\nSummarise the text above in one sentence.", 1024))
m = ask("tool_call", user("Read the file specs/worker.md with the tool.", 1024, tools=[{
    "type": "function", "function": {"name": "read_file", "description": "Read a repository file",
    "parameters": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]}}}]))
tool = bool(m.get("tool_calls"))
print(f"arithmetic correct: {ok}; tool call parsed: {tool}")
with open(f"{out}/metrics.jsonl", "a") as f:
    f.write(json.dumps({"name": "arithmetic_ok", "value": int(ok), "unit": ""}) + "\n")
    f.write(json.dumps({"name": "tool_call_ok", "value": int(tool), "unit": ""}) + "\n")
sys.exit(0 if ok else 1)
PY
}

case "${1:-}" in
  preflight) preflight ;;
  run) run ;;
  *) echo "usage: $0 preflight|run"; exit 2 ;;
esac
