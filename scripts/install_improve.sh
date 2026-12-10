#!/usr/bin/env bash
# install_improve.sh — install the idle-time improve loop (docs/improve-loop.md).
#
# Same pattern as scripts/install_think.sh (system units, User=agent,
# atomic copies). The unit runs the script straight from the repo tree,
# so a re-run of this installer is also the "script update" path.
#
# Undo:  sudo systemctl disable --now jarvis-improve-topup.timer
# Status: systemctl list-timers 'jarvis-improve*'; journalctl -u jarvis-improve-topup
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SYSTEMD_DIR=/etc/systemd/system

cd "$REPO_ROOT"

echo "==> Syntax-checking the scripts"
python3 -m py_compile scripts/improve_topup.py

echo "==> Installing systemd units"
for u in jarvis-improve-topup.service jarvis-improve-topup.timer; do
  sudo cp "systemd/$u" "$SYSTEMD_DIR/$u.tmp"
  sudo mv -f "$SYSTEMD_DIR/$u.tmp" "$SYSTEMD_DIR/$u"
done

sudo systemctl daemon-reload

echo "==> Enabling the timer"
sudo systemctl enable --now jarvis-improve-topup.timer

echo "==> State"
systemctl list-timers 'jarvis-improve*' --no-pager || true
echo "done — the improve queue activates on the next top-up tick (15 min)."