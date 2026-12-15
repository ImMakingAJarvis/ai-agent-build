#!/usr/bin/env bash
# install_image_freshness.sh — build and install the jarvis-image-freshness
# CLI (compose image freshness audit) to /usr/local/bin.
# Same pattern as scripts/install_impact_cli.sh, plus the rule from the
# agent's CLAUDE.md: never install a binary built from a tree that is behind
# origin/main — refuse and say so instead.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin

cd "$REPO_ROOT"
export PATH="/usr/local/go/bin:${PATH}"

# Only a checkout with an origin to compare against can be checked; a fresh
# clone without a remote is left alone (nothing to be behind).
if git remote get-url origin >/dev/null 2>&1; then
  git fetch -q origin main 2>/dev/null || true
  if git rev-parse --verify -q origin/main >/dev/null 2>&1; then
    if ! git merge-base --is-ancestor origin/main HEAD; then
      echo "refusing: HEAD is behind origin/main — rebase or merge first" >&2
      exit 1
    fi
  fi
fi

echo "==> Building jarvis-image-freshness"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
go build -o "$TMP/jarvis-image-freshness" ./cmd/jarvis-image-freshness/

echo "==> Installing binary atomically"
sudo cp "$TMP/jarvis-image-freshness" "$BIN_DIR/jarvis-image-freshness.tmp"
sudo mv -f "$BIN_DIR/jarvis-image-freshness.tmp" "$BIN_DIR/jarvis-image-freshness"
sudo chmod 755 "$BIN_DIR/jarvis-image-freshness"

echo "==> jarvis-image-freshness installed"
jarvis-image-freshness -stale-only || true