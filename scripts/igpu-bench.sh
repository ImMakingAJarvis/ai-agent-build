#!/usr/bin/env bash
# igpu-bench: benchmark the Ryzen iGPU (Vulkan) as a model handler.
#
# Compares prompt-processing and token-generation speed of a model on:
#   iGPU  (Radeon graphics in the Ryzen 7 7800X3D, RADV Vulkan)
#   CPU   (no offload)
#   GTX   (RTX 4090 via the same Vulkan build, for reference)
#
# Usage:
#   scripts/igpu-bench.sh [path/to/model.gguf]...
#
# With no arguments it uses the local Ollama models llama3.2:1b and
# qwen2.5:7b (their GGUF blobs are copied from the Ollama store, no
# download needed).
#
# Environment:
#   DEVS   space-separated device list, default "$AMD_DEV none $NVIDIA_DEV"
#          (an empty entry is skipped, so DEVS="Vulkan1 none" benches the
#          iGPU and the CPU only — use that when the brain holds the 4090's
#          VRAM and a Vulkan0 run would fail to allocate)
#   REPS   repeats per test, default 3
#   PP/TG  prompt and generation length, default 512/512
#   THREADS CPU-row thread count, default the build's (-t 8); the box has
#          16 threads, so CPU rows here are usually run with THREADS=16
#
# Prereqs: a Vulkan-enabled llama.cpp build. If
# /opt/jarvis-igpu/bin/llama-bench does not exist, run
#   scripts/install_igpu_engine.sh --build-only
# first. The calling user needs to be in the video and render groups
# (install_igpu_engine.sh does this).
set -uo pipefail

BIN="${BIN:-/opt/jarvis-igpu/bin/llama-bench}"
OLLAMA_BLOBS=/usr/share/ollama/.ollama/models/blobs
OLLAMA_MANIFESTS=/usr/share/ollama/.ollama/models/manifests/registry.ollama.ai/library
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

[[ -x "$BIN" ]] || { echo "llama-bench not found at $BIN (run scripts/install_igpu_engine.sh --build-only)" >&2; exit 1; }

# model path may be a file path or an ollama name like llama3.2:1b
resolve_model() {
  local name="$1"
  # Hardlink when $WORK is on the same filesystem: a multi-GB GGUF must
  # not be duplicated (and /tmp is tmpfs here, so a copy costs RAM).
  if [[ -f "$name" ]]; then
    ln "$name" "$WORK/" 2>/dev/null || cp "$name" "$WORK/"
    echo "$WORK/$(basename "$name")"; return
  fi
  local manifest="$OLLAMA_MANIFESTS/${name%%:*}/${name##*:}"
  [[ -f "$manifest" ]] || { echo "model '$name': no file and no local Ollama manifest at $manifest" >&2; return 1; }
  local digest
  digest=$(python3 -c "
import json
d = json.load(open('$manifest'))
print(max(d['layers'], key=lambda l: l['size'])['digest'].replace('sha256:', 'sha256-'))")
  [[ -f "$OLLAMA_BLOBS/$digest" ]] || { echo "model '$name': blob $digest not in Ollama store" >&2; return 1; }
  cp "$OLLAMA_BLOBS/$digest" "$WORK/$(echo "$name" | tr ':' '-').gguf"
  echo "$WORK/$(echo "$name" | tr ':' '-').gguf"
}

# Device names: order comes from '$BIN --list-devices' (Vulkan0 = 4090,
# Vulkan1 = iGPU on this machine).
AMD_DEV="${AMD_DEV:-Vulkan1}"
NVIDIA_DEV="${NVIDIA_DEV:-Vulkan0}"

[[ $# -gt 0 ]] || set -- llama3.2:1b qwen2.5:7b
models=()
for m in "$@"; do
  path=$(resolve_model "$m") || exit 1
  models+=("$path")
done

DEVS="${DEVS:-$AMD_DEV none $NVIDIA_DEV}"
REPS="${REPS:-3}"
PP="${PP:-512}"
TG="${TG:-512}"
THREADS="${THREADS:-}"   # empty = the build's default (-t 8 in 1.1.1-dev)

# GPU runs must not overlap CPU runs: the iGPU reads weights through
# system RAM, so concurrent CPU inference would distort its numbers.
for mode in $DEVS; do
  [[ -n "$mode" ]] || continue
  for m in "${models[@]}"; do
    # Load per run: on a busy box (the brain serving a round, 46
    # containers) the CPU rows are a lower bound, so record it with them.
    echo "=== $(basename "$m") [$mode] $(date '+%F %T') load$(cut -d' ' -f1-3 /proc/loadavg)"
    if [[ "$mode" == "none" ]]; then
      # -ngl 0 alone is not a CPU run any more: the Vulkan backend still
      # reserves compute buffers on *every* visible device, so while the
      # brain holds the 4090 (414 MiB free of 24564) the run dies with
      # ErrorOutOfDeviceMemory before it reaches the CPU. Hiding the Vulkan
      # devices makes it a real CPU-only run. (`-dev CPU` is not accepted
      # by this build; GGML_VK_VISIBLE_DEVICES= is.)
      GGML_VK_VISIBLE_DEVICES= "$BIN" -m "$m" -ngl 0 ${THREADS:+-t "$THREADS"} \
        -p "$PP" -n "$TG" -r "$REPS" 2>&1 | grep -E "model +:|pp$PP|tg$TG" | sed 's/^/  /'
    else
      "$BIN" -m "$m" -dev "$mode" -ngl 99 -p "$PP" -n "$TG" -r "$REPS" 2>&1 \
        | grep -E "model +:|pp$PP|tg$TG" | sed 's/^/  /'
    fi
  done
done
