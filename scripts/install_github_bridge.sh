#!/bin/bash
set -euo pipefail

# Install the GitHub webhook bridge and repo-refresh listener for
# event-driven mainline store refreshes (replaces the 5-minute timer).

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
    echo
    echo "You need to register this webhook on GitHub:"
    echo "  1. Go to https://github.com/ImMakingAJarvis/ai-agent-build/settings/hooks"
    echo "  2. Click 'Add webhook'"
    echo "  3. Payload URL: http://111.1.2.27:8103/webhook/github"
    echo "  4. Content type: application/json"
    echo "  5. Secret: $(cat "$SECRET_FILE")"
    echo "  6. Events: Pull requests (and any others you want)"
    echo "  7. Click 'Add webhook'"
    echo
else
    echo "Webhook secret already exists at $SECRET_FILE"
fi

# Enable and start services
echo "Enabling and starting services..."
sudo systemctl enable github-bridge.service
sudo systemctl enable repo-refresh-listener.service
sudo systemctl start github-bridge.service
sudo systemctl start repo-refresh-listener.service

# Check status
echo
echo "=== Service status ==="
systemctl status github-bridge.service --no-pager -l | head -10
echo
systemctl status repo-refresh-listener.service --no-pager -l | head -10

echo
echo "=== Installation complete ==="
echo
echo "Next steps:"
echo "1. Register the webhook on GitHub (see secret above)"
echo "2. Test by merging a PR and checking the logs:"
echo "   journalctl -u github-bridge -f"
echo "   journalctl -u repo-refresh-listener -f"
echo
echo "The 5-minute timer (jarvis-repo-refresh.timer) can now be disabled:"
echo "   sudo systemctl disable --now jarvis-repo-refresh.timer"