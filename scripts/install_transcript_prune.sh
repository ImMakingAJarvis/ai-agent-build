#!/usr/bin/env bash
# install_transcript_prune.sh — install the nightly transcript prune (PR #629).
# Same pattern as scripts/install_worktree_prune.sh.
#
# PR #629 shipped scripts/jarvis-transcript-prune and the
# jarvis-transcript-prune.service/.timer units, but no installer — so the
# timer was never enabled on the box. This installs the binary to
# /usr/local/bin plus the two units, then enables the 03:30 timer.
#
# The prune deletes .jsonl/.jsonl.zst files older than TRANSCRIPT_KEEP_DAYS
# (default 30) from /var/lib/jarvis/transcripts — see the script header.
#
# Undo: sudo systemctl disable --now jarvis-transcript-prune.timer
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system

cd "$REPO_ROOT"

echo "==> Installing jarvis-transcript-prune"
sudo install -m 0755 -o root -g root scripts/jarvis-transcript-prune "$BIN_DIR/jarvis-transcript-prune"

echo "==> Installing units"
sudo install -m 0644 -o root -g root systemd/jarvis-transcript-prune.service "$SYSTEMD_DIR/jarvis-transcript-prune.service"
sudo install -m 0644 -o root -g root systemd/jarvis-transcript-prune.timer "$SYSTEMD_DIR/jarvis-transcript-prune.timer"

sudo systemctl daemon-reload
sudo systemctl enable --now jarvis-transcript-prune.timer

echo "==> Done. Timer state:"
systemctl list-timers 'jarvis-transcript-prune*' --no-pager | head -3
echo "Dry-run (deletes nothing):  JARVIS_TRANSCRIPT_DIR=/var/lib/jarvis/transcripts /usr/local/bin/jarvis-transcript-prune --dry-run"
echo "Run for real now:           sudo systemctl start jarvis-transcript-prune.service"
echo "Check the log:              journalctl -u jarvis-transcript-prune.service -n 20"