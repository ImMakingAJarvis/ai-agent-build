#!/usr/bin/env bash
# install_benchrun.sh — install jarvis-benchrun and its service (boot + now).
# Inhibit: touch /var/lib/jarvis/benchrun.disabled
set -euo pipefail
cd "$(cd "$(dirname "$0")/.." && pwd)"
# The unit this installs names this checkout (BENCHRUN_REPO). A stale feature
# branch has no bench/recipes, and the runner would then find nothing to run —
# fail here instead of installing a service pointed at an empty directory.
if [[ ! -d bench/recipes ]]; then
  echo "error: $PWD has no bench/recipes; install from a checkout at origin/main (e.g. /home/agent/deploy/ai-agent-build)" >&2
  exit 1
fi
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
