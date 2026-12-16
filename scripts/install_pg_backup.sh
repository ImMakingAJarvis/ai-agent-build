#!/usr/bin/env bash
# install_pg_backup.sh — install the nightly pg_dump and the monthly restore
# drill (pgq-5).
#
# Installs scripts/jarvis-pg-backup and scripts/jarvis-pg-restore-drill to
# /usr/local/bin, the four jarvis-pg-* units to /etc/systemd/system, makes
# sure the local backup dir exists (agent-owned), daemon-reloads, and
# enables both timers (jarvis-pg-backup.timer nightly 03:30,
# jarvis-pg-restore-drill.timer monthly, both Persistent). Idempotent.
#
# Undo: sudo systemctl disable --now jarvis-pg-backup.timer \
#       jarvis-pg-restore-drill.timer
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system
LOCAL_DIR=/var/lib/jarvis/backups/jarvis-db

cd "$REPO_ROOT"

echo "==> Installing jarvis-pg-backup / jarvis-pg-restore-drill"
sudo install -m 0755 -o root -g root scripts/jarvis-pg-backup "$BIN_DIR/jarvis-pg-backup"
sudo install -m 0755 -o root -g root scripts/jarvis-pg-restore-drill "$BIN_DIR/jarvis-pg-restore-drill"

echo "==> Installing units"
for u in jarvis-pg-backup.service jarvis-pg-backup.timer \
         jarvis-pg-restore-drill.service jarvis-pg-restore-drill.timer; do
  sudo install -m 0644 -o root -g root "systemd/$u" "$SYSTEMD_DIR/$u"
done

echo "==> Ensuring local backup dir"
sudo mkdir -p "$LOCAL_DIR"
sudo chown agent:agent "$LOCAL_DIR"

sudo systemctl daemon-reload
sudo systemctl enable --now jarvis-pg-backup.timer jarvis-pg-restore-drill.timer

echo "==> Done. Timers:"
systemctl list-timers 'jarvis-pg-*' --no-pager | head -5
echo "Run by hand:    jarvis-pg-backup && jarvis-pg-restore-drill"
echo "Check the log:  journalctl -u jarvis-pg-backup.service -n 20"