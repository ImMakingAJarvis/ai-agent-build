#!/usr/bin/env bash
# install_worktree_prune.sh — install the weekly worktree sweep (J6).
# Same pattern as scripts/install_resourced.sh.
#
# Installs scripts/jarvis-worktree-prune to /usr/local/bin plus the
# jarvis-worktree-prune.service/.timer units, then enables the timer.
# The sweep releases only per-job trees whose job is done/failed, idle
# >48h and clean — see the script header for the gates.
#
# Undo: sudo systemctl disable --now jarvis-worktree-prune.timer
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system

cd "$REPO_ROOT"

echo "==> Installing jarvis-worktree-prune"
sudo install -m 0755 -o root -g root scripts/jarvis-worktree-prune "$BIN_DIR/jarvis-worktree-prune"

echo "==> Installing units"
sudo install -m 0644 -o root -g root systemd/jarvis-worktree-prune.service "$SYSTEMD_DIR/jarvis-worktree-prune.service"
sudo install -m 0644 -o root -g root systemd/jarvis-worktree-prune.timer "$SYSTEMD_DIR/jarvis-worktree-prune.timer"

sudo systemctl daemon-reload
sudo systemctl enable --now jarvis-worktree-prune.timer

echo "==> Done. Timer state:"
systemctl list-timers 'jarvis-worktree-prune*' --no-pager | head -3
echo "Run a manual dry-run:  sudo systemctl start --no-block jarvis-worktree-prune.service"
echo "Check the log:         journalctl -u jarvis-worktree-prune.service -n 20"