#!/usr/bin/env bash
# install_modelfetch.sh — install jarvis-modelfetch and its service (boot + now).
# Inhibit: touch /var/lib/jarvis/modelfetch.disabled
set -euo pipefail
cd "$(cd "$(dirname "$0")/.." && pwd)"
sudo install -m 755 scripts/jarvis-modelfetch /usr/local/bin/jarvis-modelfetch
sudo cp systemd/jarvis-modelfetch.service /etc/systemd/system/
sudo install -d -o agent -g agent /home/agent/.local/state/jarvis /home/agent/.local/share/jarvis
sudo systemctl daemon-reload
sudo systemctl enable jarvis-modelfetch
if [[ -f /var/lib/jarvis/modelfetch.disabled ]]; then
  echo "modelfetch.disabled exists; not starting"
  exit 0
fi
sudo systemctl restart jarvis-modelfetch
sleep 2
systemctl is-active jarvis-modelfetch
