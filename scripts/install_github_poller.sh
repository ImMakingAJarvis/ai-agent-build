#!/bin/bash
set -euo pipefail

# Install the GitHub poller — the webhook bridge's polling half.
#
# Why a poller and not the webhook: registering a webhook needs a human with
# repo admin (the App token gets 403 on the hooks API), and it has never been
# done — cmd/github-bridge has run since 2026-12-12 with zero deliveries while
# the 5-minute jarvis-repo-refresh.timer did the real work. Polling needs only
# the read access the App already has.
#
# The webhook bridge is left installed and running: the two publish the same
# routing keys and payload shape, so if a hook is ever registered both paths
# feed the same consumers. Stop github-bridge only if you want a single path.

REPO="${GITHUB_POLLER_REPO:-ImMakingAJarvis/ai-agent-build}"
STATE_DIR="${GITHUB_POLLER_STATE_DIR:-/home/agent/.local/share/jarvis/github-poller}"

echo "=== GitHub poller installer ==="
echo "repo:  $REPO"
echo "state: $STATE_DIR/state.json"
echo

echo "Building github-poller..."
go build -o /tmp/github-poller ./cmd/github-poller

echo "Installing binary and unit..."
sudo install -m 755 /tmp/github-poller /usr/local/bin/github-poller
sudo install -m 644 systemd/github-poller.service /etc/systemd/system/github-poller.service

# The broker credentials live in their own env file, out of the unit and out of
# this repo (the same drop-in github-bridge and repo-refresh-listener use).
if [ -f /home/agent/.config/jarvis/rabbitmq-host.env ]; then
    sudo mkdir -p /etc/systemd/system/github-poller.service.d
    printf '[Service]\nEnvironmentFile=/home/agent/.config/jarvis/rabbitmq-host.env\n' \
        | sudo tee /etc/systemd/system/github-poller.service.d/rabbitmq.conf >/dev/null
    echo "installed the rabbitmq drop-in"
else
    echo "WARNING: /home/agent/.config/jarvis/rabbitmq-host.env is missing —"
    echo "         the service will dial amqp://localhost:5672 and may not connect."
fi

sudo systemctl daemon-reload

mkdir -p "$STATE_DIR"

echo
echo "Reloading the environment file..."
if ! grep -q '^GITHUB_POLLER_' /home/agent/.config/jarvis/agent.env 2>/dev/null; then
    cat >>/home/agent/.config/jarvis/agent.env <<EOF

# GitHub poller (specs/github-poller.md)
GITHUB_POLLER_REPO=$REPO
GITHUB_POLLER_INTERVAL=60
GITHUB_POLLER_STATE=$STATE_DIR/state.json
GITHUB_POLLER_LISTEN=:8104
EOF
    echo "appended GITHUB_POLLER_* to agent.env"
else
    echo "GITHUB_POLLER_* already in agent.env — left alone"
fi

echo
echo "Starting the service..."
sudo systemctl enable --now github-poller.service
sleep 2

echo
echo "--- verify ---"
systemctl is-active github-poller.service || true
curl -fsS "http://111.1.2.27:8104/healthz" && echo || echo "healthz not answering yet (check: journalctl -u github-poller -n 20)"
curl -fsS "http://111.1.2.27:8104/state" && echo || true

echo
echo "The first poll seeds the state without emitting (a seed must not replay"
echo "the repo's history). To replay events the hook path missed, run:"
echo "  sudo -u agent /usr/local/bin/github-poller -migrate -since <RFC3339>"
echo
echo "Done. The 5-minute jarvis-repo-refresh.timer can stay as a safety net;"
echo "stretch it only after a real event has been seen on the exchange."