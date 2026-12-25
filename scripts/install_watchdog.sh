#!/usr/bin/env bash
# install_watchdog.sh — install jarvis-watchdog.service so the stack failsafe
# starts on boot. Same pattern as scripts/install_agent_run.sh.
#
# Inhibit without disable:  touch /var/lib/jarvis/jarvis-watchdog.disabled
# Undo:                     rm /var/lib/jarvis/jarvis-watchdog.disabled && sudo systemctl start jarvis-watchdog
# Also:                     sudo systemctl disable --now jarvis-watchdog
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system
NOTES_DIR=/var/lib/jarvis

cd "$REPO_ROOT"

echo "==> Installing jarvis-watchdog script atomically"
sudo cp "$REPO_ROOT/scripts/jarvis-watchdog" "$BIN_DIR/jarvis-watchdog.tmp"
sudo mv -f "$BIN_DIR/jarvis-watchdog.tmp" "$BIN_DIR/jarvis-watchdog"
sudo chmod 755 "$BIN_DIR/jarvis-watchdog"

echo "==> Notes/inhibit dir (agent owns, nathan can touch the disable file)"
sudo mkdir -p "$NOTES_DIR"
sudo chown agent:nathan "$NOTES_DIR"
sudo chmod 2775 "$NOTES_DIR"

echo "==> Installing systemd unit"
sudo cp systemd/jarvis-watchdog.service "$SYSTEMD_DIR/jarvis-watchdog.service"
sudo systemctl daemon-reload
sudo systemctl enable jarvis-watchdog

if [[ -f "$NOTES_DIR/jarvis-watchdog.disabled" ]]; then
  echo "==> $NOTES_DIR/jarvis-watchdog.disabled exists; not starting"
  exit 0
fi
# Restart, not start-behind-a-running-guard: `systemctl start` is a no-op on
# a running unit, and the old guard exited here whenever a watchdog was
# already running — so re-installing after a code update installed the new
# script but left the OLD jarvis-watchdog serving until someone restarted it
# by hand (the spec's Deploy line carried that manual restart as a
# workaround; same class of bug as #821, fixed for github-bridge in PR #876).
# `systemctl restart` applies the script installed above whether the unit is
# active or not and never starts a second copy — systemd owns the unit.
# Restarting mid-flight is safe: all watchdog state (hourly restart caps,
# escalation markers, log offsets, maintenance windows) lives in files under
# ~/.local/state/jarvis/watchdog/.
echo "==> Restarting jarvis-watchdog (applies the script installed above)"
sudo systemctl restart jarvis-watchdog
sleep 2
if systemctl is-active --quiet jarvis-watchdog; then
  echo "==> jarvis-watchdog is active"
else
  echo "==> ERROR: jarvis-watchdog failed to start" >&2
  journalctl -u jarvis-watchdog --no-pager -n 30 >&2 || true
  exit 1
fi
