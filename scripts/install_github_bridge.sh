#!/bin/bash
set -euo pipefail

# Install the GitHub webhook bridge and repo-refresh listener for
# event-driven mainline store refreshes. The 5-minute timer stays as a
# safety net until a real webhook delivery is proven (see specs).

echo "=== GitHub event-driven repo refresh installer ==="
echo

# Build binaries
echo "Building github-bridge and repo-refresh-listener..."
go build -o /tmp/github-bridge ./cmd/github-bridge
go build -o /tmp/repo-refresh-listener ./cmd/repo-refresh-listener

# Install binaries
echo "Installing binaries..."
sudo install -m 755 /tmp/github-bridge /usr/local/bin/github-bridge
sudo install -m 755 /tmp/repo-refresh-listener /usr/local/bin/repo-refresh-listener

# Install systemd units
echo "Installing systemd units..."
sudo install -m 644 systemd/github-bridge.service /etc/systemd/system/github-bridge.service
sudo install -m 644 systemd/repo-refresh-listener.service /etc/systemd/system/repo-refresh-listener.service

# Reload systemd
echo "Reloading systemd..."
sudo systemctl daemon-reload

# Create webhook secret if it doesn't exist
SECRET_FILE="/home/agent/.config/jarvis/github-webhook-secret"
if [ ! -f "$SECRET_FILE" ]; then
    echo "Creating webhook secret..."
    mkdir -p "$(dirname "$SECRET_FILE")"
    openssl rand -hex 32 > "$SECRET_FILE"
    chmod 600 "$SECRET_FILE"
    echo "Secret written to $SECRET_FILE"
fi
echo
echo "NOTE: the GitHub webhook leg is RETIRED — owner decision 2026-12-21"
echo "(\"we're not opening our system\"): do NOT register a hook for this"
echo "repo and do NOT expose port 8103. The bridge keeps running for"
echo "local/LAN event sources; repo refresh runs on"
echo "jarvis-repo-refresh.timer (5 min) only."
echo

# Enable and restart services. Restart, not start: `systemctl start` is a
# no-op on a running unit, so re-installing a new binary with `start` leaves
# the old process running — the #821 reconnect fix sat installed-but-inactive
# for 12 h that way on 2026-12-21 until a manual restart on 2026-12-22.
echo "Enabling and restarting services..."
sudo systemctl enable github-bridge.service
sudo systemctl enable repo-refresh-listener.service
sudo systemctl restart github-bridge.service
sudo systemctl restart repo-refresh-listener.service

# Check status
echo
echo "=== Service status ==="
systemctl status github-bridge.service --no-pager -l | head -10
echo
systemctl status repo-refresh-listener.service --no-pager -l | head -10

# Verify the local event path (bridge -> exchange -> listener -> refresh).
# Does not test the GitHub -> bridge leg; that needs the registered hook.
echo
echo "=== Local event path self-test ==="
if bash "$(dirname "$0")/verify_github_bridge.sh"; then
    echo "Self-test passed."
else
    echo "Self-test FAILED — fix the above before relying on the event path." >&2
fi

echo
echo "=== Installation complete ==="
echo
echo "Next steps:"
echo "- Nothing to register: the GitHub webhook leg is retired (owner"
echo "  decision 2026-12-21, \"we're not opening our system\")."
echo "- Repo refresh runs on jarvis-repo-refresh.timer (5 min) only — keep"
echo "  it enabled; do NOT disable or stretch it (the earlier \"stretch to"
echo "  ~30 min once a delivery is proven\" plan is retired; see"
echo "  specs/jarvis-repo-refresh.md)."
echo "- The local path still works and is testable any time with"
echo "  scripts/verify_github_bridge.sh."