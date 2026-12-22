#!/usr/bin/env bash
# Bench the brain model (Qwen4-35B-A3B UD-IQ4_XS, Strata) on the RTX 4090 the
# same way as the other recipes: one slot, vision off, 128K and 256K, with and
# without MTP drafting. Run by jarvis-benchrun (recipe qwen4): `run` needs the
# brain already out. Phases: preflight | run.
set -euo pipefail

# Image, family and quant come from the brain's own container, so this always
# measures what the brain is serving (the container exists while stopped).
engine_env() { docker inspect jarvis-engine --format '{{range .Config.Env}}{{println .}}{{end}}' | sed -n "s/^$1=//p"; }
IMAGE=$(docker inspect jarvis-engine --format '{{.Config.Image}}')
FAMILY=$(engine_env FAMILY)
MODEL=$(engine_env MODEL)
KV=$(engine_env KV)
PACK=$FAMILY-$(printf '%s' "$MODEL" | tr '[:upper:]' '[:lower:]')
NAME=jarvis-qwen-bench
HOST_PORT=11437
BRAIN_DATA=${BRAIN_DATA:-/mnt/ssd1t/strata-brain/Strata-data}
RESULTS=${RESULTS:-/var/tmp/qwen-bench-results}
BRAIN_URL=http://127.0.0.1:11434
BATTERY=bench/coding/run_exercises.py
BATTERY_CHECKS=86

REPO_ROOT=$(git rev-parse --show-toplevel)
cd "$REPO_ROOT"
mkdir -p "$RESULTS/ctnr-data"
SUMMARY="$RESULTS/summary.md"

log()  { printf '%s %s\n' "$(date +%H:%M:%S)" "$*"; }
note() { printf '%s\n' "$*" | tee -a "$SUMMARY"; }
. "$REPO_ROOT/scripts/bench-lib.sh"

preflight() {
  local fails=0 d
  docker image inspect "$IMAGE" >/dev/null 2>&1 || { log "MISS image $IMAGE"; fails=1; }
  for d in "models/$FAMILY" "packs/$PACK"; do
    [ -d "$BRAIN_DATA/$d" ] || { log "MISS $BRAIN_DATA/$d"; fails=1; }
  done
  if ss -ltn | grep -q ":$HOST_PORT "; then log "MISS port $HOST_PORT is taken"; fails=1; fi
  return "$fails"
}

stop_server() { docker rm -f "$NAME" >/dev/null 2>&1 || true; }
trap stop_server EXIT

# The brain's weights are mounted read-only and everything else Strata writes
# goes under $RESULTS, so a bench cannot change what the brain starts from.
start_server() { # start_server <off|mtp> <ctx>  ->  sets KEY
  live_step "Loading the model (drafting $1, context $2)"
  KEY=$(openssl rand -hex 16)
  stop_server
  docker run -d --name "$NAME" --gpus all -e NVIDIA_VISIBLE_DEVICES=all \
    -e FAMILY="$FAMILY" -e MODEL="$MODEL" -e CONTEXT="$2" -e KV="$KV" \
    -e VISION=off -e DRAFTING="$1" -e TUNE=skip -e PARALLEL=1 \
    -e PORT=8080 -e API_KEY="$KEY" \
    -v "$RESULTS/ctnr-data":/data \
    -v "$BRAIN_DATA/models":/data/Strata-data/models:ro \
    -v "$BRAIN_DATA/packs":/data/Strata-data/packs:ro \
    --shm-size 16g -p "127.0.0.1:$HOST_PORT:8080" "$IMAGE" >/dev/null
  local i
  for i in $(seq 1 180); do
    curl -sf -m 60 "http://127.0.0.1:$HOST_PORT/v1/chat/completions" \
      -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
      -d '{"model":"qwen","max_tokens":1,"messages":[{"role":"user","content":"ok"}]}' \
      >/dev/null 2>&1 && return 0
    [ -n "$(docker ps -q -f name="^/$NAME$")" ] || break
    sleep 5
  done
  docker logs --tail 30 "$NAME" 2>&1 | tail -30
  return 1
}

run() {
  preflight || exit 1
  if curl -sf -m 5 "$BRAIN_URL/health" >/dev/null 2>&1; then
    log "ERROR: the brain is up — this needs the 4090 free"; exit 1
  fi
  note "# $FAMILY $MODEL — RTX 4090, Strata ($(date -u +%F))"
  local ctx k drafting label url=http://127.0.0.1:$HOST_PORT
  for ctx in $CONTEXTS; do
    k="$((ctx / 1024))K"
    for drafting in off mtp; do
      label="plain-$k"; [ "$drafting" = mtp ] && label="mtp-$k"
      start_server "$drafting" "$ctx" || { log "ERROR: no load at $label"; exit 1; }
      note ""
      note "## $label"
      printf '{"name":"%s.vram_used","value":%s,"unit":"MiB"}\n' "$label" \
        "$(nvidia-smi --query-gpu=memory.used --format=csv,noheader,nounits | head -1)" \
        >> "$RESULTS/metrics.jsonl"
      probes "$label" "$url" "$KEY" "$ctx"
    done
    # Coding with drafting on, as the brain is served.
    coding_battery "mtp-$k" "$url/v1" "$KEY"
    [ -f "$RESULTS/coding-mtp-$k.json" ] || { log "ERROR: no coding results at $k"; exit 1; }
    stop_server
  done
}

case "${1:-}" in
  preflight) preflight ;;
  run) run ;;
  *) echo "usage: $0 preflight|run" >&2; exit 2 ;;
esac
