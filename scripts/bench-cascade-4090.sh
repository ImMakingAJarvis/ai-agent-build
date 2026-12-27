#!/usr/bin/env bash
# Bench Nemotron Cascade-3 30B-A3B on the RTX 4090 with llama.cpp (Strata
# cannot load nemotron_h_moe). Run by jarvis-benchrun (recipe cascade3):
# `run` needs the brain already out. Phases: preflight | run.
set -euo pipefail

GGUF=${GGUF:-/opt/jarvis-igpu/models/cascade-3/cascade-3-Q4_0-experts-Q8_0.gguf}
BIN=${BIN:-/opt/jarvis-igpu/bin}
RESULTS=${RESULTS:-/var/tmp/cascade-bench-results}
HOST_PORT=11437
BRAIN_URL=http://127.0.0.1:11434
BATTERY=bench/coding/run_exercises.py
BATTERY_CHECKS=86

REPO_ROOT=$(git rev-parse --show-toplevel)
cd "$REPO_ROOT"
mkdir -p "$RESULTS"
SUMMARY="$RESULTS/summary.md"

log()  { printf '%s %s\n' "$(date +%H:%M:%S)" "$*"; }
note() { printf '%s\n' "$*" | tee -a "$SUMMARY"; }
. "$REPO_ROOT/scripts/bench-lib.sh"

metric() { # metric <name> <value> <unit>
  printf '{"name":"%s","value":%s,"unit":"%s"}\n' "$1" "$2" "$3" >> "$RESULTS/metrics.jsonl"
}

# The Vulkan name of the NVIDIA card (the build also lists the iGPU).
nvidia_device() {
  "$BIN/llama-server" --list-devices 2>/dev/null | awk '/NVIDIA/ {sub(":", "", $1); print $1; exit}'
}

preflight() {
  local fails=0
  [ -r "$GGUF" ] || { log "MISS model file $GGUF"; fails=1; }
  [ -x "$BIN/llama-server" ] || { log "MISS $BIN/llama-server"; fails=1; }
  [ -n "$(nvidia_device)" ] || { log "MISS llama.cpp does not list an NVIDIA device"; fails=1; }
  if ss -ltn | grep -q ":$HOST_PORT "; then log "MISS port $HOST_PORT is taken"; fails=1; fi
  return "$fails"
}

SERVER_PID=""
stop_server() {
  if [ -n "$SERVER_PID" ]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true # 143: we killed it
  fi
  SERVER_PID=""
}
trap stop_server EXIT

start_server() { # start_server <ctx>
  live_step "Loading the model (context $1)"
  "$BIN/llama-server" -m "$GGUF" --host 127.0.0.1 --port "$HOST_PORT" \
    -dev "$DEVICE" -ngl 99 --ctx-size "$1" --parallel 1 --jinja \
    -fit off -fa on -ctk q8_0 -ctv q8_0 \
    > "$RESULTS/llama-server-$1.log" 2>&1 &
  SERVER_PID=$!
  local i
  for i in $(seq 1 120); do
    curl -sf -m 5 "http://127.0.0.1:$HOST_PORT/health" >/dev/null 2>&1 && return 0
    kill -0 "$SERVER_PID" 2>/dev/null || break
    sleep 5
  done
  tail -20 "$RESULTS/llama-server-$1.log"
  stop_server
  return 1
}

run() {
  preflight || exit 1
  if curl -sf -m 5 "$BRAIN_URL/health" >/dev/null 2>&1; then
    log "ERROR: the brain is up — this needs the 4090 free"; exit 1
  fi
  DEVICE=$(nvidia_device)
  note "# Cascade-3 30B-A3B Q4_0/experts Q8_0 — RTX 4090, llama.cpp Vulkan ($(date -u +%F))"

  local ctx k
  for ctx in $CONTEXTS; do
    k="$((ctx / 1024))K"
    # No smaller fallback: a window that will not load is a failed run.
    start_server "$ctx" || { log "ERROR: no load at $k"; exit 1; }
    note ""
    note "## $k context"
    metric "cascade-$k.vram_used" "$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits | head -1)" MiB
    probes "cascade-$k" "http://127.0.0.1:$HOST_PORT" none "$ctx"
    coding_battery "cascade-$k" "http://127.0.0.1:$HOST_PORT" none
    [ -f "$RESULTS/coding-cascade-$k.json" ] || { log "ERROR: no coding results at $k"; exit 1; }
    stop_server
  done
}

case "${1:-}" in
  preflight) preflight ;;
  run) run ;;
  *) echo "usage: $0 preflight|run" >&2; exit 2 ;;
esac
