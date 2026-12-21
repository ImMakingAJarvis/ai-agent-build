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
# The helper serves whatever `-m` in compose names, so read the path from
# the compose file rather than hard-coding a filename — a fixed name here
# goes stale the moment the model changes (specs/engine-igpu.md).
IGPU_MODEL="$(awk '
  /^  engine-igpu:$/ { inblk = 1; next }
  inblk && /^  [A-Za-z0-9_-]+:/ { exit }
  inblk && match($0, /\/opt\/jarvis-igpu\/models\/[^"]+\.gguf/) {
    print substr($0, RSTART, RLENGTH); exit
  }' "$REPO_ROOT/docker-compose.yml")"
if [[ -z "${IGPU_MODEL:-}" ]]; then
  echo "    WARNING: could not read the helper model path from docker-compose.yml"
elif [[ ! -s "$IGPU_MODEL" ]]; then
  echo "    MISSING: $IGPU_MODEL — the file named by engine-igpu.command."
  echo "    Put the GGUF there (or repoint -m), then re-run this script."
  echo "    Note: /opt/jarvis-igpu/models/jarvis-igpu.gguf is a stale symlink;"
  echo "    replacing it changes nothing the container serves."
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
