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
echo "You need to register this webhook on GitHub (manual — the app token"
echo "gets 403 on the hooks API, so only a human with repo admin can do it):"
echo "  1. Go to https://github.com/ImMakingAJarvis/ai-agent-build/settings/hooks"
echo "  2. Click 'Add webhook'"
echo "  3. Payload URL: http://111.1.2.27:8103/webhook/github"
echo "  4. Content type: application/json"
echo "  5. Secret: the value of $SECRET_FILE (cat it yourself; not printed here)"
echo "  6. Events: Pull requests"
echo "  7. Click 'Add webhook', then 'Edit' -> recent deliveries to confirm"
echo "     GitHub reaches the payload URL."
echo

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
echo "1. Register the webhook on GitHub (manual step above; the app token"
echo "   cannot do it — 403 on the hooks API)."
echo "2. Verify the GitHub leg: merge a PR (or replay a delivery from the"
echo "   hooks page) and check:"
echo "   journalctl -u github-bridge -f        # 'published event' with a github.com remote"
echo "   journalctl -u repo-refresh-listener -f  # 'merge detected' with a real title/repo"
echo
echo "Keep jarvis-repo-refresh.timer (5 min) running until a real webhook"
echo "delivery is proven — GitHub auto-disables hooks after repeated delivery"
echo "failures, and the timer is the safety net that catches that. Once the"
echo "webhook is proven, stretch the timer to ~30 min rather than disabling"
echo "it (specs/jarvis-repo-refresh.md has the edit)."