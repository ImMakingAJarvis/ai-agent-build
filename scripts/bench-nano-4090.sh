#!/usr/bin/env bash
# Bench Mistral 5 Nano (mistralai/NemoChonk-Nano-95B-A7B, Strata "Compact" pack)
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

IMAGE=ghcr.io/niko1221/strata:0.2.36-cuda13
NAME=jarvis-nano-bench
HOST_PORT=11437                 # loopback-only; the brain stays on 11434
PACKS=/mnt/data2t/mistral-5-nano
MODEL_PATH=/data-nano           # where PACKS is mounted in the container
RESULTS=/var/tmp/nano-bench-results
STRATA_PY=/opt/strata/terminal/python/bin/python3
BENCH_TOOL=/opt/strata/terminal/tools/strata_bench.py
BRAIN_URL=http://127.0.0.1:11434
BRAIN_KEY_FILE=/var/lib/jarvis/engine/strata-api-key
# Real patch task for the coding spot-check: a83578b0 "loopd: fail the broker
# wait immediately when no broker URL is configured" — a 6-line single-file fix.
SPOT_COMMIT=a83578b0
SPOT_FILE=cmd/loopd/main.go
CTX=32768                       # one context for both plain and DMTP-5 runs
# ~250 tokens per block; 32 blocks ~ 8K, 127 ~ 32K.  The engine reports the
# real prompt_tokens, so any drift is visible in the summary.
REPS_8K=32
REPS_32K=127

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
  python3 - "$reps" "$url" "$key" "$label" <<'PY'
import sys, json, time, urllib.request
reps, url, key, label = int(sys.argv[1]), sys.argv[2], sys.argv[3], sys.argv[4]
block = ("Strata keeps the experts it is using on the GPU and caches the rest "
         "across system RAM, so a split pack is sized for VRAM plus RAM rather "
         "than VRAM alone. " * 6)
text = block * reps
body = {"model": "nano", "stream": True, "temperature": 0, "max_tokens": 4,
        "messages": [{"role": "user", "content": text}]}
req = urllib.request.Request(url.rstrip("/") + "/v1/chat/completions",
    data=json.dumps(body).encode(),
    headers={"Content-Type": "application/json", "Authorization": "Bearer " + key})
t0 = time.time(); first = None; timings = None; usage = None
with urllib.request.urlopen(req, timeout=900) as r:
    for raw in r:
        line = raw.decode().strip()
        if not line.startswith("data:"):
            continue
        payload = line[5:].strip()
        if payload == "[DONE]":
            break
        try:
            j = json.loads(payload)
        except Exception:
            continue
        if j.get("timings"):
            timings = j["timings"]
        if j.get("usage"):
            usage = j["usage"]
        if first is None:
            first = time.time() - t0
pt = (usage or {}).get("prompt_tokens")
pps = (timings or {}).get("prompt_per_second")
ttft = round(first, 2) if first else None
print(f"PROBE {label}: prompt_tokens={pt} prompt_per_second={pps} ttft_s={ttft}")
PY
}

start_nano() { # start_nano <off|mtp>  ->  sets NANO_KEY
  local drafting=$1
  NANO_KEY=$(openssl rand -hex 16)
  docker rm -f "$NAME" >/dev/null 2>&1 || true
  log "starting $NAME (DRAFTING=$drafting, ctx=$CTX) on 127.0.0.1:$HOST_PORT"
  docker run -d --name "$NAME" --gpus all \
    -e NVIDIA_VISIBLE_DEVICES=all \
    -e FAMILY=nemochonk -e MODEL=Compact -e CONTEXT="$CTX" \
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
  note ""
  note "### coding spot-check on $label — $SPOT_FILE @ $SPOT_COMMIT~1"
  python3 - "$url" "$key" "$SPOT_FILE" <<PY > "$RESULTS/spot-$label.raw"
import sys, json, urllib.request
url, key, path = sys.argv[1], sys.argv[2], sys.argv[3]
before = open("$RESULTS/spot-$label.before").read()
intent = open("$RESULTS/spot-$label.intent").read()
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

phase_nano() {
  if brain_up; then
    log "ERROR: the brain is UP on $BRAIN_URL — this bench needs the 4090 free."
    log "Open a swap window first (owner). Aborting; nothing was started."
    exit 1
  fi
  note "# Mistral 5 Nano Compact — RTX 4090 bench ($(date -u +%F))"
  note ""
  note "Container $IMAGE, FAMILY=nemochonk MODEL=Compact, ctx=$CTX, PARALLEL=1, vision off."
  bench_container plain off
  bench_container dmtp5 mtp
  # spot-check on the DMTP-5 container (the fast, drafting-on config)
  start_nano mtp
  git show "$SPOT_COMMIT~1:$SPOT_FILE" > "$RESULTS/spot-nano-dmtp5.before"
  git log -1 --format=%B "$SPOT_COMMIT" | head -10 > "$RESULTS/spot-nano-dmtp5.intent"
  spot_check nano-dmtp5 "http://127.0.0.1:$HOST_PORT" "$NANO_KEY"
  docker rm -f "$NAME" >/dev/null 2>&1 || true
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
  *)     echo "usage: $0 [nano|brain|all]" >&2; exit 2 ;;
esac
log "done — summary: $SUMMARY"