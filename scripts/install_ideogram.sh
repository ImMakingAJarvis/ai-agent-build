#!/usr/bin/env bash
# Download the Ideogram 4.6 Dev fp8 weights — the art service's image
# editor ("model": "ideogram"), lazy-loaded on the first request for it.
#
#   scripts/install_ideogram.sh                    # fetch if absent
#   ART_IDEOGRAM_REPO=<repo> scripts/install_ideogram.sh   # e.g. the nf4 repo
#   ART_IDEOGRAM_DIR=<dir> scripts/install_ideogram.sh     # override the target
#
# The repo is gated: accept the licence ("Ideogram 4.6 Non-Commercial") on
# https://huggingface.co/ideogram-ai/Ideogram-4.6-dev-fp8 with the account
# whose token this box uses (hf auth login), or the download fails with
# 401/GatedRepoError. Each variant (bf16/fp8/nf4) has its own gate.
# ~18 GB: the magic-prompt LoRA (2.9 GB) is skipped — the service sends
# prompts as written.
set -euo pipefail

# Model storage is the 2 TB drive (/mnt/data2t/models, agent-owned).
MODELS=/mnt/data2t/models
MODEL_REPO="${ART_IDEOGRAM_REPO:-ideogram-ai/Ideogram-4.6-dev-fp8}"
IDEOGRAM_DIR="${ART_IDEOGRAM_DIR:-$MODELS/ideogram-4.6-dev-fp8}"

if [[ -f "$IDEOGRAM_DIR/vae/diffusion_pytorch_model.safetensors" ]]; then
  echo "==> Weights already present in $IDEOGRAM_DIR; skipping download"
  exit 0
fi

echo "==> Downloading $MODEL_REPO -> $IDEOGRAM_DIR"
python3 - "$MODEL_REPO" "$IDEOGRAM_DIR" <<'PY'
import sys

from huggingface_hub import snapshot_download

path = snapshot_download(
    repo_id=sys.argv[1],
    local_dir=sys.argv[2],
    ignore_patterns=["magic_prompt_lora/*"],
)
print("downloaded to", path)
PY
echo "==> Done; the art service loads it on the first \"model\": \"ideogram\" request"
