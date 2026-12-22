#!/usr/bin/env bash
# Bench Mistral 5 Nano (mistralai/NemoChonk-Nano-95B-A7B, Strata split pack:
# MODEL=Compact (default) or Ultra)
# on the RTX 4090, as a SECOND Strata container — never touching the live brain.
#
# Run this inside an owner-opened swap window (the brain is DOWN): the Compact
# pack needs ~12 GB of the 4090 and the brain holds 23.1 of 24.0 GB.
# See docs/brain-swap.md and docs/benchmarks/mistral-5-nano-24gb-eval.md.
#
# Phases:
#   nano   start the bench container, measure plain + DMTP-5, run the coding
#          spot-check, write results.  (brain must be DOWN — checked, aborts if up)
#   brain  re-measure the brain's decode/prompt speed.  (brain must be UP, quiet)
#   all    nano, then wait for the brain to come back, then brain.
#
# Numbers go to /var/tmp/nano-bench-results/summary.md — paste them into
# docs/benchmarks/mistral-5-nano-24gb-eval.md.  This script never runs
# jarvis-swap and never stops or restarts jarvis-engine.
set -euo pipefail

# Overridable from the environment so `preflight` can be pointed at a
# deliberately wrong path and prove its MISS branch (a readiness check nobody
# has seen fail is a readiness check nobody trusts).
IMAGE=${IMAGE:-ghcr.io/niko1221/strata:0.2.36-cuda13}
NAME=jarvis-nano-bench
HOST_PORT=11437                 # loopback-only; the brain stays on 11434
PACKS=${PACKS:-/mnt/data2t/mistral-5-nano}
MODEL_PATH=/data-nano           # where PACKS is mounted in the container
RESULTS=${RESULTS:-/var/tmp/nano-bench-results}
MODEL=${MODEL:-Compact}     # which pack: Compact | Ultra
STRATA_PY=/opt/strata/terminal/python/bin/python3
BENCH_TOOL=/opt/strata/terminal/tools/strata_bench.py
BRAIN_URL=http://127.0.0.1:11434
BRAIN_KEY_FILE=${BRAIN_KEY_FILE:-/var/lib/jarvis/engine/strata-api-key}
# Real patch task for the coding spot-check: a83578b0 "loopd: fail the broker
# wait immediately when no broker URL is configured" — a 6-line single-file fix.
SPOT_COMMIT=a83578b0
SPOT_FILE=cmd/loopd/main.go
CTX=32768                       # one context for both plain and DMTP-5 runs
# ~250 tokens per block; 32 blocks ~ 8K, 127 ~ 32K.  The engine reports the
# real prompt_tokens, so any drift is visible in the summary.
REPS_8K=32
REPS_32K=127
# The scored coding battery (5 exercises, 86 checks) — bench/coding, run
# against whichever endpoint is under test so Nano and the brain are scored
# on the same tasks.
BATTERY=bench/coding/run_exercises.py
BATTERY_CHECKS=86

REPO_ROOT=$(git rev-parse --show-toplevel 2>/dev/null || true)
[ -n "$REPO_ROOT" ] || { echo "must run inside the ai-agent-build checkout" >&2; exit 2; }
cd "$REPO_ROOT"

mkdir -p "$RESULTS"
SUMMARY="$RESULTS/summary.md"
: > "$SUMMARY"

log()  { printf '%s %s\n' "$(date +%H:%M:%S)" "$*"; }
note() { printf '%s\n' "$*" | tee -a "$SUMMARY"; }

brain_up() { curl -sf -m 5 "$BRAIN_URL/health" >/dev/null 2>&1; }

# strata_bench.py imports a sibling module, so it runs in-place inside the image.
# A throwaway --network host container reaches whichever server is up (the Nano
# container on 11437, or the brain on 11434) and writes its report to $RESULTS.
run_bench() { # run_bench <url> <key> <label> [extra strata_bench args...]
  local url=$1 key=$2 label=$3; shift 3
  docker run --rm --network host -v "$RESULTS":/out \
    --entrypoint "$STRATA_PY" "$IMAGE" "$BENCH_TOOL" \
    --url "$url" --api-key "$key" --out "/out/$label" "$@" 2>&1
}

