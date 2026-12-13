#!/usr/bin/env bash
# install_impact_cli.sh — build and install the jarvis-impact CLI (pre-PR
# impact checklist) to /usr/local/bin.
# Same pattern as scripts/install_dashboard.sh.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin

cd "$REPO_ROOT"
export PATH="/usr/local/go/bin:${PATH}"

echo "==> Building jarvis-impact"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
go build -o "$TMP/jarvis-impact" ./cmd/jarvis-impact/

echo "==> Installing binary atomically"
sudo cp "$TMP/jarvis-impact" "$BIN_DIR/jarvis-impact.tmp"
sudo mv -f "$BIN_DIR/jarvis-impact.tmp" "$BIN_DIR/jarvis-impact"
sudo chmod 755 "$BIN_DIR/jarvis-impact"

echo "==> jarvis-impact installed"
