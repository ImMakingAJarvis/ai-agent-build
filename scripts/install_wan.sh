#!/usr/bin/env bash
# Install the Wan 2.2 TI2V-5B diffusers weights at an immutable revision.
#
#   scripts/install_wan.sh             # fetch if absent or at another revision
#   scripts/install_wan.sh --check     # check the pinned revision, without downloading
#   MODELS_ROOT=<dir> scripts/install_wan.sh
set -euo pipefail

MODELS_ROOT=${MODELS_ROOT:-/mnt/data2t/models}
# Current main of Wan-AI/Wan2.2-TI2V-5B-Diffusers, resolved from the Hub
# (never track the moving main branch).
WAN_REV=b8fff7315c768468a5333511427288870b2e9635
MODEL_DIR="$MODELS_ROOT/Wan2.2-TI2V-5B-Diffusers"
REVISION_FILE="$MODEL_DIR/REVISION"
REQUIREMENTS_FILE="$MODEL_DIR/requirements.txt"

if [[ ${1:-} == "--check" ]]; then
  if [[ -f "$REVISION_FILE" ]] && [[ $(<"$REVISION_FILE") == "$WAN_REV" ]]; then
    echo "==> Wan 2.2 TI2V-5B is installed at $WAN_REV"
    exit 0
  fi
  echo "==> Wan 2.2 TI2V-5B is not installed at $WAN_REV"
  exit 1
fi

if [[ $# -ne 0 ]]; then
  echo "usage: $0 [--check]" >&2
  exit 2
fi

if [[ -f "$REVISION_FILE" ]] && [[ $(<"$REVISION_FILE") == "$WAN_REV" ]]; then
  echo "==> Weights already present at $WAN_REV; skipping download"
  exit 0
fi

mkdir -p "$MODEL_DIR"
echo "==> Downloading Wan-AI/Wan2.2-TI2V-5B-Diffusers at $WAN_REV -> $MODEL_DIR"
huggingface-cli download Wan-AI/Wan2.2-TI2V-5B-Diffusers \
  --revision "$WAN_REV" --local-dir "$MODELS_ROOT/Wan2.2-TI2V-5B-Diffusers"
printf '%s\n' "$WAN_REV" >"$REVISION_FILE"
printf '%s\n' 'diffusers' 'torch==2.9.1+cu128' >"$REQUIREMENTS_FILE"
echo "==> Done; wrote $REVISION_FILE and $REQUIREMENTS_FILE"
