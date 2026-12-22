#!/usr/bin/env bash
# install_benchrun.sh — install jarvis-benchrun and its service (boot + now).
# Inhibit: touch /var/lib/jarvis/benchrun.disabled
set -euo pipefail
cd "$(cd "$(dirname "$0")/.." && pwd)"
sudo install -m 755 scripts/jarvis-benchrun /usr/local/bin/jarvis-benchrun
sudo install -m 755 scripts/jarvis-swap /usr/local/bin/jarvis-swap
sudo cp systemd/jarvis-benchrun.service /etc/systemd/system/
sudo mkdir -p /home/agent/.local/state/jarvis /home/agent/.local/share/jarvis
sudo chown agent:agent /home/agent/.local/state/jarvis /home/agent/.local/share/jarvis
sudo systemctl daemon-reload
sudo systemctl enable jarvis-benchrun
if [[ -f /var/lib/jarvis/benchrun.disabled ]]; then
  echo "benchrun.disabled exists; not starting"
  exit 0
fi
sudo systemctl restart jarvis-benchrun
sleep 2
systemctl is-active jarvis-benchrun
