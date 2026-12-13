#!/usr/bin/env bash
# Start the VoiceChat server on the converted bundle. The bundle is made
# outside a window (specs/voicechat.md, "Deploy"); a window must never
# spend its time converting, so a missing bundle is a hard error.
set -euo pipefail
BUNDLE="${VOICECHAT_BUNDLE:-/root/.cache/huggingface/voicechat-q4km}"
if [[ ! -d "$BUNDLE" ]]; then
  echo "voicechat: bundle $BUNDLE missing — prefetch + convert first (specs/voicechat.md, Deploy)" >&2
  exit 1
fi
exec nemo-speech serve --model "$BUNDLE" --host 0.0.0.0 --port 8125 ${VOICECHAT_ARGS:-}
