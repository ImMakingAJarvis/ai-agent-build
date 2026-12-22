#!/usr/bin/env bash
# install_helper: deploy the jarvis-helper CLI + setup context, and make
# the iGPU engine container always-on.
#
#   install_helper.sh    deploy CLI + context, start jarvis-engine-igpu
#
# Re-run after editing scripts/jarvis-helper or
# scripts/jarvis-helper-context.md.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

echo "==> Installing jarvis-helper CLI"
sudo install -m 755 "$REPO_ROOT/scripts/jarvis-helper" /usr/local/bin/jarvis-helper

echo "==> Installing setup context"
sudo install -d /opt/jarvis-helper
sudo install -m 644 "$REPO_ROOT/scripts/jarvis-helper-context.md" /opt/jarvis-helper/context.md

echo "==> Ensuring iGPU engine model is present"
# The file the engine loads is named by the compose `command:` (-m), not
# by the legacy /opt/jarvis-igpu/models/jarvis-igpu.gguf alias — check
# what compose actually points at.
MODEL_PATH="$(awk '/^  engine-igpu:/{f=1;next} f&&/^  [A-Za-z0-9_-]+:/{exit} f' \
  "$REPO_ROOT/docker-compose.yml" \
  | grep -oE '/opt/jarvis-igpu/models/[A-Za-z0-9._+-]+\.gguf' | head -1)"
if [[ -z "$MODEL_PATH" ]]; then
  echo "    WARNING: could not find -m in the engine-igpu compose command"
elif [[ -s "$MODEL_PATH" ]]; then
  echo "    compose loads $MODEL_PATH (present)"
else
  echo "    MISSING: compose loads $MODEL_PATH"
  echo "    (current pick: Qwen3.5-4B UD-Q4_K_XL, ~2.9 GB — see specs/engine-igpu.md)"
fi

echo "==> Starting jarvis-engine-igpu (always-on container)"
# Same project/flags as jarvis-stack.service at boot, so this manages the
# existing stack's container instead of creating a second project.
(cd "$REPO_ROOT" && sudo docker compose -p ai-agent-build \
  -f "$REPO_ROOT/docker-compose.yml" up -d engine-igpu)

echo "==> Health"
for _ in $(seq 1 30); do
  if curl -s --max-time 3 http://127.0.0.1:11435/health 2>/dev/null | grep -q ok; then
    echo "    engine is up on 127.0.0.1:11435"
    break
  fi
  sleep 2
done

jarvis-helper --status
