#!/usr/bin/env bash
# Bench Nemotron Cascade-3 30B-A3B on the RTX 4090 with llama.cpp (Strata
# cannot load nemotron_h_moe). Run by jarvis-benchrun (recipe cascade3):
# `run` needs the brain already out. Phases: preflight | run.
set -euo pipefail

GGUF=${GGUF:-/opt/jarvis-igpu/models/cascade-3/cascade-3-Q4_0-experts-Q8_0.gguf}
BIN=${BIN:-/opt/jarvis-igpu/bin}
RESULTS=${RESULTS:-/var/tmp/cascade-bench-results}
CTX=${CTX:-65536}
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
  [ -n "$SERVER_PID" ] && kill "$SERVER_PID" 2>/dev/null && wait "$SERVER_PID" 2>/dev/null
  SERVER_PID=""
}
trap stop_server EXIT

start_server() { # start_server <ctx>
  "$BIN/llama-server" -m "$GGUF" --host 127.0.0.1 --port "$HOST_PORT" \
    -dev "$DEVICE" -ngl 99 --ctx-size "$1" --parallel 1 --jinja \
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

  # The brain's rounds pass 58K tokens, so try a long context first.
  if ! start_server "$CTX"; then
    log "no load at ctx $CTX — trying 32768"
    CTX=32768
    start_server "$CTX"
  fi
  metric context "$CTX" tokens
  metric vram_used "$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits | head -1)" MiB
  probe 32 8K "http://127.0.0.1:$HOST_PORT" none | tee -a "$SUMMARY"
  if [ "$CTX" -gt 32768 ]; then
    probe 127 32K "http://127.0.0.1:$HOST_PORT" none | tee -a "$SUMMARY"
  fi
  coding_battery cascade "http://127.0.0.1:$HOST_PORT" none
  [ -f "$RESULTS/coding-cascade.json" ] || { log "ERROR: no coding results"; exit 1; }
}

case "${1:-}" in
  preflight) preflight ;;
  run) run ;;
  *) echo "usage: $0 preflight|run" >&2; exit 2 ;;
esac
