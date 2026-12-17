#!/usr/bin/env bash
# install_docker_prune.sh — install the 6-hourly Docker prune.
# Same pattern as scripts/install_worktree_prune.sh.
#
# Undo: sudo systemctl disable --now jarvis-docker-prune.timer
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system

cd "$REPO_ROOT"

echo "==> Installing jarvis-docker-prune"
sudo install -m 0755 -o root -g root scripts/jarvis-docker-prune "$BIN_DIR/jarvis-docker-prune"

echo "==> Installing units"
sudo install -m 0644 -o root -g root systemd/jarvis-docker-prune.service "$SYSTEMD_DIR/jarvis-docker-prune.service"
sudo install -m 0644 -o root -g root systemd/jarvis-docker-prune.timer "$SYSTEMD_DIR/jarvis-docker-prune.timer"

sudo systemctl daemon-reload
sudo systemctl enable --now jarvis-docker-prune.timer

echo "==> Done. Timer state:"
systemctl list-timers 'jarvis-docker-prune*' --no-pager | head -3
echo "Dry run:  sudo systemctl start --no-block jarvis-docker-prune.service   (set DRY=1 in the unit first)"
echo "Log:      journalctl -u jarvis-docker-prune.service -n 20"
