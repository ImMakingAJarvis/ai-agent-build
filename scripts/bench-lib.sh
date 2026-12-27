# bench-lib.sh — measurements shared by the 4090 bench scripts. Source it.
# Needs: $REPO_ROOT, $RESULTS (metrics.jsonl goes there), $BATTERY, $BATTERY_CHECKS,
# note() and log().

# Every 4090 benchmark runs at these context windows, nothing smaller.
CONTEXTS=${CONTEXTS:-"131072 262144"}

# The live view on /benchmarks (bench/coding/livefeed.py; off without $RUN_DIR).
LIVEFEED_DIR=$REPO_ROOT/bench/coding
live_step() { python3 "$LIVEFEED_DIR/livefeed.py" step "$1" || true; }

# probes <label> <url> <key> <ctx> — short, medium, and ~90% of the window.
probes() {
  probe 32 "$1.8K" "$2" "$3" | tee -a "$SUMMARY"
  probe 127 "$1.32K" "$2" "$3" | tee -a "$SUMMARY"
  probe $(($4 * 9 / 10 / 230)) "$1.full" "$2" "$3" | tee -a "$SUMMARY"
}

# ---- prompt-read probe (strata_bench's ladder is 4K/16K/32K; the job asks 8K) ----
probe() { # probe <reps> <label> <url> <key>
  local reps=$1 label=$2 url=$3 key=$4
  PYTHONPATH="$LIVEFEED_DIR" python3 - "$reps" "$url" "$key" "$label" "$RESULTS/metrics.jsonl" <<'PY'
import sys, json, time, urllib.request
import livefeed
reps, url, key, label, out = int(sys.argv[1]), *sys.argv[2:6]
block = ("Strata keeps the experts it is using on the GPU and caches the rest "
         "across system RAM, so a split pack is sized for VRAM plus RAM rather "
         "than VRAM alone. " * 6)
# The label leads the prompt so no run reuses another's prompt cache.
text = f"Run {label} {time.time()}.\n" + block * reps + "\nSummarise the above in detail."
body = {"model": "nano", "stream": True, "temperature": 0, "max_tokens": 256,
        "stream_options": {"include_usage": True},
        "messages": [{"role": "user", "content": text}]}
req = urllib.request.Request(url.rstrip("/") + "/v1/chat/completions",
    data=json.dumps(body).encode(),
    headers={"Content-Type": "application/json", "Authorization": "Bearer " + key})
feed = livefeed.Feed(f"Speed probe {label}", text)
t0 = time.time(); first = last = None; usage = {}
with urllib.request.urlopen(req, timeout=900) as r:
    for raw in r:
        line = raw.decode().strip()
        if not line.startswith("data:") or line[5:].strip() == "[DONE]":
            continue
        j = json.loads(line[5:])
        usage = j.get("usage") or usage
        delta = (j.get("choices") or [{}])[0].get("delta") or {}
        if delta.get("content") or delta.get("reasoning_content"):
            last = time.time()
            first = first or last
            # After the timestamp, and only a list append: not in the numbers.
            feed.add(delta.get("content") or delta["reasoning_content"], not delta.get("content"))
feed.finish()
pt, ct = usage.get("prompt_tokens"), usage.get("completion_tokens")
ttft = first - t0 if first else None
read = pt / ttft if pt and ttft else None
write = (ct - 1) / (last - first) if ct and first and last > first else None
print(f"PROBE {label}: prompt_tokens={pt} read_tok_s={read} write_tok_s={write} ttft_s={ttft}")
with open(out, "a") as f:
    for name, value, unit in (("prompt_tokens", pt, "tokens"), ("read", read, "tok/s"),
                              ("write", write, "tok/s"), ("ttft", ttft, "s")):
        if value is not None:
            f.write(json.dumps({"name": f"{label}.{name}", "value": value, "unit": unit}) + "\n")
PY
}

coding_battery() { # coding_battery <label> <url> <key> — scored, not a spot-check
  local label=$1 url=$2 key=$3
  note ""
  note "### coding battery on $label — bench/coding, $BATTERY_CHECKS checks"
  # The battery needs the bearer token: both Strata endpoints answer 401
  # without one, which would score 0/N for an auth failure, not a coding one.
  JARVIS_API_KEY="$key" timeout 5400 \
    python3 "$BATTERY" --base-url "$url" \
      --out "$RESULTS/coding-$label.json" \
      > "$RESULTS/coding-$label.txt" 2>&1 \
    || log "battery runner exited non-zero on $label (see $RESULTS/coding-$label.txt)"
  [ -f "$RESULTS/coding-$label.json" ] || { note "- no results"; return 0; }
  python3 - "$RESULTS/coding-$label.json" "$BATTERY_CHECKS" "$RESULTS/metrics.jsonl" "$label" <<'PY' | tee -a "$SUMMARY"
import json, sys
path, total = sys.argv[1], int(sys.argv[2])
try:
    d = json.load(open(path))
except Exception as e:
    print(f"- coding battery: unreadable results ({e})")
    raise SystemExit(0)
print(f"- coding battery: **{d['pass_count']}/{d['total']} exercises, "
      f"{d.get('checks_passed', 0)}/{total} checks** (model {d.get('model')})")
with open(sys.argv[3], "a") as f:
    for name, value, unit in (("coding.checks_passed", d.get("checks_passed", 0), "checks"),
                              ("coding.exercises_passed", d["pass_count"], "exercises")):
        f.write(json.dumps({"name": f"{sys.argv[4]}.{name}", "value": value, "unit": unit}) + "\n")
for ex in d["exercises"]:
    mark = "pass" if ex["passed"] else "FAIL"
    detail = f" ({ex['error']})" if ex.get("error") else ""
    print(f"  - {ex['name']}: {mark}{detail}")
PY
}