# ---- prompt-read probe (strata_bench's ladder is 4K/16K/32K; the job asks 8K) ----
probe() { # probe <reps> <label> <url> <key>
  local reps=$1 label=$2 url=$3 key=$4
  python3 - "$reps" "$url" "$key" "$label" "$RESULTS/metrics.jsonl" <<'PY'
import sys, json, time, urllib.request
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

start_nano() { # start_nano <off|mtp>  ->  sets NANO_KEY
  local drafting=$1
  NANO_KEY=$(openssl rand -hex 16)
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  log "starting $NAME (DRAFTING=$drafting, ctx=$CTX) on 127.0.0.1:$HOST_PORT"
  docker run -d --name "$NAME" --gpus all \
    -e NVIDIA_VISIBLE_DEVICES=all \
    -e FAMILY=nemochonk -e MODEL="$MODEL" -e CONTEXT="$CTX" \
    -e VISION=off -e DRAFTING="$drafting" -e TUNE=skip -e PARALLEL=1 \
    -e MODEL_PATH="$MODEL_PATH" -e PORT=8080 -e API_KEY="$NANO_KEY" \
    -v "$PACKS":"$MODEL_PATH":ro -v "$RESULTS/ctnr-data":/data \
    --shm-size 16g -p "127.0.0.1:$HOST_PORT:8080" \
    "$IMAGE" >/dev/null
  local i
  for i in $(seq 1 180); do
    if curl -sf -m 5 "http://127.0.0.1:$HOST_PORT/health" >/dev/null 2>&1; then
      if curl -sf -m 60 "http://127.0.0.1:$HOST_PORT/v1/chat/completions" \
          -H "Authorization: Bearer $NANO_KEY" -H "Content-Type: application/json" \
          -d '{"model":"nano","max_tokens":1,"messages":[{"role":"user","content":"ok"}]}' \
          >/dev/null 2>&1; then
        log "$NAME ready after ~$((i*5))s"; return 0
      fi
    fi
    sleep 5
  done
  log "ERROR: $NAME not ready in 900s"; docker logs --tail 30 "$NAME" 2>&1 | tail -30; return 1
}

bench_container() { # bench_container <label> <off|mtp>
  local label=$1 drafting=$2
  note ""
  note "## $label (DRAFTING=$drafting, ctx=$CTX, PARALLEL=1, vision off)"
  start_nano "$drafting"
  log "strata_bench --long --runs 3 against $NAME"
  run_bench "http://127.0.0.1:$HOST_PORT" "$NANO_KEY" "bench-$label" --long --runs 3 | \
    tee "$RESULTS/bench-$label.txt" | \
    grep -iE "tok/s|prompt|decode|chat|4K|16K|32K|median" | tail -40 || true
  probe "$REPS_8K"  "8K-$label"  "http://127.0.0.1:$HOST_PORT" "$NANO_KEY" | tee -a "$SUMMARY"
  probe "$REPS_32K" "32K-$label" "http://127.0.0.1:$HOST_PORT" "$NANO_KEY" | tee -a "$SUMMARY"
  if [ -f "$RESULTS/bench-$label/README.md" ]; then
    note "strata_bench report: $RESULTS/bench-$label/README.md"
  fi
  docker rm -f "$NAME" >/dev/null 2>&1 || true
}

spot_check() { # spot_check <label> <url> <key> — judged on: does the diff apply?
  local label=$1 url=$2 key=$3
  local before
  before=$(git show "$SPOT_COMMIT~1:$SPOT_FILE")
  # The prompt inputs belong to this call: a label other than nano-dmtp5 has
  # no pre-created files, and reading a missing one aborts the window round.
  printf '%s\n' "$before" > "$RESULTS/spot-$label.before"
  git log -1 --format=%B "$SPOT_COMMIT" | head -10 > "$RESULTS/spot-$label.intent"
  note ""
  note "### coding spot-check on $label — $SPOT_FILE @ $SPOT_COMMIT~1"
  python3 - "$url" "$key" "$SPOT_FILE" \
      "$RESULTS/spot-$label.before" "$RESULTS/spot-$label.intent" \
      <<'PY' > "$RESULTS/spot-$label.raw"
import sys, json, urllib.request
url, key, path, before_path, intent_path = sys.argv[1:6]
before = open(before_path).read()
intent = open(intent_path).read()
prompt = ("You are a coding assistant. Reply with ONLY a unified git diff, "
          "no prose and no code fences. Use these exact paths:\n"
          f"--- a/{path}\n+++ b/{path}\n\n"
          f"Fix this file (its state BEFORE the fix):\n{intent}\n\n{before}")
body = {"model": "nano", "temperature": 0, "max_tokens": 2000,
        "messages": [{"role": "user", "content": prompt}]}
req = urllib.request.Request(url.rstrip("/") + "/v1/chat/completions",
    data=json.dumps(body).encode(),
    headers={"Content-Type": "application/json", "Authorization": "Bearer " + key})
with urllib.request.urlopen(req, timeout=600) as r:
    print(json.load(r)["choices"][0]["message"]["content"])
PY
  sed -e '/^```/d' "$RESULTS/spot-$label.raw" > "$RESULTS/spot-$label.diff"
  local tmp applied=no
  tmp=$(mktemp -d); mkdir -p "$tmp/$(dirname "$SPOT_FILE")"
  printf '%s\n' "$before" > "$tmp/$SPOT_FILE"
  if ( cd "$tmp" && git init -q . && git apply --check "$RESULTS/spot-$label.diff" ); then applied=yes; fi
  rm -rf "$tmp"
  note "- diff applies: **$applied** (model output: $RESULTS/spot-$label.raw)"
  if [ "$applied" = yes ]; then
    note '```diff'; cat "$RESULTS/spot-$label.diff" >> "$SUMMARY"; note '```'
  fi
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
  python3 - "$RESULTS/coding-$label.json" "$BATTERY_CHECKS" "$RESULTS/metrics.jsonl" <<'PY' | tee -a "$SUMMARY"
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
        f.write(json.dumps({"name": name, "value": value, "unit": unit}) + "\n")
for ex in d["exercises"]:
    mark = "pass" if ex["passed"] else "FAIL"
    detail = f" ({ex['error']})" if ex.get("error") else ""
    print(f"  - {ex['name']}: {mark}{detail}")
PY
}

# ---- preflight: everything the window round would otherwise discover ----
# Runs with the brain UP and touches no GPU, so the igpu round can prove
# readiness BEFORE the window opens instead of finding a missing pack 90 s
# into it with the brain already down. Every MISS line names the fix.
PF_FAILS=0
pf_ok()  { printf '  ok    %s\n' "$*"; }
pf_bad() { printf '  MISS  %s\n' "$*"; PF_FAILS=$((PF_FAILS + 1)); }

preflight() {
  PF_FAILS=0
  log "preflight — readiness for the nano bench (no GPU touched)"

  command -v docker >/dev/null 2>&1 && pf_ok "docker on PATH" \
    || pf_bad "docker not on PATH"

  if docker image inspect "$IMAGE" >/dev/null 2>&1; then
    pf_ok "image $IMAGE pulled locally"
  else
    pf_bad "image $IMAGE missing — docker pull $IMAGE"
  fi

  # The model packs: a missing one is found by start_nano, i.e. mid-window.
  [ -d "$PACKS" ] || pf_bad "$PACKS missing — the model packs are not mounted"
  if [ -d "$PACKS" ]; then
    local compact dmtp
    compact=$(find "$PACKS" -maxdepth 1 -name "*$MODEL.strata" | head -1)
    dmtp=$(find "$PACKS" -maxdepth 1 -name '*DMTP5.strata' | head -1)
    [ -n "$compact" ] && pf_ok "$MODEL pack $(du -h "$compact" | cut -f1)" \
      || pf_bad "no *$MODEL.strata in $PACKS — the plain phase cannot run"
    [ -n "$dmtp" ] && pf_ok "DMTP5 pack $(du -h "$dmtp" | cut -f1)" \
      || pf_bad "no *DMTP5.strata in $PACKS — the DMTP-5 phase cannot run"
    [ -d "$PACKS/tokenizer" ] && pf_ok "tokenizer/ present" \
      || pf_bad "$PACKS/tokenizer missing"
  fi

  [ -r "$BRAIN_KEY_FILE" ] && pf_ok "brain key readable at $BRAIN_KEY_FILE" \
    || pf_bad "cannot read $BRAIN_KEY_FILE — the brain battery cannot be scored"

  git rev-parse --verify "$SPOT_COMMIT~1" >/dev/null 2>&1 \
    && pf_ok "spot-check commit $SPOT_COMMIT present" \
    || pf_bad "commit $SPOT_COMMIT not in this checkout — the spot-check would fail"

  # A stale bench container holds the port and the GPU.
  if docker ps -q -f name="^/$NAME$" | grep -q .; then
    pf_bad "container $NAME is still running — docker rm -f $NAME"
  else
    pf_ok "no stale $NAME container"
  fi
  if ss -ltn 2>/dev/null | grep -q ":$HOST_PORT "; then
    pf_bad "port $HOST_PORT is taken — free it or change HOST_PORT"
  else
    pf_ok "port $HOST_PORT free"
  fi

  # Results land in $RESULTS; the two strata_bench runs plus the battery write
  # a few hundred MB at most, but the box has filled before.
  local free_kb
  free_kb=$(df -Pk /var/tmp | awk 'NR==2{print $4}')
  [ "$free_kb" -gt 2097152 ] && pf_ok "/var/tmp has $(awk -v k="$free_kb" 'BEGIN{printf "%.0f GB", k/1048576}') free" \
    || pf_bad "/var/tmp has under 2 GB free — clear it before benching"

  # Informational, not a failure: run BEFORE the window the brain is supposed
  # to be up, and phase_nano carries the hard guard.
  if brain_up; then
    printf '  note  the brain is UP on %s — expected before the window; the nano phase refuses until it is down\n' "$BRAIN_URL"
  else
    pf_ok "brain is down — the window is open"
  fi

  log "preflight: $PF_FAILS problem(s)"
  [ "$PF_FAILS" -eq 0 ]
}

phase_nano() {
  preflight || { log "preflight failed — nothing was started."; exit 1; }
  if brain_up; then
    log "ERROR: the brain is UP on $BRAIN_URL — this bench needs the 4090 free."
    log "Open a swap window first (owner). Aborting; nothing was started."
    exit 1
  fi
  note "# Mistral 5 Nano $MODEL — RTX 4090 bench ($(date -u +%F))"
  note ""
  note "Container $IMAGE, FAMILY=nemochonk MODEL=$MODEL, ctx=$CTX, PARALLEL=1, vision off."
  bench_container plain off
  bench_container dmtp5 mtp
  # spot-check on the DMTP-5 container (the fast, drafting-on config)
  start_nano mtp
  git show "$SPOT_COMMIT~1:$SPOT_FILE" > "$RESULTS/spot-nano-dmtp5.before"
  git log -1 --format=%B "$SPOT_COMMIT" | head -10 > "$RESULTS/spot-nano-dmtp5.intent"
  spot_check nano-dmtp5 "http://127.0.0.1:$HOST_PORT" "$NANO_KEY"
  coding_battery nano-dmtp5 "http://127.0.0.1:$HOST_PORT" "$NANO_KEY"
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  [ -f "$RESULTS/coding-nano-dmtp5.json" ] || { log "ERROR: no coding results"; exit 1; }
  log "nano phase done — $SUMMARY"
}

phase_brain() {
  if ! brain_up; then log "ERROR: the brain is not up on $BRAIN_URL"; exit 1; fi
  note ""
  note "## brain re-measurement (Qwen4-35B-A3B, strata_bench, quiet box)"
  local bkey; bkey=$(cat "$BRAIN_KEY_FILE")
  run_bench "$BRAIN_URL" "$bkey" "bench-brain" --runs 3 | \
    tee "$RESULTS/bench-brain.txt" | \
    grep -iE "tok/s|prompt|decode|chat|4K|median" | tail -30 || true
  note "brain report: $RESULTS/bench-brain.txt"
  # Same battery, same tasks as the Nano run — the comparison the job asks for.
  coding_battery brain "$BRAIN_URL" "$bkey"
}

wait_brain() {
  log "waiting for the brain to come back on $BRAIN_URL ..."
  local i
  for i in $(seq 1 240); do
    brain_up && { log "brain back"; return 0; }
    sleep 15
  done
  log "brain did not return in 60min"; return 1
}

mkdir -p "$RESULTS/ctnr-data"
case "${1:-all}" in
  nano)  phase_nano ;;
  brain) phase_brain ;;
  all)   phase_nano; wait_brain; phase_brain ;;
  # Readiness check for the window round: runs with the brain UP, no GPU.
  preflight) preflight ;;
  # Score any endpoint without a container — used to check the battery path
  # before the window opens (BATTERY_URL, optional BATTERY_KEY).
  battery)
    : "${BATTERY_URL:?set BATTERY_URL to an OpenAI-compatible /v1 endpoint}"
    coding_battery "${BATTERY_LABEL:-adhoc}" "$BATTERY_URL" "${BATTERY_KEY:-}" ;;
  *)     echo "usage: $0 [nano|brain|all|preflight|battery]" >&2; exit 2 ;;
esac
log "done — summary: $SUMMARY"